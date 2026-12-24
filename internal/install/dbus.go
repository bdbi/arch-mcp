package install

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"arch-mcp/internal/aurreview"

	"github.com/godbus/dbus/v5"
)

const (
	busName = "org.archmcp.Install1"
	busPath = dbus.ObjectPath("/org/archmcp/Install1")
)

type busBackend struct{ conn *dbus.Conn }

// Each AUR request owns its sealed files until transfer or confirmation cleanup.
type aurBusBackend struct {
	*busBackend
	pkg, sig *os.File
}

var previewSlots = make(chan struct{}, 4)

func OpenSystemBus(ctx context.Context) (Backend, error) {
	return openBus(ctx)
}

func OpenAURSystemBus(ctx context.Context) (AURBackend, error) {
	bus, err := openBus(ctx)
	if err != nil {
		return nil, err
	}
	return &aurBusBackend{busBackend: bus}, nil
}

func openBus(ctx context.Context) (*busBackend, error) {
	conn, err := dbus.ConnectSystemBus(dbus.WithContext(ctx))
	if err != nil {
		return nil, errors.New("installation service unavailable: could not connect to the system bus")
	}
	return &busBackend{conn: conn}, nil
}

func (backend *busBackend) Prepare(ctx context.Context, name string) (Plan, error) {
	var plan Plan
	err := backend.call(ctx, "Prepare", &plan, name)
	return plan, err
}

func (backend *busBackend) Apply(ctx context.Context, token string) (Result, error) {
	var result Result
	err := backend.call(ctx, "Apply", &result, token)
	return result, err
}

func (backend *busBackend) Close() error { return backend.conn.Close() }

func (backend *aurBusBackend) CheckAUR(ctx context.Context, name string) (Plan, error) {
	var plan Plan
	err := backend.call(ctx, "CheckAUR", &plan, name)
	return plan, err
}

func (backend *aurBusBackend) Close() error {
	backend.releaseFiles()
	return backend.busBackend.Close()
}

func (backend *aurBusBackend) releaseFiles() {
	if backend.pkg == nil {
		return
	}
	backend.pkg.Close()
	if backend.sig != nil {
		backend.sig.Close()
	}
	backend.pkg, backend.sig = nil, nil
	<-previewSlots
}

func (backend *aurBusBackend) PreviewAUR(ctx context.Context, recipe aurreview.Recipe, file, signature *os.File) (Plan, error) {
	select {
	case previewSlots <- struct{}{}:
	default:
		return Plan{}, errors.New("too many AUR packages awaiting confirmation")
	}
	hash := sha256.New()
	pkg, err := sealAURFile(ctx, file, maxArtifactBytes, hash)
	if err != nil {
		<-previewSlots
		return Plan{}, err
	}
	backend.pkg = pkg
	if signature != nil {
		backend.sig, err = sealAURFile(ctx, signature, maxSignatureBytes, io.Discard)
		if err != nil {
			return Plan{}, err
		}
	}
	plan, err := previewAUR(ctx, recipe.Name, backend.pkg, backend.sig)
	if err != nil || plan.AlreadyInstalled {
		return plan, err
	}
	plan.Revision = recipe.Revision
	plan.ArtifactSHA256 = hex.EncodeToString(hash.Sum(nil))
	return plan, nil
}

func (backend *aurBusBackend) StageAUR(ctx context.Context, plan Plan) (string, error) {
	if backend.pkg == nil {
		return "", errInvalidPlan
	}
	digest, err := plan.transactionDigest()
	if err != nil {
		return "", err
	}
	var offer transferOffer
	if err := backend.call(ctx, "OpenAURTransfer", &offer, plan.Target.Name, plan.Revision); err != nil {
		return "", err
	}
	transferCtx, cancel := context.WithTimeout(ctx, transferLifetime)
	defer cancel()
	if err := sendAURFiles(transferCtx, offer, 0, backend.pkg, backend.sig); err != nil {
		return "", err
	}
	backend.releaseFiles()
	var staged Plan
	if err := backend.call(ctx, "StageAUR", &staged, offer.Address, digest); err != nil {
		return "", err
	}
	if staged.ArtifactSHA256 != plan.ArtifactSHA256 || staged.Revision != plan.Revision ||
		staged.Target.Name != plan.Target.Name || staged.Token == "" || !time.Now().Before(staged.ExpiresAt) {
		return "", errors.New("installation helper returned an invalid AUR staging receipt")
	}
	return staged.Token, nil
}

func (backend *busBackend) call(ctx context.Context, method string, output any, arguments ...any) error {
	var encoded string
	err := backend.conn.Object(busName, busPath).CallWithContext(ctx, busName+"."+method, 0, arguments...).Store(&encoded)
	if err != nil {
		var busErr dbus.Error
		if errors.As(err, &busErr) && busErr.Name == busName+".Error" && len(busErr.Body) == 1 {
			if message, ok := busErr.Body[0].(string); ok {
				return errors.New(message)
			}
		}
		return errors.New("installation service unavailable or request interrupted")
	}
	if err := json.Unmarshal([]byte(encoded), output); err != nil {
		return errors.New("invalid response from installation service")
	}
	return nil
}

