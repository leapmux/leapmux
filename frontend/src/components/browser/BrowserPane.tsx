import type { Component } from 'solid-js'
import type { BrowserAgentDirectory } from './BrowserBindMenu'
import type { BrowserHandoffRequest } from './BrowserControlBanner'
import type { PaneRect, Point } from './browserGeometry'
import type { BrowserInputQueue } from './browserInputQueue'
import type { BrowserFrameDelivery, BrowserStreamHandle, BrowserViewSize } from './browserStream'
import type { BrowserAction } from './BrowserToolbar'
import type { BrowserViewportGeometry } from './BrowserViewport'
import type { ArtifactAddress, ArtifactSummary } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { BrowserDevServer, BrowserDialog as BrowserDialogState, BrowserDownload, BrowserFileChooser, BrowserPage, BrowserRecording, BrowserRect, BrowserSelectPopup as BrowserSelectPopupState, BrowserState } from '~/generated/proto/leapmux/v1/browser_pb'
import type { BrowserHistoryStepOutcome } from '~/stores/focusedBrowserPane.store'
import type { Tab } from '~/stores/tab.types'
import { Code, ConnectError } from '@connectrpc/connect'
import { createEffect, createMemo, createSignal, on, onCleanup, Show, untrack } from 'solid-js'
import { workerBrowser } from '~/api/workerRpc'
import { catalogPageArtifacts, fetchArtifactCatalogPage } from '~/components/artifacts/artifactCatalog'
import { ArtifactRevisionPicker } from '~/components/artifacts/ArtifactRevisionPicker'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { BROWSER_VIEWPORT_MAX_DEVICE_SCALE_FACTOR, BROWSER_VIEWPORT_MAX_SIZE_PX, BROWSER_VIEWPORT_MIN_SIZE_PX } from '~/generated/contracts/browser-viewport'
import { ArtifactKind, ArtifactListScope } from '~/generated/proto/leapmux/v1/artifact_pb'
import { BrowserController, BrowserHistoryStep, BrowserImageFormat, BrowserReadField, BrowserRecordOperation, BrowserSessionStatus, BrowserWindowOperation } from '~/generated/proto/leapmux/v1/browser_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { clamp } from '~/lib/clamp'
import { copyTextToClipboard } from '~/lib/clipboard'
import { useDocumentVisibility } from '~/lib/documentVisibility'
import { createLogger } from '~/lib/logger'
import { extractUrlHost } from '~/lib/url'
import { browserStore } from '~/stores/browser.store'
import { browserProfilesStore } from '~/stores/browserProfiles.store'
import { registerBrowserPane } from '~/stores/focusedBrowserPane.store'
import { workerBrowserInfoStore } from '~/stores/workerBrowserInfo.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { BrowserActivityPanel } from './BrowserActivityPanel'
import { BrowserBindMenu, browserBindSuggestions, servingAgent } from './BrowserBindMenu'
import { browserActorLabel, BrowserControlBanner } from './BrowserControlBanner'
import { BrowserDialog } from './BrowserDialog'
import { BrowserDownloadsMenu } from './BrowserDownloadsMenu'
import { BrowserFileChooserDialog } from './BrowserFileChooserDialog'
import { pageToPane } from './browserGeometry'
import { createBrowserInputQueue } from './browserInputQueue'
import * as styles from './BrowserPane.css'
import { BrowserPickPopover } from './BrowserPickPopover'
import { BrowserRecordingPlayer } from './BrowserRecordingPlayer'
import { BrowserSelectPopup, popoverAnchorForPageRect } from './BrowserSelectPopup'
import { BrowserStartPage } from './BrowserStartPage'
import { BrowserStatusView } from './BrowserStatusView'
import { openBrowserStream } from './browserStream'
import { BrowserToolbar } from './BrowserToolbar'
import { BrowserViewport } from './BrowserViewport'
import { useBrowserArtifactCapture } from './useBrowserArtifactCapture'
import { useBrowserPicker } from './useBrowserPicker'

const log = createLogger('BrowserPane')

/** How long Fit to Pane waits for a resize to settle before it sizes the page. */
const FIT_DEBOUNCE_MS = 300

/** Why nothing in an archived workspace's Browser tab can act. */
const ARCHIVED_REASON = 'This workspace is archived. Unarchive it to use this browser.'

