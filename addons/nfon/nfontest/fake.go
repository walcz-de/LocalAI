// SPDX-License-Identifier: MIT

// Package nfontest is a fake of the part of the NFON Service Portal API that the
// NFON add-on uses. It checks each request the way NFON documents it: the
// HMAC-SHA1 signature over method, date and path (for a request with a body
// also its hex MD5 and content type, which must match the body), the
// x-nfon-date header within 15 minutes of its clock, and the User-Agent
// "<product>/<version> (<K-Account>)". It answers in NFON's collection format,
// keeps the calls so a test can count them, and can answer with a status and a
// Retry-After.
//
// A PUT of a FrontDesk service stores context (the knowledge), introText and
// description. It takes the whole item, as the add-on sends it: every field the
// item has must be in the body, with the fields it does not store unchanged,
// and it refuses a knowledge above 10000 or a description above 2000
// characters with 400, as the NFON portal does.
package nfontest

import (
	"crypto/hmac"
	"crypto/md5"  // #nosec G501 -- NFON's signature scheme.
	"crypto/sha1" // #nosec G505 -- NFON's signature scheme.
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Service is one FrontDesk service of the fake.
type Service struct {
	ID              string
	Name            string
	DisplayName     string
	ExtensionNumber string
	ServiceCode     string
	Context         string
	IntroText       string
	Voice           string
	Description     string
	Language        string
}

// Call is one request the fake received.
type Call struct {
	Method    string
	Path      string
	KeyID     string
	Signed    bool
	UserAgent string
	// Body is the body of a request that has one.
	Body string
}

// Server is a fake NFON Service Portal API.
type Server struct {
	*httptest.Server

	mu       sync.Mutex
	keys     map[string]string // key ID -> secret
	accounts map[string]string // account -> key ID allowed for it
	calls    []Call
	status   int
	retry    string

	// Now is the clock of the fake; the default is time.Now.
	Now func() time.Time
	// Services are the FrontDesk services of each account.
	Services map[string][]*Service
}

// New starts a fake.
func New() *Server {
	s := &Server{keys: map[string]string{}, accounts: map[string]string{}, Services: map[string][]*Service{}, Now: time.Now}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(s.serve))
	return s
}

// AddKey adds an API key that may use account.
func (s *Server) AddKey(id, secret, account string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys[id], s.accounts[account] = secret, id
}

// Fail makes every following request answer status, with Retry-After retry
// when it is not empty. Fail(0, "") answers normally again.
func (s *Server) Fail(status int, retry string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status, s.retry = status, retry
}

// Writes returns the PUT requests so far.
func (s *Server) Writes() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Call
	for _, c := range s.calls {
		if c.Method == http.MethodPut {
			out = append(out, c)
		}
	}
	return out
}

