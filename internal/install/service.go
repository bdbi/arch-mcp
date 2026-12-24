package install

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"sync"
	"time"

	"arch-mcp/internal/pkgname"
)

const authorizationWindow = 2 * time.Minute

var (
	errInvalidPlan        = errors.New("installation plan is invalid, expired or already used")
	errNotAuthorized      = errors.New("installation not authorized by Polkit")
	errTransactionChanged = errors.New("transaction_changed: request a new installation plan")
	errStopping           = errors.New("installation service is shutting down")
	ErrPlanInvalidated    = errors.New("requested package transaction is unavailable")
)

type PackageManager interface {
	Prepare(context.Context, string) (Plan, error)
	PrepareLocked(context.Context, string) (Transaction, error)
}

type Transaction interface {
	Plan() Plan
	Commit() error
	Close() error
}

type Authorizer interface {
	Authorize(context.Context, string, Package) error
}

type Service struct {
	manager       PackageManager
	authorizer    Authorizer
	mu            sync.Mutex
	pending       map[string]Plan
	senderCalls   map[string]map[*senderCall]struct{}
	transfers     map[string]*aurTransfer
	aurSlots      chan struct{}
	transferSlots chan struct{}
	stopping      bool
	requests      sync.WaitGroup
	shutdown      context.Context
	cancel        context.CancelFunc
}

func NewService(manager PackageManager, authorizer Authorizer) *Service {
	shutdown, cancel := context.WithCancel(context.Background())
	return &Service{
		manager: manager, authorizer: authorizer, pending: make(map[string]Plan),
		senderCalls: make(map[string]map[*senderCall]struct{}),
		shutdown:    shutdown, cancel: cancel,
	}
}

func (service *Service) beginRequest(parent context.Context) (context.Context, func(), error) {
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.stopping {
		return nil, nil, errStopping
	}
	service.requests.Add(1)
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(service.shutdown, cancel)
	return ctx, func() {
		stop()
		cancel()
		service.requests.Done()
	}, nil
}

func (service *Service) Prepare(ctx context.Context, sender, name string) (Plan, error) {
	ctx, done, err := service.beginRequest(ctx)
	if err != nil {
		return Plan{}, err
	}
	defer done()
	if !pkgname.Valid(name) {
		return Plan{}, errors.New("invalid package name")
	}
	if err := ctx.Err(); err != nil {
		return Plan{}, err
	}
	service.forget(sender)
	plan, err := service.manager.Prepare(ctx, name)
	if err != nil {
		return Plan{}, err
	}
	return service.publish(ctx, sender, plan)
}

func (service *Service) publish(ctx context.Context, sender string, plan Plan) (Plan, error) {
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.stopping {
		return Plan{}, errStopping
	}
	if err := ctx.Err(); err != nil {
		return Plan{}, err
	}
	if plan.AlreadyInstalled {
		return plan, nil
	}
	plan.Token = rand.Text()
	now := time.Now()
	plan.ExpiresAt = now.Add(authorizationWindow)
	for id, pending := range service.pending {
		if !now.Before(pending.ExpiresAt) {
			service.forgetLocked(id)
		}
	}
	service.forgetLocked(sender)
	if plan.staged != nil {
		token := plan.Token
		plan.timer = time.AfterFunc(authorizationWindow, func() {
			service.mu.Lock()
			defer service.mu.Unlock()
			if service.pending[sender].Token == token {
				service.forgetLocked(sender)
			}
		})
	}
	service.pending[sender] = plan
	return plan, nil
}

func (service *Service) Apply(ctx context.Context, sender, token string) (Result, error) {
	ctx, done, err := service.beginRequest(ctx)
	if err != nil {
		return Result{}, err
	}
	defer done()
	plan, ok := service.consume(sender, token)
	if !ok {
		return Result{}, errInvalidPlan
	}
	defer plan.staged.Close()
	ctx, cancel := context.WithDeadline(ctx, plan.ExpiresAt)
	defer cancel()
	if err := service.authorize(ctx, sender, plan); err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	tx, err := service.prepareLocked(ctx, plan)
	if errors.Is(err, ErrPlanInvalidated) {
		return Result{}, errTransactionChanged
	}
	if err != nil {
		return Result{}, err
	}
	defer tx.Close()
	current := tx.Plan()
	if current.AlreadyInstalled {
		return Result{}, errTransactionChanged
	}
	if plan.staged != nil {
		digest, err := current.transactionDigest()
		if err != nil || current.Target.Name != plan.Target.Name || current.Target.Repository != "aur" ||
			digest != plan.staged.planDigest || !plan.staged.matchesDigest() {
			return Result{}, errTransactionChanged
		}
	} else if current.Target != plan.Target || !slices.Equal(current.Additions, plan.Additions) {
		return Result{}, errTransactionChanged
	}
	if err := service.beginCommit(ctx); err != nil {
		return Result{}, err
	}
	if err := tx.Commit(); err != nil {
		return Result{}, err
	}
	return Result{Status: "installed", Package: current.Target}, nil
}

func (service *Service) authorize(ctx context.Context, sender string, plan Plan) error {
	if plan.staged == nil {
		return service.authorizer.Authorize(ctx, sender, plan.Target)
	}
	return service.authorizer.(authorizationChecker).AuthorizeArtifact(ctx, sender, plan.Target, plan.ArtifactSHA256)
}

func (service *Service) prepareLocked(ctx context.Context, plan Plan) (Transaction, error) {
	if plan.staged == nil {
		return service.manager.PrepareLocked(ctx, plan.Target.Name)
	}
	return service.manager.(localPackageManager).PrepareLocalLocked(ctx, plan.Target.Name, plan.staged.path)
}

func (service *Service) beginCommit(ctx context.Context) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.stopping {
		return errStopping
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

func (service *Service) Shutdown() {
	service.mu.Lock()
	service.stopping = true
	service.cancel()
	for sender := range service.pending {
		service.forgetLocked(sender)
	}
	for sender := range service.transfers {
		service.forgetTransferLocked(sender)
	}
	service.mu.Unlock()
	service.requests.Wait()
}

func (service *Service) consume(sender, token string) (Plan, bool) {
	service.mu.Lock()
	defer service.mu.Unlock()
	plan, ok := service.pending[sender]
	if !ok || token == "" || token != plan.Token {
		return Plan{}, false
	}
	delete(service.pending, sender)
	if plan.timer != nil {
		plan.timer.Stop()
	}
	if !time.Now().Before(plan.ExpiresAt) {
		plan.staged.Close()
		return Plan{}, false
	}
	return plan, true
}

func (service *Service) forget(sender string) {
	service.mu.Lock()
	defer service.mu.Unlock()
	service.forgetLocked(sender)
	service.forgetTransferLocked(sender)
}

func (service *Service) forgetLocked(sender string) {
	plan := service.pending[sender]
	delete(service.pending, sender)
	if plan.timer != nil {
		plan.timer.Stop()
	}
	plan.staged.Close()
}
