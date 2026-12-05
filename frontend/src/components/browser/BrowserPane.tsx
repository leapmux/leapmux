import type { Component } from 'solid-js'
import type { BrowserAgentDirectory } from './BrowserBindMenu'
import type { BrowserHandoffRequest } from './BrowserControlBanner'
import type { PaneRect } from './browserGeometry'
import type { BrowserInputQueue } from './browserInput'
import type { SendPickResult } from './browserPick'
import type { PickSend } from './BrowserPickPopover'
import type { BrowserFrameDelivery, BrowserStreamHandle, BrowserViewSize } from './browserStream'
import type { BrowserAction } from './BrowserToolbar'
import type { BrowserViewportGeometry } from './BrowserViewport'
import type { BrowserApprovalDecision, BrowserDevServer, BrowserDialog as BrowserDialogState, BrowserDownload, BrowserFileChooser, BrowserPage, BrowserPick, BrowserRecording, BrowserRect, BrowserSelectPopup as BrowserSelectPopupState } from '~/generated/proto/leapmux/v1/browser_pb'
import type { Tab } from '~/stores/tab.types'
import { createEffect, createMemo, createSignal, on, onCleanup, onMount, Show, untrack } from 'solid-js'
import { workerBrowser } from '~/api/workerRpc'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { BROWSER_VIEWPORT_MAX_DEVICE_SCALE_FACTOR, BROWSER_VIEWPORT_MAX_SIZE_PX, BROWSER_VIEWPORT_MIN_SIZE_PX } from '~/generated/contracts/browser-viewport'
import { BrowserController, BrowserReadField, BrowserRecordOperation, BrowserSessionStatus, BrowserWindowOperation } from '~/generated/proto/leapmux/v1/browser_pb'
import { copyTextToClipboard } from '~/lib/clipboard'
import { randomUUID } from '~/lib/idGenerator'
import { createLogger } from '~/lib/logger'
import { browserStore } from '~/stores/browser.store'
import { registerBrowserPane } from '~/stores/focusedBrowserPane.store'
import { workerBrowserInfoStore } from '~/stores/workerBrowserInfo.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { BrowserActivityPanel } from './BrowserActivityPanel'
import { BrowserApprovalBanner } from './BrowserApprovalBanner'
import { BrowserBindMenu, browserBindSuggestions, servingAgent } from './BrowserBindMenu'
import { browserActorLabel, BrowserControlBanner } from './BrowserControlBanner'
import { BrowserDialog } from './BrowserDialog'
import { BrowserDownloadsMenu } from './BrowserDownloadsMenu'
import { BrowserFileChooserDialog } from './BrowserFileChooserDialog'
import { pageToPane } from './browserGeometry'
import { createBrowserInputQueue } from './browserInput'
import * as styles from './BrowserPane.css'
import { formatPickMessage, pickAttachments, sendPick } from './browserPick'
import { BrowserPickPopover } from './BrowserPickPopover'
import { BrowserRecordingPlayer } from './BrowserRecordingPlayer'
import { BrowserSelectPopup, popoverAnchorForPageRect } from './BrowserSelectPopup'
import { BrowserStartPage } from './BrowserStartPage'
import { BrowserStatusView } from './BrowserStatusView'
import { openBrowserStream } from './browserStream'
import { BrowserToolbar } from './BrowserToolbar'
import { BrowserViewport } from './BrowserViewport'

const log = createLogger('BrowserPane')

/** The page viewport's limits, in CSS px, as `BrowserViewport` states them. */

/** How long Fit to pane waits for a resize to settle before it sizes the page. */
const FIT_DEBOUNCE_MS = 300

/** Why nothing in an archived workspace's Browser tab can act. */
const ARCHIVED_REASON = 'This workspace is archived. Unarchive it to use this browser.'

/** Why the start page opens nothing while an agent controls the tab. */
const AGENT_CONTROLS_REASON = 'An agent controls this browser. Take control to open a page.'

/** The page that a Browser tab opens with, where the pane shows the start page. */
const BLANK_PAGE_URL = 'about:blank'

export interface BrowserPaneProps {
  tabId: string
  /** The Worker that runs the tab's browser; empty while the tab has none yet. */
  workerId: string
  /** The Worker that carries the browser's network traffic. */
  networkWorkerId: string
  /** The agent or terminal tab that opened this tab; `''` for the user. */
  ownerTabId: string
  /** The agent bound to this tab; `''` for none. */
  boundAgentId: string
  /**
   * The tab is on screen: the active tab of its tile, in the active workspace
   * (`isTabOnScreen`). The pane holds a stream only then.
   */
  onScreen: boolean
  /** The workspace is archived: nothing in the tab acts. */
  archived: boolean
  /** The agent or terminal tab of an id, for the banner's name. */
  resolveTab: (tabId: string) => Tab | undefined
  /** The agents that may receive the tab's picks, which the shell knows. */
  agents: BrowserAgentDirectory
  /** Select the receiving agent after Send delivers a pick. */
  onShowAgent: (agentId: string) => void
  /**
   * Open a page URL of the tab in the system's browser (`openInSystemBrowser`).
   * The Desktop app supplies it; the web client does not, and the toolbar then
   * hides the item.
   */
  onOpenInSystemBrowser?: ((page: Pick<BrowserPage, 'url' | 'loopbackAddress'>) => void) | undefined
}