/** Why the start page opens nothing while an agent controls the tab. */
const AGENT_CONTROLS_REASON = 'An agent controls this browser. Take Control to open a page.'

/** The page that a Browser tab opens with, where the pane shows the start page. */
const BLANK_PAGE_URL = 'about:blank'

/** Zero view sent while the browser tab/window is backgrounded so the Worker pauses screencast frames without closing the stream. */
const HIDDEN_STREAM_VIEW: BrowserViewSize = { width: 0, height: 0, devicePixelRatio: 1 }

/** How long a hidden Browser pane keeps its paused stream open before tearing it down. */
const STREAM_HIDDEN_GRACE_MS = 30_000

/** Fallback timeout to release an in-flight remote history step if BrowserState never changes. */
const HISTORY_STEP_TIMEOUT_MS = 1500

interface HistoryStepInFlight {
  token: number
  direction: -1 | 1
  settled: boolean
  pageId: string
  url: string
  canGoBack: boolean
  canGoForward: boolean
  timer: ReturnType<typeof setTimeout>
}

function hasCommittedHistoryStepChange(snap: HistoryStepInFlight, page: BrowserPage | undefined): boolean {
  if (!snap.settled || !page)
    return false
  // Stepping away from an edge (e.g. Back when canGoForward was false): require
  // pageId or history-flag change so SPA same-document URL updates do not release
  // before CDP's asynchronous runHistoryRefresh updates canGoBack/canGoForward.
  const steppingFromEdge = (snap.direction < 0 && !snap.canGoForward)
    || (snap.direction > 0 && !snap.canGoBack)
  if (steppingFromEdge) {
    return page.pageId !== snap.pageId
      || page.canGoBack !== snap.canGoBack
      || page.canGoForward !== snap.canGoForward
  }
  const changed = page.pageId !== snap.pageId
    || page.url !== snap.url
    || page.canGoBack !== snap.canGoBack
    || page.canGoForward !== snap.canGoForward
  return changed && (!page.loading || page.canGoBack !== snap.canGoBack || page.canGoForward !== snap.canGoForward)
}

export interface BrowserPaneProps {
  tabId: string
  /** The workspace that owns this Browser tab. */
  workspaceId: string
  /** The working directory of this Browser tab on the host Worker. */
  workingDir?: string | undefined
  /** The Worker that runs the tab's browser; empty while the tab has none yet. */
  workerId: string
  /** The Worker that carries the browser's network traffic. */
  networkWorkerId: string
  /** The agent or terminal tab that opened this tab; `''` for the user. */
  ownerTabId: string
  /** The agent bound to this tab; `''` for none. */
  boundAgentId: string
  profileId?: string | undefined
  /**
   * The tab is on screen: the active tab of its tile, in the active workspace
   * (`isTabOnScreen`). Off-screen panes pause screencast delivery immediately
   * and close the `WatchBrowser` stream after the hidden grace window elapses.
   */
  onScreen: boolean
  /** The workspace is archived: nothing in the tab acts. */
  archived: boolean
  /** True when the tab runs in hermetic offline artifact preview mode. */
  offline?: boolean | undefined
  /** The agent or terminal tab of an id, for the banner's name. */
  resolveTab: (tabId: string) => Tab | undefined
  /** The agents that may receive the tab's picks, which the shell knows. */
  agents: BrowserAgentDirectory
  /** Select the receiving agent after Send delivers a pick. */
  onShowAgent: (agentId: string) => void
  /** Open a saved artifact revision in a tab. */
  onOpenArtifact?: ((workerId: string, address: ArtifactAddress, title?: string) => void) | undefined
  /** Open an HTML/SVG artifact from the start page in a new hermetic offline Browser tab. */
  onOpenOfflineArtifact?: ((summary: ArtifactSummary) => void) | undefined
  /**
   * Open a page URL of the tab in the system's browser (`openInSystemBrowser`).
   * The Desktop app supplies it; the web client does not, and the toolbar then
   * hides the item.
   */
  onOpenInSystemBrowser?: ((page: Pick<BrowserPage, 'url' | 'loopbackAddress'>) => void) | undefined
}

