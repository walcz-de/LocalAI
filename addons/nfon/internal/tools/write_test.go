// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mudler/LocalAI/addons/nfon/internal/napi"
	"github.com/mudler/LocalAI/addons/nfon/internal/tools"
	"github.com/mudler/LocalAI/addons/nfon/nfontest"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// person is the actor of a confirmation on the card: a browser session.
var person = contract.Actor{UserID: "owner", CredentialID: "session:abc123", Mode: "named-user"}

var _ = Describe("the write tool in the manifest", func() {
	var m contract.Manifest
	BeforeEach(func() {
		b, err := os.ReadFile("../../manifest.json")
		Expect(err).NotTo(HaveOccurred())
		m, err = contract.ParseManifest(b)
		Expect(err).NotTo(HaveOccurred())
	})
	def := func(name string) contract.ToolDefinition {
		for _, d := range m.Capabilities.ToolDefinitions {
			if d.Name == name {
				return d
			}
		}
		Fail("no tool " + name)
		return contract.ToolDefinition{}
	}

	It("is a write tool that always waits for a person, and nobody can lift that", func() {
		d := def(tools.ToolUpdateAssistant)
		Expect(d.Kind).To(Equal(contract.ToolKindWrite))
		Expect(d.Approval).To(Equal(contract.ApprovalAlways))
		// Not overridable: no setting of the person ("ask never") and no write mode "auto" ("Allow all") skips
		// the card. HardApproval is exactly what the host reads for that.
		Expect(d.ApprovalOverridable).To(BeFalse())
		Expect(d.HardApproval()).To(BeTrue())
		for _, s := range m.Capabilities.UserSettings {
			Expect(s.Key).NotTo(Equal(contract.ApprovalSettingKey(d.Name)), "a setting would let the person skip the card")
		}
		Expect(d.Deferred).To(BeTrue())
		Expect(d.Description).To(ContainSubstring("confirms this one change"))
		// Counter-check: the read tools need no confirmation.
		for _, name := range tools.ReadTools() {
			Expect(def(name).Kind).To(Equal(contract.ToolKindRead))
			Expect(def(name).HardApproval()).To(BeFalse())
		}
	})

	It("draws its card with the add-on's ProposalCard and lets no messaging sender write", func() {
		Expect(m.Capabilities.UI.Renderers).To(ContainElement(contract.Renderer{Kind: "approval-card", Tool: tools.ToolUpdateAssistant, Component: "ProposalCard"}))
		// tools.write would let a paired sender of a messaging chat make add-on tools write; the connection does
		// not carry messages and must not grant it.
		for _, k := range m.Capabilities.Connector.Kinds {
			Expect(k.Permissions).NotTo(ContainElement(contract.CapToolsWrite))
			Expect(k.Description).To(ContainSubstring("after you confirm each change"))
		}
		Expect(m.Capabilities.Tools).To(ContainElement(tools.ToolUpdateAssistant))
	})
})

