// SPDX-License-Identifier: MIT
package sessions_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mudler/LocalAI/addons/nfon/internal/sessions"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestSessions(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "NFON FrontDesk sessions client")
}

const (
	clientID = "kfbfc-frontdesk"
	secret   = "SECRET-do-not-leak-0123456789abcdef"
	account  = "KTEST"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// fake is NFON's identity provider and Sessions API in one TLS server, built
// from the OpenAPI of 02.12.2026.
type fake struct {
	srv        *httptest.Server
	mu         sync.Mutex
	tokens     int
	lifetime   int
	issued     map[string]bool
	calls      []*http.Request
	queries    []string
	statusNext int
	retryAfter string
}

func newFake() *fake {
	f := &fake{issued: map[string]bool{}, lifetime: 300}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	return f
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r)
	if r.URL.Path == "/realms/login/protocol/openid-connect/token" {
		id, sec, ok := r.BasicAuth()
		_ = r.ParseForm()
		if r.Method != http.MethodPost || r.Form.Get("grant_type") != "client_credentials" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"unsupported_grant_type"}`))
			return
		}
		if !ok || id != clientID || sec != secret {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
			return
		}
		f.tokens++
		tok := fmt.Sprintf("tok-%d", f.tokens)
		f.issued[tok] = true
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": tok, "expires_in": f.lifetime, "token_type": "Bearer"})
		return
	}
	if f.statusNext != 0 {
		if f.retryAfter != "" {
			w.Header().Set("Retry-After", f.retryAfter)
		}
		w.WriteHeader(f.statusNext)
		_, _ = w.Write([]byte(`{"detail":"secret detail text"}`))
		f.statusNext, f.retryAfter = 0, ""
		return
	}
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !f.issued[tok] {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"detail":"Not authenticated"}`))
		return
	}
	f.queries = append(f.queries, r.URL.Path+"?"+r.URL.RawQuery)
	_, _ = w.Write([]byte(`{"sessions":[{"session_id":"s1","started_at":"2026-12-01T08:00:00Z",
	  "summary":"Rezeptanfrage","forwarded_to":"","bot":{"id":"b1","display_name":"Nia","service_number":"0","service_code":"*710"},
	  "transcript":[{"role":"caller","text":"Hallo","timestamp":"2026-12-01T08:00:01Z"},{"role":"assistant","text":"Guten Tag"}]}],
	  "pagination":{"next_cursor":"2026-12-01T08:00:00Z","total":1}}`))
}

func (f *fake) Close() { f.srv.Close() }

func (f *fake) count() (tokens, calls int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tokens, len(f.calls)
}