/** The host of a page URL, for a dialog's title; empty when it has none. */
function hostOf(url: string | undefined): string {
  if (!url)
    return ''
  try {
    return new URL(url).host
  }
  catch {
    return ''
  }
}

/** Two dialogs that state the same thing, so the modal keeps its typed answer across states. */
function sameDialog(a: BrowserDialogState | undefined, b: BrowserDialogState | undefined): boolean {
  return a === b || (a !== undefined && b !== undefined
    && a.kind === b.kind && a.message === b.message && a.defaultPrompt === b.defaultPrompt)
}

/** A pick that the popover shows, and the page that it was made on. */
interface OpenPick {
  pick: BrowserPick
  /** The page's URL when the pick arrived; a different one is a navigation. */
  pageUrl: string
}

/**
 * A Browser tab's pane: the toolbar, the control banner, and the live page,
 * with the views that replace the page while it starts, stops, or cannot run,
 * and the start page of `about:blank`.
 *
 * It holds the tab's `WatchBrowser` stream only while the tab is on screen,
 * and closes it when the tab is hidden or unmounted, so a hidden pane costs no
 * screencast, no bandwidth and no decoded bitmap. Its input queue lives as
 * long as the stream, so a batch never outlives the viewer that sent it.
 *
 * The element picker (`SetBrowserPicker`) takes control for the user when an
 * agent controls, and the Worker gives it back after the pick. Each pick that
 * the stream reports opens `BrowserPickPopover` at the element; sending it
 * binds the tab to the chosen agent and puts the pick in that agent's input
 * queue.
 *
 * Above the control banner, each approval that waits for the user shows with
 * its answers, outside the page area. The toolbar opens the activity drawer,
 * starts and stops a recording, and saves a download. The recording player
 * replaces the live page until it closes, and the pane closes it when the tab
 * leaves the screen.
 */
