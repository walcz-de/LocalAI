// SPDX-License-Identifier: MIT

// Package sessions reads finished calls of Nia FrontDesk assistants (the
// sessions with their transcripts) from the NFON FrontDesk Sessions API.
//
// The API takes an OAuth 2.0 bearer token from NFON's identity provider,
// fetched with the client credentials flow: no person signs in, one client
// per PBX. Both addresses are fixed here and never come from a model; every
// path is built from fixed segments, the K-Account and a service number.
//
// The client secret is passed to each call by the caller and never stored.
// It leaves this package only in the token request. The token is kept in
// memory until shortly before it expires, never written anywhere, and never
// part of an error. An error built here holds neither secret nor token nor
// the text of an answer.
//
// Transcripts are personal data. This package only reads them; what the host
// does with them (local models only) is decided outside.
//
// Like the portal client, this client is careful on purpose: at most one
// request per Interval, never two at once, no retries of its own, and after
// NFON refused the client credentials nothing more is sent with them for
// LockOut. A limit NFON states (429, or 503 with Retry-After) goes back to
// the host with its wait.
package sessions

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/addons/nfon/internal/napi"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/httpclient"
)

// TokenURL is NFON's identity provider (Keycloak, realm "login"); without the
// realm in the path even the discovery fails.
const TokenURL = "https://sso.cloud-cfg.com/realms/login/protocol/openid-connect/token"

// BaseURL is the NFON FrontDesk Sessions API.
const BaseURL = "https://frontdesk.nfon.net"

// Product is the User-Agent, the same as the portal client sends.
const Product = napi.Product

// MaxBody bounds one answer read in memory.
const MaxBody = 4 << 20

// Interval is the least time between two requests of one client, the token
// request included.
const Interval = time.Second

// LockOut is how long nothing is sent with client credentials NFON refused.
const LockOut = 15 * time.Minute

// Early is how long before its end a token is no longer used.
const Early = 60 * time.Second

// MaxLimit is the largest page NFON serves.
const MaxLimit = 100

const defaultWait = 60

// Errors of a call. None of them holds a secret, a token or answer text.
var (
	ErrUnauthorized = errors.New("NFON refused the client credentials of this connection")
	ErrLockedOut    = errors.New("NFON refused these client credentials a short while ago; the add-on sends nothing with them for 15 minutes so the client is not locked")
	ErrForbidden    = errors.New("the client of this connection may not read these sessions")
	ErrNotFound     = errors.New("not found, or the client of this connection cannot see it")
	ErrInvalid      = errors.New("NFON refused the request")
	ErrUnavailable  = errors.New("the NFON FrontDesk Sessions API is not reachable now")
	ErrRedirect     = errors.New("NFON answered with a redirect, which the add-on does not follow")
	ErrCertificate  = errors.New("the certificate of NFON is not trusted")
	ErrTooLarge     = errors.New("the answer of NFON is too large")
	ErrBadClient    = errors.New("the client credentials must be written as ClientID:Secret")
	ErrBadAccount   = errors.New("the K-Account must be a letter K, S or C followed by letters and digits, for example KABCD")
	ErrBadService   = errors.New("the service number must be the decimal number from the admin portal, for example 0 or 12, not the service code")
	ErrBadCursor    = errors.New("the cursor must be a time as NFON returns it (RFC 3339)")
)

// Credentials are the OAuth client of one PBX.
type Credentials struct {
	ID     string
	Secret string
}

// ParseCredentials reads "ClientID:Secret".
func ParseCredentials(s string) (Credentials, error) {
	id, secret, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok || id == "" || secret == "" || strings.ContainsAny(id, " \t\r\n") {
		return Credentials{}, ErrBadClient
	}
	return Credentials{ID: id, Secret: secret}, nil
}

// fingerprint keys the token cache and the lock-out: a changed secret is a
// different client, and the secret itself is never a map key.
func (c Credentials) fingerprint() string {
	h := sha256.Sum256([]byte(c.ID + "\x00" + c.Secret))
	return hex.EncodeToString(h[:])
}

