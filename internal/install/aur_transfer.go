package install

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"time"

	"arch-mcp/internal/aurreview"
)

const (
	transferPrefix   = "@arch-mcp-aur-"
	transferLifetime = 15 * time.Second
)

type aurTransfer struct {
	listener  *net.UnixListener
	timer     *time.Timer
	key       string
	name      string
	revision  string
	uid       uint32
	expiresAt time.Time
}

type transferOffer struct {
	Address string
	Key     string
}

func (service *Service) openAURTransfer(ctx context.Context, sender, name, revision string, uid uint32) (transferOffer, error) {
	ctx, done, err := service.beginRequest(ctx)
	if err != nil {
		return transferOffer{}, err
	}
	defer done()
	if !aurreview.ValidRevision(revision) {
		return transferOffer{}, errors.New("invalid AUR revision")
	}
	if _, err := service.checkAUR(ctx, sender, name); err != nil {
		return transferOffer{}, err
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.stopping {
		return transferOffer{}, errStopping
	}
	if err := ctx.Err(); err != nil {
		return transferOffer{}, err
	}
	service.forgetTransferLocked(sender)
	select {
	case service.transferSlots <- struct{}{}:
	default:
		return transferOffer{}, errors.New("too many AUR artifact transfers")
	}
	address := transferPrefix + rand.Text()
	listener, err := openTransferSocket(address)
	if err != nil {
		<-service.transferSlots
		return transferOffer{}, err
	}
	transfer := &aurTransfer{
		listener: listener, name: name, revision: revision, uid: uid,
		expiresAt: time.Now().Add(transferLifetime), key: rand.Text(),
	}
	transfer.timer = time.AfterFunc(time.Until(transfer.expiresAt), func() {
		service.mu.Lock()
		defer service.mu.Unlock()
		if service.transfers[sender] == transfer {
			service.forgetTransferLocked(sender)
		}
	})
	service.transfers[sender] = transfer
	return transferOffer{Address: address, Key: transfer.key}, nil
}

func (service *Service) stageAURTransfer(ctx context.Context, sender, address, digest string) (Plan, error) {
	ctx, done, err := service.beginRequest(ctx)
	if err != nil {
		return Plan{}, err
	}
	defer done()
	service.mu.Lock()
	transfer := service.transfers[sender]
	if transfer == nil || address != transfer.listener.Addr().String() {
		service.mu.Unlock()
		return Plan{}, errors.New("invalid or expired AUR artifact transfer")
	}
	if !time.Now().Before(transfer.expiresAt) {
		service.forgetTransferLocked(sender)
		service.mu.Unlock()
		return Plan{}, errors.New("expired AUR artifact transfer")
	}
	delete(service.transfers, sender)
	transfer.timer.Stop()
	service.mu.Unlock()
	defer transfer.listener.Close()
	defer func() { <-service.transferSlots }()

	receiveCtx, cancel := context.WithDeadline(ctx, transfer.expiresAt)
	defer cancel()
	pkg, signature, err := receiveAURFiles(receiveCtx, transfer.listener, transfer.uid, transfer.key)
	if err != nil {
		return Plan{}, err
	}
	defer pkg.Close()
	if signature != nil {
		defer signature.Close()
	}
	return service.StageAUR(ctx, sender, transfer.name, transfer.revision, digest, pkg, signature)
}

func (service *Service) forgetTransferLocked(sender string) {
	if transfer := service.transfers[sender]; transfer != nil {
		delete(service.transfers, sender)
		transfer.timer.Stop()
		_ = transfer.listener.Close()
		<-service.transferSlots
	}
}