export const BrowserPane: Component<BrowserPaneProps> = (props) => {
  const state = () => browserStore.state(props.tabId)
  const controller = () => state()?.controller ?? BrowserController.UNSPECIFIED
  const userControls = () => controller() === BrowserController.USER && !props.archived
  const activePage = () => {
    const current = state()
    return current?.pages.find(page => page.pageId === current.activePageId)
  }

  // Bumped to open the stream again: Check again, Start again, Reload session.
  const [streamGeneration, setStreamGeneration] = createSignal(0)
  const reopenStream = () => setStreamGeneration(n => n + 1)
  const [controlBusy, setControlBusy] = createSignal(false)
  const [fitToPane, setFitToPane] = createSignal(true)
  const [pickerBusy, setPickerBusy] = createSignal(false)
  const [openPick, setOpenPick] = createSignal<OpenPick>()
  // The dev servers that the Worker reported last: the start page lists
  // them, and the To: menu suggests the agent that serves the page's port.
  const [devServers, setDevServers] = createSignal<{ workerId: string, servers: readonly BrowserDevServer[] }>()
  let devServersRead = 0
  const networkWorkerId = createMemo(() => props.networkWorkerId)
  const [activityOpen, setActivityOpen] = createSignal(false)
  const [recordBusy, setRecordBusy] = createSignal(false)
  const [windowBusy, setWindowBusy] = createSignal(false)
  // The recording that the player plays; undefined while the live page shows.
  const [playing, setPlaying] = createSignal<BrowserRecording>()
  // The tab's downloads, as the Worker listed them last.
  const [downloads, setDownloads] = createSignal<readonly BrowserDownload[]>([])

  const [view, setView] = createSignal<BrowserViewSize>({ width: 0, height: 0, devicePixelRatio: 1 })
  let stream: BrowserStreamHandle | undefined
  let input: BrowserInputQueue | undefined
  let drawFrame: ((delivery: BrowserFrameDelivery) => void) | undefined
  let readGeometry: (() => BrowserViewportGeometry) | undefined
  let takeControlButton: HTMLButtonElement | undefined
  // The newest live frame that arrived while the player showed. The pane
  // neither decodes nor acknowledges it, so the Worker sends no more than two
  // such frames, and the player and the live page never both hold decoded
  // bitmaps. The pane draws it when the player closes; acknowledging it then
  // lets the frames flow again.
  let heldFrame: BrowserFrameDelivery | undefined
  let root!: HTMLDivElement
  // The input id of the last send of the open pick, kept while its note and
  // its agent stay the same; see `SendPickRequest.inputId`.
  let sendAttempt: { pick: BrowserPick, agentId: string, note: string, inputId: string } | undefined

  // The shell's props read the tab's metadata, which a new page URL or a
  // binding replaces with equal values. The memos pass on a real change only,
  // so the stream below reopens for a new Worker, tab, or visibility, and not
  // for a navigation: a reopened stream restarts the screencast.
  const stableWorkerId = createMemo(() => props.workerId)
  const stableTabId = createMemo(() => props.tabId)
  const onScreen = createMemo(() => props.onScreen)

  createEffect(() => {
    streamGeneration()
    const workerId = stableWorkerId()
    const tabId = stableTabId()
    if (!onScreen() || !workerId)
      return
    const queue = createBrowserInputQueue(batch => workerBrowser.sendBrowserInput(workerId, { tabId, ...batch }))
    const handle = openBrowserStream(workerId, tabId, untrack(view), {
      onFrame: (delivery) => {
        if (untrack(playing))
          heldFrame = delivery
        else
          showLiveFrame(delivery)
      },
      onPick: showPick,
      onReconnected: () => queue.streamReconnected(),
    })
    stream = handle
    input = queue
    onCleanup(() => {
      heldFrame = undefined
      handle.close()
      queue.dispose()
      if (stream === handle)
        stream = undefined
      if (input === queue)
        input = undefined
    })
  })

  /** Hand a live frame to the viewport, or acknowledge it at once while no viewport draws. */
  function showLiveFrame(delivery: BrowserFrameDelivery) {
    if (drawFrame)
      drawFrame(delivery)
    else
      delivery.acknowledge()
  }

  // The player closed: the live frame that waited is drawn now, which
  // acknowledges it, and the frames flow again.
  createEffect(on(playing, (current, previous) => {
    if (current || !previous)
      return
    const frame = heldFrame
    heldFrame = undefined
    if (frame)
      showLiveFrame(frame)
  }, { defer: true }))

  // A hidden pane holds no stream, so it plays nothing either.
  createEffect(() => {
    if (!onScreen())
      setPlaying(undefined)
  })

  /** Play a recording over the live page; the activity drawer closes, since it would cover the player's bar. */
  const playRecording = (recording: BrowserRecording) => {
    setActivityOpen(false)
    setPlaying(recording)
  }

  // --- Downloads ---

  // The newest listing asked for; an older answer that arrives later is
  // dropped.
  let downloadsRead = 0
  const readDownloads = () => {
    const workerId = props.workerId
    if (!workerId)
      return
    const read = ++downloadsRead
    void workerBrowser.inspectBrowser(workerId, {
      target: { tabId: props.tabId },
      query: { case: 'downloads', value: {} },
    })
      .then((response) => {
        if (read === downloadsRead && response.result.case === 'downloads')
          setDownloads(response.result.value.downloads)
      })
      .catch(err => log.debug('the downloads did not answer; the menu keeps the last list', { err }))
  }

  // The state's downloads_seq grows with each change of the tab's downloads,
  // so the pane lists them when it changes; 0 means that the tab had none. A
  // hidden pane receives no state, so it reads none, and lists them again
  // when it shows.
  const downloadsSeq = createMemo(() => onScreen()
    ? state()?.downloadsSeq
    : undefined)
  createEffect(on(downloadsSeq, (seq) => {
    if (seq !== undefined && seq > 0n)
      untrack(readDownloads)
  }))

  // --- Recording, approvals, and the hand-off ---

  // The network Worker that the status message reports offline, by the name
  // that this client knows; the Worker states it by id.
  const networkWorkerName = () => {
    const id = state()?.unreachableNetworkWorkerId
    return id
      ? workerInfoStore.getName(id) || id
      : undefined
  }

  const recording = () => (state()?.recordingId ?? '') !== ''
  // A recording can stop whatever the browser's status, since it holds the
  // session; one starts only on a ready browser.
  const recordEnabled = () => !props.archived
    && props.workerId !== ''
    && !recordBusy()
    && (recording() || state()?.status === BrowserSessionStatus.READY)

  /** Record: start a recording, or stop the one in progress. A user may do either while an agent controls. */
  const toggleRecording = () => {
    if (!recordEnabled())
      return
    const stopping = recording()
    setRecordBusy(true)
    void workerBrowser.actOnBrowser(props.workerId, {
      target: { tabId: props.tabId },
      action: {
        case: 'record',
        value: {
          operation: stopping
            ? BrowserRecordOperation.STOP
            : BrowserRecordOperation.START,
        },
      },
    })
      .catch(err => showWarnToast(stopping
        ? 'Cannot stop the recording'
        : 'Cannot start recording', err))
      .finally(() => setRecordBusy(false))
  }

  // --- The window on the Worker's display ---

  const windowShown = () => state()?.windowShown === true
  // A ready browser shows its window. A shown window can hide whatever the
  // browser's status, so the user can always hide it.
  const windowEnabled = () => !props.archived
    && props.workerId !== ''
    && !windowBusy()
    && (windowShown() || state()?.status === BrowserSessionStatus.READY)

  /** Open in window: show the active page's window, or hide it. A user may do either while an agent controls. */
  const toggleWindow = () => {
    if (!windowEnabled())
      return
    const hiding = windowShown()
    setWindowBusy(true)
    void workerBrowser.actOnBrowser(props.workerId, {
      target: { tabId: props.tabId },
      action: {
        case: 'window',
        value: {
          operation: hiding
            ? BrowserWindowOperation.HIDE
            : BrowserWindowOperation.SHOW,
        },
      },
    })
      .catch(err => showWarnToast(hiding
        ? 'Cannot hide the window'
        : 'Cannot open the window', err))
      .finally(() => setWindowBusy(false))
  }

  /** The name of an agent or terminal tab, for the approvals, the hand-off, and the log. */
  const nameOfTab = (tabId: string) => tabId
    ? browserActorLabel(props.resolveTab(tabId))
    : undefined

  const answerApproval = async (approvalId: string, decision: BrowserApprovalDecision): Promise<void> => {
    await workerBrowser.answerBrowserApproval(props.workerId, { tabId: props.tabId, approvalId, decision })
  }

  const handoff = (): BrowserHandoffRequest | undefined => {
    const current = state()?.handoff
    return current
      ? {
          agentName: nameOfTab(current.agentId),
          message: current.message,
        }
      : undefined
  }

  /** Run an action on the tab, and warn when it fails. The promise rejects with the failure, after the warning. */
  const runAction = (action: BrowserAction): Promise<void> =>
    workerBrowser.actOnBrowser(props.workerId, {
      target: { tabId: props.tabId },
      action,
    }).then(() => undefined, (err: unknown) => {
      showWarnToast('The browser did not do that', err)
      throw err
    })

  /** Run an action whose failure the warning reports in full. */
  const act = (action: BrowserAction) => {
    runAction(action).catch(() => {})
  }

  /** A toolbar action. A fixed viewport size ends Fit to pane. */
  const actFromToolbar = (action: BrowserAction) => {
    if (action.case === 'viewport')
      setFitToPane(false)
    act(action)
  }

  const canFit = createMemo(() => fitToPane() && onScreen() && userControls()
    && browserStore.connection(props.tabId) === 'open'
    && state()?.status === BrowserSessionStatus.READY)
  const fitViewport = createMemo(() => {
    const { width, height, devicePixelRatio } = view()
    if (!(width > 0 && height > 0))
      return undefined
    return {
      width: Math.round(Math.min(Math.max(width, BROWSER_VIEWPORT_MIN_SIZE_PX), BROWSER_VIEWPORT_MAX_SIZE_PX)),
      height: Math.round(Math.min(Math.max(height, BROWSER_VIEWPORT_MIN_SIZE_PX), BROWSER_VIEWPORT_MAX_SIZE_PX)),
      deviceScaleFactor: Number.isFinite(devicePixelRatio)
        ? Math.min(Math.max(devicePixelRatio, 1), BROWSER_VIEWPORT_MAX_DEVICE_SCALE_FACTOR)
        : 1,
    }
  }, undefined, {
    equals: (a, b) => a?.width === b?.width && a?.height === b?.height && a?.deviceScaleFactor === b?.deviceScaleFactor,
  })

  createEffect(on([
    canFit,
    fitViewport,
    stableWorkerId,
    stableTabId,
  ], ([eligible, viewport, workerId, tabId], previous) => {
    if (!eligible || !viewport || !workerId)
      return
    // The state can become ready after the first measurement. Fit as soon as
    // both are available, then debounce resizes of the same live pane.
    const resizing = previous?.[0] && previous[1] && previous[2] === workerId && previous[3] === tabId
    const timer = setTimeout(() => {
      if (!canFit() || fitViewport() !== viewport || stableWorkerId() !== workerId || stableTabId() !== tabId)
        return
      const current = state()?.viewport
      if (current?.width === viewport.width && current.height === viewport.height
        && (current.deviceScaleFactor || 1) === viewport.deviceScaleFactor) {
        return
      }
      act({ case: 'viewport', value: viewport })
    }, resizing ? FIT_DEBOUNCE_MS : 0)
    onCleanup(() => clearTimeout(timer))
  }))

  const onViewSize = (next: BrowserViewSize) => {
    setView(next)
    stream?.resize(next)
  }

  const setControl = (next: BrowserController) => {
    setControlBusy(true)
    void workerBrowser.setBrowserControl(props.workerId, { tabId: props.tabId, controller: next })
      .catch(err => showWarnToast(next === BrowserController.USER
        ? 'Cannot take control of the browser'
        : 'Cannot hand the browser back', err))
      .finally(() => setControlBusy(false))
  }

  /** Allow or forbid raw CDP for the tab. The state that the stream sends shows the result. */
  const setRawCdp = (allowed: boolean) => {
    void workerBrowser.setBrowserRawCdp(props.workerId, { tabId: props.tabId, allowed })
      .catch(err => showWarnToast(allowed
        ? 'Cannot allow raw CDP for this browser'
        : 'Cannot turn off raw CDP for this browser', err))
  }
  const rawCdpEnabled = () => !props.archived && props.workerId !== '' && state() !== undefined

  /** Open the active page in the system's browser, when the shell can. */
  const openInSystemBrowser = () => {
    const open = props.onOpenInSystemBrowser
    const page = activePage()
    if (open && page?.url)
      open({ url: page.url, loopbackAddress: page.loopbackAddress })
  }

  /**
   * Copy the page's selection to the user's clipboard. The read is a round
   * trip, after which a browser may refuse the write for want of a fresh user
   * gesture; the toast's Copy button is that gesture.
   */
  const copySelection = async () => {
    try {
      const response = await workerBrowser.inspectBrowser(props.workerId, {
        target: { tabId: props.tabId },
        query: {
          case: 'read',
          value: { field: BrowserReadField.SELECTION },
        },
      })
      const text = response.result.case === 'read'
        ? response.result.value.value
        : ''
      if (!text || await copyTextToClipboard(text, { announceFailure: false }))
        return
      showInfoToast('The browser refused to copy the selection without a click.', {
        label: 'Copy',
        run: () => void copyTextToClipboard(text),
      })
    }
    catch (err) {
      showWarnToast('Cannot read the selection of the page', err)
    }
  }

  // --- The element picker ---

  const pickerActivationId = () => state()?.pickerActivationId ?? ''
  const pickerActive = () => state()?.pickerActive === true
  // Not disabled while a call is on its way: a focused button that turns
  // disabled hands the focus to the document, and the Esc that should cancel
  // the picker then never reaches the pane. setPicker queues a request that
  // arrives meanwhile.
  const pickerEnabled = () => !props.archived
    && props.workerId !== ''
    && state()?.status === BrowserSessionStatus.READY

  // A request that arrived while another call was on its way. The Worker's
  // state can report the picker on before the reply to the start arrives, so
  // an Esc in between asks to stop while the start still runs; dropping that
  // ask would leave the picker on after an Esc that the pane consumed.
  let wantedPicker: { active: boolean, stopActivationId: string } | undefined
  // What the call on its way asks for.
  let requestedPicker = false

  let ownedPicker: {
    workerId: string
    tabId: string
    activationId: string
    start: Promise<unknown>
    observed: boolean
  } | undefined

  const setPicker = (active: boolean, stopActivationId = pickerActivationId()) => {
    const workerId = props.workerId
    const tabId = props.tabId
    if (!workerId || !onScreen())
      return
    if (pickerBusy()) {
      wantedPicker = { active, stopActivationId }
      return
    }
    const activationId = active
      ? randomUUID()
      : stopActivationId
    if (!activationId)
      return
    requestedPicker = active
    setPickerBusy(true)
    const request = workerBrowser.setBrowserPicker(workerId, { tabId, active, activationId })
    if (active) {
      ownedPicker = {
        workerId,
        tabId,
        activationId,
        start: request,
        observed: false,
      }
    }
    void request.then(() => {
      if (!active && ownedPicker?.activationId === activationId)
        ownedPicker = undefined
    }).catch(err => showWarnToast(active
      ? 'Cannot start selecting an element'
      : 'Cannot stop selecting an element', err)).finally(() => {
      setPickerBusy(false)
      const next = wantedPicker
      wantedPicker = undefined
      if (workerId !== props.workerId || tabId !== props.tabId)
        return
      if (next && (!next.active || !pickerActive()))
        setPicker(next.active, next.stopActivationId)
    })
  }

  /**
   * Select element: start the picker, or stop it while it runs. While a call
   * is on its way, it toggles what the user asked for last, which the
   * Worker's state does not show yet.
   */
  const togglePicker = () => {
    const on = pickerBusy()
      ? wantedPicker?.active ?? requestedPicker
      : pickerActive()
    if (on) {
      setPicker(false, pickerBusy() && requestedPicker
        ? ownedPicker?.activationId
        : pickerActivationId())
    }
    else if (pickerEnabled()) {
      setPicker(true)
    }
  }

  createEffect(() => {
    const active = pickerActivationId()
    if (!ownedPicker)
      return
    if (ownedPicker.activationId === active)
      ownedPicker.observed = true
    else if (ownedPicker.observed)
      ownedPicker = undefined
  })

  // Leaving the screen or disposing the pane releases its own activation.
  // Wait for its start to settle even when the stream never reported it.
  createEffect(on([stableWorkerId, stableTabId, onScreen], ([, , visible]) => {
    if (!visible)
      return
    onCleanup(() => {
      const picker = ownedPicker
      ownedPicker = undefined
      wantedPicker = undefined
      if (!picker)
        return
      const { workerId, tabId, activationId, start } = picker
      const release = () => workerBrowser.setBrowserPicker(workerId, { tabId, active: false, activationId })
      void start.then(release, release)
        .catch(err => showWarnToast('Cannot stop selecting an element', err))
    })
  }))

  // Esc stops the picker while focus is anywhere in the pane. A menu or a
  // dialog inside the pane closes itself on Esc first, one layer per press.
  // Capture, because the page's keyboard sink would send the key to the page.
  let swallowedEscape = false
  const onKeyDownCapture = (e: KeyboardEvent) => {
    if (e.key !== 'Escape' || e.isComposing || !pickerActive())
      return
    if (e.target instanceof Element && e.target.closest('[popover], dialog'))
      return
    e.preventDefault()
    e.stopPropagation()
    swallowedEscape = true
    setPicker(false)
  }
  // The release of that Esc goes nowhere either: the page never saw its press.
  const onKeyUpCapture = (e: KeyboardEvent) => {
    if (e.key !== 'Escape' || !swallowedEscape)
      return
    swallowedEscape = false
    e.stopPropagation()
  }

  onMount(() => {
    root.addEventListener('keydown', onKeyDownCapture, true)
    root.addEventListener('keyup', onKeyUpCapture, true)
    const unregister = registerBrowserPane(root, { toggleElementPicker: togglePicker })
    onCleanup(() => {
      root.removeEventListener('keydown', onKeyDownCapture, true)
      root.removeEventListener('keyup', onKeyUpCapture, true)
      unregister()
    })
  })

  // --- Picks ---

  // A navigation of the pick's page ends the pick: its ref is gone. A page
  // that loads again after it settled navigated too, as a reload does. Each
  // pick watches its page from its own arrival.
  let pickPageSettled = false

  /** A pick from the stream: it replaces any pick that the popover shows. */
  function showPick(pick: BrowserPick) {
    const page = state()?.pages.find(candidate => candidate.pageId === pick.pageId)
    pickPageSettled = false
    setOpenPick({ pick, pageUrl: page?.url ?? pick.url })
  }

  createEffect(() => {
    const open = openPick()
    if (!open) {
      pickPageSettled = false
      return
    }
    const page = state()?.pages.find(candidate => candidate.pageId === open.pick.pageId)
    if (!page || page.url !== open.pageUrl || (page.loading && pickPageSettled)) {
      setOpenPick(undefined)
      return
    }
    if (!page.loading)
      pickPageSettled = true
  })

  /** The element's box in the page area, where the popover points; null while no frame is drawn. */
  const pickAnchor = (box: BrowserRect | undefined): PaneRect | null => {
    const geometry = readGeometry?.()
    return box && geometry?.metrics
      ? pageToPane(box, geometry.drawn, geometry.metrics)
      : null
  }

  /** Ask the Worker for its dev servers, and keep them for the suggestions. */
  const listDevServers = async (workerId: string): Promise<readonly BrowserDevServer[]> => {
    const read = ++devServersRead
    const { servers } = await workerBrowser.listBrowserDevServers(workerId, {})
    if (read === devServersRead && workerId === networkWorkerId())
      setDevServers({ workerId, servers })
    return servers
  }

  /** A To: menu opens: the suggestions read the dev servers, which may have changed. */
  const refreshSuggestions = () => {
    const workerId = networkWorkerId()
    if (props.boundAgentId || !workerId)
      return
    listDevServers(workerId).catch(err => log.debug('the dev servers did not answer; the menu suggests no server owner', { err }))
  }

  // With no binding, the To: menus suggest agents. Nothing goes anywhere
  // until the user chooses one.
  const suggestions = createMemo(() => {
    if (props.boundAgentId)
      return []
    const workerId = networkWorkerId()
    const listed = devServers()
    const agents = props.agents.agents()
    const server = listed && listed.workerId === workerId
      ? servingAgent(listed.servers, activePage()?.url)
      : undefined
    return browserBindSuggestions({
      agents,
      ownerTabId: props.ownerTabId,
      server: agents.some(agent => agent.id === server?.agentId && agent.workerId === workerId)
        ? server
        : undefined,
    })
  })

  /** The toolbar's To: menu binds the tab at once. */
  const bindTo = (agentId: string) => {
    if (agentId === props.boundAgentId)
      return
    void workerBrowser.bindBrowserTab(props.workerId, { tabId: props.tabId, agentId })
      .catch(err => showWarnToast('Cannot send the picks of this browser to that agent', err))
  }

  /**
   * Send the open pick: bind the tab to the chosen agent, then put the pick
   * in that agent's input queue. Rejects when the pick did not reach the
   * queue, and the popover stays open for another try.
   */
  const sendOpenPick = async (pick: BrowserPick, send: PickSend): Promise<void> => {
    let result: SendPickResult
    try {
      const agent = props.agents.agents().find(candidate => candidate.id === send.agentId)
      if (!agent)
        throw new Error('That agent can no longer receive a pick.')
      if (props.boundAgentId !== send.agentId)
        await workerBrowser.bindBrowserTab(props.workerId, { tabId: props.tabId, agentId: send.agentId })
      if (sendAttempt?.pick !== pick || sendAttempt.agentId !== send.agentId || sendAttempt.note !== send.note) {
        sendAttempt = {
          pick,
          agentId: send.agentId,
          note: send.note,
          inputId: randomUUID(),
        }
      }
      result = await sendPick({
        agentId: send.agentId,
        workerId: agent.workerId || props.workerId,
        message: formatPickMessage(pick, send.note),
        attachments: pickAttachments(pick, agent.agentProvider),
        mode: send.mode === 'send'
          ? 'queue'
          : send.mode,
        inputId: sendAttempt.inputId,
      })
    }
    catch (err) {
      showWarnToast('Cannot send the element to the agent', err)
      throw err
    }
    sendAttempt = undefined
    if (openPick()?.pick === pick) {
      setOpenPick(undefined)
      if (send.mode === 'send' && onScreen())
        props.onShowAgent(send.agentId)
    }
    if (result.steerError !== undefined)
      showWarnToast('The element waits in the agent\'s queue, because the steer failed', result.steerError)
    else if (send.mode === 'steer' && !result.steered)
      showInfoToast('The element waits in the agent\'s queue: the agent cannot take a steer now.')
  }

  /** The start page shows for `about:blank`, on screen, while the browser is ready. */
  const startPageShown = () => onScreen()
    && state()?.status === BrowserSessionStatus.READY
    && activePage()?.url === BLANK_PAGE_URL

  const agentName = () => nameOfTab(props.ownerTabId) ?? nameOfTab(props.boundAgentId)

  const dialog = createMemo(() => state()?.dialog, undefined, { equals: sameDialog })
  // The user answers through a modal, which only a tab on screen may show; an
  // agent's dialog is one line that any pane may state.
  const shownDialog = () => userControls() && !onScreen()
    ? undefined
    : dialog()
  const selectPopup = createMemo<BrowserSelectPopupState | undefined>(() => {
    const popup = state()?.selectPopup
    return popup && userControls() && onScreen()
      ? popup
      : undefined
  }, undefined, {
    equals: (a, b) => a?.popupId === b?.popupId,
  })

  // The page's file chooser, which the user answers through a modal: only a
  // tab on screen shows one, and only while the user controls, as the
  // Worker takes files only then.
  const fileChooser = createMemo<BrowserFileChooser | undefined>(() => {
    const chooser = state()?.fileChooser
    return chooser && userControls() && onScreen()
      ? chooser
      : undefined
  }, undefined, {
    equals: (a, b) => a?.chooserId === b?.chooserId,
  })

  const anchorFor = (rect: BrowserRect) => {
    const geometry = readGeometry?.()
    return geometry
      ? popoverAnchorForPageRect(rect, geometry.paneOnScreen, geometry.drawn, geometry.metrics)
      : undefined
  }

  return (
    // `data-browser-pane` marks the pane for the `browserPaneFocused` shortcut
    // context and the focused-pane registry (BROWSER_PANE_ATTRIBUTE).
    <div ref={root} class={styles.pane} data-testid="browser-pane" data-browser-pane="" data-tab-id={props.tabId}>
      <BrowserToolbar
        state={state()}
        disabled={!userControls()}
        fitToPane={fitToPane()}
        onAct={actFromToolbar}
        onFitToPane={() => setFitToPane(true)}
        onCopyUrl={() => {
          void copyTextToClipboard(activePage()?.url ?? '').then((copied) => {
            if (copied)
              showInfoToast('Copied the URL')
          })
        }}
        onReloadSession={reopenStream}
        rawCdpEnabled={rawCdpEnabled()}
        onSetRawCdp={setRawCdp}
        onOpenInSystemBrowser={props.onOpenInSystemBrowser
          ? openInSystemBrowser
          : undefined}
        pickerActive={pickerActive()}
        pickerEnabled={pickerEnabled()}
        onTogglePicker={togglePicker}
        bindMenu={(
          <BrowserBindMenu
            selectedAgentId={props.boundAgentId ?? ''}
            directory={props.agents}
            suggestions={suggestions()}
            disabledReason={props.archived
              ? ARCHIVED_REASON
              : undefined}
            onOpen={refreshSuggestions}
            onSelect={bindTo}
            testId="browser-bind"
          />
        )}
        activityOpen={activityOpen()}
        onToggleActivity={() => setActivityOpen(open => !open)}
        recordEnabled={recordEnabled()}
        onToggleRecording={toggleRecording}
        windowEnabled={windowEnabled()}
        onToggleWindow={toggleWindow}
        downloadsMenu={(
          <Show when={downloads().length > 0}>
            <BrowserDownloadsMenu workerId={props.workerId} tabId={props.tabId} downloads={downloads()} />
          </Show>
        )}
      />
      <BrowserApprovalBanner
        approvals={state()?.approvals ?? []}
        agentName={nameOfTab}
        disabledReason={props.archived
          ? ARCHIVED_REASON
          : undefined}
        onAnswer={answerApproval}
      />
      <BrowserControlBanner
        controller={controller()}
        picking={pickerActive()}
        windowShown={windowShown()}
        agentName={agentName()}
        disabledReason={props.archived ? ARCHIVED_REASON : undefined}
        busy={controlBusy()}
        onTakeControl={() => setControl(BrowserController.USER)}
        onHandBack={() => setControl(BrowserController.AGENT)}
        takeControlRef={(el) => {
          takeControlButton = el
        }}
        handoff={handoff()}
      >
        <Show when={shownDialog()} keyed>
          {current => (
            <BrowserDialog
              dialog={current}
              answeredBy={userControls()
                ? 'user'
                : 'agent'}
              origin={hostOf(activePage()?.url)}
              onAnswer={(accept, promptText) => runAction({
                case: 'dialog',
                value: { accept, promptText },
              })}
            />
          )}
        </Show>
      </BrowserControlBanner>
      <div class={styles.content}>
        <BrowserViewport
          active={onScreen() && playing() === undefined}
          fitToPane={fitToPane()}
          inputEnabled={onScreen() && userControls() && playing() === undefined}
          picking={pickerActive()}
          pickerActivationId={pickerActivationId()}
          frameRef={(draw) => {
            drawFrame = draw
          }}
          onFrameDone={(frame, painted) => {
            if (painted)
              browserStore.applyFrame(props.tabId, frame)
          }}
          onViewSize={onViewSize}
          onInput={event => input?.push(event)}
          onPressWhileLocked={() => takeControlButton?.focus()}
          onCopy={() => void copySelection()}
          geometryRef={(read) => {
            readGeometry = read
          }}
        />
        <BrowserStatusView
          status={state()?.status}
          statusMessage={state()?.statusMessage ?? ''}
          connection={browserStore.connection(props.tabId)}
          connectionError={browserStore.connectionError(props.tabId)}
          installCommand={props.workerId && state()?.status === BrowserSessionStatus.UNAVAILABLE
            ? workerBrowserInfoStore.browserInfo(props.workerId)?.browserInstallCommand
            : undefined}
          restartNotice={browserStore.restartNotice(props.tabId)}
          onScreen={onScreen()}
          persistentProfile={state()?.persistentProfile}
          networkWorkerName={networkWorkerName()}
          onCheckAgain={() => {
            void workerBrowserInfoStore.fetchBrowserInfo(props.workerId, { force: true })
            reopenStream()
          }}
          onStartAgain={reopenStream}
          onDismissRestartNotice={id => browserStore.dismissRestartNotice(props.tabId, id)}
        />
        <Show when={startPageShown() && networkWorkerId()} keyed>
          {workerId => (
            <BrowserStartPage
              listServers={() => listDevServers(workerId)}
              resolveTab={(id) => {
                const tab = props.resolveTab(id)
                return tab?.workerId === workerId
                  ? tab
                  : undefined
              }}
              disabledReason={userControls()
                ? undefined
                : props.archived
                  ? ARCHIVED_REASON
                  : AGENT_CONTROLS_REASON}
              onOpen={url => act({ case: 'navigateUrl', value: url })}
            />
          )}
        </Show>
        {/* Kept while the pane is hidden, so a note survives a switch of
            tabs; the hidden pane hides it with the rest. */}
        <Show when={openPick()} keyed>
          {open => (
            <BrowserPickPopover
              pick={open.pick}
              anchor={() => pickAnchor(open.pick.box)}
              boundAgentId={props.boundAgentId}
              directory={props.agents}
              suggestions={suggestions()}
              onBindMenuOpen={refreshSuggestions}
              onSend={send => sendOpenPick(open.pick, send)}
              onDismiss={() => setOpenPick(undefined)}
            />
          )}
        </Show>
        <Show when={activityOpen() && props.workerId !== ''}>
          <BrowserActivityPanel
            workerId={props.workerId}
            tabId={props.tabId}
            activitySeq={state()?.activitySeq ?? 0n}
            recordingId={state()?.recordingId ?? ''}
            agentName={nameOfTab}
            onPlay={playRecording}
            onClose={() => setActivityOpen(false)}
          />
        </Show>
        <Show when={playing()} keyed>
          {current => (
            <BrowserRecordingPlayer
              workerId={props.workerId}
              tabId={props.tabId}
              recording={current}
              onClose={() => setPlaying(undefined)}
            />
          )}
        </Show>
      </div>
      <Show when={fileChooser()} keyed>
        {chooser => (
          <BrowserFileChooserDialog
            workerId={props.workerId}
            tabId={props.tabId}
            chooser={chooser}
          />
        )}
      </Show>
      <Show when={selectPopup()} keyed>
        {popup => (
          <BrowserSelectPopup
            popup={popup}
            anchorFor={anchorFor}
            onAnswer={(popupId, values) => act({
              case: 'selectPopup',
              value: { popupId, values },
            })}
          />
        )}
      </Show>
    </div>
  )
}
