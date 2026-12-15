package apikey

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	// ErrRejected means the API key validator refused the key.
	ErrRejected = errors.New("API key rejected")
	// ErrUnavailable means the API key validator gave no usable answer, so the key could not be decided.
	ErrUnavailable = errors.New("API key validator unavailable")
)

const maxAnswerBytes = 64 << 10

// Client asks the API key validator whether an API key belongs to a company and app, and what roles it has: it calls
// GET <base>/api-keys/validate. It is safe for concurrent use.
type Client struct {
	endpoint string
	token    string
	timeout  time.Duration
	http     *http.Client
}

// Query is what a request presents: the key and the company and app it claims, and an optional user.
type Query struct {
	APIKey    string
	CompanyID string
	AppID     string
	UserID    string
}

// Answer is a valid key's result.
type Answer struct {
	// Roles is the value for x-user-roles; empty when the key has none or they have a shape that cannot be used.
	Roles string
	// RolesUnusable reports roles in an unexpected shape, which are dropped rather than guessed at.
	RolesUnusable bool
}

// NewClient returns a client for the API key validator at baseURL; token, when set, goes out as a bearer token. Redirects are
// not followed, so a key never travels to another host. baseURL must be https unless allowPlaintext is set: every call
// carries the caller's API key.
func NewClient(baseURL, token string, timeout time.Duration, client *http.Client, allowPlaintext bool) (*Client, error) {
	u, err := url.Parse(strings.TrimSuffix(baseURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("parse the API key validator URL: %w", err)
	}
	if u.Scheme != "https" && !allowPlaintext {
		return nil, fmt.Errorf("API key validator URL %s is not https", u.Redacted())
	}
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{endpoint: u.String() + "/api-keys/validate", token: token, timeout: timeout, http: &c}, nil
}

// Validate asks about q. It returns an error wrapping ErrRejected for a 4xx answer and ErrUnavailable for a transport
// error, a timeout, 408, 429 or any other status. Errors never contain the key.
func (c *Client) Validate(ctx context.Context, q Query) (Answer, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	params := url.Values{"company-id": {q.CompanyID}, "app-id": {q.AppID}, "api-key": {q.APIKey}}
	if q.UserID != "" {
		params.Set("user-id", q.UserID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+"?"+params.Encode(), http.NoBody)
	if err != nil {
		return Answer{}, fmt.Errorf("build the API key validator request: %w", ErrUnavailable)
	}
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// The url.Error would carry the key in the query; only its cause is kept.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return Answer{}, fmt.Errorf("call the API key validator: %w: %w", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
	// A timed-out or throttled call says nothing about the key.
	case resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests:
		return Answer{}, fmt.Errorf("API key validator answered %d: %w", resp.StatusCode, ErrUnavailable)
	case resp.StatusCode >= 400 && resp.StatusCode < 500:
		return Answer{}, fmt.Errorf("API key validator answered %d: %w", resp.StatusCode, ErrRejected)
	default:
		return Answer{}, fmt.Errorf("API key validator answered %d: %w", resp.StatusCode, ErrUnavailable)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswerBytes))
	if err != nil {
		return Answer{}, fmt.Errorf("read the API key validator answer: %w: %w", ErrUnavailable, err)
	}
	var doc struct {
		Roles json.RawMessage `json:"roles"`
	}
	// An answer that is not a JSON object carries no roles; the 200 alone accepts the key.
	_ = json.Unmarshal(body, &doc)
	roles, ok := formatRoles(doc.Roles)
	return Answer{Roles: roles, RolesUnusable: !ok}, nil
}

// formatRoles turns the roles of an answer into a comma-separated list. A missing, null or empty value gives "" and
// true; a string is taken as it is; an array must hold non-empty strings without commas. Anything else gives "" and
// false.
func formatRoles(raw json.RawMessage) (string, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, true
	}
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil {
		return "", false
	}
	roles := make([]string, 0, len(list))
	for _, item := range list {
		var role string
		if err := json.Unmarshal(item, &role); err != nil || role == "" || strings.Contains(role, ",") {
			return "", false
		}
		roles = append(roles, role)
	}
	return strings.Join(roles, ","), true
}
