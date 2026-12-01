// SPDX-License-Identifier: MIT
package napi_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/mudler/LocalAI/addons/nfon/internal/napi"
	"github.com/mudler/LocalAI/addons/nfon/nfontest"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestNapi(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "NFON add-on client")
}

const (
	keyID   = "0f2c8a4e-1b3d-4e5f-9a8b-7c6d5e4f3a2b"
	secret  = "SECRET-do-not-leak-0123456789abcdef"
	account = "KTEST"
)

// fakeClock moves only when a test moves it, so the pacing of the client can
// be checked without waiting.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Add(d time.Duration) { c.mu.Lock(); defer c.mu.Unlock(); c.t = c.t.Add(d) }

func trust(c *napi.Client, srv *nfontest.Server) {
	// The fake serves TLS with its own certificate; the test trusts exactly it.
	napi.SetTransportForTest(c, srv.Client().Transport.(*http.Transport).Clone())
	_ = tls.VersionTLS12
}

var _ = Describe("the K-Account and the key", func() {
	It("accepts K, S and C accounts and refuses anything else", func() {
		for _, ok := range []string{"KFBFC", "kfbfc", " KAB12 ", "S1234", "C9ZZZ"} {
			_, err := napi.ParseAccount(ok)
			Expect(err).NotTo(HaveOccurred(), ok)
		}
		for _, bad := range []string{"", "K", "X1234", "K12/..", "K1 23", "K1234?x", "../K1"} {
			_, err := napi.ParseAccount(bad)
			Expect(err).To(MatchError(napi.ErrBadAccount), bad)
		}
	})
	It("reads KeyID:Secret and refuses other forms", func() {
		k, err := napi.ParseKey(keyID + ":" + secret)
		Expect(err).NotTo(HaveOccurred())
		Expect(k.ID).To(Equal(keyID))
		for _, bad := range []string{"", "nur-ein-teil", ":" + secret, keyID + ":", keyID + ": " + secret, keyID + ":\"x"} {
			_, err := napi.ParseKey(bad)
			Expect(err).To(MatchError(napi.ErrBadKey), bad)
		}
	})
	It("signs the GET example of the NFON documentation the same way the fake checks it", func() {
		k, _ := napi.ParseKey("id:geheim")
		date := "Tue, 06 Aug 2025 14:32:00 GMT"
		// Independent reference: HMAC-SHA1 of "GET\n<date>\n<path>" with the secret, Base64.
		Expect(k.Sign("GET", "", "", date, "/api/customers/K1234/phone-books")).To(Equal(reference("geheim", "GET\n"+date+"\n/api/customers/K1234/phone-books")))
		// For a body, MD5 and content type come in between, in this order.
		Expect(k.Sign("POST", "a39730b7d46d6c38f1f28c832ea18e12", "application/json", date, "/x")).
			To(Equal(reference("geheim", "POST\na39730b7d46d6c38f1f28c832ea18e12\napplication/json\n"+date+"\n/x")))
	})
})

