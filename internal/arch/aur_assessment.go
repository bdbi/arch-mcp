package arch

import (
	"context"

	"arch-mcp/internal/aurreview"
)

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
