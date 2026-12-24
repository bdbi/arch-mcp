package install

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"arch-mcp/internal/pkgname"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type input struct {
	Name string `json:"name"`
}

func Register(server *mcp.Server, open func(context.Context) (Backend, error)) {
	registerInstaller(server, &mcp.Tool{
		Name:        "install_package",
		Description: "Install a package from the system's configured pacman repositories, including third-party repositories.",
	}, open, prepareRepositoryInstall)
}

func prepareRepositoryInstall(ctx context.Context, name string, backend Backend) (*confirmation, Result, error) {
	plan, err := backend.Prepare(ctx, name)
	if err != nil {
		return nil, Result{}, err
	}
	if plan.AlreadyInstalled {
		return nil, Result{Package: plan.Target, Status: "already_installed"}, nil
	}
	return confirmInstall(backend, plan, confirmationMessage(plan)), Result{}, nil
}

func validateInstallRequest(req *mcp.CallToolRequest, name string) error {
	caps := req.ClientCapabilities()
	if caps == nil || caps.Elicitation == nil || caps.Elicitation.Form == nil && caps.Elicitation.URL != nil {
		return errors.New("Installation unavailable: this MCP client does not support form elicitation. Use a compatible client.")
	}
	if version := req.ProtocolVersion(); version != roundTripProtocol && version != "2025-11-25" && version != "2025-06-18" {
		return errors.New("Installation unavailable: the negotiated MCP protocol does not support this tool's interactive confirmation.")
	}
	if !pkgname.Valid(name) {
		return errors.New("invalid package name")
	}
	return nil
}

type confirmation struct {
	target  Package
	form    *mcp.ElicitParams
	expires time.Time
	accept  func(context.Context) (*confirmation, Result, error)
}

func newConfirmation(target Package, message string, deadline time.Time, accept func(context.Context) (*confirmation, Result, error)) *confirmation {
	if deadline.IsZero() {
		deadline = time.Now().Add(authorizationWindow)
	}
	form := &mcp.ElicitParams{
		Mode:    "form",
		Message: message,
		RequestedSchema: map[string]any{
			"type":     "object",
			"required": []string{"confirm"},
			"properties": map[string]any{
				"confirm": map[string]any{"type": "boolean", "title": "Confirm", "default": false},
			},
		},
	}
	return &confirmation{target: target, form: form, expires: deadline, accept: accept}
}

func confirmInstall(backend Backend, plan Plan, message string) *confirmation {
	return newConfirmation(plan.Target, message, plan.ExpiresAt, func(ctx context.Context) (*confirmation, Result, error) {
		result, err := backend.Apply(ctx, plan.Token)
		return nil, result, err
	})
}

func (confirmation *confirmation) resume(ctx context.Context, answer *mcp.ElicitResult) (*confirmation, Result, error) {
	if ctx.Err() != nil || !time.Now().Before(confirmation.expires) || answer == nil {
		return nil, Result{}, errConfirmationUnavailable
	}
	result := Result{Package: confirmation.target}
	if answer.Action == "cancel" {
		result.Status = "canceled"
		return nil, result, nil
	}
	confirmed, _ := answer.Content["confirm"].(bool)
	if answer.Action != "accept" || !confirmed {
		result.Status = "declined"
		return nil, result, nil
	}
	return confirmation.accept(ctx)
}

var errConfirmationUnavailable = errors.New("installation confirmation unavailable or expired")

func confirmationMessage(plan Plan) string {
	var message strings.Builder
	fmt.Fprintf(&message, "Install %s %s from %s?\nPackages to install:", plan.Target.Name, plan.Target.Version, plan.Target.Repository)
	for _, pkg := range plan.Additions {
		fmt.Fprintf(&message, "\n- %s %s (%s/%s)", pkg.Name, pkg.Version, pkg.Repository, pkg.Architecture)
	}
	return message.String()
}
