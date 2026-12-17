package arch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	maxHTTPBytes = 4 << 20
	maxResults   = 20
)

var (
	errNotFound         = errors.New("resource not found")
	errResponseTooLarge = errors.New("response exceeds size limit")
	errDestination      = errors.New("destination or redirect not allowed")
)

type Client struct {
	http *http.Client
}

func NewClient() *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &Client{http: &http.Client{
		Transport: transport,
		Timeout:   8 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 3 || !allowedDestination(req.URL) {
				return errDestination
			}
			return nil
		},
	}}
}

func (client *Client) get(ctx context.Context, endpoint url.URL, maxBytes int64) ([]byte, string, error) {
	if !allowedDestination(&endpoint) {
		return nil, "", errDestination
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, "", errors.New("invalid Arch service request")
	}
	req.Header.Set("User-Agent", "arch-mcp")
	resp, err := client.http.Do(req)
	if err != nil {
		return nil, "", requestError(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, "", errNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("Arch service returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, "", requestError(err)
	}
	if int64(len(body)) > maxBytes {
		return nil, "", errResponseTooLarge
	}
	return body, resp.Header.Get("Content-Type"), nil
}

func allowedDestination(endpoint *url.URL) bool {
	if endpoint.Scheme != "https" || endpoint.User != nil || endpoint.Opaque != "" {
		return false
	}
	host := strings.ToLower(endpoint.Hostname())
	authority := strings.ToLower(endpoint.Host)
	if authority != host && authority != host+":443" {
		return false
	}
	switch host {
	case "wiki.archlinux.org", "archlinux.org", "aur.archlinux.org":
		return true
	default:
		return false
	}
}

func requestError(err error) error {
	switch {
	case errors.Is(err, errDestination):
		return errDestination
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("Arch service request timed out: %w", context.DeadlineExceeded)
	case errors.Is(err, context.Canceled):
		return context.Canceled
	default:
		return errors.New("Arch service request failed")
	}
}