var _ = Describe("update-frontdesk-assistant", func() {
	var f *fixture
	BeforeEach(func() { f = newFixture() })

	env := func(op string, actor contract.Actor, args map[string]any) contract.Envelope {
		args["tool"] = tools.ToolUpdateAssistant
		raw, _ := json.Marshal(args)
		return contract.Envelope{Request: contract.Request{AddonID: "nfon", OperationID: op, Action: "write", Arguments: raw,
			Credential: keyID + ":" + secret, ResourceKey: account}, Authority: contract.Authority{Actor: actor}}
	}
	preview := func(op string, args map[string]any) (contract.Preview, error) {
		return f.rt.Preview(context.Background(), env(op, contract.Actor{UserID: "owner", CredentialID: "chats", Mode: "named-user"}, args))
	}
	// confirm is what the host does after the person pressed Confirm on the card.
	confirm := func(op string, pv contract.Preview, args map[string]any) (contract.Receipt, error) {
		return f.rt.Apply(context.Background(), env(op, person, args), pv.Revision)
	}
	sampleOf := func(pv contract.Preview) map[string]any {
		var s struct {
			Count  int            `json:"count"`
			Sample map[string]any `json:"sample"`
		}
		Expect(json.Unmarshal(pv.Summary, &s)).To(Succeed())
		Expect(s.Count).To(Equal(1))
		return s.Sample
	}
	service := func() *nfontest.Service { return f.srv.Services[account][0] }

	It("shows the change before and after, and writes it only when the person confirms", func() {
		old := service().Context
		next := "Öffnungszeiten Mo–Fr 08:00–18:30.\nSamstag 09:00–13:00."
		args := map[string]any{"id": "8", "knowledge": next}
		pv, err := preview("op-1", args)
		Expect(err).NotTo(HaveOccurred())
		// The preview reads and writes nothing.
		Expect(f.srv.Writes()).To(BeEmpty())
		Expect(service().Context).To(Equal(old))
		Expect(pv.ExpiresAt).To(BeTemporally("<=", time.Now().Add(tools.PreviewLife)))
		Expect(len(pv.Summary)).To(BeNumerically("<", 16<<10))
		s := sampleOf(pv)
		Expect(s["assistant"]).To(Equal("Nia Apotheke"))
		Expect(s["changes"]).To(ContainSubstring("knowledge"))
		fs := s["fields"].([]any)[0].(map[string]any)
		Expect(fs["field"]).To(Equal("knowledge"))
		Expect(fs["limit"]).To(BeNumerically("==", 10000))
		Expect(fs["before"]).To(BeNumerically("==", utf8.RuneCountInString(old)))
		Expect(fs["after"]).To(BeNumerically("==", utf8.RuneCountInString(next)))
		ops := []string{}
		for _, d := range fs["diff"].([]any) {
			o := d.(map[string]any)
			ops = append(ops, o["op"].(string)+":"+strings.TrimSpace(asString(o["text"])))
		}
		Expect(ops).To(ContainElement("-:" + old))
		Expect(ops).To(ContainElement("+:Samstag 09:00–13:00."))
		Expect(string(pv.Summary)).NotTo(ContainSubstring(secret))

		rc, err := confirm("op-1", pv, args)
		Expect(err).NotTo(HaveOccurred())
		Expect(rc.State).To(Equal(contract.ReceiptCommitted))
		Expect(service().Context).To(Equal(next), "NFON stores the new text")
		// Read-modify-write: one PUT with the whole item, signed with its MD5 and content type (the fake checks).
		w := f.srv.Writes()
		Expect(w).To(HaveLen(1))
		Expect(w[0].Signed).To(BeTrue())
		Expect(w[0].Path).To(Equal("/api/customers/KTEST/targets/frontdesk-services/8"))
		Expect(w[0].Body).To(ContainSubstring(`"name":"voice"`))
		Expect(w[0].Body).To(ContainSubstring(`"name":"introText","value":"Willkommen in der Apotheke"`))
		// The result says what NFON stores now, without the whole text twice, and is marked untrusted.
		var r reply
		Expect(json.Unmarshal(rc.Result.Payload, &r)).To(Succeed())
		Expect(r.Untrusted).To(BeTrue())
		Expect(r.Data["readBack"]).To(BeTrue())
		Expect(r.Data["matches"]).To(BeTrue())
		st := r.Data["stored"].([]any)[0].(map[string]any)
		Expect(st["characters"]).To(BeNumerically("==", utf8.RuneCountInString(next)))
		Expect(st["sha256"]).To(HaveLen(64))
		Expect(strings.Count(string(rc.Result.Payload), "Samstag")).To(BeNumerically("<=", 1))
	})

	It("never writes for a caller that is not a person on the card (counter-check: the person's session writes)", func() {
		args := map[string]any{"id": "8", "greeting": "Guten Tag, Apotheke am Markt."}
		pv, err := preview("op-2", args)
		Expect(err).NotTo(HaveOccurred())
		before := len(f.srv.Calls())
		for _, a := range []contract.Actor{
			{UserID: "owner", CredentialID: "chats", Mode: "named-user"},      // the model in a chat
			{UserID: "owner", CredentialID: "trigger:1", Mode: "named-user"},  // a trigger, nobody watching
			{UserID: "owner", CredentialID: "job:1", Mode: "named-user"},      // a scheduled job
			{UserID: "owner", CredentialID: "agent:1", Mode: "named-user"},    // an agent
			{UserID: "owner", CredentialID: "telegram:1", Mode: "named-user"}, // a messaging chat
			{UserID: "owner", CredentialID: "session:", Mode: "named-user"},   // a session without an id
			{UserID: "owner", CredentialID: "local-owner", Mode: "named-user"},
			{},
		} {
			_, err := f.rt.Apply(context.Background(), env("op-2", a, args), pv.Revision)
			Expect(errors.Is(err, protocol.ErrForbidden)).To(BeTrue(), "%q: %v", a.CredentialID, err)
		}
		Expect(f.srv.Calls()).To(HaveLen(before), "nothing was even read")
		Expect(service().IntroText).To(Equal("Willkommen in der Apotheke"))
		rc, err := f.rt.Receipt(context.Background(), "op-2")
		Expect(err).NotTo(HaveOccurred())
		Expect(rc.State).To(Equal(contract.ReceiptUnknown), "a refusal is not journaled; the person can still confirm")

		rc, err = confirm("op-2", pv, args)
		Expect(err).NotTo(HaveOccurred())
		Expect(rc.State).To(Equal(contract.ReceiptCommitted))
		Expect(service().IntroText).To(Equal("Guten Tag, Apotheke am Markt."))
		// The owner of a single-user install confirms in the browser as local-owner.
		args2 := map[string]any{"id": "8", "greeting": "Hallo."}
		pv2, err := preview("op-3", args2)
		Expect(err).NotTo(HaveOccurred())
		_, err = f.rt.Apply(context.Background(), env("op-3", contract.Actor{UserID: "owner", CredentialID: "local-owner", Mode: "local-owner"}, args2), pv2.Revision)
		Expect(err).NotTo(HaveOccurred())
		Expect(service().IntroText).To(Equal("Hallo."))
	})

	It("refuses a knowledge above 10000 and a description above 2000 characters without a request (counter-check: exactly at the limit is written)", func() {
		// ä is two bytes and one character: the limit counts characters.
		for _, args := range []map[string]any{
			{"id": "8", "knowledge": strings.Repeat("ä", 10001)},
			{"id": "8", "description": strings.Repeat("ä", 2001)},
			{"id": "8", "greeting": strings.Repeat("a", 2001)},
		} {
			_, err := preview("big", args)
			refused(err)
			Expect(err.Error()).To(ContainSubstring("nothing was sent"))
		}
		Expect(f.srv.Calls()).To(BeEmpty())

		args := map[string]any{"id": "8", "knowledge": strings.Repeat("ä", 10000), "description": strings.Repeat("d", 2000)}
		pv, err := preview("full", args)
		Expect(err).NotTo(HaveOccurred())
		Expect(len(pv.Summary)).To(BeNumerically("<=", 16<<10), "a long change still fits the card")
		_, err = confirm("full", pv, args)
		Expect(err).NotTo(HaveOccurred())
		Expect(utf8.RuneCountInString(service().Context)).To(Equal(10000))
		Expect(utf8.RuneCountInString(service().Description)).To(Equal(2000))
	})

	It("refuses a call with nothing to change, an empty or unchanged text, and other arguments", func() {
		for _, args := range []map[string]any{
			{"id": "8"},
			{"id": "8", "knowledge": ""},
			{"id": "8", "voice": "x", "greeting": "Hallo"},
			{"id": "8", "name": "Neu"},
			{"knowledge": "x"},
			{"id": "../9", "knowledge": "x"},
		} {
			_, err := preview("r", args)
			Expect(err).To(HaveOccurred(), "%v", args)
		}
		Expect(f.srv.Writes()).To(BeEmpty())
		_, err := preview("same", map[string]any{"id": "8", "greeting": "Willkommen in der Apotheke"})
		refused(err)
		Expect(err.Error()).To(ContainSubstring("already exactly this text"))
		Expect(f.srv.Writes()).To(BeEmpty())
		for _, c := range f.srv.Calls() {
			Expect(c.Path).NotTo(ContainSubstring(".."))
		}
		// The read route does not run the write tool.
		_, err = f.read(tools.ToolUpdateAssistant, map[string]any{"id": "8", "greeting": "x"})
		refused(err)
	})

	It("rejects a confirmation when the assistant changed in NFON after the card was shown", func() {
		args := map[string]any{"id": "8", "description": "Neue Beschreibung."}
		pv, err := preview("stale", args)
		Expect(err).NotTo(HaveOccurred())
		service().Voice = "de-DE-male" // someone changed the assistant in the portal
		rc, err := confirm("stale", pv, args)
		Expect(err).NotTo(HaveOccurred())
		Expect(rc.State).To(Equal(contract.ReceiptRejected))
		Expect(string(rc.Result.Payload)).To(ContainSubstring("Nothing was sent"))
		Expect(f.srv.Writes()).To(BeEmpty())
		Expect(service().Description).To(Equal("Du bist der Telefonassistent."))
		Expect(service().Voice).To(Equal("de-DE-male"), "the change in the portal is kept")
	})

	It("answers a repeated confirmation from the journal and writes once, across a restart", func() {
		dir := GinkgoT().TempDir()
		c := napi.NewAt(f.srv.URL, time.Now)
		napi.SetTransportForTest(c, f.srv.Client().Transport.(*http.Transport).Clone())
		napi.SetSleepForTest(c, func(context.Context, time.Duration) error { return nil })
		f.rt = tools.New(c).WithDataDir(dir)
		args := map[string]any{"id": "8", "greeting": "Moin."}
		pv, err := preview("once", args)
		Expect(err).NotTo(HaveOccurred())
		_, err = confirm("once", pv, args)
		Expect(err).NotTo(HaveOccurred())
		_, err = confirm("once", pv, args)
		Expect(err).NotTo(HaveOccurred())
		Expect(f.srv.Writes()).To(HaveLen(1))
		b, err := os.ReadFile(filepath.Join(dir, "journal.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(b)).NotTo(ContainSubstring(secret))
		again := tools.New(c).WithDataDir(dir)
		rc, err := again.Receipt(context.Background(), "once")
		Expect(err).NotTo(HaveOccurred())
		Expect(rc.State).To(Equal(contract.ReceiptCommitted))
		unk, _ := again.Receipt(context.Background(), "never")
		Expect(unk.State).To(Equal(contract.ReceiptUnknown))
	})

	It("cannot change another account with this key: 403, nothing written", func() {
		raw, _ := json.Marshal(map[string]any{"tool": tools.ToolUpdateAssistant, "id": "9", "greeting": "x"})
		_, err := f.rt.Preview(context.Background(), contract.Envelope{Request: contract.Request{OperationID: "x", Arguments: raw,
			Credential: keyID + ":" + secret, ResourceKey: other}})
		up, ok := contract.UpstreamOf(err)
		Expect(ok).To(BeTrue(), "%v", err)
		Expect(up.Status).To(Equal(http.StatusForbidden))
		Expect(f.srv.Writes()).To(BeEmpty())
		Expect(f.srv.Services[other][0].IntroText).To(BeEmpty())
	})

	It("stops after a refused key: 401 with the hint, then nothing is sent with it, not even on a confirmation", func() {
		args := map[string]any{"id": "8", "greeting": "Hallo."}
		pv, err := preview("ok", args)
		Expect(err).NotTo(HaveOccurred())
		raw, _ := json.Marshal(map[string]any{"tool": tools.ToolUpdateAssistant, "id": "8", "greeting": "x"})
		_, err = f.rt.Preview(context.Background(), contract.Envelope{Request: contract.Request{OperationID: "bad", Arguments: raw,
			Credential: keyID + ":falsch", ResourceKey: account}})
		up, ok := contract.UpstreamOf(err)
		Expect(ok).To(BeTrue(), "%v", err)
		Expect(up.Status).To(Equal(http.StatusUnauthorized))
		Expect(up.Hint).To(ContainSubstring("Do not retry"))
		n := len(f.srv.Calls())
		_, err = confirm("ok", pv, args)
		up, ok = contract.UpstreamOf(err)
		Expect(ok).To(BeTrue(), "%v", err)
		Expect(up.Status).To(Equal(http.StatusUnauthorized))
		Expect(f.srv.Calls()).To(HaveLen(n), "the lock-out sends no request")
		Expect(service().IntroText).To(Equal("Willkommen in der Apotheke"))
	})

	It("passes NFON's wait on a 429 back and does not write or retry", func() {
		args := map[string]any{"id": "8", "greeting": "Hallo."}
		pv, err := preview("lim", args)
		Expect(err).NotTo(HaveOccurred())
		f.srv.Fail(http.StatusTooManyRequests, "90")
		n := len(f.srv.Calls())
		_, err = confirm("lim", pv, args)
		var limited *contract.ErrRateLimited
		Expect(errors.As(err, &limited)).To(BeTrue(), "%v", err)
		Expect(limited.RetryAfter).To(Equal(90))
		Expect(f.srv.Calls()).To(HaveLen(n+1), "one request, no retry")
		f.srv.Fail(0, "")
		Expect(service().IntroText).To(Equal("Willkommen in der Apotheke"))
	})

	It("keeps one second between its requests, also inside one confirmation", func() {
		var mu sync.Mutex
		var waits []time.Duration
		c := napi.NewAt(f.srv.URL, time.Now)
		napi.SetTransportForTest(c, f.srv.Client().Transport.(*http.Transport).Clone())
		napi.SetSleepForTest(c, func(_ context.Context, d time.Duration) error {
			mu.Lock()
			defer mu.Unlock()
			waits = append(waits, d)
			return nil
		})
		f.rt = tools.New(c)
		args := map[string]any{"id": "8", "greeting": "Hallo."}
		pv, err := preview("pace", args)
		Expect(err).NotTo(HaveOccurred())
		_, err = confirm("pace", pv, args)
		Expect(err).NotTo(HaveOccurred())
		// Preview GET, then GET, PUT and GET of the apply: each later one waits for its turn.
		Expect(f.srv.Calls()).To(HaveLen(4))
		Expect(waits).To(HaveLen(3))
		for _, d := range waits {
			Expect(d).To(BeNumerically(">", 0))
			Expect(d).To(BeNumerically("<=", napi.Interval))
		}
	})
})

func asString(v any) string {
	s, _ := v.(string)
	return s
}
