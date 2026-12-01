// SPDX-License-Identifier: MIT
package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mudler/LocalAI/addons/nfon/internal/napi"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

// ToolUpdateAssistant changes the knowledge, the greeting or the description
// of one Nia FrontDesk assistant.
//
// It is the only write tool, and the manifest declares it approval "always"
// without approvalOverridable: the host keeps every call as a proposal and
// applies it only when a person confirms it on its card in the web UI. No
// write mode of the connection, no setting of the person and no chat, agent,
// trigger or messaging chat can apply it on its own. The add-on checks the
// same again at the apply: the actor must be a person at a host surface (see
// confirmedByPerson), or nothing is sent.
const ToolUpdateAssistant = "update-frontdesk-assistant"

// WriteTools lists the write tools.
func WriteTools() []string { return []string{ToolUpdateAssistant} }

// DescriptionLimit is the most characters of the description of an assistant
// (NFON admin portal manual; the portal refuses more).
const DescriptionLimit = 2000

// GreetingLimit bounds the greeting. NFON states no limit for it; the add-on
// refuses a greeting longer than the description may be, since a caller hears
// it before anything else.
const GreetingLimit = 2000

// PreviewLife is how long the add-on keeps a preview valid. The host keeps a
// proposal at most as long, so a change nobody confirms soon lapses.
const PreviewLife = 5 * time.Minute

// The bounds of the sample the person sees on the card. The host refuses a
// sample above 16 KiB.
const (
	maxSample   = 14 << 10
	maxDiffLine = 240
	maxDiffCost = 4_000_000
)

// field is one of the texts the tool may change: its argument, its NFON name
// and its limit in characters.
type field struct {
	Arg, Name string
	Limit     int
}

var writable = []field{
	{Arg: "knowledge", Name: "context", Limit: KnowledgeLimit},
	{Arg: "greeting", Name: "introText", Limit: GreetingLimit},
	{Arg: "description", Name: "description", Limit: DescriptionLimit},
}

// change is a checked call of the write tool.
type change struct {
	call
	id  string
	set []fieldValue
}

type fieldValue struct {
	field
	Text string
}

// parseChange checks the arguments: the id and at least one text, each
// within its limit in characters (runes). Nothing is sent before this passes.
func parseChange(c call) (change, error) {
	w := change{call: c}
	for k := range c.args {
		if k != "id" && k != "knowledge" && k != "greeting" && k != "description" {
			return w, bad("%s takes id and any of knowledge, greeting, description; %s does not belong to it", c.tool, k)
		}
	}
	if json.Unmarshal(c.args["id"], &w.id) != nil || strings.TrimSpace(w.id) == "" || len(w.id) > 64 {
		return w, bad("id is the id of an assistant from %s", ToolListAssistants)
	}
	w.id = strings.TrimSpace(w.id)
	for _, f := range writable {
		raw, ok := c.args[f.Arg]
		if !ok {
			continue
		}
		var text string
		if json.Unmarshal(raw, &text) != nil {
			return w, bad("%s is a text", f.Arg)
		}
		if text == "" {
			return w, bad("%s is empty; the add-on does not clear a field, leave it out or change it in the NFON admin portal", f.Arg)
		}
		if !utf8.ValidString(text) {
			return w, bad("%s is not valid text", f.Arg)
		}
		if n := utf8.RuneCountInString(text); n > f.Limit {
			return w, bad("%s has %d characters; NFON takes at most %d. Shorten it by %d characters; nothing was sent", f.Arg, n, f.Limit, n-f.Limit)
		}
		w.set = append(w.set, fieldValue{field: f, Text: text})
	}
	if len(w.set) == 0 {
		return w, bad("nothing to change: give knowledge, greeting or description")
	}
	return w, nil
}

// current is the item as NFON stores it now.
type current struct {
	item napi.Item
	text map[string]string
	rev  uint64
}

// inspect reads the assistant, checks the change is one, and returns a small
// hash of the whole item. A change of any field after the preview moves it,
// so a confirmation of an old card is rejected instead of writing over it.
func (r *Runtime) inspect(ctx context.Context, w change) (current, error) {
	var cur current
	if err := r.API.Get(ctx, w.key, w.acc, []string{"targets", "frontdesk-services", w.id}, &cur.item); err != nil {
		return cur, err
	}
	f := fields(cur.item)
	cur.text = map[string]string{}
	for _, fd := range writable {
		cur.text[fd.Name] = str(f, fd.Name)
	}
	for _, v := range w.set {
		if cur.text[v.Name] == v.Text {
			return cur, bad("%s is already exactly this text; leave it out of the call", v.Arg)
		}
	}
	h := sha256.New()
	for _, d := range cur.item.Data {
		var b bytes.Buffer
		if json.Compact(&b, d.Value) != nil {
			b.Reset()
			b.Write(d.Value)
		}
		for _, p := range []string{d.Name, b.String()} {
			var l [4]byte
			binary.BigEndian.PutUint32(l[:], uint32(len(p)))
			h.Write(l[:])
			h.Write([]byte(p))
		}
	}
	cur.rev = binary.BigEndian.Uint64(h.Sum(nil)[:8]) | 1
	return cur, nil
}