/** Two dialogs that state the same thing, so the modal keeps its typed answer across states. */
function sameDialog(a: BrowserDialogState | undefined, b: BrowserDialogState | undefined): boolean {
  return a === b || (a !== undefined && b !== undefined
    && a.kind === b.kind && a.message === b.message && a.defaultPrompt === b.defaultPrompt)
}

/**
 * A Browser tab's pane: the toolbar, the control banner, and the live page,
 * with the views that replace the page while it starts, stops, or cannot run,
 * and the start page of `about:blank`.
 *
 * It streams live screencast frames only while the tab is on screen; hiding the
 * tab pauses screencast delivery immediately (0x0 view) and closes the
 * `WatchBrowser` stream after `STREAM_HIDDEN_GRACE_MS` so quick tab switches
 * avoid renegotiating the stream while hidden panes cost no screencast frames
 * or decoded bitmaps. Its input queue is disposed immediately on hide and
 * recreated on return, so a pending batch never fires while the pane is hidden.
 *
 * The element picker (`SetBrowserPicker`) takes control for the user when an
 * agent controls, and the Worker gives it back after the pick. Each pick that
 * the stream reports opens `BrowserPickPopover` at the element; sending it
 * binds the tab to the chosen agent and puts the pick in that agent's input
 * queue.
 *
 * The toolbar opens the activity drawer, toggles recording, and saves downloads. The recording player
 * replaces the live page until it closes, and the pane closes it when the tab
 * leaves the screen.
 */
