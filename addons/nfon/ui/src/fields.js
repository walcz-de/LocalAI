// Helpers of the NFON page. No React, so a node test drives them.

// The K-Account (also S- or C-Account) as napi.ParseAccount reads it: a letter
// K, S or C and 2 to 15 capital letters or digits, upper-cased first.
export const ACCOUNT_PATTERN = /^[KSC][A-Z0-9]{2,15}$/

// The account as the connection lists it: trimmed and upper-cased.
export const normalizeAccount = (text) => String(text || '').trim().toUpperCase()

// What is wrong with the account, as a key of the page's words, or ''. An
// empty field is no problem on an untouched form: extraValid asks for one.
export function accountIssue(text) {
  const a = normalizeAccount(text)
  if (a === '') return ''
  return ACCOUNT_PATTERN.test(a) ? '' : 'accountShape'
}

// The longest credential the host keeps (contract.MaxCredentialBytes).
export const MAX_KEY_BYTES = 16 << 10

// A character napi.ParseKey refuses: a control character, a space, a quote or
// a backslash. The key id also has no colon, since the colon ends it.
const badChar = (text, extra = '') => [...text].some((c) => c.codePointAt(0) <= 0x20 || c.codePointAt(0) === 0x7f || `"\\${extra}`.includes(c))

// What is wrong with the two key fields, as a key of the page's words, or ''.
// Both empty is no problem: on an edit it keeps the saved key, and a new
// connection cannot be saved without a key anyway.
export function keyIssue(form) {
  const id = String(form.key_id || '').trim()
  const secret = String(form.key_secret || '').trim()
  if (id === '' && secret === '') return ''
  if (id === '' || secret === '') return 'keyHalf'
  if (badChar(id, ':')) return 'keyIdShape'
  if (badChar(secret)) return 'secretShape'
  if (new TextEncoder().encode(`${id}:${secret}`).length > MAX_KEY_BYTES) return 'keyLong'
  return ''
}

// The secret the fields make, KeyID:Secret, or '' when not typed or not right.
// The add-on reads it with napi.ParseKey.
export function tokenOf(form) {
  if (keyIssue(form)) return ''
  const id = String(form.key_id || '').trim()
  const secret = String(form.key_secret || '').trim()
  return id && secret ? `${id}:${secret}` : ''
}

// The name a new connection gets from its account.
export function defaultName(account) {
  const a = normalizeAccount(account)
  return a ? `NFON: ${a}` : ''
}

// The name after the account changed: an empty name, or one this page made
// from the earlier account, follows the new one. A name the person typed stays.
export function followName(name, oldAccount, newAccount) {
  const current = String(name || '')
  if (current !== '' && current !== defaultName(oldAccount)) return current
  return defaultName(newAccount)
}

// The write modes this page offers. "auto" (Allow all) is not one of them:
// the write tool always waits for the person's confirmation on its card, so it
// would promise what it cannot do, and no change to an assistant may run
// without that confirmation.
export const WRITE_MODES = ['off', 'propose']

// The mode a new connection starts with: the strictest one that still lets a
// confirmed change through. Each change waits for the person.
export const DEFAULT_WRITE_MODE = 'propose'

// The mode of a saved connection as this page shows it. A connection saved
// before the add-on could write has none, which the host reads as off; one
// that says auto shows, and saves, as propose.
export function writeModeOf(mode) {
  if (mode === 'propose' || mode === 'auto') return 'propose'
  return 'off'
}

// The fields this page adds to a binding: its form values, the request body
// they make, and whether they allow saving. One connection holds one account.
// The key fields always start empty: the saved key is never shown, and typing
// both replaces it.
export const extraForm = (c) => ({
  account_text: (c.resources || [])[0] || '',
  key_id: '',
  key_secret: '',
  write_mode: c.id ? writeModeOf(c.write_mode) : DEFAULT_WRITE_MODE,
})
export const extraBody = (form) => {
  const a = normalizeAccount(form.account_text)
  return { resources: a ? [a] : [], write_mode: WRITE_MODES.includes(form.write_mode) ? form.write_mode : 'off' }
}
export const extraValid = (form) => normalizeAccount(form.account_text) !== '' && !accountIssue(form.account_text) && !keyIssue(form)
