import { useEffect } from 'react'
import { Alert, Button, Descriptions, Modal, Space, Spin, Steps, Typography } from 'antd'
import { useNavigate } from 'react-router'
import { useTranslation } from 'react-i18next'
import { usePrefs } from '../../prefs'
import { appDisplayText } from '../../lib/appDisplayV2'
import { joinList } from '../../lib/joinList'
import StatusTag, { type StatusTone } from '../../components/StatusTag'
import PlatformReviewDetails, { reviewBlocked } from './PlatformReviewDetails'
import OperationSteps, { useLastRunning } from './OperationSteps'
import { useVersionChoice, VersionStepBody } from './PlatformVersionStep'
import { installationPath } from './appsAdminModel'
import RecipientPicker from '../../components/RecipientPicker'
import { useDirectoryOus, usePrincipalNames } from '../../components/useRecipientDirectory'
import type { PlatformLifecycle } from './platformLifecycle'

const TITLE = { install: 'appPlatform.confirmTitle', update: 'appPlatform.confirmUpdateTitle', disable: 'appPlatform.confirmDisableTitle', uninstall: 'appPlatform.confirmUninstallTitle', enable: 'appPlatform.confirmEnableTitle', repair: 'appPlatform.confirmRepairTitle' } as const
const OK = { install: 'appPlatform.confirm', update: 'appPlatform.confirmUpdate', disable: 'appPlatform.confirmDisable', uninstall: 'appPlatform.confirmUninstall', enable: 'appPlatform.confirmEnable', repair: 'appPlatform.confirmRepair' } as const

// The platform accepts at most this many units in one open_to_ous list.
const MAX_AUDIENCE = 128

// Who a new app is opened to: organizational units only, picked from the directory. The platform's own
// ids are bare strings; the picker's values are the `g:<id>` principals, so the two are mapped here.
// Union: choosing a unit opens the app to everything beneath it, and the Default OU covers every unit.
function AudienceOUs({ lifecycle }: { lifecycle: PlatformLifecycle }) {
  const { t } = useTranslation()
  const dir = useDirectoryOus()
  const { selected, groups, busy } = lifecycle
  const defaultId = dir.ous.find(o => o.isDefault)?.id
  const defaultChosen = groups.some(g => g.default && selected.includes(g.id)) || (defaultId !== undefined && selected.includes(String(defaultId)))
  return <>
    <RecipientPicker mode="union" ouOnly allowDefaultOU value={selected.map(id => `g:${id}`)} onChange={values => lifecycle.setSelected(values.map(p => p.slice(2)))} disabled={busy || lifecycle.groupsLoading || !!lifecycle.groupsError} />
    {selected.length > MAX_AUDIENCE && <Alert type="error" showIcon title={t('appPlatform.audienceTooMany', { count: MAX_AUDIENCE })} />}
    {defaultChosen && <Alert type="info" showIcon title={t('appPlatform.defaultOUNote')} />}
    {lifecycle.groupsError && <Alert type="error" title={lifecycle.groupsError} />}
  </>
}

/**
 * The one modal every lifecycle action runs in: Steps for who can use a new app, the review, and the progress of
 * the operation. A flow that is not an install has no first step. It shows no state of its own; everything comes
 * from the lifecycle hook, which keeps the safety rules.
 */
