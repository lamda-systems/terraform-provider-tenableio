package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	defaultBaseURL = "https://cloud.tenable.com"
	userAgentFmt   = "Integration/1.0 (Tenable; TerraformProvider; Build/%s)"
)

type Client struct {
	BaseURL         string
	AccessKey       string
	SecretKey       string
	UserAgent       string
	ProxyAuthHeader string
	ProxyAuthValue  string
	HTTPClient      *http.Client
}

func New(accessKey, secretKey, baseURL, proxyAuthHeader, proxyAuthValue, version string) *Client {
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	return &Client{
		BaseURL:         baseURL,
		AccessKey:       accessKey,
		SecretKey:       secretKey,
		UserAgent:       fmt.Sprintf(userAgentFmt, version),
		ProxyAuthHeader: proxyAuthHeader,
		ProxyAuthValue:  proxyAuthValue,
		HTTPClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

func (c *Client) Do(ctx context.Context, method, path string, body any, result any) error {
	var reqBody io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshaling request body: %w", err)
		}
		reqBody = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reqBody)
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}

	req.Header.Set("X-ApiKeys", fmt.Sprintf("accessKey=%s;secretKey=%s;", c.AccessKey, c.SecretKey))
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept", "application/json")
	if c.ProxyAuthHeader != "" {
		req.Header.Set(c.ProxyAuthHeader, c.ProxyAuthValue)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("executing request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("reading response body: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{
			StatusCode: resp.StatusCode,
			Body:       string(respBody),
		}
	}

	if result != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, result); err != nil {
			return fmt.Errorf("unmarshaling response: %w", err)
		}
	}

	return nil
}

func (c *Client) Get(ctx context.Context, path string, result any) error {
	return c.Do(ctx, http.MethodGet, path, nil, result)
}

func (c *Client) Post(ctx context.Context, path string, body any, result any) error {
	return c.Do(ctx, http.MethodPost, path, body, result)
}

func (c *Client) Put(ctx context.Context, path string, body any, result any) error {
	return c.Do(ctx, http.MethodPut, path, body, result)
}

func (c *Client) Delete(ctx context.Context, path string) error {
	return c.Do(ctx, http.MethodDelete, path, nil, nil)
}

// ProxyForURL reports the HTTP proxy the environment imposes on requests to
// this client's base URL, or "" when none applies.
//
// The provider's HTTP client is the stock one, so it honours HTTP_PROXY,
// HTTPS_PROXY and NO_PROXY through http.ProxyFromEnvironment. A hand-made
// request from an API client or a browser usually does not read the same
// variables, which makes "works by hand, fails from Terraform" a real and
// otherwise invisible outcome. Naming the proxy in a diagnostic is how that gets
// spotted on a machine whose logs cannot be collected.
//
// The result is redacted: a proxy URL carrying credentials prints its password
// as "xxxxx".
func (c *Client) ProxyForURL() string {
	req, err := http.NewRequest(http.MethodGet, c.BaseURL, nil)
	if err != nil {
		return ""
	}
	proxy, err := http.ProxyFromEnvironment(req)
	if err != nil || proxy == nil {
		return ""
	}
	return proxy.Redacted()
}

type APIError struct {
	StatusCode int
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("tenable API error (status %d): %s", e.StatusCode, e.Body)
}

// IsNotFound reports whether err was caused by a 404 from the API.
//
// errors.As, not a type assertion: every method on Client wraps its error with
// fmt.Errorf("...: %w", err), so callers never receive a bare *APIError. A
// direct assertion silently returns false for every real error, which leaves
// resources unable to detect out-of-band deletion.
func IsNotFound(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusNotFound
	}
	return false
}

// IsForbidden reports whether err was caused by a 403 from the API: the keys are
// valid, but their role or permissions do not cover the request.
func IsForbidden(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden
}
