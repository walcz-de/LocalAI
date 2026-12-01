import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { ACCOUNT_PATTERN, accountIssue, DEFAULT_WRITE_MODE, defaultName, extraBody, extraForm, extraValid, followName, keyIssue, MAX_KEY_BYTES, normalizeAccount, tokenOf, WRITE_MODES, writeModeOf } from '../src/fields.js'
import { canSave, connectorPayload, emptyConnector } from '../../../internal/connector-ui/src/connector.js'
import en from '../src/i18n/nfon.en.json' with { type: 'json' }
import de from '../src/i18n/nfon.de.json' with { type: 'json' }

const KEY_ID = '0f2c8a4e-1b3d-4e5f-9a8b-7c6d5e4f3a2b'
const SECRET = 'SECRET-do-not-leak-0123456789abcdef'

test('nfon: the account pattern is the one of napi.ParseAccount', () => {
  // The Go client reads the account with ^[KSC][A-Z0-9]{2,15}$; a drift here
  // would let the page save an account the add-on refuses on every call.
  const go = readFileSync(new URL('../../internal/napi/client.go', import.meta.url), 'utf8')
  const m = go.match(/accountRe = regexp\.MustCompile\(`([^`]+)`\)/)
  assert.ok(m, 'accountRe not found in client.go')
  assert.equal(ACCOUNT_PATTERN.source, m[1])
})

test('nfon: a K-Account is accepted, upper-cased, and a wrong shape is refused', () => {
  assert.equal(accountIssue('KFBFC'), '')
  assert.equal(accountIssue('kfbfc'), '', 'lower case is upper-cased first')
  assert.equal(normalizeAccount(' kfbfc '), 'KFBFC')
  assert.equal(accountIssue('S12'), '')
  assert.equal(accountIssue('C' + 'A'.repeat(15)), '')
  assert.equal(accountIssue(''), '', 'an untouched field is no error; extraValid asks for one')
  for (const bad of ['K1', 'XABCD', 'KAB CD', 'KAB-CD', 'K' + 'A'.repeat(16), 'KÄBCD', '1ABCD']) {
    assert.equal(accountIssue(bad), 'accountShape', bad)
  }
})

test('nfon: Key ID and Secret make KeyID:Secret, and a key id with a colon or a space is refused', () => {
  assert.equal(tokenOf({ key_id: KEY_ID, key_secret: SECRET }), `${KEY_ID}:${SECRET}`)
  assert.equal(tokenOf({ key_id: ` ${KEY_ID} `, key_secret: ` ${SECRET}\n` }), `${KEY_ID}:${SECRET}`, 'pasted space around is dropped')
  assert.equal(tokenOf({ key_id: KEY_ID, key_secret: 'a:b' }), `${KEY_ID}:a:b`, 'the secret may hold a colon: the first one ends the id')
  assert.equal(keyIssue({ key_id: 'ab:cd', key_secret: SECRET }), 'keyIdShape')
  assert.equal(keyIssue({ key_id: 'ab cd', key_secret: SECRET }), 'keyIdShape')
  assert.equal(keyIssue({ key_id: 'ab\tcd', key_secret: SECRET }), 'keyIdShape')
  assert.equal(keyIssue({ key_id: 'ab"cd', key_secret: SECRET }), 'keyIdShape')
  assert.equal(keyIssue({ key_id: KEY_ID, key_secret: 'se cret' }), 'secretShape')
  assert.equal(keyIssue({ key_id: KEY_ID, key_secret: 'se\\cret' }), 'secretShape')
  assert.equal(keyIssue({ key_id: KEY_ID, key_secret: 'x'.repeat(MAX_KEY_BYTES) }), 'keyLong')
  for (const form of [{ key_id: 'ab:cd', key_secret: SECRET }, { key_id: KEY_ID, key_secret: 'se cret' }]) {
    assert.equal(tokenOf(form), '', 'a refused key makes no token')
  }
})

test('nfon: one half of the key is refused; nothing typed on an edit keeps the saved key', () => {
  assert.equal(keyIssue({ key_id: KEY_ID }), 'keyHalf')
  assert.equal(keyIssue({ key_secret: SECRET }), 'keyHalf')
  assert.equal(tokenOf({ key_id: KEY_ID }), '')
  assert.equal(extraValid({ account_text: 'KABCD', key_id: KEY_ID }), false, 'half a key never saves silently over the old one')
  // An edit with both fields empty sends no token, so the host keeps the saved one.
  const saved = { id: 'b1', name: 'NFON: KABCD', resources: ['KABCD'] }
  const form = { ...emptyConnector(), ...saved, token: '', ...extraForm(saved) }
  assert.equal(form.key_id, '')
  assert.equal(form.key_secret, '')
  assert.equal(keyIssue(form), '')
  assert.equal(extraValid(form), true)
  const body = connectorPayload(form, 'nfon', tokenOf(form), { enabled: false, accept_any: false, ...extraBody(form) })
  assert.equal('token' in body, false)
  assert.deepEqual(body.resources, ['KABCD'])
  assert.equal(body.write_mode, 'off', 'a connection saved before 0.1.4 stays read only until the person changes it')
  assert.equal(canSave(form, false, false, null, true), true, 'an edit saves without a typed key')
  // Counter-check: a new connection without a key cannot be saved.
  assert.equal(canSave({ ...form, id: '' }, false, false, null, true), false)
})

test('nfon: the request carries the token and one account, never the key fields; a saved one reads back', () => {
  const form = { ...emptyConnector(), name: 'Front desk', ...extraForm({}), account_text: 'kfbfc', key_id: KEY_ID, key_secret: SECRET }
  assert.equal(extraValid(form), true)
  const body = connectorPayload(form, 'nfon', tokenOf(form), { enabled: false, accept_any: false, ...extraBody(form) })
  assert.equal(body.kind, 'nfon')
  assert.equal(body.token, `${KEY_ID}:${SECRET}`)
  assert.deepEqual(body.resources, ['KFBFC'])
  assert.equal(body.enabled, false)
  assert.equal('key_id' in body || 'key_secret' in body || 'account_text' in body, false)
  assert.equal(canSave(form, false, Boolean(tokenOf(form)), null, true), true)
  // Round trip: the saved binding gives the form back, with empty key fields.
  const back = extraForm({ id: 'b1', resources: body.resources, write_mode: body.write_mode })
  assert.deepEqual(back, { account_text: 'KFBFC', key_id: '', key_secret: '', write_mode: 'propose' })
  assert.deepEqual(extraBody(back), { resources: ['KFBFC'], write_mode: 'propose' })
  assert.deepEqual(extraForm({}), { account_text: '', key_id: '', key_secret: '', write_mode: 'propose' })
  assert.deepEqual(extraBody({ account_text: '  ' }), { resources: [], write_mode: 'off' })
  assert.equal(extraValid({ account_text: '' }), false)
  assert.equal(extraValid({ account_text: 'XABCD' }), false)
})

test('nfon: the name follows the account until the person types one', () => {
  assert.equal(defaultName('kabcd'), 'NFON: KABCD')
  assert.equal(defaultName(''), '')
  assert.equal(followName('', '', 'KABCD'), 'NFON: KABCD')
  assert.equal(followName('NFON: KABCD', 'KABCD', 'KXYZ1'), 'NFON: KXYZ1')
  assert.equal(followName('Reception', 'KABCD', 'KXYZ1'), 'Reception')
})

test('nfon: every word the page asks for exists, in English and in German', () => {
  const keys = ['title', 'intro', 'limits', 'new', 'edit', 'token', 'tokenHelp', 'tokenSaved', 'keyId', 'keyIdHelp', 'keyIdShape', 'secret', 'secretHelp', 'secretShape', 'keyHalf', 'keyLong', 'account', 'accountHelp', 'accountShape', 'test', 'testOk', 'save', 'cancel', 'empty', 'noAccount', 'accountOf', 'confirmDelete', 'setup']
  for (const key of keys) {
    assert.ok(en[key], `en ${key}`)
    assert.ok(de[key], `de ${key}`)
  }
  for (const key of ['title', 'step1', 'step2', 'step3', 'step4', 'lockout']) assert.ok(en.setup[key] && de.setup[key], key)
  // The help says what the person must know before saving.
  assert.match(en.limits, /a run without you never changes anything/)
  assert.match(en.limits, /one request per second/)
  assert.match(en.setup.lockout, /15 minutes/)
  assert.match(de.setup.lockout, /15 Minuten/)
  assert.match(en.testOk, /NFON was not asked/)
  assert.notEqual(de.intro, en.intro, 'German is translated, not a copy of English')
})

test('nfon: a new connection asks first, and no mode lets a change run without the card', () => {
  // The operator's rule: the strictest mode that still lets a confirmed change through, never an automatic one.
  assert.equal(DEFAULT_WRITE_MODE, 'propose')
  assert.equal(extraForm({}).write_mode, 'propose')
  assert.deepEqual(WRITE_MODES, ['off', 'propose'])
  assert.equal(WRITE_MODES.includes('auto'), false, 'Allow all is not offered')
  // A saved auto (set elsewhere) shows and saves as propose; nothing ever sends auto.
  assert.equal(writeModeOf('auto'), 'propose')
  assert.equal(extraBody({ account_text: 'KABCD', write_mode: 'auto' }).write_mode, 'off')
  assert.equal(extraBody({ ...extraForm({ id: 'b1', resources: ['KABCD'], write_mode: 'auto' }) }).write_mode, 'propose')
  // Counter-check: off stays off, and an unknown or missing mode on a saved connection is off.
  assert.equal(writeModeOf('off'), 'off')
  assert.equal(writeModeOf(undefined), 'off')
  assert.equal(writeModeOf('everything'), 'off')
  assert.equal(extraForm({ id: 'b1', resources: ['KABCD'] }).write_mode, 'off')
  for (const m of WRITE_MODES) {
    assert.ok(en.writeMode[m] && de.writeMode[m] && en.writeMode.line[m] && en.writeMode.note[m] && en.writeMode.row[m], m)
  }
  assert.equal(de.writeMode.propose, 'Fragt Sie zuerst')
  assert.match(en.writeMode.note.propose, /no setting that skips/)
  assert.match(en.limits, /waits for your confirmation/)
})
