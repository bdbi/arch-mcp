package arch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"arch-mcp/internal/aurreview"
	"arch-mcp/internal/pkgname"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	aurHost          = "aur.archlinux.org"
	aurWarning       = "Contenuto inviato dalla comunità AUR; la consultazione non ne verifica la sicurezza."
	maxPKGBUILDBytes = 128 << 10
)

type aurSearchInput struct {
	Query string `json:"query" jsonschema:"Package name search text (2 to 255 bytes)."`
}

type aurNameInput struct {
	Name string `json:"name" jsonschema:"Exact AUR package name."`
}

type aurPackage struct {
	Name        string `json:"name"`
	PackageBase string `json:"package_base"`
	Version     string `json:"version"`
	Description string `json:"description"`
	URL         string `json:"url"`
}

type aurSearchOutput struct {
	Results []aurPackage `json:"results"`
	Warning string       `json:"warning"`
}

type aurInfoOutput struct {
	aurPackage
	Maintainer string `json:"maintainer"`
	Warning    string `json:"warning"`
}

type aurPKGBUILDOutput struct {
	Name        string `json:"name"`
	PackageBase string `json:"package_base"`
	URL         string `json:"url"`
	Content     string `json:"content"`
	Warning     string `json:"warning"`
}

type aurPackageRecord struct {
	Name        string
	PackageBase string
	Version     string
	Description string
	Maintainer  string
}

func RegisterAUR(server *mcp.Server, client *Client) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "aur_search",
		Description: "Search the community-maintained Arch User Repository by package name (2 to 255 bytes).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input aurSearchInput) (*mcp.CallToolResult, aurSearchOutput, error) {
		output, err := client.searchAUR(ctx, strings.TrimSpace(input.Query))
		return nil, output, err
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "aur_package_info",
		Description: "Read community-maintained AUR metadata for an exact package name.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input aurNameInput) (*mcp.CallToolResult, aurInfoOutput, error) {
		output, err := client.aurPackageInfo(ctx, input.Name)
		return nil, output, err
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "aur_pkgbuild",
		Description: "Read the untrusted PKGBUILD text (up to 128 KiB) for an AUR package. This does not execute or verify it.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input aurNameInput) (*mcp.CallToolResult, aurPKGBUILDOutput, error) {
		output, err := client.readAURPKGBUILD(ctx, input.Name)
		return nil, output, err
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "aur_assess_package",
		Description: "Assess an AUR package recipe.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input aurNameInput) (*mcp.CallToolResult, aurreview.Report, error) {
		output, err := client.assessAUR(ctx, input.Name, aurreview.Fetch)
		return nil, output, err
	})
}

func (client *Client) searchAUR(ctx context.Context, query string) (aurSearchOutput, error) {
	if !validSearchText(query) || len(query) < 2 || query == ".." {
		return aurSearchOutput{}, errors.New("query must be 2 to 255 bytes of UTF-8 search text")
	}
	const searchPath = "/rpc/v5/search/"
	records, err := client.getAURRecords(ctx, url.URL{
		Scheme: "https", Host: aurHost, Path: searchPath + query,
		RawPath: searchPath + url.PathEscape(query), RawQuery: "by=name",
	}, "search")
	if err != nil {
		return aurSearchOutput{}, err
	}
	records = records[:min(len(records), maxResults)]
	results := make([]aurPackage, 0, len(records))
	for _, record := range records {
		if !pkgname.Valid(record.Name) || !pkgname.Valid(record.PackageBase) || strings.TrimSpace(record.Version) == "" {
			return aurSearchOutput{}, errors.New("AUR returned incomplete or invalid package metadata")
		}
		results = append(results, record.result())
	}
	return aurSearchOutput{Results: results, Warning: aurWarning}, nil
}

func (client *Client) aurPackageInfo(ctx context.Context, name string) (aurInfoOutput, error) {
	record, err := client.lookupAURPackage(ctx, name)
	if err != nil {
		return aurInfoOutput{}, err
	}
	return aurInfoOutput{aurPackage: record.result(), Maintainer: record.Maintainer, Warning: aurWarning}, nil
}

func (client *Client) readAURPKGBUILD(ctx context.Context, name string) (aurPKGBUILDOutput, error) {
	record, err := client.lookupAURPackage(ctx, name)
	if err != nil {
		return aurPKGBUILDOutput{}, err
	}
	params := url.Values{"h": {record.PackageBase}}
	endpoint := url.URL{Scheme: "https", Host: aurHost, Path: "/cgit/aur.git/plain/PKGBUILD", RawQuery: params.Encode()}
	body, contentType, err := client.get(ctx, endpoint, maxPKGBUILDBytes)
	if err != nil {
		return aurPKGBUILDOutput{}, err
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	probe := bytes.TrimSpace(bytes.TrimPrefix(body, []byte("\ufeff")))
	if err != nil || mediaType != "text/plain" || !utf8.Valid(body) ||
		strings.HasPrefix(http.DetectContentType(probe), "text/html") {
		return aurPKGBUILDOutput{}, errors.New("AUR did not return a text/plain UTF-8 PKGBUILD")
	}
	return aurPKGBUILDOutput{
		Name: record.Name, PackageBase: record.PackageBase, URL: endpoint.String(),
		Content: string(body), Warning: aurWarning,
	}, nil
}

func (client *Client) lookupAURPackage(ctx context.Context, name string) (aurPackageRecord, error) {
	if !pkgname.Valid(name) {
		return aurPackageRecord{}, errors.New("invalid AUR package name")
	}
	params := url.Values{"arg[]": {name}}
	records, err := client.getAURRecords(ctx, url.URL{
		Scheme: "https", Host: aurHost, Path: "/rpc/v5/info", RawQuery: params.Encode(),
	}, "multiinfo")
	if err != nil {
		return aurPackageRecord{}, err
	}
	for _, record := range records {
		if record.Name == name {
			if !pkgname.Valid(record.PackageBase) {
				return aurPackageRecord{}, errors.New("AUR returned an invalid package base")
			}
			if strings.TrimSpace(record.Version) == "" {
				return aurPackageRecord{}, errors.New("AUR did not return a package version")
			}
			return record, nil
		}
	}
	return aurPackageRecord{}, errNotFound
}

func (client *Client) getAURRecords(ctx context.Context, endpoint url.URL, responseType string) ([]aurPackageRecord, error) {
	body, _, err := client.get(ctx, endpoint, maxHTTPBytes)
	if err != nil {
		return nil, err
	}
	var response struct {
		Type    string
		Results []aurPackageRecord
	}
	if err := json.Unmarshal(body, &response); err != nil || response.Type != responseType || response.Results == nil {
		return nil, errors.New("AUR API error")
	}
	return response.Results, nil
}

func (record aurPackageRecord) result() aurPackage {
	return aurPackage{
		Name: record.Name, PackageBase: record.PackageBase, Version: record.Version,
		Description: record.Description, URL: "https://" + aurHost + "/packages/" + url.PathEscape(record.Name),
	}
}
