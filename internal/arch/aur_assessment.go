package arch

import (
	"context"

	"arch-mcp/internal/aurreview"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerAURAssessment(server *mcp.Server, client *Client, fetch func(context.Context, string) (aurreview.Snapshot, error)) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "aur_assess_package",
		Description: "Assess an AUR package recipe.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input aurNameInput) (*mcp.CallToolResult, aurreview.Report, error) {
		output, err := client.assessAUR(ctx, input.Name, fetch)
		return nil, output, err
	})
}

func (client *Client) assessAUR(ctx context.Context, name string, fetch func(context.Context, string) (aurreview.Snapshot, error)) (aurreview.Report, error) {
	record, err := client.lookupAURPackage(ctx, name)
	if err != nil {
		return aurreview.Report{}, err
	}
	snapshot, err := fetch(ctx, record.PackageBase)
	if err != nil {
		return aurreview.Report{}, err
	}
	return aurreview.Assess(record.Name, record.PackageBase, snapshot), nil
}
