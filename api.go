package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

const (
	userAgent     = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:140.0) Gecko/20100101 Firefox/140.0"
	clientVersion = "2.20261201.00.00"
	// Google rotates session cookies; the browser keeps the fresh ones.
	cookieMaxAge = 20 * time.Minute
)

var errSignedOut = errors.New("YouTube says this session is signed out")

// Account is one identity of the browser's session: a Google account, or a
// channel (page) it owns.
type Account struct {
	Key      string `json:"key"` // Google's stable id
	Name     string `json:"name"`
	Handle   string `json:"handle"`
	AuthUser int    `json:"-"` // position in the browser's sign-in order, can change
	PageID   string `json:"-"`
	Active   bool   `json:"-"` // the one the browser uses
}

// Request names a page of YouTube.
type Request struct {
	Endpoint string // browse, search or next
	Body     map[string]any
}

type Client struct {
	browser string
	http    *http.Client

	mu    sync.Mutex
	jar   cookies
	jarAt time.Time
}

func newClient(browser string) *Client {
	return &Client{browser: browser, http: &http.Client{Timeout: 30 * time.Second}}
}

func (c *Client) cookies(ctx context.Context, fresh bool) (cookies, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.jar != nil && !fresh && time.Since(c.jarAt) < cookieMaxAge {
		return c.jar, nil
	}
	jar, err := browserCookies(ctx, c.browser)
	if err != nil {
		return nil, err
	}
	c.jar, c.jarAt = jar, time.Now()
	return jar, nil
}

// call sends one request, and once more with newly read cookies if YouTube
// does not accept the session.
func (c *Client) call(ctx context.Context, method, path string, body map[string]any, acct Account) (map[string]any, error) {
	res, err := c.callOnce(ctx, method, path, body, acct, false)
	if errors.Is(err, errSignedOut) {
		res, err = c.callOnce(ctx, method, path, body, acct, true)
	}
	return res, err
}

func (c *Client) callOnce(ctx context.Context, method, path string, body map[string]any, acct Account, fresh bool) (map[string]any, error) {
	jar, err := c.cookies(ctx, fresh)
	if err != nil {
		return nil, err
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, origin+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cookie", jar.header())
	req.Header.Set("Authorization", jar.authorization(time.Now()))
	req.Header.Set("Origin", origin)
	req.Header.Set("X-Origin", origin)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Goog-AuthUser", strconv.Itoa(acct.AuthUser))
	if acct.PageID != "" {
		req.Header.Set("X-Goog-PageId", acct.PageID)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the URL adds nothing
		}
		return nil, fmt.Errorf("YouTube: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("YouTube: %w", err)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, errSignedOut
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("YouTube: %s", resp.Status)
	}
	// The account switcher's JSON follows a )]}' guard.
	if i := bytes.IndexByte(data, '{'); i > 0 {
		data = data[i:]
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("YouTube sent something unexpected: %w", err)
	}
	if v, ok := dig(out, "responseContext", "mainAppWebResponseContext", "loggedOut").(bool); ok && v {
		return nil, errSignedOut
	}
	return out, nil
}

func (c *Client) innertube(ctx context.Context, endpoint string, body map[string]any, acct Account) (map[string]any, error) {
	full := map[string]any{"context": map[string]any{"client": map[string]any{
		"clientName": "WEB", "clientVersion": clientVersion, "hl": "en",
	}}}
	for k, v := range body {
		full[k] = v
	}
	return c.call(ctx, http.MethodPost, "/youtubei/v1/"+endpoint+"?prettyPrint=false", full, acct)
}

// Page fetches a page, or its continuation if token is set. section is the
// heading the previous part ended in.
func (c *Client) Page(ctx context.Context, r Request, token, section string, acct Account) (Result, error) {
	body := r.Body
	if token != "" {
		body = map[string]any{"continuation": token}
	}
	res, err := c.innertube(ctx, r.Endpoint, body, acct)
	if err != nil {
		return Result{}, err
	}
	return parsePage(res, section), nil
}

// Accounts lists every identity signed in to in the browser.
func (c *Client) Accounts(ctx context.Context) ([]Account, error) {
	sw, err := c.call(ctx, http.MethodGet, "/getAccountSwitcherEndpoint", nil, Account{})
	if err != nil {
		return nil, err
	}
	all := parseAccounts(sw)
	if len(all) == 0 {
		return nil, errors.New("YouTube listed no accounts")
	}
	active := ""
	users := map[int]bool{}
	for _, a := range all {
		if a.Active {
			active = a.Key
		}
		if a.PageID == "" {
			users[a.AuthUser] = true
		}
	}
	// The switcher does not say which Google account owns a channel, so ask
	// each account for its own list.
	var out []Account
	seen := map[string]bool{}
	for u := range 10 { // Google's limit of accounts in one session
		if !users[u] {
			continue
		}
		res, err := c.innertube(ctx, "account/accounts_list", map[string]any{}, Account{AuthUser: u})
		if errors.Is(err, errSignedOut) {
			continue // this account's sign-in has expired; the others still work
		}
		if err != nil {
			return nil, err
		}
		for _, a := range parseAccounts(res) {
			if !seen[a.Key] {
				seen[a.Key] = true
				a.AuthUser, a.Active = u, a.Key == active
				out = append(out, a)
			}
		}
	}
	if len(out) == 0 {
		return nil, errSignedOut
	}
	return out, nil
}