// Calls returns the requests so far.
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Call(nil), s.calls...)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	call := Call{Method: r.Method, Path: r.URL.EscapedPath(), UserAgent: r.UserAgent()}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	call.Body = string(body)
	keyID, ok := s.check(r, body)
	call.KeyID, call.Signed = keyID, ok
	s.calls = append(s.calls, call)
	if s.status != 0 {
		if s.retry != "" {
			w.Header().Set("Retry-After", s.retry)
		}
		w.WriteHeader(s.status)
		return
	}
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Header.Get("Accept") != "*/*" {
		w.WriteHeader(http.StatusNotAcceptable)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	// api customers <account> targets frontdesk-services [id]
	if len(parts) < 5 || parts[0] != "api" || parts[1] != "customers" || parts[3] != "targets" || parts[4] != "frontdesk-services" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	account := parts[2]
	if s.accounts[account] != keyID {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if !strings.HasSuffix(r.UserAgent(), "("+account+")") || !strings.Contains(r.UserAgent(), "/") {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	base := "/api/customers/" + account + "/targets/frontdesk-services"
	if r.Method == http.MethodPut {
		if len(parts) != 6 {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(s.put(account, parts[5], body))
		return
	}
	w.Header().Set("Content-Type", "application/vnd.collection.next+json")
	switch len(parts) {
	case 5:
		items := []map[string]any{}
		for _, sv := range s.Services[account] {
			items = append(items, map[string]any{"href": base + "/" + sv.ID, "links": []any{}, "data": []map[string]any{
				{"name": "name", "value": sv.Name}, {"name": "displayName", "value": sv.DisplayName},
				{"name": "extensionNumber", "value": sv.ExtensionNumber}, {"name": "type", "value": "FRONTDESK"},
				{"name": "serviceNumber", "value": 0}, {"name": "serviceCode", "value": sv.ServiceCode},
			}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"href": base, "offset": 0, "total": len(items), "size": len(items), "links": []any{}, "items": items})
	case 6:
		for _, sv := range s.Services[account] {
			if sv.ID != parts[5] {
				continue
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"href": base + "/" + sv.ID,
				"links": []map[string]string{{"rel": "fallbackTarget", "href": base + "/" + sv.ID + "/fallback"}, {"rel": "inboundTrunkNumbers", "href": base + "/" + sv.ID + "/inbound-trunk-numbers"}},
				"data":  itemData(sv)})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func itemData(sv *Service) []map[string]any {
	return []map[string]any{
		{"name": "name", "value": sv.Name}, {"name": "displayName", "value": sv.DisplayName},
		{"name": "extensionNumber", "value": sv.ExtensionNumber}, {"name": "type", "value": "FRONTDESK"},
		{"name": "serviceNumber", "value": 0}, {"name": "serviceCode", "value": sv.ServiceCode},
		{"name": "context", "value": sv.Context}, {"name": "introText", "value": sv.IntroText},
		{"name": "voice", "value": sv.Voice}, {"name": "description", "value": sv.Description},
		{"name": "language", "value": sv.Language},
	}
}

// put stores a PUT of one service and returns the status.
func (s *Server) put(account, id string, body []byte) int {
	var sv *Service
	for _, x := range s.Services[account] {
		if x.ID == id {
			sv = x
		}
	}
	if sv == nil {
		return http.StatusNotFound
	}
	var in struct {
		Data []struct {
			Name  string          `json:"name"`
			Value json.RawMessage `json:"value"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &in) != nil {
		return http.StatusBadRequest
	}
	got := map[string]json.RawMessage{}
	for _, d := range in.Data {
		got[d.Name] = d.Value
	}
	next := *sv
	for _, cur := range itemData(sv) {
		name := cur["name"].(string)
		raw, ok := got[name]
		if !ok {
			return http.StatusBadRequest
		}
		want, _ := json.Marshal(cur["value"])
		switch name {
		case "context", "introText", "description":
			var v string
			if json.Unmarshal(raw, &v) != nil {
				return http.StatusBadRequest
			}
			switch name {
			case "context":
				next.Context = v
			case "introText":
				next.IntroText = v
			case "description":
				next.Description = v
			}
		default:
			// The fields the add-on does not change must come back as read.
			if string(raw) != string(want) {
				return http.StatusBadRequest
			}
		}
	}
	if len(got) != len(itemData(sv)) {
		return http.StatusBadRequest
	}
	if utf8.RuneCountInString(next.Context) > 10000 || utf8.RuneCountInString(next.Description) > 2000 {
		return http.StatusBadRequest
	}
	*sv = next
	return http.StatusNoContent
}

// check verifies the signature, the date and the scheme of the Authorization
// header. It returns the key ID and whether the request is signed right.
func (s *Server) check(r *http.Request, body []byte) (string, bool) {
	auth := r.Header.Get("Authorization")
	rest, ok := strings.CutPrefix(auth, "NFON-API ")
	if !ok {
		return "", false
	}
	id, sig, ok := strings.Cut(rest, ":")
	if !ok {
		return "", false
	}
	secret, known := s.keys[id]
	date := r.Header.Get("x-nfon-date")
	t, err := http.ParseTime(date)
	if !known || err != nil {
		return id, false
	}
	if d := s.Now().Sub(t); d > 15*time.Minute || d < -15*time.Minute {
		return id, false
	}
	toSign := r.Method + "\n"
	if len(body) > 0 {
		// A request with a body signs the hex MD5 of the body and its content
		// type; both headers must match what was sent.
		sum := md5.Sum(body) // #nosec G401 -- NFON's signature scheme.
		if r.Header.Get("Content-MD5") != hex.EncodeToString(sum[:]) || r.Header.Get("Content-Type") != "application/json" {
			return id, false
		}
		toSign += r.Header.Get("Content-MD5") + "\n" + r.Header.Get("Content-Type") + "\n"
	} else if r.Method != http.MethodGet {
		return id, false
	}
	m := hmac.New(sha1.New, []byte(secret))
	m.Write([]byte(toSign + date + "\n" + r.URL.EscapedPath()))
	want := base64.StdEncoding.EncodeToString(m.Sum(nil))
	return id, hmac.Equal([]byte(want), []byte(sig))
}
