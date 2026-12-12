package addon_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node/nodetest"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/addon"
)

func TestAddon(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Add-on step")
}

type call struct {
	addon, tool, key string
	args             map[string]any
	connection       string
}

type fakeAddons struct {
	mu    sync.Mutex
	calls []call
	err   error
	// conns are the owner's connections by add-on; unread says that the
	// host cannot read them.
	conns  map[string][]node.AddonConnection
	unread bool
}

var tools = map[string]node.AddonTool{
	"notes/search": {Addon: "notes", Name: "search", Kind: "read", Inputs: []fields.Field{{Path: "query", Type: fields.Text}, {Path: "limit", Type: fields.Number}}, Required: []string{"query"}},
	"notes/create": {Addon: "notes", Name: "create", Kind: "write", Inputs: []fields.Field{{Path: "title", Type: fields.Text}, {Path: "body", Type: fields.Text}}, Required: []string{"title"}},
	"notes/add": {Addon: "notes", Name: "add", Kind: "create", Effects: []string{"changes"}, Idempotent: true,
		Output: []fields.Field{{Path: "id", Type: fields.Text}}},
	"notes/share": {Addon: "notes", Name: "share", Kind: "action", Effects: []string{"changes", "sends"}},
}

func (f *fakeAddons) Tool(_, a, n string) (node.AddonTool, bool) {
	t, ok := tools[a+"/"+n]
	return t, ok
}

func (f *fakeAddons) Connections(_, a string) ([]node.AddonConnection, bool) {
	return f.conns[a], !f.unread
}

func (f *fakeAddons) Call(_ context.Context, _, a, n, connection string, raw json.RawMessage, key string) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	var args map[string]any
	_ = json.Unmarshal(raw, &args)
	f.calls = append(f.calls, call{a, n, key, args, connection})
	if n == "search" {
		return json.RawMessage(`{"hits":[{"title":"one"}]}`), nil
	}
	return json.RawMessage(`"created"`), nil
}

func registry() *node.Registry {
	r := node.NewRegistry()
	node.Register(r, addon.New())
	return r
}

func load(raw string) node.Config {
	c, err := registry().Load(addon.Kind, 0, json.RawMessage(raw))
	Expect(err).NotTo(HaveOccurred())
	return c
}

