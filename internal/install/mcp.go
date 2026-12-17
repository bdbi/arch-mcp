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
	caps := req.ClientCapabilities()
	if caps == nil || caps.Elicitation == nil || caps.Elicitation.Form == nil && caps.Elicitation.URL != nil {
		return Result{}, errors.New("Installation unavailable: this MCP client does not support form elicitation. Use a compatible client.")
	}
	if version := req.ProtocolVersion(); version != "2025-11-25" && version != "2025-06-18" {
		return Result{}, errors.New("Installation unavailable: the negotiated MCP protocol does not support this tool's interactive confirmation.")
	}
	if !pkgname.Valid(name) {
		return Result{}, errors.New("invalid package name")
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
	result := Result{Package: plan.Target}
	if plan.AlreadyInstalled {
		result.Status = "already_installed"
		return result, nil
	}

	deadline := plan.ExpiresAt
	if deadline.IsZero() {
		deadline = time.Now().Add(2 * time.Minute)
	}
	confirmCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	answer, err := req.Session.Elicit(confirmCtx, &mcp.ElicitParams{
		Mode:    "form",
		Message: confirmationMessage(plan),
		RequestedSchema: map[string]any{
			"type":     "object",
			"required": []string{"confirm"},
			"properties": map[string]any{
				"confirm": map[string]any{"type": "boolean", "title": "Confirm installation", "default": false},
			},
		},
	})
	if err != nil || confirmCtx.Err() != nil {
		return Result{}, errors.New("installation confirmation unavailable or expired")
	}
	if answer.Action == "cancel" {
		result.Status = "canceled"
		return result, nil
	}
	confirmed, _ := answer.Content["confirm"].(bool)
	if answer.Action != "accept" || !confirmed {
		result.Status = "declined"
		return result, nil
	}
	return backend.Apply(ctx, plan.Token)
}

func confirmationMessage(plan Plan) string {
	var message strings.Builder
	fmt.Fprintf(&message, "Install %s %s from %s?\nPackages to install:", plan.Target.Name, plan.Target.Version, plan.Target.Repository)
	for _, pkg := range plan.Additions {
		fmt.Fprintf(&message, "\n- %s %s (%s/%s)", pkg.Name, pkg.Version, pkg.Repository, pkg.Architecture)
	}
	return message.String()
}
