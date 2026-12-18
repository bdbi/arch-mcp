package install

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"arch-mcp/internal/aurbuild"
	"arch-mcp/internal/aurreview"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func RegisterAUR(server *mcp.Server, open func(context.Context) (AURBackend, error), resolve func(context.Context, string) (aurreview.Recipe, error), build func(context.Context, aurreview.Recipe) (*aurbuild.Artifact, error)) {
	registerInstaller(server, &mcp.Tool{
		Name:        "install_aur_package",
		Description: "Build and install an AUR package.",
	}, open, func(ctx context.Context, name string, backend AURBackend) (*confirmation, Result, error) {
		return prepareAURBuild(ctx, name, backend, resolve, build)
	})
}

func prepareAURBuild(ctx context.Context, name string, backend AURBackend, resolve func(context.Context, string) (aurreview.Recipe, error), build func(context.Context, aurreview.Recipe) (*aurbuild.Artifact, error)) (*confirmation, Result, error) {
	existing, err := backend.CheckAUR(ctx, name)
	if err != nil {
		return nil, Result{}, err
	}
	if existing.AlreadyInstalled {
		return nil, Result{Package: existing.Target, Status: "already_installed"}, nil
	}
	recipe, err := resolve(ctx, name)
	if err != nil {
		return nil, Result{}, err
	}
	buildPrompt := fmt.Sprintf("Build AUR package %s (base %s)?\nSource: %s\nRevision: %s\nThe build runs the community PKGBUILD with your user's permissions.",
		recipe.Name, recipe.Base, recipe.Source, recipe.Revision)
	target := Package{Name: name, Repository: "aur"}
	return newConfirmation(target, buildPrompt, time.Time{}, func(ctx context.Context) (*confirmation, Result, error) {
		return prepareAURInstall(ctx, target.Name, recipe, backend, build)
	}), Result{}, nil
}

func prepareAURInstall(ctx context.Context, name string, recipe aurreview.Recipe, backend AURBackend, build func(context.Context, aurreview.Recipe) (*aurbuild.Artifact, error)) (*confirmation, Result, error) {
	artifact, err := build(ctx, recipe)
	if err != nil {
		return nil, Result{}, err
	}
	defer artifact.Close()
	plan, err := backend.StageAUR(ctx, recipe, artifact.Package, artifact.Signature)
	if err != nil {
		return nil, Result{}, err
	}
	if plan.AlreadyInstalled {
		return nil, Result{Package: plan.Target, Status: "already_installed"}, nil
	}
	digest, err := hex.DecodeString(plan.ArtifactSHA256)
	if err != nil || len(digest) != 32 || plan.Revision != recipe.Revision ||
		plan.Target.Name != name || plan.Target.Repository != "aur" || plan.Token == "" {
		return nil, Result{}, errors.New("installation helper returned an invalid AUR plan")
	}
	installPrompt := fmt.Sprintf("%s\nAUR recipe revision: %s\nArtifact SHA-256: %s\nPackage installation scripts can run as root. Polkit authorization follows confirmation.",
		confirmationMessage(plan), plan.Revision, plan.ArtifactSHA256)
	return confirmInstall(backend, plan, installPrompt), Result{}, nil
}
