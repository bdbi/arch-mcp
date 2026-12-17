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
	mcp.AddTool(server, &mcp.Tool{
		Name:        "install_aur_package",
		Description: "Build and install an AUR package.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, input input) (*mcp.CallToolResult, Result, error) {
		if err := validateInstallRequest(req, input.Name); err != nil {
			return nil, Result{}, err
		}
		backend, err := open(ctx)
		if err != nil {
			return nil, Result{}, err
		}
		defer backend.Close()
		result, err := installAUR(ctx, req, input.Name, backend, resolve, build)
		return nil, result, err
	})
}

func installAUR(ctx context.Context, req *mcp.CallToolRequest, name string, backend AURBackend, resolve func(context.Context, string) (aurreview.Recipe, error), build func(context.Context, aurreview.Recipe) (*aurbuild.Artifact, error)) (Result, error) {
	existing, err := backend.CheckAUR(ctx, name)
	if err != nil {
		return Result{}, err
	}
	if existing.AlreadyInstalled {
		return Result{Package: existing.Target, Status: "already_installed"}, nil
	}
	recipe, err := resolve(ctx, name)
	if err != nil {
		return Result{}, err
	}
	buildPrompt := fmt.Sprintf("Build AUR package %s (base %s)?\nSource: %s\nRevision: %s\nThe build runs the community PKGBUILD with your user's permissions.",
		recipe.Name, recipe.Base, recipe.Source, recipe.Revision)
	status, err := askConfirmation(ctx, req, buildPrompt, time.Time{})
	if err != nil || status != "" {
		return Result{Package: Package{Name: name, Repository: "aur"}, Status: status}, err
	}
	artifact, err := build(ctx, recipe)
	if err != nil {
		return Result{}, err
	}
	defer artifact.Close()
	plan, err := backend.StageAUR(ctx, recipe, artifact.Package, artifact.Signature)
	if err != nil {
		return Result{}, err
	}
	if plan.AlreadyInstalled {
		return Result{Package: plan.Target, Status: "already_installed"}, nil
	}
	digest, err := hex.DecodeString(plan.ArtifactSHA256)
	if err != nil || len(digest) != 32 || plan.Revision != recipe.Revision ||
		plan.Target.Name != name || plan.Target.Repository != "aur" || plan.Token == "" {
		return Result{}, errors.New("installation helper returned an invalid AUR plan")
	}
	installPrompt := fmt.Sprintf("%s\nAUR recipe revision: %s\nArtifact SHA-256: %s\nPackage installation scripts can run as root. Polkit authorization follows confirmation.",
		confirmationMessage(plan), plan.Revision, plan.ArtifactSHA256)
	status, err = askConfirmation(ctx, req, installPrompt, plan.ExpiresAt)
	if err != nil || status != "" {
		return Result{Package: plan.Target, Status: status}, err
	}
	return backend.Apply(ctx, plan.Token)
}