type busService struct {
	conn    *dbus.Conn
	service *Service
}

type senderCall struct{ cancel context.CancelFunc }

func Export(conn *dbus.Conn, service *Service) error {
	err := conn.AddMatchSignal(
		dbus.WithMatchSender("org.freedesktop.DBus"),
		dbus.WithMatchInterface("org.freedesktop.DBus"),
		dbus.WithMatchMember("NameOwnerChanged"),
	)
	if err != nil {
		return err
	}
	signals := make(chan *dbus.Signal, 16)
	conn.Signal(signals)
	go func() {
		for {
			select {
			case signal, ok := <-signals:
				if !ok {
					return
				}
				if sender, ok := disconnectedSender(signal); ok {
					service.disconnectSender(sender)
				}
			case <-conn.Context().Done():
				return
			}
		}
	}()
	if err := conn.Export(busService{conn, service}, busPath, busName); err != nil {
		return err
	}
	reply, err := conn.RequestName(busName, dbus.NameFlagDoNotQueue)
	if err != nil {
		return err
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		return errors.New("installation service name is already in use")
	}
	return nil
}

func (server busService) Prepare(sender dbus.Sender, name string) (string, *dbus.Error) {
	ctx, done := server.watchSender(string(sender))
	defer done()
	plan, err := server.service.Prepare(ctx, string(sender), name)
	return encodeBusResult(plan, err)
}

func (server busService) Apply(sender dbus.Sender, token string) (string, *dbus.Error) {
	ctx, done := server.watchSender(string(sender))
	defer done()
	result, err := server.service.Apply(ctx, string(sender), token)
	return encodeBusResult(result, err)
}

func (server busService) CheckAUR(sender dbus.Sender, name string) (string, *dbus.Error) {
	ctx, done := server.watchSender(string(sender))
	defer done()
	plan, err := server.service.CheckAUR(ctx, string(sender), name)
	return encodeBusResult(plan, err)
}

func (server busService) OpenAURTransfer(sender dbus.Sender, name, revision string) (string, *dbus.Error) {
	ctx, done := server.watchSender(string(sender))
	defer done()
	var uid uint32
	if err := server.conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.GetConnectionUnixUser", 0, string(sender)).Store(&uid); err != nil {
		return encodeBusResult(nil, errors.New("could not identify AUR artifact sender"))
	}
	offer, err := server.service.openAURTransfer(ctx, string(sender), name, revision, uid)
	return encodeBusResult(offer, err)
}

func (server busService) StageAUR(sender dbus.Sender, address, digest string) (string, *dbus.Error) {
	ctx, done := server.watchSender(string(sender))
	defer done()
	plan, err := server.service.stageAURTransfer(ctx, string(sender), address, digest)
	return encodeBusResult(plan, err)
}

func disconnectedSender(signal *dbus.Signal) (string, bool) {
	if signal.Sender != "org.freedesktop.DBus" || signal.Name != "org.freedesktop.DBus.NameOwnerChanged" ||
		len(signal.Body) != 3 || signal.Body[2] != "" {
		return "", false
	}
	sender, ok := signal.Body[0].(string)
	return sender, ok && len(sender) > 0 && sender[0] == ':'
}

func (server busService) watchSender(sender string) (context.Context, func()) {
	ctx, cancel := context.WithTimeout(server.conn.Context(), 3*time.Minute)
	done := server.service.trackSenderCall(sender, cancel)
	var present bool
	err := server.conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.NameHasOwner", 0, sender).Store(&present)
	if err != nil || !present {
		cancel()
	}
	return ctx, done
}

func (service *Service) trackSenderCall(sender string, cancel context.CancelFunc) func() {
	call := &senderCall{cancel: cancel}
	service.mu.Lock()
	calls := service.senderCalls[sender]
	if calls == nil {
		calls = make(map[*senderCall]struct{})
		service.senderCalls[sender] = calls
	}
	calls[call] = struct{}{}
	service.mu.Unlock()
	return func() {
		cancel()
		service.mu.Lock()
		defer service.mu.Unlock()
		calls := service.senderCalls[sender]
		delete(calls, call)
		if len(calls) == 0 {
			delete(service.senderCalls, sender)
		}
	}
}

func (service *Service) disconnectSender(sender string) {
	service.mu.Lock()
	defer service.mu.Unlock()
	for call := range service.senderCalls[sender] {
		call.cancel()
	}
	delete(service.senderCalls, sender)
	service.forgetLocked(sender)
	service.forgetTransferLocked(sender)
}

func encodeBusResult(result any, err error) (string, *dbus.Error) {
	if err != nil {
		return "", dbus.NewError(busName+".Error", []any{err.Error()})
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return "", dbus.NewError(busName+".Error", []any{"could not encode installation result"})
	}
	return string(encoded), nil
}
