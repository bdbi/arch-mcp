package arch

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const officialHost = "archlinux.org"

type officialPackage struct {
	Name         string `json:"name"`
	Version      string `json:"version"`
	Repository   string `json:"repository"`
	Architecture string `json:"architecture"`
	URL          string `json:"url"`
}

type officialSearchOutput struct {
	Results []officialPackage `json:"results"`
}

type officialPackageRecord struct {
	Name         string `json:"pkgname"`
	Version      string `json:"pkgver"`
	Release      string `json:"pkgrel"`
	Epoch        int    `json:"epoch"`
	Repository   string `json:"repo"`
	Architecture string `json:"arch"`
}

func RegisterOfficialPackages(server *mcp.Server, client *Client) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "official_package_search",
		Description: "Search the official Arch Linux repositories. Returns up to 20 packages with versions and source URLs.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input searchInput) (*mcp.CallToolResult, officialSearchOutput, error) {
		output, err := client.searchOfficialPackages(ctx, strings.TrimSpace(input.Query))
		return nil, output, err
	})
}

func (client *Client) searchOfficialPackages(ctx context.Context, query string) (officialSearchOutput, error) {
	if !validSearchText(query) {
		return officialSearchOutput{}, errors.New("query must contain 1 to 255 bytes of UTF-8 text")
	}
	params := url.Values{"q": {query}}
	body, _, err := client.get(ctx, url.URL{
		Scheme: "https", Host: officialHost, Path: "/packages/search/json/", RawQuery: params.Encode(),
	}, maxHTTPBytes)
	if err != nil {
		return officialSearchOutput{}, err
	}
	var response struct {
		Valid   bool                    `json:"valid"`
		Results []officialPackageRecord `json:"results"`
	}
	if err := json.Unmarshal(body, &response); err != nil || !response.Valid || response.Results == nil {
		return officialSearchOutput{}, errors.New("invalid official package search response")
	}
	records := response.Results[:min(len(response.Results), maxResults)]
	results := make([]officialPackage, 0, len(records))
	for _, record := range records {
		if record.Name == "" || record.Version == "" || record.Release == "" || record.Epoch < 0 ||
			record.Repository == "" || record.Architecture == "" {
			return officialSearchOutput{}, errors.New("official package search returned incomplete or invalid metadata")
		}
		results = append(results, record.result())
	}
	return officialSearchOutput{Results: results}, nil
}

func (record officialPackageRecord) result() officialPackage {
	version := record.Version + "-" + record.Release
	if record.Epoch != 0 {
		version = strconv.Itoa(record.Epoch) + ":" + version
	}
	source := "https://" + officialHost + "/packages/" +
		url.PathEscape(record.Repository) + "/" + url.PathEscape(record.Architecture) + "/" + url.PathEscape(record.Name) + "/"
	return officialPackage{
		Name:         record.Name,
		Version:      version,
		Repository:   record.Repository,
		Architecture: record.Architecture,
		URL:          source,
	}
}
