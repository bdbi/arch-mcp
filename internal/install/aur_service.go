package install

import (
	"context"
	"errors"
	"os"

	"arch-mcp/internal/aurreview"
	"arch-mcp/internal/pkgname"
)

var errAURDisabled = errors.New("AUR installation is disabled in the system helper")

type localPackageManager interface {
	LocalStatus(context.Context, string) (Plan, error)
	PreviewLocal(context.Context, string, string) (Plan, error)
	PrepareLocalLocked(context.Context, string, string) (Transaction, error)
}

type authorizationChecker interface {
	Check(context.Context, string, Package) error
	AuthorizeArtifact(context.Context, string, Package, string) error
}

// EnableAUR is only called at service startup.
func (service *Service) EnableAUR() {
	service.aurSlots = make(chan struct{}, 4)
	service.transferSlots = make(chan struct{}, 4)
	service.transfers = make(map[string]*aurTransfer)
}

func (service *Service) CheckAUR(ctx context.Context, sender, name string) (Plan, error) {
	ctx, done, err := service.beginRequest(ctx)
	if err != nil {
		return Plan{}, err
	}
	defer done()
	manager, err := service.checkAUR(ctx, sender, name)
	if err != nil {
		return Plan{}, err
	}
	return manager.LocalStatus(ctx, name)
}

func (service *Service) checkAUR(ctx context.Context, sender, name string) (localPackageManager, error) {
	manager, available := service.manager.(localPackageManager)
	checker, canCheck := service.authorizer.(authorizationChecker)
	if service.aurSlots == nil || !available || !canCheck {
		return nil, errAURDisabled
	}
	if !pkgname.Valid(name) {
		return nil, errors.New("invalid package name")
	}
	if err := checker.Check(ctx, sender, Package{Name: name, Repository: "aur"}); err != nil {
		return nil, err
	}
	return manager, nil
}

func (service *Service) StageAUR(ctx context.Context, sender, name, revision string, file, signature *os.File) (_ Plan, err error) {
	ctx, done, err := service.beginRequest(ctx)
	if err != nil {
		return Plan{}, err
	}
	defer done()
	manager, err := service.checkAUR(ctx, sender, name)
	if err != nil {
		return Plan{}, err
	}
	if file == nil || !aurreview.ValidRevision(revision) {
		return Plan{}, errors.New("missing package artifact or invalid AUR revision")
	}
	service.forget(sender)
	select {
	case service.aurSlots <- struct{}{}:
	default:
		return Plan{}, errors.New("too many AUR artifacts in staging")
	}
	artifact, err := stageArtifact(ctx, file, signature)
	if err != nil {
		<-service.aurSlots
		return Plan{}, err
	}
	artifact.release = func() { <-service.aurSlots }
	kept := false
	defer func() {
		if !kept {
			artifact.Close()
		}
	}()
	plan, err := manager.PreviewLocal(ctx, name, artifact.path)
	if err != nil {
		return Plan{}, err
	}
	if plan.AlreadyInstalled {
		return plan, nil
	}
	if plan.Target.Name != name || plan.Target.Repository != "aur" {
		return Plan{}, ErrPlanInvalidated
	}
	plan.Revision = revision
	plan.ArtifactSHA256 = artifact.digest
	plan.staged = artifact
	prepared, err := service.publish(ctx, sender, plan)
	kept = err == nil
	return prepared, err
}
