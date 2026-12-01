// SPDX-License-Identifier: MIT

// Package napi is the part of the NFON Service Portal API that the NFON add-on
// uses. It talks to one service only, the NFON Service Portal API at a fixed
// address. The address never comes from a model, and every path is built here
// from fixed segments and the K-Account of the connection.
//
// The API key (key ID and secret) is passed to each call by the caller and is
// never stored. The secret never leaves this package: it only signs the
// request (HMAC-SHA1, as NFON documents it). The key ID leaves it only in the
// Authorization header. An error built here holds neither.
//
// NFON documents no rate limit. To stay clear of a lock-out the client is
// careful on purpose: it sends at most one request per Interval, never two at
// once, never repeats a request on its own, and after NFON refused a key it
// sends nothing more with that key for LockOut. A limit NFON states (429, or
// 503 with Retry-After) goes back to the host with its wait.
package napi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"  // #nosec G501 -- NFON's signature scheme signs the hex MD5 of the body; it is not used for anything else.
	"crypto/sha1" // #nosec G505 -- NFON's signature scheme is HMAC-SHA1; it is not used for anything else.
	"crypto/tls"
	"encoding/base64"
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

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/httpclient"
)

// BaseURL is the NFON Service Portal API.
const BaseURL = "https://portal-api.nfon.net:8090"

// Product is the name and version in the User-Agent NFON asks for:
// "<productname>/<productversion> (<K-Account>)".
const Product = "LocalAI-nfon-addon/0.1.4"

// MaxBody bounds one answer read in memory.
const MaxBody = 4 << 20

// Interval is the least time between two requests of one client.
const Interval = time.Second

// LockOut is how long the client sends nothing with a key NFON refused.
const LockOut = 15 * time.Minute

// defaultWait is how long a limit with no stated end lasts, in seconds.
const defaultWait = 60

// Errors of a call. None of them holds the key or the text of the answer.
var (
	ErrUnauthorized = errors.New("NFON refused the API key of this connection")
	ErrLockedOut    = errors.New("NFON refused this API key a short while ago; the add-on sends nothing with it for 15 minutes so the account is not locked")
	ErrForbidden    = errors.New("the API key of this connection may not do this")
	ErrNotFound     = errors.New("not found, or the API key of this connection cannot see it")
	ErrNotAccepted  = errors.New("NFON did not accept the format of the request")
	ErrInvalid      = errors.New("NFON refused the request")
	ErrUnavailable  = errors.New("the NFON Service Portal API is not reachable now")
	ErrRedirect     = errors.New("NFON answered with a redirect, which the add-on does not follow")
	ErrCertificate  = errors.New("the certificate of the NFON Service Portal API is not trusted")
	ErrTooLarge     = errors.New("the answer of NFON is too large")
	ErrBadKey       = errors.New("the API key must be written as KeyID:Secret")
	ErrBadAccount   = errors.New("the K-Account must be a letter K, S or C followed by letters and digits, for example KABCD")
)

var accountRe = regexp.MustCompile(`^[KSC][A-Z0-9]{2,15}$`)

// ParseAccount reads the K-Account (also S- or C-Account) of a connection.
func ParseAccount(s string) (string, error) {
	s = strings.ToUpper(strings.TrimSpace(s))
	if !accountRe.MatchString(s) {
		return "", ErrBadAccount
	}
	return s, nil
}

// Key is the API key of a connection.
type Key struct {
	ID     string
	secret string
}

// ParseKey reads "KeyID:Secret".
func ParseKey(s string) (Key, error) {
	id, secret, ok := strings.Cut(s, ":")
	if !ok || id == "" || secret == "" || len(s) > contract.MaxCredentialBytes {
		return Key{}, ErrBadKey
	}
	for _, r := range s {
		if r < 0x21 || r == 0x7f || r == '"' || r == '\\' {
			return Key{}, ErrBadKey
		}
	}
	return Key{ID: id, secret: secret}, nil
}