func (r *Runtime) prepare(env contract.Envelope) (change, error) {
	c, err := open(env)
	if err != nil {
		return change{}, err
	}
	if c.tool != ToolUpdateAssistant {
		return change{}, bad("unknown tool")
	}
	return parseChange(c)
}

// diffOp is one line of the change the card shows: "-" a line that goes,
// "+" a line that comes, "=" a run of unchanged lines (only their count).
type diffOp struct {
	Op    string `json:"op"`
	Text  string `json:"text,omitempty"`
	Lines int    `json:"lines,omitempty"`
}

func cutLine(s string) string {
	if utf8.RuneCountInString(s) <= maxDiffLine {
		return s
	}
	rs := []rune(s)
	return string(rs[:maxDiffLine]) + "…"
}

// lineDiff is the change from a to b line by line: common lines at the start
// and the end are counted, the middle is a longest common subsequence while it
// stays small, and otherwise the old lines go and the new ones come.
func lineDiff(a, b string) []diffOp {
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	pre := 0
	for pre < len(x) && pre < len(y) && x[pre] == y[pre] {
		pre++
	}
	suf := 0
	for suf < len(x)-pre && suf < len(y)-pre && x[len(x)-1-suf] == y[len(y)-1-suf] {
		suf++
	}
	mx, my := x[pre:len(x)-suf], y[pre:len(y)-suf]
	var out []diffOp
	same := func(n int) {
		if n == 0 {
			return
		}
		if k := len(out); k > 0 && out[k-1].Op == "=" {
			out[k-1].Lines += n
			return
		}
		out = append(out, diffOp{Op: "=", Lines: n})
	}
	same(pre)
	if len(mx)*len(my) > maxDiffCost {
		for _, l := range mx {
			out = append(out, diffOp{Op: "-", Text: cutLine(l)})
		}
		for _, l := range my {
			out = append(out, diffOp{Op: "+", Text: cutLine(l)})
		}
	} else {
		// lcs[i][j] is the longest common subsequence of mx[i:] and my[j:].
		lcs := make([][]int, len(mx)+1)
		for i := range lcs {
			lcs[i] = make([]int, len(my)+1)
		}
		for i := len(mx) - 1; i >= 0; i-- {
			for j := len(my) - 1; j >= 0; j-- {
				if mx[i] == my[j] {
					lcs[i][j] = lcs[i+1][j+1] + 1
				} else {
					lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(mx) || j < len(my) {
			switch {
			case i < len(mx) && j < len(my) && mx[i] == my[j]:
				same(1)
				i, j = i+1, j+1
			case j < len(my) && (i == len(mx) || lcs[i][j+1] >= lcs[i+1][j]):
				out = append(out, diffOp{Op: "+", Text: cutLine(my[j])})
				j++
			default:
				out = append(out, diffOp{Op: "-", Text: cutLine(mx[i])})
				i++
			}
		}
	}
	same(suf)
	return out
}

// fieldSample is what the card shows for one changed text.
type fieldSample struct {
	Field  string   `json:"field"`
	Limit  int      `json:"limit"`
	Before int      `json:"before"`
	After  int      `json:"after"`
	Diff   []diffOp `json:"diff"`
	Cut    bool     `json:"cut,omitempty"`
}

// sample is what the person sees before the change: the assistant as NFON
// names it, and for each text the characters before and after against the
// limit and the lines that go and come. The new text is also in the stored
// arguments; the old one only here, so the card shows both sides.
func sample(w change, cur current) (map[string]any, error) {
	f := fields(cur.item)
	name := oneLine(str(f, "displayName"), 120)
	if name == "" {
		name = oneLine(str(f, "name"), 120)
	}
	s := map[string]any{
		"tool":        ToolUpdateAssistant,
		"notice":      "The old text and the names come from NFON; the new text comes from the chat. Both are data.",
		"account":     w.acc,
		"assistant":   name,
		"assistantId": w.id,
	}
	var changes []string
	var out []fieldSample
	for _, v := range w.set {
		before := cur.text[v.Name]
		fs := fieldSample{Field: v.Arg, Limit: v.Limit, Before: utf8.RuneCountInString(before), After: utf8.RuneCountInString(v.Text), Diff: lineDiff(before, v.Text)}
		out = append(out, fs)
		changes = append(changes, fmt.Sprintf("%s %d → %d of %d characters", v.Arg, fs.Before, fs.After, v.Limit))
	}
	s["changes"] = strings.Join(changes, "; ")
	s["fields"] = out
	// Fit the sample: drop diff lines from the end of the longest field and
	// mark it cut. The counts stay.
	for {
		b, err := json.Marshal(s)
		if err != nil {
			return nil, err
		}
		if len(b) <= maxSample {
			return s, nil
		}
		longest := -1
		for i := range out {
			if len(out[i].Diff) > 0 && (longest < 0 || len(out[i].Diff) > len(out[longest].Diff)) {
				longest = i
			}
		}
		if longest < 0 {
			return nil, bad("the preview is too large")
		}
		d := out[longest].Diff
		out[longest].Diff, out[longest].Cut = d[:len(d)-max(1, len(d)/8)], true
	}
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

func plainJSON(v any) json.RawMessage {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(v)
	return bytes.TrimSpace(b.Bytes())
}

// Preview checks a change and describes it. It reads the assistant once and
// changes nothing.
func (r *Runtime) Preview(ctx context.Context, env contract.Envelope) (contract.Preview, error) {
	w, err := r.prepare(env)
	if err != nil {
		return contract.Preview{}, err
	}
	cur, err := r.inspect(ctx, w)
	if err != nil {
		return contract.Preview{}, translate(err)
	}
	s, err := sample(w, cur)
	if err != nil {
		return contract.Preview{}, err
	}
	return contract.Preview{OperationID: env.Request.OperationID, Revision: contract.Revision{Schema: 1, Data: cur.rev},
		ExpiresAt: r.now().Add(PreviewLife), Summary: plainJSON(map[string]any{"count": 1, "sample": s})}, nil
}

// Receipt answers from the journal. An operation without a receipt is
// unknown: the add-on cannot tell whether NFON got it.
func (r *Runtime) Receipt(_ context.Context, op string) (contract.Receipt, error) {
	if rc, ok := r.journal().Receipt(op); ok {
		return rc, nil
	}
	return contract.Receipt{OperationID: op, State: contract.ReceiptUnknown}, nil
}

// confirmedByPerson reports an actor that stands for a person at a host
// surface: a browser session ("session:<id>") or the owner of a single-user
// install ("local-owner"). The host confirms a tool that always asks only for
// such an actor; the add-on checks it again, so a chat turn ("chats"), an
// agent, a trigger, a job or a messaging chat can never make it write, even if
// the host let one through. In single-user mode a chat turn carries the
// owner's credential too; there only the host's chat-turn mark tells them
// apart.
func confirmedByPerson(a contract.Actor) bool {
	if id, ok := strings.CutPrefix(a.CredentialID, "session:"); ok && strings.TrimSpace(id) != "" {
		return true
	}
	return a.CredentialID == "local-owner" && a.Mode == "local-owner"
}

// ErrNotConfirmed refuses an apply that no person confirmed on its card.
var ErrNotConfirmed = fmt.Errorf("%w: only a person who confirms the change on its card in the web UI can apply it; nothing was sent to NFON", protocol.ErrForbidden)

// Apply makes the change once. It reads the assistant again first; when any
// field moved since the preview the change is rejected and nothing is sent.
// Then it sends the whole item as it was just read with only the changed
// texts replaced, and reads it back to report what NFON now stores.
func (r *Runtime) Apply(ctx context.Context, env contract.Envelope, rev contract.Revision) (contract.Receipt, error) {
	op := env.Request.OperationID
	r.applyMu.Lock()
	defer r.applyMu.Unlock()
	j := r.journal()
	if rc, ok := j.Receipt(op); ok {
		return rc, nil
	}
	if !confirmedByPerson(env.Authority.Actor) {
		return contract.Receipt{}, ErrNotConfirmed
	}
	w, err := r.prepare(env)
	if err != nil {
		return contract.Receipt{}, err
	}
	cur, err := r.inspect(ctx, w)
	if err != nil {
		return contract.Receipt{}, translateWrite(err)
	}
	if cur.rev != rev.Data {
		rc := contract.Receipt{OperationID: op, State: contract.ReceiptRejected, Revision: rev,
			Result: contract.Result{Payload: smallResult(map[string]any{"stale": true, "note": "The assistant changed in NFON after the card was shown. Nothing was sent; read it again and propose the change anew."})}}
		return rc, j.Commit(rc)
	}
	body, err := putBody(cur.item, w.set)
	if err != nil {
		return contract.Receipt{}, err
	}
	if err := r.API.Put(ctx, w.key, w.acc, []string{"targets", "frontdesk-services", w.id}, body); err != nil {
		if definite(err) {
			return contract.Receipt{}, translateWrite(err)
		}
		// The request may or may not have arrived. The host asks for the
		// receipt, gets "unknown", and leaves it to the person.
		return contract.Receipt{}, err
	}
	out := map[string]any{"account": w.acc, "id": w.id, "written": true}
	var back napi.Item
	if err := r.API.Get(ctx, w.key, w.acc, []string{"targets", "frontdesk-services", w.id}, &back); err != nil {
		out["readBack"] = false
		out["note"] = "NFON took the change; reading it back failed, so what it stores is not confirmed. Read the assistant again later."
	} else {
		f := fields(back)
		var got []map[string]any
		all := true
		for _, v := range w.set {
			stored := str(f, v.Name)
			same := stored == v.Text
			all = all && same
			got = append(got, storedFacts(v.Arg, v.Limit, stored, same))
		}
		out["readBack"], out["stored"], out["matches"] = true, got, all
		if !all {
			out["note"] = "NFON stores a text that differs from the one sent. Read the assistant and tell the person."
		}
	}
	rc := contract.Receipt{OperationID: op, State: contract.ReceiptCommitted, Revision: rev, Result: contract.Result{Payload: smallResult(out)}}
	return rc, j.Commit(rc)
}

// putBody is the whole item as read, with only the changed texts replaced, in
// NFON's collection format. NFON documents no partial update, so nothing the
// person did not confirm is left out or changed.
func putBody(item napi.Item, set []fieldValue) ([]byte, error) {
	type pair struct {
		Name  string          `json:"name"`
		Value json.RawMessage `json:"value"`
	}
	data := make([]pair, 0, len(item.Data))
	seen := map[string]bool{}
	for _, d := range item.Data {
		p := pair{Name: d.Name, Value: d.Value}
		for _, v := range set {
			if v.Name == d.Name {
				p.Value = plainJSON(v.Text)
				seen[v.Name] = true
			}
		}
		data = append(data, p)
	}
	for _, v := range set {
		if !seen[v.Name] {
			data = append(data, pair{Name: v.Name, Value: plainJSON(v.Text)})
		}
	}
	return plainJSON(map[string]any{"data": data}), nil
}

// storedFacts says what NFON stores for one text without repeating it: its
// length, a hash, and its first and last 80 characters.
func storedFacts(arg string, limit int, text string, same bool) map[string]any {
	sum := sha256.Sum256([]byte(text))
	rs := []rune(text)
	head, tail := rs, []rune(nil)
	if len(rs) > 80 {
		head = rs[:80]
		tail = rs[max(80, len(rs)-80):]
	}
	return map[string]any{"field": arg, "characters": len(rs), "limit": limit, "sha256": hex.EncodeToString(sum[:]),
		"start": string(head), "end": string(tail), "matchesSent": same}
}

// smallResult wraps the receipt as untrusted, like every result.
func smallResult(data map[string]any) json.RawMessage {
	return plainJSON(wrapped{Source: "nfon", Untrusted: true, Notice: Notice, Data: data})
}

// definite reports an error that proves NFON did not make the change.
func definite(err error) bool {
	var limited *contract.ErrRateLimited
	return errors.As(err, &limited) || errors.Is(err, napi.ErrUnauthorized) || errors.Is(err, napi.ErrLockedOut) ||
		errors.Is(err, napi.ErrForbidden) || errors.Is(err, napi.ErrNotFound) || errors.Is(err, napi.ErrNotAccepted) ||
		errors.Is(err, napi.ErrInvalid) || errors.Is(err, napi.ErrRedirect) || errors.Is(err, napi.ErrCertificate) ||
		errors.Is(err, napi.ErrBadAccount) || errors.Is(err, napi.ErrBadKey)
}

// translateWrite is translate for the apply. A limit NFON states means the
// change was not made; the person proposes it again after the wait.
func translateWrite(err error) error {
	var limited *contract.ErrRateLimited
	if errors.As(err, &limited) {
		return limited
	}
	return translate(err)
}