var _ = Describe("Add-on step", func() {
	ctx := context.Background()
	var (
		ad  *fakeAddons
		env func() node.Env
	)
	BeforeEach(func() {
		ad = &fakeAddons{}
		env = func() node.Env {
			return node.Env{Owner: "u1", Key: "wf:r:s:0", Addons: ad, Grants: []string{"act.addons:notes"}}
		}
	})

	Describe("the kind contract", func() {
		nodetest.RunKindSuite(registry(), addon.Kind, func() node.Env {
			return node.Env{Owner: "u1", Key: "wf:r:s:0", Addons: &fakeAddons{}, Grants: []string{"act.addons:notes"}}
		}, func() []nodetest.Sample { return nodetest.LoadSamples("testdata") })
	})

	It("takes the inputs of the tool and gives its result", func() {
		in, out := load(`{"addon":"notes","tool":"search"}`).Ports(env())
		Expect(in).To(Equal(tools["notes/search"].Inputs))
		Expect(out).To(Equal([]fields.Field{{Path: "result", Type: fields.Record}}))
	})

	It("calls the tool with the fixed arguments and the inputs, and the step's key", func() {
		res, err := load(`{"addon":"notes","tool":"search","args":{"limit":3}}`).Run(ctx, env(), node.Values{"query": "from a line"})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Out).To(HaveKey("result"))
		Expect(ad.calls).To(HaveLen(1))
		Expect(ad.calls[0].args).To(HaveKeyWithValue("query", "from a line"))
		Expect(ad.calls[0].args).To(HaveKeyWithValue("limit", BeNumerically("==", 3)))
		Expect(ad.calls[0].key).To(Equal("wf:r:s:0"))

		res, err = load(`{"addon":"notes","tool":"create","args":{"title":"t"}}`).Run(ctx, env(), nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Out["result"]).To(Equal(map[string]any{"value": "created"}))
	})

	It("takes no input for a fixed argument, and no input replaces one", func() {
		c := load(`{"addon":"notes","tool":"search","args":{"query":"fixed"}}`)
		in, _ := c.Ports(env())
		for _, f := range in {
			Expect(f.Path).NotTo(Equal("query"), "a fixed argument is no input")
		}
		// An input of that name, such as one an approver adds when editing
		// the inputs, does not change what the owner fixed.
		_, err := c.Run(ctx, env(), node.Values{"query": "from outside"})
		Expect(err).NotTo(HaveOccurred())
		Expect(ad.calls[0].args).To(HaveKeyWithValue("query", "fixed"))
	})

	It("fills the {placeholders} of a fixed text argument from inputs of their own, which the call does not get", func() {
		c := load(`{"addon":"notes","tool":"create","args":{"title":"Mail from {sender}: {subject}","body":"{subject}"}}`)
		in, _ := c.Ports(env())
		Expect(in).To(Equal([]fields.Field{{Path: "subject", Type: fields.Text}, {Path: "sender", Type: fields.Text}}),
			"the tool's inputs that no argument fixes, then one per placeholder, by argument name")
		_, err := c.Run(ctx, env(), node.Values{"sender": "ann@example.com", "subject": "Hi", "unknown": "x"})
		Expect(err).NotTo(HaveOccurred())
		Expect(ad.calls[0].args).To(Equal(map[string]any{"title": "Mail from ann@example.com: Hi", "body": "Hi"}))
		Expect(load(`{"addon":"notes","tool":"create","args":{"title":"{title} again"}}`).Validate(env())).To(BeEmpty())
	})

	It("refuses a call that misses a required argument", func() {
		_, err := load(`{"addon":"notes","tool":"search"}`).Run(ctx, env(), nil)
		Expect(err).To(MatchError(ContainSubstring("needs query")))
	})

	It("lists its problems", func() {
		codes := func(raw string, e node.Env) []string {
			var out []string
			for _, p := range load(raw).Validate(e) {
				out = append(out, p.Code)
			}
			return out
		}
		Expect(codes(`{}`, env())).To(Equal([]string{"addon.no_tool"}))
		Expect(codes(`{"addon":"notes","tool":"nope"}`, env())).To(Equal([]string{"addon.unknown_tool"}))
		Expect(codes(`{"addon":"notes","tool":"search","args":{"nope":1}}`, env())).To(Equal([]string{"addon.unknown_arg"}))
		bare := env()
		bare.Grants = nil
		Expect(codes(`{"addon":"notes","tool":"create"}`, bare)).To(Equal([]string{"addon.no_grant"}))
		Expect(codes(`{"addon":"notes","tool":"search"}`, bare)).To(BeEmpty(), "a read needs no grant")
		Expect(codes(`{"addon":"notes","tool":"create"}`, node.Env{Grants: []string{"act.addons"}, Addons: ad})).To(BeEmpty(), "act.addons covers every add-on")
	})

	Describe("the connection of the call", func() {
		work, home := node.AddonConnection{ID: "b-work", Name: "Work"}, node.AddonConnection{ID: "b-home", Name: "Home"}
		shared := node.AddonConnection{ID: "b-team", Name: "Team", Shared: true}
		codes := func(raw string) []string {
			var out []string
			for _, p := range load(raw).Validate(env()) {
				Expect(p.Field).To(Equal("connection"))
				out = append(out, p.Code)
			}
			return out
		}

		It("calls with the connection the step names, and with none when it names none", func() {
			ad.conns = map[string][]node.AddonConnection{"notes": {work, home}}
			_, err := load(`{"addon":"notes","tool":"search","connection":"b-home"}`).Run(ctx, env(), node.Values{"query": "q"})
			Expect(err).NotTo(HaveOccurred())
			_, err = load(`{"addon":"notes","tool":"search"}`).Run(ctx, env(), node.Values{"query": "q"})
			Expect(err).NotTo(HaveOccurred())
			Expect(ad.calls).To(HaveLen(2))
			Expect(ad.calls[0].connection).To(Equal("b-home"))
			Expect(ad.calls[0].args).NotTo(HaveKey("connection"), "the connection is no argument of the tool")
			Expect(ad.calls[1].connection).To(BeEmpty(), "the step picks none: the host decides")
		})

		It("has no problem with no connection, or with the owner's only one", func() {
			Expect(codes(`{"addon":"notes","tool":"search"}`)).To(BeEmpty(), "an add-on without connections")
			ad.conns = map[string][]node.AddonConnection{"notes": {work}}
			Expect(codes(`{"addon":"notes","tool":"search"}`)).To(BeEmpty())
			Expect(codes(`{"addon":"notes","tool":"search","connection":"b-work"}`)).To(BeEmpty())
			ad.conns["notes"] = []node.AddonConnection{work, shared}
			Expect(codes(`{"addon":"notes","tool":"search"}`)).To(BeEmpty(), "the host uses the owner's own one")
		})

		It("asks for the connection when the host has no single one to use", func() {
			ad.conns = map[string][]node.AddonConnection{"notes": {work, home}}
			Expect(codes(`{"addon":"notes","tool":"search"}`)).To(Equal([]string{"addon.no_connection"}))
			Expect(codes(`{"addon":"notes","tool":"search","connection":"b-home"}`)).To(BeEmpty())
			ad.conns["notes"] = []node.AddonConnection{shared}
			Expect(codes(`{"addon":"notes","tool":"search"}`)).To(Equal([]string{"addon.no_connection"}), "a shared one is used only when named")
			Expect(codes(`{"addon":"notes","tool":"search","connection":"b-team"}`)).To(BeEmpty())
		})

		It("reports a connection the owner cannot use", func() {
			ad.conns = map[string][]node.AddonConnection{"notes": {work}, "mail": {home}}
			Expect(codes(`{"addon":"notes","tool":"search","connection":"b-home"}`)).To(Equal([]string{"addon.unknown_connection"}), "a connection of another add-on")
			Expect(codes(`{"addon":"notes","tool":"search","connection":"gone"}`)).To(Equal([]string{"addon.unknown_connection"}))
		})

		It("reports nothing when the connections cannot be read", func() {
			ad.unread = true
			Expect(codes(`{"addon":"notes","tool":"search","connection":"gone"}`)).To(BeEmpty())
		})
	})

	It("counts a tool that changes things as one that may send or delete", func() {
		Expect(load(`{"addon":"notes","tool":"search"}`).Effects(env()).Changes()).To(BeFalse())
		e := load(`{"addon":"notes","tool":"create"}`).Effects(env())
		Expect(e.Risky()).To(BeTrue())
		Expect(e.Idempotent).To(BeFalse())
	})

	It("counts a tool it cannot look up as one that may send or delete", func() {
		for _, e := range []node.Env{env(), {Owner: "u1"}} {
			got := load(`{"addon":"notes","tool":"gone"}`).Effects(e)
			Expect(got.Writes && got.Sends && got.Deletes).To(BeTrue())
			Expect(got.Idempotent).To(BeFalse())
		}
	})

	It("follows the effects a tool declares, and gives its declared output", func() {
		e := load(`{"addon":"notes","tool":"add"}`).Effects(env())
		Expect(e.Changes()).To(BeTrue())
		Expect(e.Risky()).To(BeFalse(), "a tool that only changes needs no approval")
		Expect(e.Idempotent).To(BeTrue())
		e = load(`{"addon":"notes","tool":"share"}`).Effects(env())
		Expect(e.Sends).To(BeTrue())
		Expect(e.Deletes).To(BeFalse())
		_, out := load(`{"addon":"notes","tool":"add"}`).Ports(env())
		Expect(out).To(HaveLen(1))
		Expect(out[0].Fields).To(Equal([]fields.Field{{Path: "id", Type: fields.Text}}))
	})

	It("tests a write by showing the call, and calls nothing", func() {
		res, err := load(`{"addon":"notes","tool":"create"}`).Test(ctx, env(), node.Values{"title": "x"})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Out["result"]).To(HaveKeyWithValue("would_call", "notes/create"))
		Expect(ad.calls).To(BeEmpty())
	})

	It("passes an error of the add-on on", func() {
		ad.err = errors.New("boom")
		_, err := load(`{"addon":"notes","tool":"search"}`).Run(ctx, env(), node.Values{"query": "q"})
		Expect(err).To(MatchError("boom"))
	})
})

var _ = Describe("A addon step in a file", func() {
	It("records the add-on a file needs, scrubs the fixed arguments and drops the connection", func() {
		k, _ := registry().Kind(addon.Kind)
		var needed []string
		cfg := map[string]any{"addon": "mail", "tool": "list", "args": map[string]any{"token": "x"}, "connection": "b-work"}
		k.Port(cfg, node.Porting{
			NeedAddon: func(id string) { needed = append(needed, id) },
			Scrub:     func(any) any { return map[string]any{} },
		})
		Expect(needed).To(Equal([]string{"mail"}))
		Expect(cfg).To(Equal(map[string]any{"addon": "mail", "tool": "list", "args": map[string]any{}}))
	})
})