var (
	accountRe = regexp.MustCompile(`^[KSC][A-Z0-9]{2,15}$`)
	serviceRe = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})$`)
)

// Turn is one line of a transcript.
type Turn struct {
	Role      string `json:"role"`
	Text      string `json:"text"`
	Timestamp string `json:"timestamp,omitempty"`
}

// Bot is the assistant that took the call.
type Bot struct {
	ID            string `json:"id,omitempty"`
	DisplayName   string `json:"display_name,omitempty"`
	ServiceNumber string `json:"service_number,omitempty"`
	ServiceCode   string `json:"service_code,omitempty"`
}

// Session is one finished call.
type Session struct {
	SessionID      string `json:"session_id"`
	StartedAt      string `json:"started_at,omitempty"`
	LastActivityAt string `json:"last_activity_at,omitempty"`
	Summary        string `json:"summary,omitempty"`
	ForwardedTo    string `json:"forwarded_to,omitempty"`
	Bot            *Bot   `json:"bot,omitempty"`
	Transcript     []Turn `json:"transcript,omitempty"`
}

// Page is one answer of the list.
type Page struct {
	Sessions   []Session `json:"sessions"`
	Pagination struct {
		NextCursor string `json:"next_cursor,omitempty"`
		PrevCursor string `json:"prev_cursor,omitempty"`
		Total      int    `json:"total,omitempty"`
	} `json:"pagination"`
}

// Query selects a page. Service "" lists all assistants of the PBX. Order is
// "next" (older than Cursor) or "prev" (newer); Mode "first"/"last" starts at
// an end instead of a cursor.
type Query struct {
	Service string
	Limit   int
	Cursor  string
	Order   string
	Mode    string
}

type token struct {
	value string
	until time.Time
}

// Client talks to the identity provider and the Sessions API.
type Client struct {
	tokenURL *url.URL
	base     *url.URL
	now      func() time.Time
	sleep    func(context.Context, time.Duration) error
	tr       *http.Transport // set only by tests

	once sync.Once
	http *http.Client

	pace    sync.Mutex // held for one request, so requests never overlap
	last    time.Time
	mu      sync.Mutex
	tokens  map[string]token
	refused map[string]time.Time
}

// New returns a client for NFON.
func New() *Client { return NewAt(TokenURL, BaseURL, time.Now) }

// NewAt returns a client for other addresses and another clock, for tests.
func NewAt(tokenURL, base string, now func() time.Time) *Client {
	t, err := url.Parse(tokenURL)
	if err != nil {
		panic(err)
	}
	b, err := url.Parse(base)
	if err != nil {
		panic(err)
	}
	return &Client{tokenURL: t, base: b, now: now, sleep: sleepCtx,
		tokens: map[string]token{}, refused: map[string]time.Time{}}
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

func (c *Client) client() *http.Client {
	c.once.Do(func() {
		tr := c.tr
		if tr == nil {
			tr = httpclient.HardenedTransport()
		}
		tr.Proxy = nil
		if tr.TLSClientConfig == nil {
			tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		}
		c.http = httpclient.NewWithTimeout(25*time.Second, httpclient.WithTransport(tr))
	})
	return c.http
}

// List reads one page of finished calls of the PBX, or of one assistant.
func (c *Client) List(ctx context.Context, cr Credentials, account string, q Query) (*Page, error) {
	if !accountRe.MatchString(account) {
		return nil, ErrBadAccount
	}
	elems := []string{"api", "v1", "tenants", account}
	if q.Service != "" {
		if !serviceRe.MatchString(q.Service) {
			return nil, ErrBadService
		}
		elems = append(elems, "services", q.Service)
	}
	elems = append(elems, "sessions")
	v := url.Values{}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	v.Set("limit", strconv.Itoa(min(limit, MaxLimit)))
	switch {
	case q.Mode != "":
		if q.Mode != "first" && q.Mode != "last" || q.Cursor != "" {
			return nil, ErrInvalid
		}
		v.Set("mode", q.Mode)
	case q.Cursor != "":
		if _, err := time.Parse(time.RFC3339Nano, q.Cursor); err != nil {
			return nil, ErrBadCursor
		}
		order := q.Order
		if order == "" {
			order = "next"
		}
		if order != "next" && order != "prev" {
			return nil, ErrInvalid
		}
		v.Set("cursor", q.Cursor)
		v.Set("order", order)
	}
	u := c.base.JoinPath(elems...)
	if !strings.HasPrefix(u.Path, "/") {
		u.Path = "/" + u.Path
	}
	u.RawQuery = v.Encode()
	if !strings.EqualFold(u.Host, c.base.Host) || u.Scheme != c.base.Scheme {
		return nil, ErrInvalid
	}
	tok, err := c.token(ctx, cr)
	if err != nil {
		return nil, err
	}
	body, status, h, err := c.send(ctx, http.MethodGet, u.String(), nil, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Accept", "application/json")
		r.Header.Set("User-Agent", Product+" ("+account+")")
	})
	if err != nil {
		return nil, err
	}
	if status == http.StatusUnauthorized {
		// The token may have ended early on NFON's side: forget it; the next
		// call fetches a new one. The credentials themselves were not refused.
		c.mu.Lock()
		delete(c.tokens, cr.fingerprint())
		c.mu.Unlock()
		return nil, ErrUnauthorized
	}
	if status < 200 || status > 299 {
		return nil, failure(status, h)
	}
	var p Page
	if json.Unmarshal(body, &p) != nil {
		return nil, ErrUnavailable
	}
	return &p, nil
}

// token returns a cached token or fetches a new one with the client
// credentials flow.
func (c *Client) token(ctx context.Context, cr Credentials) (string, error) {
	if cr.ID == "" || cr.Secret == "" {
		return "", ErrBadClient
	}
	fp := cr.fingerprint()
	c.mu.Lock()
	if until, ok := c.refused[fp]; ok {
		if c.now().Before(until) {
			c.mu.Unlock()
			return "", ErrLockedOut
		}
		delete(c.refused, fp)
	}
	if t, ok := c.tokens[fp]; ok && c.now().Before(t.until) {
		c.mu.Unlock()
		return t.value, nil
	}
	c.mu.Unlock()

	form := url.Values{"grant_type": {"client_credentials"}}
	body, status, h, err := c.send(ctx, http.MethodPost, c.tokenURL.String(), strings.NewReader(form.Encode()), func(r *http.Request) {
		r.SetBasicAuth(url.QueryEscape(cr.ID), url.QueryEscape(cr.Secret))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Accept", "application/json")
		r.Header.Set("User-Agent", Product)
	})
	if err != nil {
		return "", err
	}
	if status == http.StatusUnauthorized || status == http.StatusBadRequest && strings.Contains(string(body), "invalid_client") {
		c.mu.Lock()
		c.refused[fp] = c.now().Add(LockOut)
		c.mu.Unlock()
		return "", ErrUnauthorized
	}
	if status < 200 || status > 299 {
		return "", failure(status, h)
	}
	var a struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		TokenType   string `json:"token_type"`
	}
	if json.Unmarshal(body, &a) != nil || a.AccessToken == "" || a.TokenType != "" && !strings.EqualFold(a.TokenType, "bearer") {
		return "", ErrUnavailable
	}
	life := time.Duration(a.ExpiresIn) * time.Second
	if life > Early {
		c.mu.Lock()
		c.tokens[fp] = token{value: a.AccessToken, until: c.now().Add(life - Early)}
		c.mu.Unlock()
	}
	return a.AccessToken, nil
}

// send makes one request at the pace of the client and reads the answer.
func (c *Client) send(ctx context.Context, method, target string, body io.Reader, set func(*http.Request)) ([]byte, int, http.Header, error) {
	c.pace.Lock()
	defer c.pace.Unlock()
	if wait := Interval - c.now().Sub(c.last); !c.last.IsZero() && wait > 0 {
		if err := c.sleep(ctx, wait); err != nil {
			return nil, 0, nil, err
		}
	}
	c.last = c.now()
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, 0, nil, ErrInvalid
	}
	set(req)
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, 0, nil, classify(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return nil, 0, nil, ErrUnavailable
	}
	if len(b) > MaxBody {
		return nil, 0, nil, ErrTooLarge
	}
	return b, resp.StatusCode, resp.Header, nil
}

func classify(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var cv *tls.CertificateVerificationError
	switch {
	case errors.Is(err, httpclient.ErrRedirectBlocked):
		return ErrRedirect
	case errors.As(err, &cv):
		return ErrCertificate
	}
	return ErrUnavailable
}

func failure(status int, h http.Header) error {
	switch status {
	case http.StatusForbidden:
		return ErrForbidden
	case http.StatusNotFound, http.StatusGone:
		return ErrNotFound
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		ra := strings.TrimSpace(h.Get("Retry-After"))
		wait := defaultWait
		if n, err := strconv.Atoi(ra); err == nil {
			wait = n
		}
		if status == http.StatusTooManyRequests || ra != "" {
			return &contract.ErrRateLimited{RetryAfter: min(max(wait, 1), contract.MaxRetryAfter)}
		}
		return ErrUnavailable
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return ErrRedirect
	}
	if status >= 500 {
		return ErrUnavailable
	}
	return ErrInvalid
}
