import type { Component } from 'solid-js'
import type { ComputerInputQueue } from './computerInputQueue'
import type { ComputerClearNotice, ComputerStreamHandle, ComputerViewSize } from './computerStream'
import type { ComputerScaleMode, ComputerTelemetry } from './ComputerToolbar'
import type { ComputerViewportImperative } from './ComputerViewport'
import type { PickWithPicture } from './useComputerPicker'
import type { BrowserAgentDirectory } from '~/components/browser/BrowserBindMenu'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ComputerSessionMode, ComputerState } from '~/generated/proto/leapmux/v1/computer_pb'
import type { MediaRecordingSummary } from '~/generated/proto/leapmux/v1/media_pb'
import type { MediaStreamDecoder } from '~/lib/media/offscreenDecoderHost'
import type { Tab } from '~/stores/tab.types'
import { createEffect, createMemo, createSignal, on, onCleanup, Show } from 'solid-js'
import { workerComputer } from '~/api/workerRpc'
import { browserBindSuggestions } from '~/components/browser/BrowserBindMenu'
import { browserActorLabel } from '~/components/browser/BrowserControlBanner'
import { showWarnToast } from '~/components/common/Toast'
import { MediaRecordingPlayer } from '~/components/media/MediaRecordingPlayer'
import { RpcErrorReason } from '~/generated/proto/leapmux/v1/channel_pb'
import { ComputerController } from '~/generated/proto/leapmux/v1/computer_pb'
import { AudioCodec } from '~/generated/proto/leapmux/v1/media_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { isClearedComputerStatus } from '~/lib/computerStatus'
import { useDocumentVisibility } from '~/lib/documentVisibility'
import { formatErrorMessage } from '~/lib/errors'
import { createLogger } from '~/lib/logger'
import { MediaAudioPlayer } from '~/lib/media/audioPlayer'
import { probeMediaCodecs } from '~/lib/media/codecProbe'
import { suspendBindings } from '~/lib/shortcuts/keybindings'
import { computerStore } from '~/stores/computer.store'
import { registerComputerPane } from '~/stores/focusedComputerPane.store'
import { ComputerActivityPanel } from './ComputerActivityPanel'
import { ComputerControlBanner } from './ComputerControlBanner'
import { createComputerInputQueue } from './computerInputQueue'
import * as styles from './ComputerPane.css'
import { ComputerPickPopover } from './ComputerPickPopover'
import { deriveComputerSessionView } from './computerSessionView'
import { ComputerStatusView } from './ComputerStatusView'
import { openComputerStream } from './computerStream'
import { ComputerToolbar } from './ComputerToolbar'
import { ComputerViewport } from './ComputerViewport'
import { useComputerArtifactCapture } from './useComputerArtifactCapture'
import { useComputerPicker } from './useComputerPicker'

const log = createLogger('ComputerPane')

const HIDDEN_STREAM_VIEW: ComputerViewSize = { width: 0, height: 0, devicePixelRatio: 1 }
const STREAM_HIDDEN_GRACE_MS = 30_000

const NO_AUDIO_DECODER_REASON = 'This browser cannot play the remote audio. Open LeapMux over HTTPS, or use a browser with WebCodecs audio.'

/** The refusals that the next state of the session explains. */
const REFUSALS_IN_THE_STATE: ReadonlySet<RpcErrorReason | undefined> = new Set([
  RpcErrorReason.COMPUTER_AWAITING_HANDBACK,
  RpcErrorReason.COMPUTER_GENERATION_STALE,
  RpcErrorReason.COMPUTER_HOST_PAUSED,
  RpcErrorReason.COMPUTER_INTERRUPTED,
  RpcErrorReason.COMPUTER_LEASE_HELD,
  RpcErrorReason.COMPUTER_POLICY_DISABLED,
])

