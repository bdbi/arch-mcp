package arch

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	wikiHost     = "wiki.archlinux.org"
	maxWikiBytes = 64 << 10
)

type searchInput struct {
	Query string `json:"query" jsonschema:"Search text (1 to 255 bytes)."`
}

type wikiReadInput struct {
	Title string `json:"title" jsonschema:"One Arch Wiki page title (1 to 255 bytes)."`
}

type wikiLink struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

type wikiSearchOutput struct {
	Results []wikiLink `json:"results"`
}

type wikiReadOutput struct {
	wikiLink
	Format    string `json:"format"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
}

type wikiResponse struct {
	Error json.RawMessage `json:"error"`
	Query *struct {
		Search []struct{ Title string }
		Pages  []struct {
			Title     string
			Missing   bool
			Invalid   bool
			Revisions []struct {
				Slots struct {
					Main struct {
						ContentModel string `json:"contentmodel"`
						Content      *string
					}
				}
			}
		}
	}
}

func RegisterWiki(server *mcp.Server, client *Client) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "wiki_search",
		Description: "Search Arch Wiki articles and return up to 20 titles with source URLs.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input searchInput) (*mcp.CallToolResult, wikiSearchOutput, error) {
		output, err := client.searchWiki(ctx, strings.TrimSpace(input.Query))
		return nil, output, err
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "wiki_read",
		Description: "Read a page by title. Returns up to 64 KiB of untrusted wikitext and its source URL.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input wikiReadInput) (*mcp.CallToolResult, wikiReadOutput, error) {
		output, err := client.readWiki(ctx, strings.TrimSpace(input.Title))
		return nil, output, err
	})
}

func (client *Client) searchWiki(ctx context.Context, query string) (wikiSearchOutput, error) {
	if !validSearchText(query) {
		return wikiSearchOutput{}, errors.New("query must contain 1 to 255 bytes of UTF-8 text")
	}
	response, err := client.getWiki(ctx, url.Values{
		"list":        {"search"},
		"srnamespace": {"0"},
		"srlimit":     {strconv.Itoa(maxResults)},
		"srsearch":    {query},
	})
	if err != nil {
		return wikiSearchOutput{}, err
	}
	matches := response.Query.Search
	if matches == nil {
		return wikiSearchOutput{}, errors.New("invalid Arch Wiki response: missing search results")
	}
	results := make([]wikiLink, 0, min(len(matches), maxResults))
	for _, match := range matches[:min(len(matches), maxResults)] {
		if strings.TrimSpace(match.Title) == "" {
			return wikiSearchOutput{}, errors.New("invalid Arch Wiki response: missing article title")
		}
		results = append(results, wikiSource(match.Title))
	}
	return wikiSearchOutput{Results: results}, nil
}

func (client *Client) readWiki(ctx context.Context, title string) (wikiReadOutput, error) {
	if !validSearchText(title) || strings.Contains(title, "|") {
		return wikiReadOutput{}, errors.New("title must be one non-empty page title of at most 255 UTF-8 bytes")
	}
	response, err := client.getWiki(ctx, url.Values{
		"prop":          {"revisions"},
		"rvprop":        {"content|contentmodel"},
		"rvslots":       {"main"},
		"redirects":     {"1"},
		"formatversion": {"2"},
		"titles":        {title},
	})
	if err != nil {
		return wikiReadOutput{}, err
	}
	pages := response.Query.Pages
	if pages == nil || len(pages) > 1 {
		return wikiReadOutput{}, errors.New("invalid Arch Wiki response: expected one page")
	}
	if len(pages) == 0 || pages[0].Missing || pages[0].Invalid {
		return wikiReadOutput{}, errNotFound
	}
	page := pages[0]
	if strings.TrimSpace(page.Title) == "" {
		return wikiReadOutput{}, errors.New("invalid Arch Wiki response: missing page title")
	}
	if len(page.Revisions) == 0 || page.Revisions[0].Slots.Main.Content == nil {
		return wikiReadOutput{}, errors.New("Arch Wiki response has no page content")
	}
	slot := page.Revisions[0].Slots.Main
	if slot.ContentModel != "wikitext" {
		return wikiReadOutput{}, errors.New("Arch Wiki page is not wikitext")
	}
	content := *slot.Content
	end := min(len(content), maxWikiBytes)
	if end < len(content) {
		for !utf8.RuneStart(content[end]) {
			end--
		}
	}
	return wikiReadOutput{
		wikiLink:  wikiSource(page.Title),
		Format:    "wikitext",
		Content:   content[:end],
		Truncated: end < len(content),
	}, nil
}

func (client *Client) getWiki(ctx context.Context, query url.Values) (wikiResponse, error) {
	query.Set("action", "query")
	query.Set("format", "json")
	body, _, err := client.get(ctx, url.URL{
		Scheme: "https", Host: wikiHost, Path: "/api.php", RawQuery: query.Encode(),
	}, maxHTTPBytes)
	if err != nil {
		return wikiResponse{}, err
	}
	var response wikiResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return wikiResponse{}, errors.New("invalid Arch Wiki response")
	}
	if len(response.Error) != 0 || response.Query == nil {
		return wikiResponse{}, errors.New("Arch Wiki API error")
	}
	return response, nil
}

func wikiSource(title string) wikiLink {
	source := url.URL{Scheme: "https", Host: wikiHost, Path: "/title/" + strings.ReplaceAll(title, " ", "_")}
	return wikiLink{Title: title, URL: source.String()}
}

func validSearchText(text string) bool {
	return text != "" && len(text) <= 255 && utf8.ValidString(text)
}
