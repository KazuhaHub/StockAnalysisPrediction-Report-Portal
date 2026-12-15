// Experimental app host. The caller supplies an admitted document binding;
// backend calls still require current server authorization. No token is shared.
import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { Alert, Button, Spin } from 'antd'
import { useTranslation } from 'react-i18next'
import { BRIDGE_DEADLINE_MS, createBridgeHost, parseBridgePresentation, type BridgeBinding, type BridgePresentation, type BridgeSurface, type PageActionSnapshot } from '../../lib/bridge-v2'
import './AppFrameV2.css'
import { errText } from '../../api/client'
import { consumeNetworkPlan, planNetworkChange, readNetworkPolicy, type CapabilityPlan } from '../../lib/appNetworkTargetsV2'
import type { NetworkTargetRequest, NetworkTargetsResult } from '../../lib/network-v2'
import { networkTargetsGate, networkTargetsOpen, noteNetworkTargetsApplied, noteNetworkTargetsRefusal } from '../../lib/networkTargetsGate'
import NetworkChangeReview from './NetworkChangeReview'
import { createAppBackendTransport } from '../../lib/appBackendV2'
import { createAppNetworkStreamTransport, createAppNetworkTransport } from '../../lib/appNetworkV2'
import { createAppReportsTransport } from '../../lib/appReportsV2'
import { createAppObjectsTransport } from '../../lib/appObjectsV2'
import { createAppNotificationsTransport } from '../../lib/appNotificationsV2'
import { createAppPrincipalsTransport } from '../../lib/appPrincipalsV2'

// How long the frame waits for its document to arrive and evaluate (the iframe's load event). This is
// delivery, not the bridge: every asset is inlined into the one document, so a large app is a page of
// several megabytes whose download, decode and first evaluation can by themselves take longer than the
// handshake deadline on an ordinary connection. The handshake keeps its own BRIDGE_DEADLINE_MS, which
// the bridge host starts once the document has loaded; this one only bounds a document that never does.
export const APP_DOCUMENT_LOAD_DEADLINE_MS = 60_000

