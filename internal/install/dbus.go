package install

import (
	"context"
	"encoding/json"
	"errors"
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

func OpenSystemBus(ctx context.Context) (Backend, error) {
	return openBus(ctx)
}

func OpenAURSystemBus(ctx context.Context) (AURBackend, error) {
	backend, err := openBus(ctx)
	if err != nil {
		return nil, err
	}
	if !backend.conn.SupportsUnixFDs() {
		_ = backend.Close()
		return nil, errors.New("installation service requires D-Bus Unix descriptor passing")
	}
	return backend, nil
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

func (backend *busBackend) CheckAUR(ctx context.Context, name string) (Plan, error) {
	var plan Plan
	err := backend.call(ctx, "CheckAUR", &plan, name)
	return plan, err
}

func (backend *busBackend) StageAUR(ctx context.Context, recipe aurreview.Recipe, file, signature *os.File) (Plan, error) {
	var plan Plan
	if signature != nil {
		err := backend.call(ctx, "StageSignedAUR", &plan, recipe.Name, recipe.Revision, dbus.UnixFD(file.Fd()), dbus.UnixFD(signature.Fd()))
		return plan, err
	}
	err := backend.call(ctx, "StageAUR", &plan, recipe.Name, recipe.Revision, dbus.UnixFD(file.Fd()))
	return plan, err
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
					service.forget(sender)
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

func (server busService) StageAUR(sender dbus.Sender, name, revision string, packageFD dbus.UnixFD) (string, *dbus.Error) {
	return server.stageAUR(sender, name, revision, []dbus.UnixFD{packageFD})
}

func (server busService) StageSignedAUR(sender dbus.Sender, name, revision string, packageFD, signatureFD dbus.UnixFD) (string, *dbus.Error) {
	return server.stageAUR(sender, name, revision, []dbus.UnixFD{packageFD, signatureFD})
}

func (server busService) stageAUR(sender dbus.Sender, name, revision string, fds []dbus.UnixFD) (string, *dbus.Error) {
	files := make(map[dbus.UnixFD]*os.File, len(fds))
	for _, fd := range fds {
		if _, exists := files[fd]; !exists {
			files[fd] = os.NewFile(uintptr(fd), "AUR artifact")
		}
	}
	defer func() {
		for _, file := range files {
			if file != nil {
				_ = file.Close()
			}
		}
	}()
	if len(fds) == 0 || len(fds) > 2 || len(files) != len(fds) {
		return encodeBusResult(nil, errors.New("invalid number of AUR artifact descriptors"))
	}
	var signature *os.File
	if len(fds) == 2 {
		signature = files[fds[1]]
	}
	ctx, done := server.watchSender(string(sender))
	defer done()
	plan, err := server.service.StageAUR(ctx, string(sender), name, revision, files[fds[0]], signature)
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
	signals := make(chan *dbus.Signal, 8)
	server.conn.Signal(signals)
	var present bool
	err := server.conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.NameHasOwner", 0, sender).Store(&present)
	if err != nil || !present {
		cancel()
	}
	go func() {
		for {
			select {
			case signal, ok := <-signals:
				if !ok {
					return
				}
				if lost, ok := disconnectedSender(signal); ok && lost == sender {
					cancel()
					server.service.forget(sender)
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return ctx, func() {
		cancel()
		server.conn.RemoveSignal(signals)
	}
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
