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
	manager    PackageManager
	authorizer Authorizer
	mu         sync.Mutex
	pending    map[string]Plan
}

func NewService(manager PackageManager, authorizer Authorizer) *Service {
	return &Service{manager: manager, authorizer: authorizer, pending: make(map[string]Plan)}
}

func (service *Service) Prepare(ctx context.Context, sender, name string) (Plan, error) {
	if !pkgname.Valid(name) {
		return Plan{}, errors.New("invalid package name")
	}
	service.forget(sender)
	plan, err := service.manager.Prepare(ctx, name)
	if err != nil {
		return Plan{}, err
	}
	if plan.AlreadyInstalled {
		return plan, nil
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Plan{}, err
	}
	plan.Token = rand.Text()
	now := time.Now()
	plan.ExpiresAt = now.Add(authorizationWindow)
	for id, pending := range service.pending {
		if !now.Before(pending.ExpiresAt) {
			delete(service.pending, id)
		}
	}
	service.pending[sender] = plan
	return plan, nil
}

func (service *Service) Apply(ctx context.Context, sender, token string) (Result, error) {
	plan, ok := service.consume(sender, token)
	if !ok {
		return Result{}, errInvalidPlan
	}
	ctx, cancel := context.WithDeadline(ctx, plan.ExpiresAt)
	defer cancel()
	if err := service.authorizer.Authorize(ctx, sender, plan.Target); err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	tx, err := service.manager.PrepareLocked(ctx, plan.Target.Name)
	if err != nil {
		return Result{}, err
	}
	defer tx.Close()
	current := tx.Plan()
	if current.AlreadyInstalled || current.Target != plan.Target || !slices.Equal(current.Additions, plan.Additions) {
		return Result{}, errTransactionChanged
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if err := tx.Commit(); err != nil {
		return Result{}, err
	}
	return Result{Status: "installed", Package: current.Target}, nil
}

func (service *Service) consume(sender, token string) (Plan, bool) {
	service.mu.Lock()
	defer service.mu.Unlock()
	plan, ok := service.pending[sender]
	if !ok || token == "" || token != plan.Token {
		return Plan{}, false
	}
	delete(service.pending, sender)
	return plan, time.Now().Before(plan.ExpiresAt)
}

func (service *Service) forget(sender string) {
	service.mu.Lock()
	defer service.mu.Unlock()
	delete(service.pending, sender)
}