export default function PlatformLifecycleModal({ lifecycle, backTo }: { lifecycle: PlatformLifecycle; backTo?: string }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const { lang } = usePrefs()
  const { target, step, review, intent, busy, expired, progress, progressError, actionError, groups } = lifecycle
  // A unit chosen from the directory may not be on the first page of OUs the review is named from.
  const opened = review?.review.action === 'install' ? review.review.open_to_ous : []
  const openedName = usePrincipalNames(opened.filter(id => !groups.some(g => g.id === id)).map(id => `g:${id}`))
  const reviewGroups = [...groups, ...opened.filter(id => !groups.some(g => g.id === id) && openedName(`g:${id}`) !== `g:${id}`).map(id => ({ id, name: openedName(`g:${id}`) }))]
  const action = lifecycle.action ?? 'install'
  const lastRunning = useLastRunning(progress)
  const choice = useVersionChoice(lifecycle)
  const install = action === 'install'
  // The step before the review: who can use a new app, or which version a switch or an update goes to.
  const lead = install ? 'audience' : lifecycle.withVersion ? 'version' : null
  // The review fetched for a flow that was resumed after a reload has no release; the review is then the only record.
  const release = target?.release
  const copy = release ? appDisplayText(release.app_id, release.display, lang) : null
  const stepItems = [
    ...(lead ? [{ title: t(`appPlatform.step.${lead}`) }] : []),
    { title: t('appPlatform.step.review') },
    { title: t('appPlatform.step.progress') },
  ]
  const stepIndex = step === 'audience' || step === 'version' ? 0 : step === 'review' ? (lead ? 1 : 0) : (lead ? 2 : 1)

  // Keep keyboard focus inside the dialog, and on the review itself when it appears, so a keyboard user lands on
  // what they are confirming.
  useEffect(() => {
    if (!lifecycle.open) return
    const timer = setTimeout(() => {
      const review = document.querySelector<HTMLElement>('.rp-platform-review')
      if (review) review.focus()
      else {
        const dialog = document.querySelector<HTMLElement>('[role="dialog"].rp-platform-review-modal, .rp-platform-review-modal [role="dialog"]')
        if (dialog && !dialog.contains(document.activeElement)) dialog.focus()
      }
    }, 0)
    return () => clearTimeout(timer)
  }, [lifecycle.open, lifecycle.step, lifecycle.review, lifecycle.intent])

  const progressTone: StatusTone = progress?.control_paused ? 'warning'
    : progress?.terminal && ['failed', 'recovery_required'].includes(progress.stage) ? 'error'
    : progress?.stage === 'complete' ? 'success' : 'processing'
  const complete = progress?.stage === 'complete'
  const installationId = progress?.installation_id
  const uninstalled = action === 'uninstall' || progress?.action === 'uninstall'
  const go = (path: string) => { lifecycle.close(); navigate(path) }

  const footer = () => {
    if (step === 'version') return [
      <Button key="cancel" onClick={lifecycle.close}>{t('appPlatform.cancel')}</Button>,
      <Button key="next" type="primary" loading={choice.staging} disabled={!choice.canContinue} onClick={() => void choice.next()}>{t('appPlatform.next')}</Button>,
    ]
    if (step === 'audience') return [
      <Button key="cancel" disabled={busy} onClick={lifecycle.close}>{t('appPlatform.cancel')}</Button>,
      <Button key="next" type="primary" loading={busy} disabled={lifecycle.groupsLoading || !!lifecycle.groupsError || lifecycle.selected.length > MAX_AUDIENCE} onClick={lifecycle.next}>{t('appPlatform.next')}</Button>,
    ]
    if (step === 'review') return [
      <Button key="cancel" disabled={busy} onClick={lifecycle.close}>{t('appPlatform.cancel')}</Button>,
      ...(lead && !intent && review ? [<Button key="back" disabled={busy} onClick={lifecycle.back}>{t('appPlatform.back')}</Button>] : []),
      ...(review || intent ? [<Button key="ok" type="primary" danger={action === 'uninstall'} loading={busy} disabled={!intent && (expired || reviewBlocked(review))} onClick={() => void lifecycle.confirm()}>{intent ? t('appPlatform.retrySame') : t(OK[action])}</Button>] : []),
    ]
    return [
      <Button key="refresh" disabled={busy} onClick={lifecycle.refreshProgress}>{t('appPlatform.refresh')}</Button>,
      // Plain buttons, not links around buttons: antd spaces footer buttons with `.ant-btn + .ant-btn`, which a
      // wrapping link breaks. An uninstall leaves no settings to open.
      ...(complete && installationId && !uninstalled ? [<Button key="settings" onClick={() => go(installationPath(installationId))}>{t('appPlatform.openSettings')}</Button>] : []),
      ...(complete && backTo ? [<Button key="back" onClick={() => go(backTo)}>{t('appStore.backToApps')}</Button>] : []),
      <Button key="done" type="primary" onClick={lifecycle.close}>{t('appPlatform.done')}</Button>,
    ]
  }

  return <Modal className="rp-platform-review-modal" open={lifecycle.open} title={step === 'version' && lifecycle.picker?.mode === 'switch' ? t('appPlatform.switchVersionTitle') : t(TITLE[action])} footer={footer()} mask={{ closable: false }} closable={!busy} keyboard={!busy} onCancel={lifecycle.close} destroyOnHidden>
    <div className="rp-lifecycle-body">
      <Steps size="small" current={stepIndex} items={stepItems} />
      {step === 'version' && lifecycle.picker
        ? <Typography.Text strong>{[lifecycle.picker.subject.name, lifecycle.picker.subject.version].filter(Boolean).join(' · ')}</Typography.Text>
        : copy ? <Typography.Text strong>{copy.name} · {release?.version}</Typography.Text> : intent?.app_id && <Typography.Text strong>{intent.app_id}</Typography.Text>}
      {actionError && <Alert type="error" title={actionError} />}
      {intent && <Alert type="warning" title={t('appPlatform.uncertain')} action={lifecycle.definitive ? <Button disabled={busy} onClick={lifecycle.clearRejected}>{t('appPlatform.reviewAgain')}</Button> : undefined} />}
      {step === 'version' && <VersionStepBody choice={choice} />}
      {step === 'audience' && <Space orientation="vertical" style={{ width: '100%' }}>
        {release && <Descriptions column={1} size="small" items={[
          { key: 'publisher', label: t('appPlatform.publisher'), children: release.publisher_id },
          { key: 'version', label: t('appPlatform.version'), children: release.version },
          { key: 'required', label: t('appPlatform.requiredPermissions'), children: release.required_capabilities?.length ? joinList(release.required_capabilities.map(c => t(`appPlatform.capability.${c}`, { defaultValue: c })), lang) : t('appPlatform.none') },
          { key: 'optional', label: t('appPlatform.optionalPermissions'), children: release.optional_capabilities?.length ? joinList(release.optional_capabilities.map(c => t(`appPlatform.capability.${c}`, { defaultValue: c })), lang) : t('appPlatform.none') },
          { key: 'resources', label: t('appPlatform.resources'), children: release.backend && release.resources ? t('appPlatform.resourceSummary', { platforms: release.platforms?.join(', ') ?? t('appPlatform.none'), memory: release.resources.memory_mib, cpu: release.resources.cpu_millis, pids: release.resources.pids }) : t('appPlatform.frontendOnly') },
        ]} />}
        <Typography.Text strong>{t('appPlatform.audience')}</Typography.Text>
        <AudienceOUs lifecycle={lifecycle} />
      </Space>}
      {step === 'review' && !review && !intent && !actionError && <div style={{ textAlign: 'center' }}><Spin /></div>}
      {step === 'review' && review && !intent && <PlatformReviewDetails review={review} release={release} groups={reviewGroups} expired={expired} />}
      {step === 'progress' && <div className="rp-lifecycle-progress" role="region" aria-label={t('appPlatform.step.progress')} tabIndex={0}>
        <div role="status" aria-live="polite">
          {progressError && <Alert type="error" title={progressError} />}
          {progress && <Space orientation="vertical" size="small" style={{ width: '100%' }}>
            <StatusTag tone={progressTone}>{progress.control_paused ? t('err.app_platform_control_paused') : t(`appPlatform.stage.${progress.stage}`, { defaultValue: progress.stage })}</StatusTag>
            {progress.error_code && !progress.control_paused && <Alert type="error" title={t(`err.${progress.error_code}`, { defaultValue: t('appPlatform.operationNeedsReview') })} />}
          </Space>}
          {!progress && !progressError && <Spin />}
        </div>
        {/* The list sits outside the live region: the status line announces the stage, the list is for looking at. */}
        {progress && <OperationSteps progress={progress} managed={release?.backend} lastRunning={lastRunning} />}
      </div>}
    </div>
  </Modal>
}
