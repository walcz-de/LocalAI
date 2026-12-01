// What the proposal card of an NFON change shows, from the plain data the host
// hands it. No React, so a node test drives it. The old text and the names
// come from NFON (the sample of the add-on's preview); the new text is the one
// stored in the arguments of the call, which is what will be sent. Everything
// is drawn as text.

// The texts the write tool may change, in the order the card shows them, with
// their limits in characters (the add-on's tools.KnowledgeLimit,
// DescriptionLimit and GreetingLimit).
export const FIELDS = ['knowledge', 'greeting', 'description']
export const LIMITS = { knowledge: 10000, greeting: 2000, description: 2000 }

const str = (v) => (typeof v === 'string' ? v : '')
const count = (v) => (Number.isInteger(v) && v >= 0 ? v : null)

// Characters as the add-on counts them: code points, not UTF-16 units.
export const chars = (s) => [...str(s)].length

// One line of the change: '-' goes, '+' comes, '=' a run of unchanged lines.
function diffOf(list) {
  return (Array.isArray(list) ? list : []).flatMap((d) => {
    if (!d || typeof d !== 'object') return []
    if (d.op === '=' && count(d.lines)) return [{ op: '=', lines: d.lines }]
    // An empty line comes without text (the add-on omits an empty field).
    if ((d.op === '-' || d.op === '+') && (d.text === undefined || typeof d.text === 'string')) return [{ op: d.op, text: d.text || '' }]
    return []
  })
}

// The facts of one proposal. A field shows only when the arguments change it;
// the counts of the sample win, and the arguments fill in what it lacks.
export function proposalView(tool, args, sample) {
  const a = args && typeof args === 'object' ? args : {}
  const s = sample && typeof sample === 'object' ? sample : {}
  const fromSample = {}
  for (const f of Array.isArray(s.fields) ? s.fields : []) {
    if (f && FIELDS.includes(f.field)) fromSample[f.field] = f
  }
  const fields = FIELDS.filter((name) => typeof a[name] === 'string').map((name) => {
    const f = fromSample[name] || {}
    const after = count(f.after) ?? chars(a[name])
    const limit = LIMITS[name]
    const before = count(f.before)
    return {
      field: name,
      limit,
      before,
      after,
      delta: before === null ? null : after - before,
      over: after > limit,
      diff: diffOf(f.diff),
      cut: f.cut === true,
      text: a[name],
    }
  })
  return {
    tool: str(tool),
    assistant: str(s.assistant),
    assistantId: str(s.assistantId) || str(a.id),
    account: str(s.account) || str(a.account),
    fields,
  }
}