export interface AppFrameV2Props {
  source: string
  title: string
  binding: BridgeBinding
  presentation: BridgePresentation
  capabilities: readonly string[]
  backendAvailable?: boolean
  // The audience this launch serves. It picks the backend endpoint and is told to the app; the same
  // frame serves readers and app administrators.
  surface?: BridgeSurface
  onPageChange?: (snapshot:PageActionSnapshot|null)=>void
  onDraftChange?: (dirty: boolean) => void
  // Only an administrator may answer an app's request for network destinations; for anyone else the
  // bridge says not_permitted without a single request. The caller relaunches the frame when the
  // policy revision has changed.
  canReviewNetwork?: boolean
  onNetworkPolicyChanged?: (policyRevision?: string) => void
  onNavigate?: (path:string,replace:boolean,search:string,bypassDraft:boolean)=>void
  // Viewport height, also used as the initial document loading-cover height.
  height: number
}
function safeSource(source: string, binding: BridgeBinding, surface: BridgeSurface | undefined): boolean {
  if (source.length > 2048 || (!source.startsWith('/app-assets/') && !source.startsWith('/app-documents/')) || /[\\\s?#]/.test(source)) return false
  try {
    const url = new URL(source, window.location.origin)
    const decoded = decodeURIComponent(url.pathname)
    if (source.startsWith('/app-documents/')) {
      // An admin document lives under /app-documents/<installation>/admin/…; a reader's never does.
      const parts = source.split('/')
      const admin = surface === 'admin'
      if (admin) { if (parts[3] !== 'admin') return false; parts.splice(3, 1) }
      if (parts.length < 8 || parts[2] !== binding.installationId || parts[3] !== binding.generation ||
        parts[4] !== binding.policyRevision || parts[5] !== binding.releaseSha256 ||
        !/^[a-f0-9]{64}$/.test(parts[6]) || decoded !== source) return false
    }
    return url.origin === window.location.origin && url.pathname === source && !decoded.includes('//') && !decoded.includes('\\') && !/[\x00-\x20\x7f]/.test(decoded) && !decoded.split('/').some(part => part === '..' || part === '.')
  } catch { return false }
}
export default function AppFrameV2(props: AppFrameV2Props) {
  const { t } = useTranslation()
  if (!safeSource(props.source, props.binding, props.surface) || !parseBridgePresentation(props.presentation, props.surface) || !Number.isInteger(props.height) || props.height < 64 || props.height > 16384) {
    return <Alert type="error" showIcon title={t('apps.v2Failed')} />
  }
  const identity = JSON.stringify([props.source, props.binding.installationId, props.binding.generation, props.binding.policyRevision, props.binding.releaseSha256, [...props.capabilities].sort(), props.backendAvailable === true, props.surface === 'admin'])
  return <FrameDocument key={identity} {...props} />
}
function FrameDocument({ source, title, binding, presentation, capabilities: launched, height, backendAvailable, surface, canReviewNetwork, onNetworkPolicyChanged, onDraftChange, onNavigate, onPageChange }: AppFrameV2Props) {
  const { t } = useTranslation()
  // Only the backend transport is admin-scoped (doc 191): every other transport goes to a reader endpoint
  // gated by the audience, which an app administrator outside the audience would not pass. So the admin
  // surface has no capability here whatever its launch said: nothing is advertised to the app and nothing
  // is wired, and the bridge refuses those requests locally without a single network request.
  const capabilities: readonly string[] = surface === 'admin' ? [] : launched
  const frame = useRef<HTMLIFrameElement>(null)
  const navigationObserver=useRef(onNavigate)
  navigationObserver.current=onNavigate
  const pageObserver=useRef(onPageChange)
  pageObserver.current=onPageChange
  const draftObserver = useRef(onDraftChange)
  draftObserver.current = onDraftChange
  const policyObserver = useRef(onNetworkPolicyChanged)
  policyObserver.current = onNetworkPolicyChanged
  const [review, setReview] = useState<{ plan: CapabilityPlan; busy: boolean; error: string } | null>(null)
  const reviewDone = useRef<((result: NetworkTargetsResult) => void) | null>(null)
  // The dialog is built from the plan the server drew up for these targets, never from their text.
  const askNetworkTargets = useCallback(async (targets: readonly NetworkTargetRequest[], signal: AbortSignal): Promise<NetworkTargetsResult> => {
    const installation = binding.installationId
    // Paced per installation, outside this component and the bridge session, so a reload of the
    // iframe cannot reset it. Every path that touches the server is behind it.
    if (networkTargetsGate(installation) !== 'ok') return { state: 'declined' }
    const release = networkTargetsOpen(installation)
    try {
      const state = await readNetworkPolicy(installation, signal)
      if (!state) { noteNetworkTargetsRefusal(installation); return { state: 'not_permitted' } }
      const plan = await planNetworkChange(installation, state, { add: targets, remove: [] }, signal)
      const result = await new Promise<NetworkTargetsResult>(resolve => {
        const finish = (value: NetworkTargetsResult) => { if (reviewDone.current === finish) reviewDone.current = null; setReview(null); resolve(value) }
        reviewDone.current = finish
        signal.addEventListener('abort', () => { if (reviewDone.current === finish) finish({ state: 'declined' }) }, { once: true })
        setReview({ plan, busy: false, error: '' })
      })
      if (result.state === 'applied') noteNetworkTargetsApplied(installation)
      else noteNetworkTargetsRefusal(installation)
      return result
    } catch (failure) {
      noteNetworkTargetsRefusal(installation)
      throw failure
    } finally {
      release()
    }
  }, [binding.installationId])
  const confirmReview = async () => {
    if (!review || review.busy) return
    const current = review
    // This confirmation belongs to the request that is open now; if that request is gone by the time
    // the consume returns, its result must not answer a newer one.
    const owner = reviewDone.current
    setReview({ ...current, busy: true, error: '' })
    try {
      const done = await consumeNetworkPlan(current.plan)
      if (owner && reviewDone.current === owner) owner({ state: 'applied', policyRevision: done.policyRevision })
      else {
        // The plan was consumed after its request ended (aborted, or the frame reloaded): the
        // policy revision changed all the same, so the page still needs a fresh launch.
        noteNetworkTargetsApplied(binding.installationId)
        policyObserver.current?.(done.policyRevision)
      }
    } catch (failure) {
      if (owner && reviewDone.current === owner) setReview({ plan: current.plan, busy: false, error: errText(failure, t) })
    }
  }
  const session = useRef<ReturnType<typeof createBridgeHost> | null>(null)
  const assetTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const live = useRef(true)
  const epoch = useRef(0)
  const latest = useRef(presentation)
  latest.current = presentation
  const [ready, setReady] = useState(false)
  const readyRef = useRef(false)
  readyRef.current = ready
  const [documentHeight, setDocumentHeight] = useState<number | null>(null)
  const measureTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const [failed, setFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const close = useCallback(() => {
    clearTimeout(assetTimer.current)
    clearTimeout(measureTimer.current)
    epoch.current++
    session.current?.close()
    session.current = null
    draftObserver.current?.(false)
    pageObserver.current?.(null)
  }, [])
  const fail = useCallback(() => {
    if (!live.current) return
    close()
    setReady(false)
    setDocumentHeight(null)
    setFailed(true)
  }, [close])
  function loaded() {
    close()
    setReady(false)
    setDocumentHeight(null)
    if (!frame.current?.contentWindow) { fail(); return }
    const generation = epoch.current
    try { session.current = createBridgeHost({
      localWindow: window,
      frameWindow: frame.current.contentWindow,
      binding,
      presentation: latest.current,
      capabilities,
      surface,
      onBackendRequest: backendAvailable ? createAppBackendTransport(binding, surface) : undefined,
      onNetworkRequest: capabilities.includes('network.http') ? createAppNetworkTransport(binding) : undefined,
      onNetworkTargetsRequest: capabilities.includes('network.http') && canReviewNetwork ? askNetworkTargets : undefined,
      onNetworkTargetsApplied: revision => { if (live.current && epoch.current === generation) policyObserver.current?.(revision) },
      onNetworkStreamRequest: capabilities.includes('network.stream') ? (() => {
        const streamTransport = createAppNetworkStreamTransport(binding)
        return async (request, signal, emit) => { await streamTransport(request, signal, emit) }
      })() : undefined,
      onReportRequest: capabilities.includes('reports.read') ? createAppReportsTransport(binding) : undefined,
      onObjectRequest: capabilities.includes('storage.files') ? createAppObjectsTransport(binding) : undefined,
      onNotificationRequest: capabilities.includes('notifications.publish') ? createAppNotificationsTransport(binding) : undefined,
      onPrincipalRequest: capabilities.includes('principals.read') ? createAppPrincipalsTransport(binding) : undefined,
      onNavigate: (path,replace,search,bypassDraft)=>{if(live.current&&epoch.current===generation)navigationObserver.current?.(path,replace,search,bypassDraft)},
      onPageChange: value=>{if(live.current&&epoch.current===generation)pageObserver.current?.(value)},
      onDraftChange: value => { if (live.current && epoch.current === generation) draftObserver.current?.(value) },
      onReady: () => { if (live.current && epoch.current === generation) {
        setReady(true)
        if (latest.current.layout === 'document') measureTimer.current = setTimeout(fail, BRIDGE_DEADLINE_MS)
      } },
      onDocumentHeight: value => { if (live.current && epoch.current === generation) {
        clearTimeout(measureTimer.current)
        setDocumentHeight(Math.max(64, value))
      } },
      onFailure: () => { if (live.current && epoch.current === generation) fail() },
    }) } catch { fail() }
  }
  useLayoutEffect(() => {
    live.current = true
    return () => { live.current = false; close() }
  }, [close])
  useLayoutEffect(() => {
    assetTimer.current = setTimeout(fail, APP_DOCUMENT_LOAD_DEADLINE_MS)
    return () => clearTimeout(assetTimer.current)
  }, [attempt, fail])
  useLayoutEffect(() => {
    if (session.current && !session.current.updatePresentation(presentation)) fail()
  }, [presentation, fail])
  const layout = presentation.layout
  useLayoutEffect(() => {
    setDocumentHeight(null)
    if (readyRef.current && layout === 'document') measureTimer.current = setTimeout(fail, BRIDGE_DEADLINE_MS)
    return () => clearTimeout(measureTimer.current)
    // The initial ready transition starts its own deadline above.
  }, [layout, fail])
  const visible = ready && (layout === 'viewport' || documentHeight !== null)
  if (failed) return <Alert type="error" showIcon title={t('apps.v2Failed')} action={<Button className="rp-safe-primary" type="primary" onClick={() => { close(); setReady(false); setFailed(false); setAttempt(value => value + 1) }}>{t('apps.v2Retry')}</Button>} />
  return <>
  <div className="portal-app-frame-v2" aria-busy={!visible} style={{ height: layout === 'document' ? documentHeight ?? height : height, background: presentation.theme.colorBgLayout, color: presentation.theme.colorText, colorScheme: presentation.theme.dark ? 'dark' : 'light' }}>
    <iframe key={attempt} ref={frame} src={source} title={title} sandbox="allow-scripts" referrerPolicy="no-referrer" onLoad={loaded} aria-hidden={visible ? undefined : true} tabIndex={visible ? 0 : -1} style={{ visibility: visible ? 'visible' : 'hidden', border: 0, background: presentation.theme.colorBgLayout, colorScheme: presentation.theme.dark ? 'dark' : 'light' }} />
    {!visible && <div className="portal-app-frame-v2-cover" role="status"><Spin aria-hidden="true" /><span>{t('apps.v2Loading')}</span></div>}
  </div>
  <NetworkChangeReview appName={title} plan={review?.plan ?? null} busy={review?.busy ?? false} error={review?.error ?? ''} onConfirm={() => void confirmReview()} onCancel={() => reviewDone.current?.({ state: 'declined' })} />
  </>
}
