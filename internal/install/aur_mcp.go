package install

import (
	"context"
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
	if recipe.Name != name {
		return nil, Result{}, errors.New("AUR recipe does not match the requested package")
	}
	buildPrompt := fmt.Sprintf("Build AUR package %s (base %s)?\nSource: %s\nRevision: %s\nThe build runs the community PKGBUILD without a sandbox, with your user's permissions.",
		recipe.Name, recipe.Base, recipe.Source, recipe.Revision)
	target := Package{Name: name, Repository: "aur"}
	return newConfirmation(target, buildPrompt, time.Time{}, func(ctx context.Context) (*confirmation, Result, error) {
		return prepareAURInstall(ctx, recipe, backend, build)
	}), Result{}, nil
}

func prepareAURInstall(ctx context.Context, recipe aurreview.Recipe, backend AURBackend, build func(context.Context, aurreview.Recipe) (*aurbuild.Artifact, error)) (*confirmation, Result, error) {
	artifact, err := build(ctx, recipe)
	if err != nil {
		return nil, Result{}, err
	}
	defer artifact.Close()
	plan, err := backend.PreviewAUR(ctx, recipe, artifact.Package, artifact.Signature)
	if err != nil {
		return nil, Result{}, err
	}
	if plan.AlreadyInstalled {
		return nil, Result{Package: plan.Target, Status: "already_installed"}, nil
	}
	installPrompt := fmt.Sprintf("%s\nBuilt from: %s (base %s)\nAUR recipe revision: %s\nArtifact SHA-256: %s\nPackage installation scripts can run as root.",
		confirmationMessage(plan), recipe.Source, recipe.Base, plan.Revision, plan.ArtifactSHA256)
	return newConfirmation(plan.Target, installPrompt, time.Time{}, func(ctx context.Context) (*confirmation, Result, error) {
		token, err := backend.StageAUR(ctx, plan)
		if err != nil {
			return nil, Result{}, err
		}
		result, err := backend.Apply(ctx, token)
		return nil, result, err
	}), Result{}, nil
}
