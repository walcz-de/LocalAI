// SPDX-License-Identifier: MIT

// Package nfontest is a fake of the part of the NFON Service Portal API that the
// NFON add-on uses. It checks each request the way NFON documents it: the
// HMAC-SHA1 signature over method, date and path, the x-nfon-date header within
// 15 minutes of its clock, and the User-Agent "<product>/<version> (<K-Account>)".
// It answers in NFON's collection format, keeps the calls so a test can count
// them, and can answer with a status and a Retry-After.
package nfontest

import (
	"crypto/hmac"
	"crypto/sha1" // #nosec G505 -- NFON's signature scheme.
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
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
	keyID, ok := s.check(r)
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
	if r.Method != http.MethodGet {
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
				"data": []map[string]any{
					{"name": "name", "value": sv.Name}, {"name": "displayName", "value": sv.DisplayName},
					{"name": "extensionNumber", "value": sv.ExtensionNumber}, {"name": "type", "value": "FRONTDESK"},
					{"name": "serviceNumber", "value": 0}, {"name": "serviceCode", "value": sv.ServiceCode},
					{"name": "context", "value": sv.Context}, {"name": "introText", "value": sv.IntroText},
					{"name": "voice", "value": sv.Voice}, {"name": "description", "value": sv.Description},
					{"name": "language", "value": sv.Language},
				}})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// check verifies the signature, the date and the scheme of the Authorization
// header. It returns the key ID and whether the request is signed right.
func (s *Server) check(r *http.Request) (string, bool) {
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
	m := hmac.New(sha1.New, []byte(secret))
	m.Write([]byte(r.Method + "\n" + date + "\n" + r.URL.EscapedPath()))
	want := base64.StdEncoding.EncodeToString(m.Sum(nil))
	return id, hmac.Equal([]byte(want), []byte(sig))
}
