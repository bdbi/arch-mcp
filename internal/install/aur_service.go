package install

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"

	"arch-mcp/internal/aurreview"
	"arch-mcp/internal/pkgname"
)

var errAURDisabled = errors.New("AUR installation is disabled in the system helper")

type localPackageManager interface {
	LocalStatus(context.Context, string) (Plan, error)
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

// The manager sorts additions by name before either side hashes the plan.
func (plan Plan) transactionDigest() (string, error) {
	data, err := json.Marshal(struct {
		Target    Package
		Additions []Package
	}{plan.Target, plan.Additions})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func (service *Service) StageAUR(ctx context.Context, sender, name, revision, digest string, file, signature *os.File) (Plan, error) {
	ctx, done, err := service.beginRequest(ctx)
	if err != nil {
		return Plan{}, err
	}
	defer done()
	if _, err := service.checkAUR(ctx, sender, name); err != nil {
		return Plan{}, err
	}
	if file == nil || !aurreview.ValidRevision(revision) {
		return Plan{}, errors.New("missing package artifact or invalid AUR revision")
	}
	if len(digest) != 2*sha256.Size {
		return Plan{}, errors.New("invalid AUR plan digest")
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return Plan{}, errors.New("invalid AUR plan digest")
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
	artifact.planDigest = digest
	plan, err := service.publish(ctx, sender, Plan{
		Target:         Package{Name: name, Repository: "aur"},
		Revision:       revision,
		ArtifactSHA256: artifact.digest,
		staged:         artifact,
	})
	if err != nil {
		artifact.Close()
	}
	return plan, err
}