// Sign returns the signature of NFON's scheme for the given parts:
// Base64(HMAC-SHA1(secret, StringToSign)). StringToSign is method, then for a
// request with a body its hex MD5 and content type, then the date, then the
// encoded resource path, one per line; a part that does not apply is left out
// with its line.
func (k Key) Sign(method, contentMD5, contentType, date, resource string) string {
	parts := []string{strings.ToUpper(method)}
	if contentMD5 != "" {
		parts = append(parts, contentMD5)
	}
	if contentType != "" {
		parts = append(parts, contentType)
	}
	parts = append(parts, date, resource)
	m := hmac.New(sha1.New, []byte(k.secret))
	m.Write([]byte(strings.Join(parts, "\n")))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// Client calls the API. Use New or NewAt.
type Client struct {
	base  *url.URL
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
	tr    *http.Transport // set only by tests

	once sync.Once
	http *http.Client

	pace    sync.Mutex // held for one request, so requests never overlap
	last    time.Time
	lockMu  sync.Mutex
	refused map[string]time.Time // key ID -> until
}

// New returns a client for the NFON Service Portal API.
func New() *Client { return NewAt(BaseURL, time.Now) }

// NewAt returns a client for another base address and clock, for tests.
func NewAt(base string, now func() time.Time) *Client {
	u, err := url.Parse(base)
	if err != nil {
		panic(err)
	}
	return &Client{base: u, now: now, sleep: sleepCtx, refused: map[string]time.Time{}}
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

var segmentRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

func validSegment(s string) bool { return segmentRe.MatchString(s) && s != "." && s != ".." }

// Item is one object of NFON's collection format: its address, links and
// name/value pairs.
type Item struct {
	Href  string `json:"href"`
	Links []struct {
		Rel  string `json:"rel"`
		Href string `json:"href"`
	} `json:"links"`
	Data []struct {
		Name  string          `json:"name"`
		Value json.RawMessage `json:"value"`
	} `json:"data"`
}

// Collection is a list answer.
type Collection struct {
	Href   string `json:"href"`
	Offset int    `json:"offset"`
	Total  int    `json:"total"`
	Size   int    `json:"size"`
	Items  []Item `json:"items"`
}

// Get calls GET /api/customers/<account>/<path...> with the key and decodes
// the answer into v.
func (c *Client) Get(ctx context.Context, key Key, account string, path []string, v any) error {
	body, err := c.do(ctx, http.MethodGet, key, account, path, nil)
	if err != nil {
		return err
	}
	if json.Unmarshal(body, v) != nil {
		return ErrUnavailable
	}
	return nil
}

// Put calls PUT /api/customers/<account>/<path...> with the key and the JSON
// body, signed with its MD5 and content type as NFON documents it. The answer
// body is not read into anything: the caller reads the item back to see what
// NFON stores.
func (c *Client) Put(ctx context.Context, key Key, account string, path []string, body []byte) error {
	if len(body) == 0 || len(body) > MaxBody {
		return ErrInvalid
	}
	_, err := c.do(ctx, http.MethodPut, key, account, path, body)
	return err
}

// contentType is the type of every request; NFON's Postman collection sends it
// even on a GET, and without it the portal answers 406.
const contentType = "application/json"

func (c *Client) do(ctx context.Context, method string, key Key, account string, path []string, payload []byte) ([]byte, error) {
	acc, err := ParseAccount(account)
	if err != nil {
		return nil, err
	}
	elems := []string{"api", "customers", acc}
	for _, s := range path {
		if !validSegment(s) {
			return nil, ErrInvalid
		}
		elems = append(elems, s)
	}
	u := *c.base.JoinPath(elems...)
	// JoinPath on a base without a path gives "api/…"; NFON signs "/api/…".
	if !strings.HasPrefix(u.Path, "/") {
		u.Path = "/" + u.Path
	}
	if !strings.EqualFold(u.Host, c.base.Host) || u.Scheme != c.base.Scheme {
		return nil, ErrInvalid
	}
	if c.lockedOut(key.ID) {
		return nil, ErrLockedOut
	}
	c.pace.Lock()
	defer c.pace.Unlock()
	if wait := Interval - c.now().Sub(c.last); !c.last.IsZero() && wait > 0 {
		if err := c.sleep(ctx, wait); err != nil {
			return nil, err
		}
	}
	// The lock-out may have started while this call waited for its turn.
	if c.lockedOut(key.ID) {
		return nil, ErrLockedOut
	}
	c.last = c.now()

	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), reader)
	if err != nil {
		return nil, ErrInvalid
	}
	date := c.now().UTC().Format(http.TimeFormat)
	// Sign exactly the path the request carries. A request with a body signs
	// the hex MD5 of the body and its content type as well.
	resource := req.URL.EscapedPath()
	sum, ctype := "", ""
	if payload != nil {
		h := md5.Sum(payload) // #nosec G401 -- part of NFON's signature scheme.
		sum, ctype = hex.EncodeToString(h[:]), contentType
		req.Header.Set("Content-MD5", sum)
	}
	req.Header.Set("Authorization", "NFON-API "+key.ID+":"+key.Sign(method, sum, ctype, date, resource))
	req.Header.Set("x-nfon-date", date)
	req.Header.Set("User-Agent", Product+" ("+acc+")")
	// The Postman collection of NFON sends both on every request; without
	// them the portal answers 406.
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Content-Type", contentType)
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, classify(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return nil, ErrUnavailable
	}
	if len(body) > MaxBody {
		return nil, ErrTooLarge
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if resp.StatusCode == http.StatusUnauthorized {
			c.lock(key.ID)
		}
		return nil, failure(resp.StatusCode, resp.Header)
	}
	return body, nil
}

func (c *Client) lockedOut(id string) bool {
	c.lockMu.Lock()
	defer c.lockMu.Unlock()
	until, ok := c.refused[id]
	if ok && c.now().After(until) {
		delete(c.refused, id)
		return false
	}
	return ok
}

func (c *Client) lock(id string) {
	c.lockMu.Lock()
	defer c.lockMu.Unlock()
	c.refused[id] = c.now().Add(LockOut)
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
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusForbidden:
		return ErrForbidden
	case http.StatusNotFound, http.StatusGone:
		return ErrNotFound
	case http.StatusNotAcceptable:
		return ErrNotAccepted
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

// StatusOf is the HTTP status behind an error of this package, or 0.
func StatusOf(err error) int {
	switch {
	case errors.Is(err, ErrUnauthorized), errors.Is(err, ErrLockedOut):
		return http.StatusUnauthorized
	case errors.Is(err, ErrForbidden):
		return http.StatusForbidden
	case errors.Is(err, ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrNotAccepted):
		return http.StatusNotAcceptable
	}
	return 0
}

// Describe is a fixed sentence for an error of this package.
func Describe(err error) string {
	for _, e := range []error{ErrLockedOut, ErrUnauthorized, ErrForbidden, ErrNotFound, ErrNotAccepted, ErrInvalid, ErrRedirect, ErrCertificate, ErrTooLarge, ErrBadKey, ErrBadAccount} {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return ErrUnavailable.Error()
}
