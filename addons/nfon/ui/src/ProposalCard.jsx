/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
// The details of an NFON change that waits for the person, inside the host's
// approval frame: which assistant, and for each text the characters before and
// after against the limit, the lines that go and come, and the whole new text.
// The frame owns Confirm and Cancel; this card only draws. Every text is drawn
// as text: the old one comes from NFON, the new one from the chat.
import { useTranslation } from 'react-i18next'
import { Notice } from '../../../internal/connector-ui/src/controls'
import { ProposalFacts, ProposalFrame, ProposalRow as Row } from '../../../internal/connector-ui/src/addonparts'
import { proposalView } from './proposal'
import './nfon.css'

function Diff({ f, t }) {
  if (f.diff.length === 0) return null
  return (
    <ol className="nf-diff" aria-label={t('approval.changes')} data-testid={`nfon-proposal-diff-${f.field}`}>
      {f.diff.map((d, i) => (d.op === '='
        ? <li key={i} className="nf-diff__same">{t('approval.unchanged', { count: d.lines })}</li>
        : (
          <li key={i} className={d.op === '-' ? 'nf-diff__del' : 'nf-diff__add'}>
            <span className="nf-diff__mark" role="img" aria-label={d.op === '-' ? t('approval.removed') : t('approval.added')}>{d.op === '-' ? '−' : '+'}</span>
            <span className="nf-diff__text">{d.text || ' '}</span>
          </li>
          )))}
    </ol>
  )
}

function FieldChange({ f, t }) {
  const counts = f.before === null
    ? t('approval.countsNew', { after: f.after, limit: f.limit })
    : t('approval.counts', { before: f.before, after: f.after, limit: f.limit })
  return (
    <section className="nf-prop__field" data-testid={`nfon-proposal-${f.field}`}>
      <h4 className="nf-prop__name">{t(`approval.field.${f.field}`)}</h4>
      <p className={f.over ? 'nf-prop__counts nf-prop__counts--over' : 'nf-prop__counts'} data-testid={`nfon-proposal-counts-${f.field}`}>{counts}</p>
      {f.over && <Notice tone="error" role="alert">{t('approval.over', { limit: f.limit })}</Notice>}
      <Diff f={f} t={t} />
      {f.cut && <p className="cn-muted">{t('approval.cut')}</p>}
      <details className="nf-prop__full">
        <summary>{t('approval.fullText')}</summary>
        <pre className="nf-prop__text" data-testid={`nfon-proposal-text-${f.field}`}>{f.text}</pre>
      </details>
    </section>
  )
}

export default function ProposalCard({ tool, effects, arguments: args }) {
  const { t } = useTranslation('nfon')
  const v = proposalView(tool, args, effects?.sample)
  return (
    <ProposalFrame ns="nfon" title={t('approval.title')}>
      <ProposalFacts>
        <Row label={t('approval.assistant')} testId="nfon-proposal-assistant">{v.assistant || v.assistantId || '?'}</Row>
        {v.account && <Row label={t('approval.account')}>{v.account}</Row>}
      </ProposalFacts>
      {v.fields.map((f) => <FieldChange key={f.field} f={f} t={t} />)}
      <Notice tone="warn" role="note" testId="nfon-proposal-callers">{t('approval.callers')}</Notice>
      <p className="cn-muted">{t('approval.sources')}</p>
    </ProposalFrame>
  )
}