var _ = Describe("the client against the fake", func() {
	var (
		srv   *nfontest.Server
		clock *fakeClock
		c     *napi.Client
		key   napi.Key
	)
	BeforeEach(func() {
		srv = nfontest.New()
		DeferCleanup(srv.Close)
		clock = &fakeClock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
		srv.Now = clock.Now
		srv.AddKey(keyID, secret, account)
		srv.Services[account] = []*nfontest.Service{{ID: "8", Name: "FrontDesk", DisplayName: "Nia", ExtensionNumber: "90"}}
		c = napi.NewAt(srv.URL, clock.Now)
		trust(c, srv)
		key, _ = napi.ParseKey(keyID + ":" + secret)
		napi.SetSleepForTest(c, func(ctx context.Context, d time.Duration) error { clock.Add(d); return nil })
	})

	It("reads with a signature NFON accepts and names the account in the User-Agent", func() {
		var col napi.Collection
		Expect(c.Get(context.Background(), key, account, []string{"targets", "frontdesk-services"}, &col)).To(Succeed())
		Expect(col.Items).To(HaveLen(1))
		calls := srv.Calls()
		Expect(calls).To(HaveLen(1))
		Expect(calls[0].Signed).To(BeTrue())
		Expect(calls[0].UserAgent).To(Equal(napi.Product + " (" + account + ")"))
	})

	It("is refused by NFON with a wrong secret (counter-check of the signature)", func() {
		wrong, _ := napi.ParseKey(keyID + ":falsch")
		var col napi.Collection
		Expect(c.Get(context.Background(), wrong, account, []string{"targets", "frontdesk-services"}, &col)).To(MatchError(napi.ErrUnauthorized))
		Expect(srv.Calls()[0].Signed).To(BeFalse())
	})

	It("after a refused key sends nothing more with it for 15 minutes, then tries again", func() {
		wrong, _ := napi.ParseKey(keyID + ":falsch")
		var col napi.Collection
		Expect(c.Get(context.Background(), wrong, account, []string{"targets", "frontdesk-services"}, &col)).To(MatchError(napi.ErrUnauthorized))
		for range 5 {
			Expect(c.Get(context.Background(), wrong, account, []string{"targets", "frontdesk-services"}, &col)).To(MatchError(napi.ErrLockedOut))
		}
		// The right key has the same ID: it is locked too, the account is protected, not the key text.
		Expect(c.Get(context.Background(), key, account, []string{"targets", "frontdesk-services"}, &col)).To(MatchError(napi.ErrLockedOut))
		Expect(srv.Calls()).To(HaveLen(1), "no request reached NFON during the lock-out")
		clock.Add(napi.LockOut + time.Second)
		Expect(c.Get(context.Background(), key, account, []string{"targets", "frontdesk-services"}, &col)).To(Succeed())
		Expect(srv.Calls()).To(HaveLen(2))
	})

	It("keeps at least one second between two requests and never repeats one on its own", func() {
		var col napi.Collection
		var times []time.Time
		for range 3 {
			Expect(c.Get(context.Background(), key, account, []string{"targets", "frontdesk-services"}, &col)).To(Succeed())
			times = append(times, clock.Now())
		}
		Expect(times[1].Sub(times[0])).To(BeNumerically(">=", napi.Interval))
		Expect(times[2].Sub(times[1])).To(BeNumerically(">=", napi.Interval))
		Expect(srv.Calls()).To(HaveLen(3))
	})

	DescribeTable("passes a stated limit back with its wait and does not retry",
		func(status int, retry string, wait int) {
			srv.Fail(status, retry)
			var col napi.Collection
			err := c.Get(context.Background(), key, account, []string{"targets", "frontdesk-services"}, &col)
			var limited *contract.ErrRateLimited
			Expect(errors.As(err, &limited)).To(BeTrue(), "%v", err)
			Expect(limited.RetryAfter).To(Equal(wait))
			Expect(srv.Calls()).To(HaveLen(1))
		},
		Entry("429 with Retry-After", http.StatusTooManyRequests, "120", 120),
		Entry("429 without Retry-After waits 60 s", http.StatusTooManyRequests, "", 60),
		Entry("503 with Retry-After", http.StatusServiceUnavailable, "30", 30),
	)

	It("reports 503 without Retry-After as an outage, without retrying", func() {
		srv.Fail(http.StatusServiceUnavailable, "")
		var col napi.Collection
		Expect(c.Get(context.Background(), key, account, []string{"targets", "frontdesk-services"}, &col)).To(MatchError(napi.ErrUnavailable))
		Expect(srv.Calls()).To(HaveLen(1))
	})

	It("refuses a path segment that could leave the account", func() {
		var col napi.Collection
		for _, seg := range []string{"..", "a/b", "a?b", "", "x y"} {
			Expect(c.Get(context.Background(), key, account, []string{"targets", seg}, &col)).To(MatchError(napi.ErrInvalid), seg)
		}
		Expect(c.Get(context.Background(), key, "../KX", []string{"targets"}, &col)).To(MatchError(napi.ErrBadAccount))
		Expect(srv.Calls()).To(BeEmpty())
	})

	It("never puts the secret into an error or a request", func() {
		srv.Fail(http.StatusInternalServerError, "")
		var col napi.Collection
		err := c.Get(context.Background(), key, account, []string{"targets", "frontdesk-services"}, &col)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).NotTo(ContainSubstring(secret))
		Expect(napi.Describe(err)).NotTo(ContainSubstring(secret))
		for _, call := range srv.Calls() {
			Expect(call.Path + call.UserAgent).NotTo(ContainSubstring(secret))
		}
	})
})

func reference(secret, s string) string {
	m := hmac.New(sha1.New, []byte(secret))
	m.Write([]byte(s))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}
