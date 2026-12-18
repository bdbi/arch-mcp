package arch

import (
	"context"
	_ "embed"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"
	"text/template"

	"arch-mcp/internal/aurreview"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

//go:embed aur_review_prompt.tmpl
var aurReviewPromptText string

var aurReviewTemplate = template.Must(template.New("aur_review_prompt").Parse(aurReviewPromptText))

func registerAURReviewPrompt(server *mcp.Server, client *Client, fetch func(context.Context, string) (aurreview.Snapshot, error)) {
	server.AddPrompt(&mcp.Prompt{
		Name:        "review_aur_package",
		Description: "Review an AUR package recipe.",
		Arguments:   []*mcp.PromptArgument{{Name: "name", Description: "Exact AUR package name.", Required: true}},
	}, func(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		record, err := client.lookupAURPackage(ctx, req.Params.Arguments["name"])
		if err != nil {
			return nil, err
		}
		snapshot, err := fetch(ctx, record.PackageBase)
		if err != nil {
			return nil, err
		}
		return aurReviewPrompt(record, snapshot)
	})
}

func (client *Client) ResolveAURRecipe(ctx context.Context, name string) (aurreview.Recipe, error) {
	record, err := client.lookupAURPackage(ctx, name)
	if err != nil {
		return aurreview.Recipe{}, err
	}
	snapshot, err := aurreview.Fetch(ctx, record.PackageBase)
	if err != nil {
		return aurreview.Recipe{}, err
	}
	return aurreview.Recipe{Name: record.Name, Base: record.PackageBase, Revision: snapshot.Revision, Source: snapshot.Source}, nil
}

func aurReviewPrompt(record aurPackageRecord, snapshot aurreview.Snapshot) (*mcp.GetPromptResult, error) {
	files := slices.Clone(snapshot.Files)
	slices.SortStableFunc(files, func(a, b aurreview.File) int {
		return reviewFilePriority(a.Path) - reviewFilePriority(b.Path)
	})
	messages := make([]*mcp.PromptMessage, 1, len(files)+1)
	const maxEvidenceBytes = 64 << 10
	remaining := maxEvidenceBytes
	var promptOmissions []string
	var includedRecipe, includedMetadata bool
	for _, file := range files {
		if file.Text == "" {
			promptOmissions = append(promptOmissions, fmt.Sprintf("%q: empty file", file.Path))
			continue
		}
		resource := url.URL{
			Scheme: "aur", Host: aurHost,
			Path: "/" + record.PackageBase + "/" + snapshot.Revision + "/" + file.Path,
		}
		uri := resource.String()
		size := len(file.Text) + len(uri)
		if size > remaining {
			promptOmissions = append(promptOmissions, fmt.Sprintf("%q: exceeds the remaining prompt evidence budget", file.Path))
			continue
		}
		messages = append(messages, &mcp.PromptMessage{
			Role: "user", Content: &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{
				URI: uri, MIMEType: "text/plain", Text: file.Text,
			}},
		})
		remaining -= size
		includedRecipe = includedRecipe || file.Path == "PKGBUILD"
		includedMetadata = includedMetadata || file.Path == ".SRCINFO"
	}

	data := struct {
		Name, PackageBase, Revision, Source string
		CoverageReasons, PromptOmissions    []string
		IncludedRecipe, IncludedMetadata    bool
	}{
		Name:             record.Name,
		PackageBase:      record.PackageBase,
		Revision:         snapshot.Revision,
		Source:           snapshot.Source,
		CoverageReasons:  snapshot.CoverageReasons,
		PromptOmissions:  promptOmissions,
		IncludedRecipe:   includedRecipe,
		IncludedMetadata: includedMetadata,
	}
	var prompt strings.Builder
	if err := aurReviewTemplate.Execute(&prompt, data); err != nil {
		return nil, fmt.Errorf("render AUR review prompt: %w", err)
	}

	messages[0] = &mcp.PromptMessage{Role: "user", Content: &mcp.TextContent{Text: prompt.String()}}
	return &mcp.GetPromptResult{Messages: messages}, nil
}

func reviewFilePriority(name string) int {
	switch name {
	case "PKGBUILD":
		return 0
	case ".SRCINFO":
		return 1
	}
	switch path.Ext(name) {
	case ".install", ".sh", ".bash", ".patch", ".diff":
		return 2
	default:
		return 3
	}
}
