package hookclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// httpClient does not follow redirects: the key is for the configured address.
var httpClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func request(ctx context.Context, method string, cfg Config, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, cfg.URL+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
	}

	return httpClient.Do(req) //nolint:gosec // The address is the user's own configuration.
}

func decodeReply(resp *http.Response, v any) error {
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the server answered %d", resp.StatusCode)
	}

	return json.NewDecoder(io.LimitReader(resp.Body, maxReply)).Decode(v)
}