var _ = Describe("the sessions client against the fake", func() {
	var (
		f  *fake
		ck *clock
		c  *sessions.Client
		cr sessions.Credentials
		bg = context.Background()
	)
	BeforeEach(func() {
		f = newFake()
		DeferCleanup(f.Close)
		ck = &clock{t: time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)}
		c = sessions.NewAt(f.srv.URL+"/realms/login/protocol/openid-connect/token", f.srv.URL, ck.Now)
		pool := x509.NewCertPool()
		pool.AddCert(f.srv.Certificate())
		sessions.SetTransportForTest(c, &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}})
		sessions.SetSleepForTest(c, func(_ context.Context, d time.Duration) error { ck.Add(d); return nil })
		var err error
		cr, err = sessions.ParseCredentials(clientID + ":" + secret)
		Expect(err).NotTo(HaveOccurred())
	})

	It("fetches a token with client credentials and reads a page with its transcript", func() {
		p, err := c.List(bg, cr, account, sessions.Query{})
		Expect(err).NotTo(HaveOccurred())
		Expect(p.Sessions).To(HaveLen(1))
		Expect(p.Sessions[0].Transcript).To(HaveLen(2))
		Expect(p.Sessions[0].Transcript[0].Role).To(Equal("caller"))
		Expect(p.Sessions[0].Bot.ServiceNumber).To(Equal("0"))
		Expect(p.Pagination.NextCursor).To(Equal("2026-12-01T08:00:00Z"))
		Expect(f.queries).To(Equal([]string{"/api/v1/tenants/KTEST/sessions?limit=20"}))
	})

	It("keeps the token until shortly before it ends, then fetches a new one", func() {
		for range 3 {
			_, err := c.List(bg, cr, account, sessions.Query{})
			Expect(err).NotTo(HaveOccurred())
		}
		tokens, _ := f.count()
		Expect(tokens).To(Equal(1))
		ck.Add(300*time.Second - sessions.Early + time.Second)
		_, err := c.List(bg, cr, account, sessions.Query{})
		Expect(err).NotTo(HaveOccurred())
		tokens, _ = f.count()
		Expect(tokens).To(Equal(2))
	})

	It("builds the path of one assistant and the cursor query, and caps the page", func() {
		_, err := c.List(bg, cr, account, sessions.Query{Service: "12", Limit: 500, Cursor: "2026-12-01T08:00:00Z", Order: "prev"})
		Expect(err).NotTo(HaveOccurred())
		_, err = c.List(bg, cr, account, sessions.Query{Mode: "last", Limit: 5})
		Expect(err).NotTo(HaveOccurred())
		Expect(f.queries).To(Equal([]string{
			"/api/v1/tenants/KTEST/services/12/sessions?cursor=2026-12-01T08%3A00%3A00Z&limit=100&order=prev",
			"/api/v1/tenants/KTEST/sessions?limit=5&mode=last",
		}))
	})

	It("refuses bad input before anything is sent", func() {
		cases := []struct {
			acc string
			q   sessions.Query
			err error
		}{
			{"../x", sessions.Query{}, sessions.ErrBadAccount},
			{account, sessions.Query{Service: "*710"}, sessions.ErrBadService},
			{account, sessions.Query{Service: "1/../2"}, sessions.ErrBadService},
			{account, sessions.Query{Cursor: "gestern"}, sessions.ErrBadCursor},
			{account, sessions.Query{Cursor: "2026-12-01T08:00:00Z", Order: "sideways"}, sessions.ErrInvalid},
			{account, sessions.Query{Mode: "first", Cursor: "2026-12-01T08:00:00Z"}, sessions.ErrInvalid},
		}
		for _, tc := range cases {
			_, err := c.List(bg, cr, tc.acc, tc.q)
			Expect(err).To(MatchError(tc.err), tc.acc+" "+tc.q.Service+tc.q.Cursor)
		}
		_, calls := f.count()
		Expect(calls).To(BeZero())
		_, err := sessions.ParseCredentials("nur-eine-id")
		Expect(err).To(MatchError(sessions.ErrBadClient))
	})

	It("sends nothing more with refused client credentials for the lock-out, and nothing secret in the error", func() {
		bad, _ := sessions.ParseCredentials(clientID + ":falsch")
		_, err := c.List(bg, bad, account, sessions.Query{})
		Expect(err).To(MatchError(sessions.ErrUnauthorized))
		_, err = c.List(bg, bad, account, sessions.Query{})
		Expect(err).To(MatchError(sessions.ErrLockedOut))
		_, calls := f.count()
		Expect(calls).To(Equal(1))
		Expect(err.Error()).NotTo(ContainSubstring("falsch"))
		// Gegenprobe: correct credentials are not locked by someone else's refusal.
		_, err = c.List(bg, cr, account, sessions.Query{})
		Expect(err).NotTo(HaveOccurred())
		// After the lock-out the refused client may try again.
		ck.Add(sessions.LockOut + time.Second)
		_, err = c.List(bg, bad, account, sessions.Query{})
		Expect(err).To(MatchError(sessions.ErrUnauthorized))
	})

	It("forgets a token NFON no longer accepts without locking the credentials", func() {
		_, err := c.List(bg, cr, account, sessions.Query{})
		Expect(err).NotTo(HaveOccurred())
		f.mu.Lock()
		f.issued = map[string]bool{}
		f.mu.Unlock()
		_, err = c.List(bg, cr, account, sessions.Query{})
		Expect(err).To(MatchError(sessions.ErrUnauthorized))
		_, err = c.List(bg, cr, account, sessions.Query{})
		Expect(err).NotTo(HaveOccurred())
		tokens, _ := f.count()
		Expect(tokens).To(Equal(2))
	})

	It("passes a stated limit back with its wait and keeps answer text out of errors", func() {
		_, _ = c.List(bg, cr, account, sessions.Query{})
		f.mu.Lock()
		f.statusNext, f.retryAfter = http.StatusTooManyRequests, "42"
		f.mu.Unlock()
		_, err := c.List(bg, cr, account, sessions.Query{})
		var rl *contract.ErrRateLimited
		Expect(errors.As(err, &rl)).To(BeTrue())
		Expect(rl.RetryAfter).To(Equal(42))
		for _, st := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusBadGateway, http.StatusUnprocessableEntity} {
			f.mu.Lock()
			f.statusNext = st
			f.mu.Unlock()
			_, err = c.List(bg, cr, account, sessions.Query{})
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).NotTo(ContainSubstring("secret detail"))
		}
	})

	It("never sends two requests closer than the interval", func() {
		start := ck.Now()
		for range 3 {
			_, err := c.List(bg, cr, account, sessions.Query{})
			Expect(err).NotTo(HaveOccurred())
		}
		// token + 3 lists = 4 requests, so at least 3 intervals passed
		Expect(ck.Now().Sub(start)).To(BeNumerically(">=", 3*sessions.Interval))
	})
})
