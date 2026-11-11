package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const maxAttempts = 3

type Client struct {
	baseURL, email, token string
	hc                    *http.Client
	sleep                 func(context.Context, time.Duration) error
	size                  SizeField
}

func New(baseURL, email, token string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		email:   email,
		token:   token,
		hc:      httpClient,
		sleep:   sleepCtx,
	}
}

// SetSizeField sets the size field used when parsing and writing issues.
func (c *Client) SetSizeField(f SizeField) { c.size = f }

// Myself verifies the credentials.
func (c *Client) Myself(ctx context.Context) error {
	return c.do(ctx, http.MethodGet, "/rest/api/3/myself", nil, nil)
}

// do performs a JSON request, retrying 429/503 responses. out may be nil.
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return err
		}
	}
	for attempt := 1; ; attempt++ {
		var rdr io.Reader
		if payload != nil {
			rdr = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rdr)
		if err != nil {
			return err
		}
		req.SetBasicAuth(c.email, c.token)
		req.Header.Set("Accept", "application/json")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.hc.Do(req)
		if err != nil {
			return err
		}
		data, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return err
		}
		switch {
		case resp.StatusCode >= 200 && resp.StatusCode < 300:
			if out == nil || len(data) == 0 {
				return nil
			}
			return json.Unmarshal(data, out)
		case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
			return fmt.Errorf("%w (HTTP %d)", ErrUnauthorized, resp.StatusCode)
		case (resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode == http.StatusServiceUnavailable && idempotentRetry(method, path))) && attempt < maxAttempts:
			if err := c.sleep(ctx, retryDelay(resp.Header.Get("Retry-After"))); err != nil {
				return err
			}
		case resp.StatusCode >= 300 && resp.StatusCode < 400:
			return fmt.Errorf("jira: HTTP %d redirect to %s (redirects are not followed)", resp.StatusCode, resp.Header.Get("Location"))
		default:
			return &APIError{Status: resp.StatusCode, Body: string(data)}
		}
	}
}

// idempotentRetry reports whether a 503 may be retried: JIRA may have processed
// an issue create or update before failing, so those are never replayed.
func idempotentRetry(method, path string) bool {
	if method == http.MethodPut {
		return false
	}
	return method != http.MethodPost || path != "/rest/api/3/issue"
}

func retryDelay(h string) time.Duration {
	secs, err := strconv.Atoi(strings.TrimSpace(h))
	if err != nil || secs < 0 {
		secs = 1
	}
	if secs > 10 {
		secs = 10
	}
	return time.Duration(secs) * time.Second
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