/** Whether the pane already shows why the input failed: in the state of the session, or as a lost connection. */
function explainsItself(err: unknown): boolean {
  return err instanceof ChannelError && (err.disconnected || REFUSALS_IN_THE_STATE.has(err.reason))
}

function sameView(a: ComputerViewSize, b: ComputerViewSize): boolean {
  return a.width === b.width && a.height === b.height && a.devicePixelRatio === b.devicePixelRatio
}

export interface ComputerPaneProps {
  tabId: string
  workspaceId: string
  workerId: string
  ownerTabId: string
  boundAgentId: string
  mode?: ComputerSessionMode | undefined
  displayId?: string | undefined
  onScreen: boolean
  archived: boolean
  resolveTab: (tabId: string) => Tab | undefined
  agents: BrowserAgentDirectory
  onShowAgent: (agentId: string) => void
  onOpenArtifact?: ((workerId: string, address: ArtifactAddress, title?: string) => void) | undefined
}

export const ComputerPane: Component<ComputerPaneProps> = (props) => {
  // oxlint-disable-next-line solid/reactivity -- a pane shows one tab for its whole life
  const viewerId = computerStore.viewerId(props.tabId)
  const state = () => computerStore.state(props.tabId)
  const availability = () => computerStore.availability(props.workerId)
  const connection = () => computerStore.connection(props.tabId)
  const connectionError = () => computerStore.connectionError(props.tabId)
  const session = createMemo(() => deriveComputerSessionView({
    state: state(),
    availability: availability(),
    connection: connection(),
    connectionError: connectionError(),
    archived: props.archived,
    viewerId,
  }))

  const [streamGeneration, setStreamGeneration] = createSignal(0)
  const [accountEpoch, setAccountEpoch] = createSignal(0)
  onCleanup(onStorageAccountChange(() => setAccountEpoch(n => n + 1)))

  // The display that the user selected, until the Worker answers with a state. The
  // state then decides, because another viewer or an unplugged monitor can change it.
  const [requestedDisplayId, setRequestedDisplayId] = createSignal<string>()
  const [scaleMode, setScaleMode] = createSignal<ComputerScaleMode>('fit')
  const [telemetry, setTelemetry] = createSignal<ComputerTelemetry>()
  const [controlBusy, setControlBusy] = createSignal(false)
  const [recordBusy, setRecordBusy] = createSignal(false)
  const [audioMuted, setAudioMuted] = createSignal(true)
  // Undefined until the probe of the browser answers.
  const [canDecodeAudio, setCanDecodeAudio] = createSignal<boolean>()
  const [activityOpen, setActivityOpen] = createSignal(false)
  const [captureShortcuts, setCaptureShortcuts] = createSignal(false)
  const [keycapHudEnabled, setKeycapHudEnabled] = createSignal(false)
  const [playing, setPlaying] = createSignal<MediaRecordingSummary>()
  const [view, setView] = createSignal<ComputerViewSize>(HIDDEN_STREAM_VIEW, { equals: sameView })

  const stableWorkerId = createMemo(() => props.workerId)
  const stableTabId = createMemo(() => props.tabId)
  const onScreen = createMemo(() => props.onScreen)
  const documentVisible = useDocumentVisibility()

  // The user can see the live desktop. The stream sends frames only while this holds.
  const showsDesktop = createMemo(() => onScreen() && documentVisible() && playing() === undefined)

  const activeDisplayId = createMemo(() => {
    const displays = state()?.displays ?? []
    return requestedDisplayId()
      || state()?.activeDisplayId
      || props.displayId
      || (displays.find(d => d.primary) ?? displays[0])?.displayId
      || ''
  })

  // The size that the stream needs. A picture of real size has one pixel for each unit of the
  // desktop, also outside of the part that the pane shows.
  const streamView = createMemo((): ComputerViewSize => {
    if (!showsDesktop())
      return HIDDEN_STREAM_VIEW
    const display = scaleMode() === 'actual'
      ? state()?.displays.find(d => d.displayId === activeDisplayId())
      : undefined
    return display && display.logicalWidth > 0 && display.logicalHeight > 0
      ? { width: display.logicalWidth, height: display.logicalHeight, devicePixelRatio: view().devicePixelRatio }
      : view()
  }, undefined, { equals: sameView })

  const sessionGeneration = createMemo(() => session().sessionGeneration)
  const cleared = createMemo(() => session().cleared)
  const viewerCanSendInput = createMemo(() => session().canSendInput)

  let root!: HTMLDivElement
  let stream: ComputerStreamHandle | undefined
  let input: ComputerInputQueue | undefined
  let viewportApi: ComputerViewportImperative | undefined
  let mediaDecoder: MediaStreamDecoder | undefined
  let takeControlButton: HTMLButtonElement | undefined
  let closeGraceTimer: ReturnType<typeof setTimeout> | undefined
  let activeStreamKey: string | undefined

  const audioPlayer = new MediaAudioPlayer({
    onError: message => log.debug('computer audio playback error', { tabId: props.tabId, message }),
  })
  onCleanup(() => audioPlayer.dispose())
  void probeMediaCodecs()
    .then(probe => setCanDecodeAudio(probe.audioCodecs.includes(AudioCodec.OPUS)))
    .catch((err: unknown) => log.debug('a computer audio codec probe failed', { err }))

  // An empty ID in the state means that the tab has no agent now. The payload of the tab can be older.
  const effectiveBoundAgentId = () => state()?.boundAgentId ?? props.boundAgentId
  const boundAgentName = () => {
    const id = effectiveBoundAgentId()
    return id ? browserActorLabel(props.resolveTab(id)) : undefined
  }

  const recording = () => state()?.recording === true

  const picker = useComputerPicker({
    workerId: stableWorkerId,
    tabId: stableTabId,
    onScreen,
    live: () => showsDesktop() && !cleared(),
    archived: () => props.archived,
    accountEpoch,
    state,
    activeDisplayId,
    agents: () => props.agents,
    onShowAgent: agentId => props.onShowAgent(agentId),
    captureDesktopRect: async (rect, displayId) => viewportApi?.captureDesktopRect(rect, displayId),
    root: () => root,
  })

  // The desktop gets each key only while the viewport sends it. A chord on the toolbar,
  // or during Point & Ask, stays with LeapMux.
  // oxlint-disable-next-line solid/reactivity -- each key press calls the condition again
  onCleanup(suspendBindings(() => captureShortcuts() && viewportApi?.sendsKeys() === true))

  // Focus the root and never the viewport, so a step in the history sends no key to the desktop.
  const focusPane = (): boolean => {
    if (!onScreen() || playing())
      return false
    root.focus({ preventScroll: true })
    return true
  }
  createEffect(() => {
    onCleanup(registerComputerPane(root, { toggleElementPicker: picker.togglePicker, focusPane }, stableTabId()))
  })

  const refreshAvailability = () => {
    const workerId = props.workerId
    if (!workerId)
      return
    void workerComputer.getComputerAvailability(workerId, {})
      .then((avail) => {
        if (props.workerId === workerId)
          computerStore.setAvailability(workerId, avail)
      })
      .catch((err: unknown) => log.debug('getComputerAvailability failed', { workerId, err }))
  }

  createEffect(on([stableWorkerId, accountEpoch], ([workerId]) => {
    if (workerId)
      refreshAvailability()
  }))

  // The last refusal that the user read. An accepted batch ends it.
  let reportedRefusal: string | undefined
  createEffect(on([stableWorkerId, stableTabId], ([workerId, tabId]) => {
    if (!workerId)
      return
    const queue = createComputerInputQueue(
      ({ events, ...batch }) => workerComputer.sendComputerInput(workerId, { tabId, ...batch, events: events.map(event => ({ event })) }),
      {
        viewerId,
        getSessionGeneration: sessionGeneration,
        canSend: () => viewerCanSendInput() && showsDesktop(),
        holdsControl: () => session().holdsControl,
        onAccepted: () => {
          reportedRefusal = undefined
        },
        onRefused: (err) => {
          if (explainsItself(err))
            return
          const refusal = formatErrorMessage(err)
          if (refusal !== reportedRefusal)
            showWarnToast('The desktop did not accept your input', err)
          reportedRefusal = refusal
        },
      },
    )
    input = queue
    onCleanup(() => {
      queue.dispose()
      input = undefined
    })
  }))

  // Drop the waiting input when the right to send it ends, or when the generation that it
  // belongs to ends. Every other change of the state leaves the queue alone.
  createEffect(on([viewerCanSendInput, sessionGeneration, showsDesktop], () => input?.clear(), { defer: true }))

  const clearCloseGraceTimer = () => {
    clearTimeout(closeGraceTimer)
    closeGraceTimer = undefined
  }

  const closeStream = () => {
    clearCloseGraceTimer()
    const currentStream = stream
    stream = undefined
    activeStreamKey = undefined
    currentStream?.close()
    audioPlayer.flush()
  }

  // The recording status that the user knows. A pane that mounts takes it from the last
  // state in the store. Without one, the first state gives it, and warns about nothing.
  let knownRecordingStatus: string | undefined
  createEffect(on(stableTabId, () => {
    knownRecordingStatus = state()?.recordingStatus
  }))

  const handleClearFrame = (notice: ComputerClearNotice) => {
    if (notice.streamEnded) {
      audioPlayer.endStream()
      input?.clear()
    }
    else {
      audioPlayer.clearFrame(notice.sessionGeneration > 0n ? notice.sessionGeneration : undefined)
      // The Worker released every held button before it sent the notice.
      input?.abandon()
    }
    viewportApi?.handleClearFrame(notice)
    // The decoder reads the clear of the viewport on another port than the frames, so that
    // clear can remove a newer picture. A desktop that does not change sends no other one.
    if (!notice.streamEnded)
      stream?.sendFeedback({ requestKeyframe: true })
  }

  const handleState = (st: ComputerState) => {
    if (st.recordingStatus && knownRecordingStatus !== undefined && knownRecordingStatus !== st.recordingStatus)
      showWarnToast('Recording stopped', new Error(st.recordingStatus))
    knownRecordingStatus = st.recordingStatus
    setRequestedDisplayId(undefined)
  }

  // An archived workspace gets no stream, because the Worker refuses each one.
  const streamKey = createMemo(() => {
    const workerId = stableWorkerId()
    return workerId && !props.archived
      ? `${accountEpoch()}\0${streamGeneration()}\0${workerId}\0${stableTabId()}`
      : undefined
  })

  createEffect(on([streamKey, onScreen], ([nextKey, visible]) => {
    if (activeStreamKey !== nextKey)
      closeStream()

    if (!visible) {
      // Close the stream after a while. Until then, `streamView` pauses its frames.
      audioPlayer.flush()
      setPlaying(undefined)
      if (stream && closeGraceTimer === undefined)
        closeGraceTimer = setTimeout(closeStream, STREAM_HIDDEN_GRACE_MS)
      return
    }

    clearCloseGraceTimer()
    if (nextKey === undefined || stream)
      return
    stream = openComputerStream(
      stableWorkerId(),
      stableTabId(),
      {
        viewerId,
        view: streamView(),
        enableAudio: !audioMuted(),
      },
      {
        onState: handleState,
        onMediaPacket: (delivery) => {
          if (delivery.packet.packet.case === 'audio') {
            if (!cleared() && onScreen() && documentVisible())
              audioPlayer.pushPacket(delivery.packet.packet.value)
            return
          }
          viewportApi?.handleMedia(delivery)
        },
        onKeycap: ev => viewportApi?.handleKeycap(ev),
        onClearFrame: handleClearFrame,
        // The policy or a permission of the host can explain the refusal.
        onPreconditionFailed: refreshAvailability,
        mediaDecoder: () => mediaDecoder,
      },
    )
    activeStreamKey = nextKey
  }))
  onCleanup(closeStream)

  createEffect(on(streamView, next => stream?.update({ view: next }), { defer: true }))

  const onSelectDisplay = (displayId: string) => {
    // The menu of the displays can be open when another viewer takes the control.
    if (displayId === activeDisplayId() || session().displayDisabledReason !== undefined)
      return
    setRequestedDisplayId(displayId)
    stream?.selectDisplay(displayId)
  }

  // The player and the stream start muted, as `audioMuted` does.
  createEffect(on(audioMuted, (muted) => {
    audioPlayer.setMuted(muted)
    stream?.update({ enableAudio: !muted })
  }, { defer: true }))
  const onToggleAudio = () => {
    if (canDecodeAudio() === true)
      setAudioMuted(muted => !muted)
  }

  // The menu gives the focus back to its button when it closes, so the desktop takes the
  // keyboard after that.
  let focusDesktopAfterMenu = false
  const onToggleCaptureShortcuts = () => {
    focusDesktopAfterMenu = setCaptureShortcuts(v => !v)
  }
  const onOverflowMenuClosed = () => {
    if (focusDesktopAfterMenu)
      viewportApi?.focusKeyboard()
    focusDesktopAfterMenu = false
  }

  /**
   * Ask the Worker for a change of the control. The answer is not applied here: the
   * stream delivers the new state, and a late answer would replace a newer one.
   */
  const runSetControl = (req: {
    controller: ComputerController
    privateEntry: boolean
    explicitHandback: boolean
    sessionGeneration: bigint
  }, errorTitle: string) => {
    if (!props.workerId || props.archived || controlBusy())
      return
    if (req.sessionGeneration === 0n) {
      showWarnToast(errorTitle, new Error('Waiting for the computer session to connect.'))
      return
    }
    setControlBusy(true)
    void workerComputer.setComputerControl(props.workerId, {
      tabId: props.tabId,
      controller: req.controller,
      privateEntry: req.privateEntry,
      explicitHandback: req.explicitHandback,
      sessionGeneration: req.sessionGeneration,
      viewerId,
    }).catch((err: unknown) => {
      showWarnToast(errorTitle, err)
    }).finally(() => setControlBusy(false))
  }

  const handleTakeControl = () => {
    input?.clear()
    runSetControl({
      controller: ComputerController.VIEWER,
      privateEntry: false,
      explicitHandback: false,
      sessionGeneration: sessionGeneration(),
    }, 'Cannot take control of this computer')
  }

  const handleHandBack = (gen: bigint) => {
    input?.clear()
    runSetControl({
      // An observer cannot give the control to an agent, and without a binding no agent can take it.
      controller: session().observeOnly || !effectiveBoundAgentId()
        ? session().idleController
        : ComputerController.AGENT,
      privateEntry: false,
      explicitHandback: true,
      sessionGeneration: gen,
    }, 'Cannot hand back control of this computer')
  }

  const handleTogglePrivateEntry = (nextPrivateEntry: boolean) => {
    input?.clear()
    if (nextPrivateEntry)
      audioPlayer.flush()
    runSetControl({
      controller: ComputerController.VIEWER,
      privateEntry: nextPrivateEntry,
      explicitHandback: false,
      sessionGeneration: sessionGeneration(),
    }, nextPrivateEntry ? 'Cannot enter Private Entry' : 'Cannot exit Private Entry')
  }

  const handleBindAgent = (agentId: string) => {
    if (!props.workerId || agentId === effectiveBoundAgentId())
      return
    void workerComputer.bindComputerTab(props.workerId, {
      tabId: props.tabId,
      boundAgentId: agentId,
    }).catch((err: unknown) => {
      showWarnToast('Cannot bind this computer tab to that agent', err)
    })
  }

  const handleToggleRecording = () => {
    const gen = sessionGeneration()
    if (!props.workerId || props.archived || recordBusy() || gen === 0n)
      return
    const stopping = recording()
    setRecordBusy(true)
    void workerComputer.setComputerRecording(props.workerId, {
      tabId: props.tabId,
      sessionGeneration: gen,
      active: !stopping,
    }).catch((err: unknown) => {
      showWarnToast(stopping ? 'Cannot stop recording' : 'Cannot start recording', err)
    }).finally(() => setRecordBusy(false))
  }

  const capture = useComputerArtifactCapture({
    workerId: stableWorkerId,
    tabId: stableTabId,
    archived: () => props.archived,
    activeDisplayId,
    onOpenArtifact: () => props.onOpenArtifact,
  })
  const handleSavePickCrop = async (open: PickWithPicture): Promise<void> => {
    if (picker.canUseOpenPick(open))
      await capture.savePickCrop(open)
  }

  const suggestions = createMemo(() => {
    if (effectiveBoundAgentId())
      return []
    return browserBindSuggestions({
      agents: props.agents.agents(),
      ownerTabId: props.ownerTabId,
      server: undefined,
    })
  })

  const onCheckAgain = () => {
    refreshAvailability()
    setStreamGeneration(n => n + 1)
  }

  return (
    <div
      ref={root}
      class={styles.pane}
      tabIndex={-1}
      data-testid="computer-pane"
      data-computer-pane=""
      data-command-page
      data-tab-id={props.tabId}
      data-viewer-id={viewerId}
    >
      <ComputerToolbar
        state={state()}
        activeDisplayId={activeDisplayId()}
        displayDisabledReason={session().displayDisabledReason}
        scaleMode={scaleMode()}
        telemetry={cleared() ? undefined : telemetry()}
        picking={picker.pickerActive()}
        pickerEnabled={picker.pickerEnabled()}
        recording={recording()}
        recordEnabled={session().canRecord}
        recordBusy={recordBusy()}
        screenshotEnabled={session().canInteractLive}
        screenshotBusy={capture.screenshotBusy()}
        audioMuted={audioMuted()}
        audioEnabled={session().canInteractLive && canDecodeAudio() === true}
        audioUnavailableReason={canDecodeAudio() === false ? NO_AUDIO_DECODER_REASON : undefined}
        activityOpen={activityOpen()}
        captureShortcuts={captureShortcuts()}
        keycapHudEnabled={keycapHudEnabled()}
        boundAgentId={effectiveBoundAgentId()}
        directory={props.agents}
        suggestions={suggestions()}
        disabledReason={props.archived ? 'This workspace is archived.' : undefined}
        onSelectDisplay={onSelectDisplay}
        onSelectScale={setScaleMode}
        onBindAgent={handleBindAgent}
        onTogglePicker={picker.togglePicker}
        onScreenshot={capture.saveScreenshot}
        onToggleRecording={handleToggleRecording}
        onToggleAudio={onToggleAudio}
        onToggleActivity={() => setActivityOpen(v => !v)}
        onToggleCaptureShortcuts={onToggleCaptureShortcuts}
        onOverflowMenuClosed={onOverflowMenuClosed}
        onToggleKeycapHud={() => setKeycapHudEnabled(v => !v)}
        onRequestKeyframe={() => stream?.sendFeedback({ requestKeyframe: true })}
        onRefreshPreflight={refreshAvailability}
      />

      {/* The last state of an archived session is history: nobody controls the desktop. */}
      <Show when={!props.archived}>
        <ComputerControlBanner
          state={state()}
          session={session()}
          picking={picker.pickerActive()}
          busy={controlBusy()}
          agentBound={effectiveBoundAgentId() !== ''}
          boundAgentName={boundAgentName()}
          onTakeControl={handleTakeControl}
          onHandBack={handleHandBack}
          onTogglePrivateEntry={handleTogglePrivateEntry}
          takeControlRef={(el) => { takeControlButton = el }}
        />
      </Show>

      <div class={styles.content}>
        <ComputerViewport
          active={showsDesktop()}
          cleared={cleared()}
          clearedMessage={session().clearedMessage}
          interruption={session().interruption}
          privateEntry={session().privateEntry}
          agentControls={session().controller === ComputerController.AGENT}
          scaleMode={scaleMode()}
          displays={state()?.displays ?? []}
          inputEnabled={viewerCanSendInput()}
          picking={picker.pickerActive()}
          pickerScope={picker.pickerScope()}
          hoverPick={picker.hoverPick()}
          captureShortcuts={captureShortcuts()}
          keycapHudEnabled={keycapHudEnabled()}
          viewportRef={(api) => { viewportApi = api }}
          onDecoderRestart={() => setStreamGeneration(n => n + 1)}
          mediaDecoderRef={(decoder) => { mediaDecoder = decoder }}
          onViewSize={setView}
          onMediaFeedback={({ streamEpoch, ...feedback }) => stream?.sendFeedback(feedback, streamEpoch)}
          onTelemetry={setTelemetry}
          onInput={event => input?.push(event)}
          onWake={point => input?.wake(point)}
          onPressWhileLocked={() => takeControlButton?.focus()}
          onPickerHover={picker.hitTestHover}
          onPickerHoverLeave={picker.clearHover}
          onPickPoint={(point, displayId) => { void picker.pickAtPoint(point, displayId) }}
          onPickRegion={picker.pickRegion}
          onReleaseShortcutCapture={() => setCaptureShortcuts(false)}
        />

        <Show when={!props.archived}>
          <ComputerStatusView
            onScreen={onScreen() && !props.archived}
            workerId={props.workerId}
            tabId={props.tabId}
            mode={props.mode}
            availability={availability()}
            state={state()}
            session={session()}
            connection={connection()}
            connectionError={connectionError()}
            onCheckAgain={onCheckAgain}
          />
        </Show>

        <Show when={picker.openPick()} keyed>
          {open => (
            <ComputerPickPopover
              workerId={props.workerId}
              recognition={open.recognition}
              pick={open.pick}
              cropPng={open.cropPng}
              anchor={() => viewportApi?.desktopRectToPane(open.pick.bounds) ?? null}
              boundAgentId={effectiveBoundAgentId()}
              directory={props.agents}
              suggestions={suggestions()}
              onSend={send => picker.sendOpenPick(open, send)}
              archived={props.archived}
              onSaveCrop={() => handleSavePickCrop(open)}
              onDismiss={picker.dismissPick}
            />
          )}
        </Show>

        <Show when={activityOpen()}>
          <ComputerActivityPanel
            workerId={props.workerId}
            tabId={props.tabId}
            sessionGeneration={sessionGeneration()}
            auditSeq={state()?.auditSeq ?? 0n}
            live={!isClearedComputerStatus(session().status)}
            recording={recording()}
            activeRecordingId={state()?.activeRecordingId ?? ''}
            agentName={id => browserActorLabel(props.resolveTab(id))}
            onPlay={(rec) => {
              setActivityOpen(false)
              setPlaying(rec)
            }}
            onClose={() => setActivityOpen(false)}
          />
        </Show>

        <Show when={playing()} keyed>
          {rec => (
            <MediaRecordingPlayer
              recordingId={rec.recordingId}
              startUnixMs={rec.startUnixMs}
              endUnixMs={rec.endUnixMs}
              archived={props.archived}
              testIdPrefix="computer-recording"
              readRecording={read => workerComputer.readComputerRecording(props.workerId, { tabId: props.tabId, read })}
              onSaveFrame={payload => capture.saveRecordingFrame(rec, payload)}
              onSaveClip={capture.saveRecordingClip}
              onClose={() => setPlaying(undefined)}
            />
          )}
        </Show>
      </div>
    </div>
  )
}
