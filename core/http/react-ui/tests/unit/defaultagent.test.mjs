import test from 'node:test'
import assert from 'node:assert/strict'
import { defaultAgent, draftAgent } from '../../src/utils/defaults.js'

const AGENTS = [{ id: 'a1', name: 'Daily' }, { id: 'a2', name: 'Coder' }, { id: 'p1', name: 'Bound', project_id: 'x' }]

test('default agent: read from defaults.json, unset without a usable value', () => {
  assert.equal(defaultAgent({ agent: ' a1 ' }), 'a1')
  for (const d of [undefined, null, {}, { agent: null }, { agent: 3 }]) assert.equal(defaultAgent(d), '')
})

test('default agent: a new chat starts with it until the person picks', () => {
  assert.equal(draftAgent(null, 'a1', AGENTS), 'a1')
  assert.equal(draftAgent('a2', 'a1', AGENTS), 'a2')
  assert.equal(draftAgent('', 'a1', AGENTS), '', 'No agent is a choice')
  assert.equal(draftAgent(null, '', AGENTS), '')
})

test('default agent: kept while the list is read, left out when it is gone or bound to a project', () => {
  assert.equal(draftAgent(null, 'a1', null), 'a1')
  assert.equal(draftAgent(null, 'gone', AGENTS), '')
  assert.equal(draftAgent(null, 'p1', AGENTS), '')
})
