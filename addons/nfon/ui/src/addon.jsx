/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useState } from 'react'
import { RouteProvider } from 'react-router-dom'
import { registerLocales } from '../../../internal/host-compat/src/i18n.js'
import ConnectorPage from '../../../internal/connector-ui/src/ConnectorPage'
import { connectorsApi } from '../../../internal/connector-ui/src/api'
import { Field, TextInput } from '../../../internal/connector-ui/src/controls'
import { WriteModeChip, WriteModeField } from '../../../internal/connector-ui/src/addonparts'
import en from './i18n/nfon.en.json'
import it from './i18n/nfon.it.json'
import es from './i18n/nfon.es.json'
import de from './i18n/nfon.de.json'
import fr from './i18n/nfon.fr.json'
import zh from './i18n/nfon.zh-CN.json'
import id from './i18n/nfon.id.json'
import ko from './i18n/nfon.ko.json'
import tr from './i18n/nfon.tr.json'
import pt from './i18n/nfon.pt-BR.json'
import bn from './i18n/nfon.bn.json'
import { accountIssue, extraBody, extraForm, extraValid, followName, keyIssue, normalizeAccount, tokenOf, WRITE_MODES, writeModeOf } from './fields'
import ProposalCard from './ProposalCard'
import './nfon.css'

// The words of the page, in every language of the web UI; a key a language lacks reads in English.
registerLocales({ nfon: { en, it, es, de, fr, 'zh-CN': zh, id, ko, tr, 'pt-BR': pt, bn } })

// The API key, in its two parts: the key ID and the secret. They are typed
// only to replace the saved key; the page joins them as KeyID:Secret.
function NfonKey({ form, setForm, t }) {
  const problem = keyIssue(form)
  const idProblem = problem === 'keyIdShape' || (problem === 'keyHalf' && !String(form.key_id || '').trim())
  const secretProblem = problem && !idProblem
  return (
    <>
      <Field label={t('keyId')} hint={t('keyIdHelp')} error={idProblem ? t(problem) : undefined}>
        {(p) => (
          <TextInput {...p} mono autoComplete="off" spellCheck={false} data-testid="nfon-key-id" value={form.key_id || ''} required={!form.id}
            placeholder={form.id ? t('tokenSaved') : ''}
            onChange={(e) => setForm({ ...form, key_id: e.target.value })} />
        )}
      </Field>
      <Field label={t('secret')} hint={t('secretHelp')} error={secretProblem ? t(problem) : undefined}>
        {(p) => (
          <TextInput {...p} mono type="password" autoComplete="new-password" data-testid="nfon-secret" value={form.key_secret || ''} required={!form.id}
            placeholder={form.id ? t('tokenSaved') : ''}
            onChange={(e) => setForm({ ...form, key_secret: e.target.value })} />
        )}
      </Field>
    </>
  )
}

// The K-Account of this connection, and whether the agent may propose
// changes. The host refuses any other account before the add-on is called.
// The write mode offers read only and "asks first"; a change always waits for
// the person's confirmation on its card, whatever is chosen here.
function NfonFields({ form, setForm, t }) {
  const issue = accountIssue(form.account_text)
  const change = (text) => setForm({ ...form, account_text: text, name: followName(form.name, form.account_text, text) })
  return (
    <>
      <Field label={t('account')} hint={t('accountHelp')} error={issue ? t(issue) : undefined}>
        {(p) => (
          <TextInput {...p} mono autoComplete="off" spellCheck={false} data-testid="nfon-account" value={form.account_text || ''}
            placeholder="KABCD" required onChange={(e) => change(e.target.value)}
            onBlur={() => setForm({ ...form, account_text: normalizeAccount(form.account_text) })} />
        )}
      </Field>
      <WriteModeField ns="nfon" form={form} setForm={setForm} t={t} modes={WRITE_MODES} modeOf={writeModeOf} />
    </>
  )
}

// What the connection does not do, always shown; and where the key comes
// from, open while there is no connection yet.
function Help({ t }) {
  const [open, setOpen] = useState(null)
  useEffect(() => {
    let live = true
    connectorsApi.list().then((r) => { if (live && open === null) setOpen(!(r.connectors || []).some((c) => c.kind === 'nfon')) }).catch(() => {})
    return () => { live = false }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- runs once; the person's own toggle wins afterwards
  }, [])
  return (
    <div className="nf-help">
      <p className="cn-muted" data-testid="nfon-limits">{t('limits')}</p>
      <details className="cn-help" data-testid="nfon-setup" open={open === true} onToggle={(e) => setOpen(e.currentTarget.open)}>
        <summary>{t('setup.title')}</summary>
        <ol>
          <li>{t('setup.step1')}</li>
          <li>{t('setup.step2')}</li>
          <li>{t('setup.step3')}</li>
          <li>{t('setup.step4')}</li>
        </ol>
        <p className="cn-muted" data-testid="nfon-lockout">{t('setup.lockout')}</p>
      </details>
    </div>
  )
}

function RowInfo({ c, t }) {
  const accounts = c.resources || []
  return (
    <>
      <span className="cn-muted" data-testid="nfon-row-account">{accounts.length === 0 ? t('noAccount') : t('accountOf', { account: accounts[0] })}</span>
      <span><WriteModeChip ns="nfon" mode={writeModeOf(c.write_mode)} t={t} /></span>
    </>
  )
}

// No testExtra: the host's Test only checks that the key is written as
// KeyID:Secret (the add-on's "me" sends nothing). A check that asked NFON
// would count a wrong key as a failed login there.
export function createNfon() {
  function Component({ page, path, search }) {
    if (page !== 'nfon') return null
    return (
      <RouteProvider value={{ page, path: path || '', search: search || '' }}>
        <ConnectorPage kind="nfon" ns="nfon" testId="nfon-page" TokenFields={NfonKey} tokenOf={tokenOf} messaging={false}
          ExtraFields={NfonFields} extraBody={extraBody} extraForm={extraForm} extraValid={extraValid}
          Help={Help} RowInfo={RowInfo} />
      </RouteProvider>
    )
  }
  return { Component, components: { ProposalCard }, chatActions: [], dispose() {} }
}
