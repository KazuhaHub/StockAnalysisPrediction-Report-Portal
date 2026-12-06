import { useEffect, useState } from 'react'
import { Button, Input, Modal, Space, Typography } from 'antd'
import { useTranslation } from 'react-i18next'
import { api } from '../api/client'
import type { StepUpPolicy } from '../api/types'
import SSOIcon from './SSOIcon'
import { LoadingPlaceholder } from './LoadGate'

// resumeKey remembers which action was interrupted by a trip to the identity provider, so the page
// can finish it on the way back instead of asking the user to find the button again. sessionStorage,
// not a URL: it is scoped to this tab, dies with it, and the round-trip stays free of anything that
// looks like a token to a proxy log.
const resumeKey = 'rp_stepup_resume'

/**
 * Read and clear the pending action, if this load is the far side of a step-up round-trip. With `only`, an
 * action other than that one is left in place: several cards on one page each look for their own, and one
 * must not swallow another's.
 */
export function takeStepUpResume(only?: string): string | null {
  try {
    const v = sessionStorage.getItem(resumeKey)
    if (v && (only === undefined || v === only)) sessionStorage.removeItem(resumeKey)
    return only !== undefined && v !== only ? null : v
  } catch {
    return null // private mode / storage disabled: the action is simply not resumed
  }
}

// ProofModal collects the re-proved factor for one action. A typed value lives in this component's
// state and dies with it: nothing is cached for "next time", because a cached proof is exactly the
// stolen session the step-up exists to stop.
//
// What it offers is decided by the SERVER (/api/account/stepup/policy), not by what the account
// happens to have. Under force-SSO the portal has stopped accepting a password at the front door,
// so the password box is not drawn here either — and the dialog says why rather than silently
// bouncing the user to a provider they did not ask for.
export default function ProofModal({
  open,
  totpEnabled,
  resume,
  onCancel,
  onSubmit,
}: {
  open: boolean
  totpEnabled: boolean
  resume?: string
  onCancel: () => void
  onSubmit: (proof: string) => void | Promise<void>
}) {
  const { t } = useTranslation()
  const [proof, setProof] = useState('')
  const [policy, setPolicy] = useState<StepUpPolicy | null>(null)
  // Same handoff as the login page's provider buttons: window.location changes nothing here until
  // the browser leaves, so without this the button reads as dead for the whole wait.
  const [leavingTo, setLeavingTo] = useState('')

  useEffect(() => {
    if (!open) return
    api
      .get<StepUpPolicy>('/api/account/stepup/policy')
      // A policy we cannot read must not hide the password box: failing closed here would strand
      // an account whose only way through is the one we just refused to draw.
      .then(setPolicy)
      .catch(() => setPolicy({ password: true, sso: false }))
  }, [open])

  // Back from the provider restores this page from the bfcache with its state intact, spinner and
  // all. Same guard as the login page's.
  useEffect(() => {
    const onShow = () => setLeavingTo('')
    window.addEventListener('pageshow', onShow)
    return () => window.removeEventListener('pageshow', onShow)
  }, [])

  const close = () => {
    setProof('')
    setLeavingTo('')
    onCancel()
  }

  // A full page navigation, deliberately: the round-trip is the browser's, not fetch's.
  const goToProvider = (kind: string, slug: string) => {
    setLeavingTo(slug)
    try {
      if (resume) sessionStorage.setItem(resumeKey, resume)
    } catch {
      /* storage disabled — the trip still works, it just will not resume itself */
    }
    // The query comes back too: a page that keeps its section in the address returns to that section.
    const next = encodeURIComponent(window.location.pathname + window.location.search)
    window.location.href = `/api/auth/${kind}/${slug}/start?purpose=step_up&next=${next}`
  }

  const password = policy?.password ?? true

  return (
    <Modal
      open={open}
      title={t('account.confirmTitle')}
      okText={t('account.confirmOk')}
      okButtonProps={{ disabled: !proof.trim() }}
      onCancel={close}
      onOk={async () => {
        const v = proof.trim()
        setProof('')
        await onSubmit(v)
      }}
      // With no password channel there is nothing for the OK button to submit: the only way on is
      // the provider button below, and an enabled-looking confirm would be a dead end.
      footer={password ? undefined : null}
      destroyOnHidden
    >
      {policy == null ? (
        // The default `password: true` below is a sensible fallback for a policy we could not
        // read, but drawn straight away it also hides the SSO buttons — so an account whose only
        // way through is a provider is shown a password box and nothing else, until the answer
        // lands. A moment's spinner says the same thing without deciding it.
        <LoadingPlaceholder />
      ) : (
      <>
      <Typography.Paragraph type="secondary">
        {!password
          ? t('account.confirmSSOOnly')
          : totpEnabled
            ? t('account.confirmWithCode')
            : t('account.confirmWithPassword')}
      </Typography.Paragraph>
      {password &&
        (totpEnabled ? (
          <Input
            value={proof}
            onChange={(e) => setProof(e.target.value)}
            placeholder={t('account.totpCodePlaceholder')}
            autoComplete="one-time-code"
            inputMode="numeric"
          />
        ) : (
          <Input.Password
            value={proof}
            onChange={(e) => setProof(e.target.value)}
            autoComplete="current-password"
          />
        ))}
      {policy?.sso && (policy.providers ?? []).length > 0 && (
        <div style={{ marginTop: password ? 14 : 0 }}>
          {password && (
            <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 6 }}>
              {t('account.confirmOrSSO')}
            </Typography.Text>
          )}
          {/* The admin-configured icon, the same one the login page draws. A hard-coded glyph here
              would make one provider look like two different things depending on the screen. */}
          <Space wrap>
            {(policy.providers ?? []).map((p) => (
              <Button
                key={p.slug}
                loading={leavingTo === p.slug}
                disabled={!!leavingTo && leavingTo !== p.slug}
                onClick={() => goToProvider(p.kind, p.slug)}
              >
                <Space size={8}>
                  <SSOIcon icon={p.icon} />
                  {t('account.confirmViaSSO', { name: p.name })}
                </Space>
              </Button>
            ))}
          </Space>
        </div>
      )}
      </>
      )}
    </Modal>
  )
}
