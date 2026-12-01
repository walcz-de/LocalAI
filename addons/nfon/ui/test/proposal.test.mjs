import test from 'node:test'
import assert from 'node:assert/strict'
import { chars, FIELDS, LIMITS, proposalView } from '../src/proposal.js'
import en from '../src/i18n/nfon.en.json' with { type: 'json' }
import de from '../src/i18n/nfon.de.json' with { type: 'json' }
import manifest from '../../manifest.json' with { type: 'json' }

// A sample as the add-on's preview makes it (internal/tools/write.go sample).
const SAMPLE = {
  tool: 'update-frontdesk-assistant', account: 'KTEST', assistant: 'Nia Apotheke', assistantId: '8',
  changes: 'knowledge 40 → 52 of 10000 characters',
  fields: [{ field: 'knowledge', limit: 10000, before: 40, after: 52, diff: [{ op: '=', lines: 3 }, { op: '-', text: 'Mo–Fr 8–18' }, { op: '+', text: 'Mo–Fr 8–18:30' }, { op: '+', text: 'Sa 9–13' }] }],
}

test('nfon proposal: the card shows the assistant, before and after with the counts, and the lines that change', () => {
  const v = proposalView('update-frontdesk-assistant', { id: '8', knowledge: 'x'.repeat(52) }, SAMPLE)
  assert.equal(v.assistant, 'Nia Apotheke')
  assert.equal(v.account, 'KTEST')
  assert.equal(v.fields.length, 1)
  const f = v.fields[0]
  assert.equal(f.field, 'knowledge')
  assert.equal(f.before, 40)
  assert.equal(f.after, 52)
  assert.equal(f.delta, 12)
  assert.equal(f.limit, 10000)
  assert.equal(f.over, false)
  assert.deepEqual(f.diff.map((d) => d.op), ['=', '-', '+', '+'])
  assert.equal(f.diff[1].text, 'Mo–Fr 8–18')
  assert.equal(f.text, 'x'.repeat(52), 'the whole new text is the one stored in the arguments')
})

test('nfon proposal: a text over its limit is marked, counted in characters, not bytes', () => {
  assert.equal(chars('ää'), 2)
  assert.equal(chars('😀'), 1)
  const v = proposalView('update-frontdesk-assistant', { id: '8', description: 'ä'.repeat(2001), greeting: 'Hallo' }, {})
  const d = v.fields.find((f) => f.field === 'description')
  assert.equal(d.after, 2001)
  assert.equal(d.over, true)
  assert.equal(d.before, null, 'without a sample the old count is unknown, not zero')
  // Counter-check: exactly at the limit is fine.
  assert.equal(proposalView('x', { description: 'ä'.repeat(2000) }, {}).fields[0].over, false)
  assert.deepEqual(v.fields.map((f) => f.field), ['greeting', 'description'], 'the card keeps a fixed order')
})

test('nfon proposal: only texts in the arguments show, and odd sample data is dropped', () => {
  const v = proposalView('x', { greeting: 'Hi', voice: 'x', name: 'y' }, { fields: [{ field: 'knowledge', after: 5 }, { field: 'greeting', after: 'many', diff: [{ op: '!', text: 'x' }, { op: '+', text: 3 }, { op: '+', text: 'Hi' }, null] }] })
  assert.deepEqual(v.fields.map((f) => f.field), ['greeting'])
  assert.equal(v.fields[0].after, 2, 'a count that is not a number falls back to the text')
  assert.deepEqual(v.fields[0].diff, [{ op: '+', text: 'Hi' }])
  assert.deepEqual(proposalView('x', null, null).fields, [])
  // An empty line that goes or comes has no text in the sample; it is still a line.
  const blank = proposalView('x', { greeting: 'a' }, { fields: [{ field: 'greeting', diff: [{ op: '-' }, { op: '+', text: 'a' }] }] })
  assert.deepEqual(blank.fields[0].diff, [{ op: '-', text: '' }, { op: '+', text: 'a' }])
})

test('nfon proposal: the limits are the ones of the manifest and every field and line has words', () => {
  const d = manifest.capabilities.toolDefinitions.find((x) => x.name === 'update-frontdesk-assistant')
  assert.equal(d.kind, 'write')
  assert.equal(d.approval, 'always')
  assert.notEqual(d.approvalOverridable, true)
  for (const f of FIELDS) assert.equal(d.inputSchema.properties[f].maxLength, LIMITS[f], f)
  assert.ok(manifest.capabilities.ui.renderers.some((r) => r.kind === 'approval-card' && r.tool === d.name && r.component === 'ProposalCard'))
  for (const lang of [en, de]) {
    for (const f of FIELDS) assert.ok(lang.approval.field[f], f)
    for (const k of ['title', 'assistant', 'account', 'counts', 'countsNew', 'over', 'changes', 'unchanged_one', 'unchanged_other', 'removed', 'added', 'cut', 'fullText', 'callers', 'sources']) assert.ok(lang.approval[k], k)
  }
  assert.match(en.approval.counts, /\{\{before\}\} → \{\{after\}\} of \{\{limit\}\}/)
  assert.match(en.approval.callers, /nothing is written to NFON before you confirm/)
})
