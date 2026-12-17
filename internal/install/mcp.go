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
	mcp.AddTool(server, &mcp.Tool{
		Name:        "install_package",
		Description: "Install a package from the official Arch repositories.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, input input) (*mcp.CallToolResult, Result, error) {
		result, err := installPackage(ctx, req, input.Name, open)
		return nil, result, err
	})
}

func installPackage(ctx context.Context, req *mcp.CallToolRequest, name string, open func(context.Context) (Backend, error)) (Result, error) {
	if err := validateInstallRequest(req, name); err != nil {
		return Result{}, err
	}
	backend, err := open(ctx)
	if err != nil {
		return Result{}, err
	}
	defer backend.Close()

	plan, err := backend.Prepare(ctx, name)
	if err != nil {
		return Result{}, err
	}
	if plan.AlreadyInstalled {
		return Result{Package: plan.Target, Status: "already_installed"}, nil
	}
	status, err := askConfirmation(ctx, req, confirmationMessage(plan), plan.ExpiresAt)
	if err != nil || status != "" {
		return Result{Package: plan.Target, Status: status}, err
	}
	return backend.Apply(ctx, plan.Token)
}

func validateInstallRequest(req *mcp.CallToolRequest, name string) error {
	caps := req.ClientCapabilities()
	if caps == nil || caps.Elicitation == nil || caps.Elicitation.Form == nil && caps.Elicitation.URL != nil {
		return errors.New("Installation unavailable: this MCP client does not support form elicitation. Use a compatible client.")
	}
	if version := req.ProtocolVersion(); version != "2025-11-25" && version != "2025-06-18" {
		return errors.New("Installation unavailable: the negotiated MCP protocol does not support this tool's interactive confirmation.")
	}
	if !pkgname.Valid(name) {
		return errors.New("invalid package name")
	}
	return nil
}

func askConfirmation(ctx context.Context, req *mcp.CallToolRequest, message string, deadline time.Time) (string, error) {
	if deadline.IsZero() {
		deadline = time.Now().Add(2 * time.Minute)
	}
	confirmCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	answer, err := req.Session.Elicit(confirmCtx, &mcp.ElicitParams{
		Mode:    "form",
		Message: message,
		RequestedSchema: map[string]any{
			"type":     "object",
			"required": []string{"confirm"},
			"properties": map[string]any{
				"confirm": map[string]any{"type": "boolean", "title": "Confirm", "default": false},
			},
		},
	})
	if err != nil || confirmCtx.Err() != nil {
		return "", errors.New("installation confirmation unavailable or expired")
	}
	if answer.Action == "cancel" {
		return "canceled", nil
	}
	confirmed, _ := answer.Content["confirm"].(bool)
	if answer.Action != "accept" || !confirmed {
		return "declined", nil
	}
	return "", nil
}

func confirmationMessage(plan Plan) string {
	var message strings.Builder
	fmt.Fprintf(&message, "Install %s %s from %s?\nPackages to install:", plan.Target.Name, plan.Target.Version, plan.Target.Repository)
	for _, pkg := range plan.Additions {
		fmt.Fprintf(&message, "\n- %s %s (%s/%s)", pkg.Name, pkg.Version, pkg.Repository, pkg.Architecture)
	}
	return message.String()
}