export const BrowserPane: Component<BrowserPaneProps> = (props) => {
  const state = () => browserStore.state(props.tabId)
  const profileId = () => state()?.profileId || props.profileId
  const profileName = () => browserProfilesStore.get(props.workerId).find(profile => profile.id === profileId())?.name || state()?.profileName
  const profileBinding = () => state()?.boundAgentId || ''
  const profileGeneration = () => state()?.profileSessionId || ''
  const controller = () => state()?.controller ?? BrowserController.UNSPECIFIED
  const userControls = () => controller() === BrowserController.USER && !props.archived
  const activePage = () => {
    const current = state()
    return current?.pages.find(page => page.pageId === current.activePageId)
  }

  // Bumped to open the stream again: Check Again, Start Again, Reload Session.
  const [streamGeneration, setStreamGeneration] = createSignal(0)
  const reopenStream = () => setStreamGeneration(n => n + 1)
  const [controlBusy, setControlBusy] = createSignal(false)
  const [fitToPane, setFitToPane] = createSignal(true)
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

  // The shell's props read the tab's metadata, which a new page URL or a
  // binding replaces with equal values. The memos pass on a real change only,
  // so the stream below reopens for a new Worker, tab, or visibility, and not
  // for a navigation: a reopened stream restarts the screencast.
  const stableWorkerId = createMemo(() => props.workerId)
  const stableTabId = createMemo(() => props.tabId)
  const onScreen = createMemo(() => props.onScreen)
  const documentVisible = useDocumentVisibility()
  const [accountEpoch, setAccountEpoch] = createSignal(0)
  onCleanup(onStorageAccountChange(() => {
    setAccountEpoch(n => n + 1)
  }))
  const previewKey = createMemo(() => JSON.stringify([
    accountEpoch(),
    stableWorkerId(),
    stableTabId(),
    streamGeneration(),
    state()?.restartId ?? '',
  ]))

  const picker = useBrowserPicker({
    workerId: stableWorkerId,
    tabId: stableTabId,
    onScreen,
    documentVisible,
    archived: () => props.archived,
    state,
    boundAgentId: () => props.boundAgentId,
    agents: () => props.agents,
    onShowAgent: agentId => props.onShowAgent(agentId),
    root: () => root,
  })

  // Serialize keyboard/mouse remote history steps until BrowserState reflects
  // the navigation so rapid presses cannot read stale canGoBack/canGoForward.
  let historyStepToken = 0
  let historyStepInFlight: HistoryStepInFlight | null = null

  const clearHistoryStepInFlight = (token?: number): void => {
    if (!historyStepInFlight)
      return
    if (token !== undefined && historyStepInFlight.token !== token)
      return
    clearTimeout(historyStepInFlight.timer)
    historyStepInFlight = null
  }

  onCleanup(() => clearHistoryStepInFlight())

  createEffect(on(stableTabId, () => clearHistoryStepInFlight(), { defer: true }))

  createEffect(() => {
    const page = activePage()
    if (historyStepInFlight && hasCommittedHistoryStepChange(historyStepInFlight, page))
      clearHistoryStepInFlight()
  })

  const tryStepHistory = (direction: -1 | 1): BrowserHistoryStepOutcome => {
    if (!userControls() || playing() !== undefined || !onScreen() || !props.workerId)
      return 'boundary'
    if (historyStepInFlight !== null)
      return 'in-flight'
    const page = activePage()
    const canStep = direction < 0
      ? Boolean(page?.canGoBack)
      : Boolean(page?.canGoForward)
    if (!page || !canStep)
      return 'boundary'

    const token = ++historyStepToken
    const timer = setTimeout(() => clearHistoryStepInFlight(token), HISTORY_STEP_TIMEOUT_MS)
    historyStepInFlight = {
      token,
      direction,
      settled: false,
      pageId: page.pageId,
      url: page.url,
      canGoBack: page.canGoBack,
      canGoForward: page.canGoForward,
      timer,
    }

    const workerId = props.workerId
    const tabId = props.tabId
    void workerBrowser.actOnBrowser(workerId, {
      target: { tabId },
      action: {
        case: 'history',
        value: direction < 0
          ? BrowserHistoryStep.BACK
          : BrowserHistoryStep.FORWARD,
      },
    }).then(() => {
      if (historyStepInFlight?.token !== token)
        return
      historyStepInFlight.settled = true
      if (hasCommittedHistoryStepChange(historyStepInFlight, untrack(activePage)))
        clearHistoryStepInFlight(token)
    }).catch((err: unknown) => {
      clearHistoryStepInFlight(token)
      if (!(err instanceof ConnectError && err.code === Code.Aborted))
        showWarnToast('The browser did not do that', err)
    })
    return 'stepped'
  }

  const focusPane = (): boolean => {
    if (!userControls() || playing() !== undefined || !onScreen() || !root)
      return false
    root.focus({ preventScroll: true })
    return true
  }

  createEffect(() => {
    const tabId = stableTabId()
    if (!root)
      return
    onCleanup(registerBrowserPane(root, {
      toggleElementPicker: picker.togglePicker,
      tryStepHistory,
      focusPane,
    }, tabId))
  })

  const capture = useBrowserArtifactCapture({
    workerId: stableWorkerId,
    tabId: stableTabId,
    workingDir: () => props.workingDir,
    archived: () => props.archived,
    archivedReason: ARCHIVED_REASON,
    state,
    activePage,
    userControls,
    onOpenArtifact: () => props.onOpenArtifact,
  })

  let closeGraceTimer: ReturnType<typeof setTimeout> | undefined
  let activeStreamKey: string | undefined

  const clearCloseGraceTimer = () => {
    if (closeGraceTimer !== undefined) {
      clearTimeout(closeGraceTimer)
      closeGraceTimer = undefined
    }
  }

  const closeStream = () => {
    clearCloseGraceTimer()
    heldFrame = undefined
    const currentStream = stream
    const currentInput = input
    stream = undefined
    input = undefined
    activeStreamKey = undefined
    currentStream?.close()
    currentInput?.dispose()
  }

  createEffect(() => {
    const gen = streamGeneration()
    const epoch = accountEpoch()
    const workerId = stableWorkerId()
    const tabId = stableTabId()
    const visibleOnScreen = onScreen()
    const nextKey = workerId
      ? `${epoch}\0${gen}\0${workerId}\0${tabId}`
      : undefined

    if (activeStreamKey !== nextKey)
      closeStream()

    if (!nextKey)
      return

    const ensureInputQueue = () => {
      if (!input)
        input = createBrowserInputQueue(batch => workerBrowser.sendBrowserInput(workerId, { tabId, ...batch }))
    }

    if (visibleOnScreen) {
      clearCloseGraceTimer()
      ensureInputQueue()
      if (stream) {
        stream.resize(untrack(documentVisible)
          ? untrack(view)
          : HIDDEN_STREAM_VIEW)
        return
      }
      const handle = openBrowserStream(workerId, tabId, untrack(() => (documentVisible()
        ? view()
        : HIDDEN_STREAM_VIEW)), {
        onFrame: (delivery) => {
          if (untrack(playing))
            heldFrame = delivery
          else
            showLiveFrame(delivery)
        },
        onPick: picker.showPick,
        onReconnected: () => input?.streamReconnected(),
      })
      stream = handle
      activeStreamKey = nextKey
      return
    }

    // Off-screen: dispose the input queue immediately so no pending batch fires
    // while hidden, pause screencast delivery via 0x0 view, and close the stream
    // only after the 30 s grace window elapses.
    const currentInput = input
    input = undefined
    currentInput?.dispose()
    if (stream) {
      stream.resize(HIDDEN_STREAM_VIEW)
      if (closeGraceTimer === undefined) {
        closeGraceTimer = setTimeout(() => {
          closeGraceTimer = undefined
          closeStream()
        }, STREAM_HIDDEN_GRACE_MS)
      }
    }
  })
  onCleanup(closeStream)

  // Pause screencast delivery while the outer browser tab or desktop window is
  // hidden without tearing down the WatchBrowser state stream. Never unpause a
  // stream whose pane is off-screen during the grace window.
  createEffect(on(documentVisible, (visible) => {
    stream?.resize(untrack(onScreen) && visible
      ? untrack(view)
      : HIDDEN_STREAM_VIEW)
  }, { defer: true }))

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

  // Stop recording playback when the pane leaves the screen.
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
    const tabId = props.tabId
    if (!workerId)
      return
    const read = ++downloadsRead
    void workerBrowser.inspectBrowser(workerId, {
      target: { tabId },
      query: { case: 'downloads', value: {} },
    })
      .then((response) => {
        if (read === downloadsRead && workerId === props.workerId && tabId === props.tabId && response.result.case === 'downloads')
          setDownloads(response.result.value.downloads)
      })
      .catch((err: unknown) => log.debug('the downloads did not answer; the menu keeps the last list', { err }))
  }

  createEffect(on([stableWorkerId, stableTabId], () => {
    downloadsRead++
    setDownloads([])
  }, { defer: true }))

  // The state's downloads_seq grows with each change of the tab's downloads,
  // so the pane lists them when it changes; 0 means that the tab had none.
  // Skip listing while the pane is hidden, and list again when it returns.
  const downloadsSeq = createMemo(() => onScreen()
    ? state()?.downloadsSeq
    : undefined)
  createEffect(on([stableWorkerId, stableTabId, downloadsSeq], ([, , seq]) => {
    if (seq === 0n) {
      downloadsRead++
      setDownloads([])
    }
    else if (seq !== undefined && seq > 0n) {
      untrack(readDownloads)
    }
  }))

  // --- Recording and handoff ---

  // The network Worker that the status message reports offline, by the name
  // that this client knows; the Worker states it by id.
  const networkWorkerName = () => {
    const id = state()?.unreachableNetworkWorkerId
    return id
      ? workerInfoStore.getName(id) || id
      : undefined
  }

  const runBusyToggle = (
    isEnabled: () => boolean,
    setBusy: (busy: boolean) => void,
    action: BrowserAction,
    errorTitle: string,
  ) => {
    if (!isEnabled())
      return
    setBusy(true)
    void workerBrowser.actOnBrowser(props.workerId, {
      target: { tabId: props.tabId },
      action,
    })
      .catch((err: unknown) => showWarnToast(errorTitle, err))
      .finally(() => setBusy(false))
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
    const stopping = recording()
    runBusyToggle(
      recordEnabled,
      setRecordBusy,
      {
        case: 'record',
        value: {
          operation: stopping
            ? BrowserRecordOperation.STOP
            : BrowserRecordOperation.START,
        },
      },
      stopping
        ? 'Cannot stop the recording'
        : 'Cannot start recording',
    )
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
    const hiding = windowShown()
    runBusyToggle(
      windowEnabled,
      setWindowBusy,
      {
        case: 'window',
        value: {
          operation: hiding
            ? BrowserWindowOperation.HIDE
            : BrowserWindowOperation.SHOW,
        },
      },
      hiding
        ? 'Cannot hide the window'
        : 'Cannot open the window',
    )
  }

  /** The name of an agent or terminal tab, for the handoff and activity log. */
  const nameOfTab = (tabId: string) => tabId
    ? browserActorLabel(props.resolveTab(tabId))
    : undefined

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

  /** A toolbar action. History Back/Forward serialize through tryStepHistory; fixed viewport ends Fit to Pane. */
  const actFromToolbar = (action: BrowserAction) => {
    if (action.case === 'history' && (action.value === BrowserHistoryStep.BACK || action.value === BrowserHistoryStep.FORWARD)) {
      tryStepHistory(action.value === BrowserHistoryStep.BACK ? -1 : 1)
      return
    }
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
      width: Math.round(clamp(width, BROWSER_VIEWPORT_MIN_SIZE_PX, BROWSER_VIEWPORT_MAX_SIZE_PX)),
      height: Math.round(clamp(height, BROWSER_VIEWPORT_MIN_SIZE_PX, BROWSER_VIEWPORT_MAX_SIZE_PX)),
      deviceScaleFactor: Number.isFinite(devicePixelRatio)
        ? clamp(devicePixelRatio, 1, BROWSER_VIEWPORT_MAX_DEVICE_SCALE_FACTOR)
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
    stream?.resize(untrack(onScreen) && untrack(documentVisible)
      ? next
      : HIDDEN_STREAM_VIEW)
  }

  const setControl = (next: BrowserController) => {
    const profiledHandBack = next === BrowserController.AGENT && !!profileId()
    const boundAgentId = profileBinding()
    const generation = profileGeneration()
    if (profiledHandBack && (!boundAgentId || !generation))
      return
    setControlBusy(true)
    void workerBrowser.setBrowserControl(props.workerId, {
      tabId: props.tabId,
      controller: next,
      ...(profiledHandBack ? { expectedBoundAgentId: boundAgentId, expectedProfileSessionId: generation } : {}),
    })
      .catch((err: unknown) => showWarnToast(next === BrowserController.USER
        ? 'Cannot take control of the browser'
        : 'Cannot hand the browser back', err))
      .finally(() => setControlBusy(false))
  }

  /** Open the active page in the system's browser, when the shell can. */
  const openInSystemBrowser = () => {
    const open = props.onOpenInSystemBrowser
    const page = activePage()
    if (open && page?.url)
      open({ url: page.url, loopbackAddress: page.loopbackAddress })
  }

  const textInputAt = async (pageId: string, point: Point) => {
    const current = stream
    if (!current)
      return false
    const response = await workerBrowser.inspectBrowser(props.workerId, {
      target: { tabId: props.tabId, pageId },
      query: { case: 'textInputAt', value: point },
    })
    return stream === current && response.result.case === 'textInputAt' && response.result.value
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
    listDevServers(workerId).catch((err: unknown) => log.debug('the dev servers did not answer; the menu suggests no server owner', { err }))
  }

  const activePageUrl = createMemo(() => activePage()?.url)

  // With no binding, the To: menus suggest agents. Nothing goes anywhere
  // until the user chooses one.
  const suggestions = createMemo(() => {
    if (props.boundAgentId)
      return []
    const workerId = networkWorkerId()
    const listed = devServers()
    const agents = props.agents.agents()
    const server = listed && listed.workerId === workerId
      ? servingAgent(listed.servers, activePageUrl())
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
      .catch((err: unknown) => showWarnToast('Cannot send the picks of this browser to that agent', err))
  }

  /** The start page shows for `about:blank`, on screen, while the browser is ready. */
  const startPageShown = () => onScreen()
    && state()?.status === BrowserSessionStatus.READY
    && activePage()?.url === BLANK_PAGE_URL

  const startPageWorkers = createMemo<{ hostWorkerId: string, networkWorkerId: string } | undefined>(
    () => (startPageShown() && networkWorkerId() !== ''
      ? {
          hostWorkerId: stableWorkerId(),
          networkWorkerId: networkWorkerId(),
        }
      : undefined),
    undefined,
    {
      equals: (a, b) => a?.hostWorkerId === b?.hostWorkerId && a?.networkWorkerId === b?.networkWorkerId,
    },
  )

  // Consecutive identical dialogs carry no dialog ID in the protocol. Track
  // when an answer completes so either an immediate `effects.dialog` or a
  // later BrowserState that still carries a dialog remounts `BrowserDialog`.
  const [dialogGeneration, setDialogGeneration] = createSignal(0)
  let answeredDialogState: BrowserState | undefined
  createEffect(() => {
    const current = state()
    if (!current?.dialog) {
      answeredDialogState = undefined
      return
    }
    if (answeredDialogState !== undefined && current !== answeredDialogState) {
      answeredDialogState = undefined
      setDialogGeneration(n => n + 1)
    }
  })

  const answerDialog = async (accept: boolean, promptText: string): Promise<void> => {
    try {
      const response = await workerBrowser.actOnBrowser(props.workerId, {
        target: { tabId: props.tabId },
        action: {
          case: 'dialog',
          value: { accept, promptText },
        },
      })
      if (response?.effects?.dialog) {
        answeredDialogState = undefined
        setDialogGeneration(n => n + 1)
      }
      else if (state()?.dialog) {
        answeredDialogState = state()
      }
    }
    catch (err) {
      showWarnToast('The browser did not do that', err)
      throw err
    }
  }

  const dialog = createMemo(() => state()?.dialog, undefined, { equals: sameDialog })
  // The user answers through a modal, which only a tab on screen may show; an
  // agent's dialog (or an archived tab's dialog) is one line that any pane may state.
  const shownDialog = createMemo(
    () => {
      const current = dialog()
      if (!current || (userControls() && !onScreen()))
        return undefined
      return {
        dialog: current,
        generation: dialogGeneration(),
      }
    },
    undefined,
    {
      equals: (a, b) => a?.generation === b?.generation && sameDialog(a?.dialog, b?.dialog),
    },
  )
  const dialogAnsweredBy = (): 'user' | 'agent' | 'archived' => userControls()
    ? 'user'
    : controller() === BrowserController.USER
      ? 'archived'
      : 'agent'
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
    <div ref={root} tabIndex={-1} class={styles.pane} data-testid="browser-pane" data-browser-pane="" data-tab-id={props.tabId}>
      <BrowserToolbar
        state={state()}
        profileName={profileId() ? profileName() || 'Persistent profile' : undefined}
        disabled={!userControls()}
        offline={props.offline}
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
        onOpenInSystemBrowser={props.onOpenInSystemBrowser
          ? openInSystemBrowser
          : undefined}
        pickerActive={picker.pickerActive()}
        pickerEnabled={picker.pickerEnabled()}
        onTogglePicker={picker.togglePicker}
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
        artifactCapture={capture.artifactCapture}
        downloadsMenu={(
          <Show when={downloads().length > 0}>
            <BrowserDownloadsMenu
              workerId={props.workerId}
              tabId={props.tabId}
              downloads={downloads()}
              archived={props.archived}
              onSaveAsArtifact={capture.saveDownloadArtifact}
            />
          </Show>
        )}
      />
      <BrowserControlBanner
        controller={controller()}
        picking={picker.pickerActive()}
        windowShown={windowShown()}
        offline={props.offline}
        disabledReason={props.archived ? ARCHIVED_REASON : undefined}
        handBackDisabledReason={profileId() && (!profileBinding() || !profileGeneration()) ? 'Bind an agent and open the browser before handing it back.' : undefined}
        handBackTarget={profileId() && profileBinding() ? nameOfTab(profileBinding()) || profileBinding() : undefined}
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
              dialog={current.dialog}
              answeredBy={dialogAnsweredBy()}
              origin={extractUrlHost(activePage()?.url)}
              onAnswer={answerDialog}
            />
          )}
        </Show>
      </BrowserControlBanner>
      <div class={styles.content}>
        <BrowserViewport
          active={onScreen() && playing() === undefined}
          previewKey={previewKey()}
          streamPaused={!onScreen() || !documentVisible()}
          fitToPane={fitToPane()}
          inputEnabled={onScreen() && userControls() && playing() === undefined}
          picking={picker.pickerActive()}
          pickerActivationId={picker.pickerActivationId()}
          frameRef={(draw) => {
            drawFrame = draw
          }}
          onViewSize={onViewSize}
          onInput={event => input?.push(event)}
          page={activePage()}
          textInputAt={textInputAt}
          onPressWhileLocked={() => takeControlButton?.focus()}
          onCopy={() => void copySelection()}
          geometryRef={(read) => {
            readGeometry = read
          }}
        />
        <Show when={startPageWorkers()} keyed>
          {workers => (
            <BrowserStartPage
              listServers={() => listDevServers(workers.networkWorkerId)}
              resolveTab={(id) => {
                const tab = props.resolveTab(id)
                return tab?.workerId === workers.networkWorkerId
                  ? tab
                  : undefined
              }}
              disabledReason={userControls()
                ? undefined
                : props.archived
                  ? ARCHIVED_REASON
                  : AGENT_CONTROLS_REASON}
              onOpen={url => act({ case: 'navigateUrl', value: url })}
              listHtmlArtifacts={workers.hostWorkerId !== '' && !props.archived && !props.offline && props.onOpenOfflineArtifact
                ? () => fetchArtifactCatalogPage(workers.hostWorkerId, {
                    kinds: [ArtifactKind.HTML, ArtifactKind.SVG],
                    scope: ArtifactListScope.ALL,
                    limit: 20,
                  }).then(catalogPageArtifacts)
                : undefined}
              onOpenOfflineArtifact={workers.hostWorkerId !== '' && !props.archived && !props.offline
                ? props.onOpenOfflineArtifact
                : undefined}
            />
          )}
        </Show>
        <BrowserStatusView
          status={state()?.status}
          statusMessage={state()?.statusMessage ?? ''}
          profileName={profileId() ? profileName() ?? '' : undefined}
          connection={browserStore.connection(props.tabId)}
          connectionError={browserStore.connectionError(props.tabId)}
          installCommand={props.workerId && state()?.status === BrowserSessionStatus.UNAVAILABLE
            ? workerBrowserInfoStore.browserInfo(props.workerId)?.browserInstallCommand
            : undefined}
          restartId={browserStore.restartNotice(props.tabId)}
          onScreen={onScreen()}
          networkWorkerName={networkWorkerName()}
          onCheckAgain={() => {
            void workerBrowserInfoStore.fetchBrowserInfo(props.workerId, { force: true })
            reopenStream()
          }}
          onStartAgain={reopenStream}
          onDismissRestartNotice={id => browserStore.dismissRestartNotice(props.tabId, id)}
        />
        {/* Kept while the pane is hidden, so a note survives a switch of
            tabs; the hidden pane hides it with the rest. */}
        <Show when={picker.openPick()} keyed>
          {open => (
            <BrowserPickPopover
              pick={open.pick}
              anchor={() => pickAnchor(open.pick.box)}
              boundAgentId={props.boundAgentId}
              directory={props.agents}
              suggestions={suggestions()}
              onBindMenuOpen={refreshSuggestions}
              onSend={send => picker.sendOpenPick(open.pick, send)}
              archived={props.archived}
              onSaveCrop={capture.savePickCropArtifact}
              onDismiss={picker.dismissPick}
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
            canSaveDiagnosticReport={capture.canSaveArtifact()}
            onSaveDiagnosticReport={capture.saveDiagnosticReportArtifact}
            onClose={() => setActivityOpen(false)}
          />
        </Show>
        <Show when={playing()} keyed>
          {current => (
            <BrowserRecordingPlayer
              workerId={props.workerId}
              tabId={props.tabId}
              recording={current}
              archived={props.archived}
              onSaveFrame={capture.saveRecordingFrameArtifact}
              onClose={() => setPlaying(undefined)}
            />
          )}
        </Show>
      </div>
      <Show when={capture.screenshotVersionPickerOpen() && onScreen() && !props.archived && props.workerId !== ''}>
        <ArtifactRevisionPicker
          target={{
            kind: 'select-base',
            artifactKind: ArtifactKind.IMAGE,
            title: activePage()?.title || 'Browser screenshot',
            sourceKindLabel: 'Screenshot',
            saveErrorMessage: 'Could not save the screenshot as a version.',
            onSelect: (base, baseTitle) => capture.publishBrowserArtifact(
              {
                case: 'screenshot',
                value: {
                  fullPage: false,
                  format: BrowserImageFormat.PNG,
                },
              },
              { base, title: baseTitle },
            ),
          }}
          workerId={props.workerId}
          workspaceId={props.workspaceId}
          close={() => capture.setScreenshotVersionPickerOpen(false)}
          saved={() => capture.setScreenshotVersionPickerOpen(false)}
        />
      </Show>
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
            onAnswer={(popupId, indices, dismissed) => act({
              case: 'selectPopup',
              value: { popupId, indices, dismissed },
            })}
          />
        )}
      </Show>
    </div>
  )
}
