import type { Component } from 'solid-js'
import type { AgentComposerActionStateStore } from './agentComposerActionState'
import type { SteerRequest } from './agentInputQueuePolicy'
import type { AttachmentFiles } from './attachmentIngestion'
import type { FileAttachment } from './attachments'
import type { FileDropMode } from './ChatDropZone'
import type { ControlAnswerGroupHandler, ControlAnswerHandler, EditorContentRef } from './controls/types'
import type { EditorInsert } from './markdownEditor/editorRefHandlers'
import type { EditorFocusRequest, MarkdownEditorAttachments } from './markdownEditor/MarkdownEditor'
import type { ProviderSettingChangeHandler } from './providerSettings'
import type { BeginQueueEdit } from './queueEditSession'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { WorkingTreeInfo } from '~/components/common/WorkingTree'
import type { BranchMenuActions } from '~/components/workspace/branchActions'
import type { AgentInfo, AgentInputProcessRecovery, AgentInputQueueSnapshot, QueuedAgentInput } from '~/generated/proto/leapmux/v1/agent_pb'
import type { AgentSettingsSnapshot } from '~/lib/completion/agentSettings'
import type { CompletionConfig, CompletionTargetContext, CompletionTriggerKind } from '~/lib/completion/types'
import type { SendChord } from '~/lib/editor/keyboardPlugins'
import type { PickerMode } from '~/lib/shortcuts/commands'
import type { AgentSessionInfo } from '~/stores/agentSession.store'
import type { PromptSuggestion } from '~/stores/chatPromptSuggestion'
import type { TurnRetryOffer } from '~/stores/chatTurnRetryOffer'
import type { ControlRequest } from '~/stores/control.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { TabDetails } from '~/stores/tab.helpers'
import type { AgentRestartAction, Tab } from '~/stores/tab.types'
import Pause from 'lucide-solid/icons/pause'
import Play from 'lucide-solid/icons/play'
import SendHorizontal from 'lucide-solid/icons/send-horizontal'
import Square from 'lucide-solid/icons/square'
import { batch, createEffect, createMemo, createSignal, on, onCleanup, Show, untrack, useContext } from 'solid-js'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { ContextSelectionComposer } from '~/components/common/ContextSelectionActions'
import { dismissPopoversInSubtree } from '~/components/common/dismissPopovers'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { openBtwSideChat } from '~/components/sidechat/btwSideChat'
import { SideChatCard } from '~/components/sidechat/SideChatCard'
import { usePreferences } from '~/context/PreferencesContext'
import { AgentActivityState, AgentInputQueuePauseReason, AgentInputState, AgentProvider, AgentStatus, QueuedInputDispatch } from '~/generated/proto/leapmux/v1/agent_pb'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { loadAgentCommands } from '~/lib/completion/sources/skillSource'
import { EDITOR_MIN_HEIGHT } from '~/lib/editor/editorMinHeight'
import { keepFocusOnPress } from '~/lib/focusRetention'
import { flavorFromOs } from '~/lib/paths'
import { rateLimitResetTooltip, rateLimitStatusLabel } from '~/lib/rateLimitUtils'
import { dismissSoftKeyboard } from '~/lib/softKeyboard'
import { utf8ByteLength } from '~/lib/validate'
import { validRecovery } from '~/models/agentInputRecovery'
import { registerEditorRef } from '~/stores/editorRef.store'
import { registerChatPanel, unregisterChatPanel } from '~/stores/focusedChatPanel.store'
import { repoGitView } from '~/stores/repoGit'
import { SideChatsContext } from '~/stores/sideChats.store'
import { optionValuesFromGroups } from '~/stores/tab.helpers'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { hideInNarrowComposer } from '~/styles/shared.css'
import { iconSize } from '~/styles/tokens'
import { createAgentComposerActionStateStore } from './agentComposerActionState'
import { useAgentInfoCard } from './AgentInfoCard'
import { AgentInputQueue } from './AgentInputQueue'
import { AgentInputQueuePauseBanner } from './AgentInputQueuePauseBanner'
import { isDeliveryFailedState, queueHeadIndex, requiresLoginRecovery } from './agentInputQueuePolicy'
import { ATTACHMENT_READ_PENDING_WARNING } from './attachmentIngestion'
import { ANY_FILE_ATTACHMENT_CAPABILITIES, clearAttachments, getAttachments, hasPendingAttachmentReads } from './attachments'
import { AttachmentStrip } from './AttachmentStrip'
import { composerAttachments } from './AttachmentStrip.css'
import * as styles from './ChatView.css'
import { ComposerPlusMenu } from './composer/ComposerPlusMenu'
import { ComposerScheduleControl } from './composer/ComposerScheduleControl'
import { ComposerStatusBar } from './composer/ComposerStatusBar'
import { clearScheduleDraft, getScheduleDraft, hydrateScheduleDraft, isScheduleDraftReady, prepareScheduleDraft, scheduleDraftEpoch, scheduleDraftMetadataRecords, setScheduleDraft as storeScheduleDraft } from './composer/scheduleDrafts'
import { checkSchedule, datetimeLocalOf, EMPTY_SCHEDULE, scheduleRefusalMessage } from './composer/scheduleSend'
import { ControlRequestActions, ControlRequestContent } from './ControlRequestBanner'
import { useControlResponseHandling } from './controlResponseHandling'
import { actionButtonClass } from './controls/ControlActionRow'
import { createControlAnswerState } from './controls/types'
import { FailedTurnFailoverBanner } from './FailedTurnFailoverBanner'
import { MarkdownEditor } from './markdownEditor/MarkdownEditor'
import { observeComposerLayout } from './observeComposerLayout'
import { PendingQuestionsBanner } from './PendingQuestionsBanner'
import { PreviousAttemptDialog } from './PreviousAttemptDialog'
import { PromptSuggestionChip } from './PromptSuggestionChip'
import { permissionPresetController, permissionPresetsFromProto } from './providerSettings'
import { createQueueEditSession } from './queueEditSession'
import {
  OPTION_ID_MODEL,
  optionGroup,
  selectedModelContextWindow,
} from './settingsGroups'
import { TurnRetryOfferBanner } from './TurnRetryOfferBanner'
import { useChatAttachments } from './useChatAttachments'
import { useEditorMinHeight } from './useEditorMinHeight'
import { ContextUsageGrid } from './widgets/ContextUsageGrid'

export interface AgentEditorPanelProps {
  onFailover?: (() => void) | undefined
  failedTurnSeq?: bigint | undefined
  failedTurnSummary?: string | undefined
  /** Whether the panel is currently shown and interactive (defaults to `true`). */
  active?: boolean
  /** Runs when composer DOM mutations, draft swaps, or layout updates change panel height. */
  onLayoutChange?: () => void
  /** See `MarkdownEditorProps.suppressAutoFocus`. Forwarded unchanged. */
  suppressAutoFocus?: () => boolean
  agentId: string
  /** Workspace ID owning this agent tab (used by completion mention ranking). */
  workspaceId?: string | undefined
  /** Shell-owned request state that survives focus changes and retires with the agent tab. */
  actionStateStore?: AgentComposerActionStateStore
  agent?: AgentInfo
  /**
   * Why the composer accepts no input, when it does not (e.g. a non-steerable
   * subagent). Its PRESENCE is what disables the composer, so a dead box with no
   * stated reason is unrepresentable -- and every surface that states it (the
   * editor's placeholder, the `[+]` menu's attach item, each settings submenu)
   * shows this one resolved string rather than inventing its own wording.
   */
  disabledReason?: string
  /** Send a message. `scheduledAt` is the wire schedule, or empty for none. */
  onSendMessage: (content: string, attachments?: FileAttachment[], scheduledAt?: string) => void | Promise<void>
  /**
   * Send a message and deliver it into the running turn at once: steer it, or
   * preempt the turn for it (see `SteerRequest`). The composer calls it for
   * the send chord that steers (see the `steerOnSend` preference). Omit it to
   * make both send chords send plainly.
   */
  onSendMessageNow?: (content: string, attachments: FileAttachment[] | undefined, request: SteerRequest) => void | Promise<void>
  /**
   * Retry an exact unanswered send. False means no such attempt exists, so an
   * expired schedule stays in the composer instead of sending immediately.
   */
  onRetryPendingSend?: (content: string, attachments: FileAttachment[], scheduledAt: string) => Promise<boolean>
  inputQueue?: AgentInputQueueSnapshot
  /** When the queue panel shows the row of an input (see AgentInputQueueProps.revealTimeOf). */
  inputQueueRevealTime?: (inputId: string) => number | undefined
  queueClientId?: string
  /**
   * The title of a tab that the browser holds, by its id. A queued message from
   * another agent states its sender by the title of the sender's tab.
   */
  tabTitle?: (tabId: string) => string | undefined
  onBeginQueueEdit?: BeginQueueEdit
  /**
   * Save the open edit. `scheduledAt` is undefined to keep the stored
   * schedule, empty to clear it, or the new wire schedule.
   */
  onUpdateQueueItem?: (agentId: string, item: QueuedAgentInput, text: string, attachments: FileAttachment[], scheduledAt: string | undefined) => Promise<void>
  // Each queue command takes the agent beside the item, because a queued item
  // states no agent: the snapshot that holds it belongs to one.
  onCancelQueueEdit?: (agentId: string, item: QueuedAgentInput) => Promise<void>
  onDeleteQueueItem?: (agentId: string, item: QueuedAgentInput) => Promise<void>
  onMoveQueueItem?: (agentId: string, item: QueuedAgentInput, beforeInputId: string) => Promise<void>
  onRetryQueueItem?: (agentId: string, item: QueuedAgentInput, confirmUncertain: boolean) => Promise<void>
  onSteerQueueItem?: (agentId: string, item: QueuedAgentInput) => Promise<void>
  onPreemptQueueItem?: (agentId: string, item: QueuedAgentInput) => Promise<void>
  onSetQueuePaused?: (agentId: string, paused: boolean) => Promise<void>
  onRecoverInputProcess?: (recovery: AgentInputProcessRecovery) => void
  focusRef?: (focus: EditorFocusRequest) => void
  controlRequests?: ControlRequest[]
  /** Whether the reader opened this agent's non-blocking questions. */
  questionsOpen?: boolean
  onQuestionsOpenChange?: (open: boolean) => void
  /** Delivers ONE answer for a request instance: a decision, or a recording. */
  onControlAnswer?: ControlAnswerHandler
  /** Delivers answers for a group of pending non-blocking questions as one response. */
  onControlAnswerGroup?: ControlAnswerGroupHandler
  /** Single dispatcher for all settings panel changes (model/effort/permissionMode/optionGroup). */
  onSettingChange?: ProviderSettingChangeHandler
  restartAction?: AgentRestartAction | undefined
  /**
   * Requests interruption and settles after the owner reports any delivery
   * failure. The panel keeps its loading state for this complete interval.
   */
  onInterrupt?: () => void | Promise<void>
  /**
   * Whether Interrupt can target this agent alone. Omit (or pass true) for a
   * root agent; pass false for a subagent tab whose provider cannot interrupt a
   * single subagent, which hides the button instead of offering a click that
   * can only fail.
   */
  canInterrupt?: boolean
  settingsLoading?: boolean
  /** The live turn-retry offer that the worker made, or undefined when it made none. */
  turnRetryOffer?: TurnRetryOffer
  promptSuggestion?: PromptSuggestion
  onDismissPromptSuggestion?: () => void
  /**
   * Stop the offered attempt and send its input again on the offered model.
   * It resolves true when the worker accepts the retry and false when the
   * worker refuses it. The handler reports a refusal itself, and it must never
   * reject.
   *
   * Omit it on a surface that cannot retry. The panel then shows no offer,
   * because a "Retry with" button that can do nothing must not appear.
   */
  onRetryTurn?: (turnId: string, model: string) => Promise<boolean>
  agentSessionInfo?: AgentSessionInfo
  tabDetails?: TabDetails
  /** The activity level the Worker last published; the Interrupt button reads it. */
  agentActivity?: AgentActivityState
  /**
   * Every branch-menu action for the agent's repo, already bound to that
   * branch. Wired from the shell, which built them over the BranchRef the
   * agent's git status + worker id resolve to. Undefined leaves the branch
   * chip non-interactive.
   */
  branchActions?: BranchMenuActions
  /**
   * The Worker the agent's branch is checked out on. The branch menu lists
   * THAT Worker's agent providers and shells, not the ones already loaded for
   * whichever tab is focused.
   */
  branchWorkerId?: string
  /**
   * Why the branch actions are unusable (e.g. worker offline), or undefined
   * when usable. Every action needs the Worker, so one reason covers them all.
   */
  branchDisabledReason?: string
  /** Repo-keyed git store for branch label and info-card flags. */
  repoGitStore: ReturnType<typeof createRepoGitStore>
  /** Tab git identity for {@link repoGitView} (includes `workingDir` for file tabs). */
  gitTab?: Pick<Tab, 'workerId' | 'gitToplevel' | 'workingDir'>
  /** Height of the parent container, used for max editor height calculation. */
  containerHeight?: number
  /**
   * Ref to expose the handler of a file drop beside the editor (`ChatDropZone`). It adds
   * the files, and sends them when the drop held Shift and `onFileDropModeChange` last
   * answered `attachOrSend`.
   */
  dropFilesRef?: (fn: (dataTransfer: DataTransfer, shiftKey: boolean) => Promise<void>) => void
  /** Notifies the host whenever the effect of a file drop changes. */
  onFileDropModeChange?: (mode: FileDropMode) => void
}

/**
 * Swallows the rejection of a queue RPC.
 *
 * `runQueueRpc` in `~/components/shell/agentInputQueueOperations` already shows
 * the failure to the user and then rethrows, so every caller here owes the
 * promise a handler and owes the user nothing further. One helper, so the
 * reason is stated once rather than at each call site.
 */
function fireQueueRpc(call: Promise<unknown> | undefined): void {
  void call?.catch(() => {})
}

/**
 * The queue's pause toggle, which shares the composer's action cluster with
 * Interrupt and Send.
 *
 * `hideInNarrowComposer` hides the word below `sm`, so the three buttons shrink to
 * icons together on a phone and the cluster stops crowding the `[+]` button.
 * The tooltip carries the name once the word is gone -- and, through
 * `ariaLabel`, so does the accessibility tree, which reads nothing from a
 * `display: none` label.
 */
const AgentInputQueuePauseButton: Component<{
  paused: boolean
  busy: boolean
  onToggle: () => void
}> = (props) => {
  const label = () => {
    if (!props.paused)
      return 'Pause Queue'
    return 'Resume Queue'
  }
  return (
    <Tooltip text={label()} ariaLabel>
      <button
        type="button"
        class={actionButtonClass(true)}
        disabled={props.busy}
        onMouseDown={keepFocusOnPress}
        onClick={() => props.onToggle()}
        data-testid="queue-pause-button"
      >
        <Icon
          icon={props.paused
            ? Play
            : Pause}
          size="sm"
        />
        <span class={hideInNarrowComposer}>{label()}</span>
      </button>
    </Tooltip>
  )
}

export const AgentEditorPanel: Component<AgentEditorPanelProps> = (props) => {
  const [previousAttempt, setPreviousAttempt] = createSignal<{ agentId: string, workerId: string }>()
  createEffect(on(() => [props.agentId, props.active] as const, () => {
    setPreviousAttempt(undefined)
  }, { defer: true }))

  let panelRef: HTMLDivElement | undefined
  const active = createMemo(() => props.active !== false)
  const [_editorContentHeight, setEditorContentHeight] = createSignal(0)
  const [hasContent, setHasContent] = createSignal(false)
  let fileInputRef: HTMLInputElement | undefined
  // The shell reuses this panel across focused agent tabs. Each action state
  // therefore belongs to an agent ID, so tab B never inherits tab A's request.
  const actionStates = untrack(() => props.actionStateStore) ?? createAgentComposerActionStateStore()
  const actionState = () => actionStates.forAgent(props.agentId)
  // Each sending signal stays true for a debounce window after `stop()`, so a
  // spinner that appears never flashes away.
  const sending = () => actionState().sending.loading()
  // Whether the enqueue RPC is still in flight. Every attachment path reads
  // THIS, never `sending()`: the debounce window that steadies the spinner must
  // never refuse a paste, a drop, or the file picker, because the enqueue
  // usually finishes in milliseconds and the user gets a dead composer for the
  // rest of the second.
  const enqueueInFlight = () => actionState().enqueueInFlight()
  const interrupting = () => actionState().interrupting.loading()
  const handleInterruptClick = () => {
    // The click must settle the tab that sent this request, even after focus moves.
    const state = actionState()
    state.interrupting.start()
    const stopLoading = () => state.interrupting.stop()
    // The callback owner reports delivery failures. The panel only tracks when
    // the request settles, so success and failure both release the button.
    try {
      void Promise.resolve(props.onInterrupt?.()).then(stopLoading, stopLoading)
    }
    catch {
      stopLoading()
    }
    // The press leaves the composer focused, so the keyboard would sit over the
    // output the user stopped the agent to read. `keepFocusOnPress` on the button
    // makes the composer the active element on Chrome and Firefox, which focus a
    // pressed button. The send path reads the same state through `decideSendFocus`.
    dismissSoftKeyboard()
  }
  // A paused queue changes what Send DOES, and it is what the banner and the
  // two pause toggles state. ONE accessor answers the question for all four, so
  // a change to the source or to the default cannot reach three of them and
  // miss the fourth.
  // The worker pauses a queue exactly when it states a pause reason.
  const queuePauseReason = () => props.inputQueue?.pauseReason ?? AgentInputQueuePauseReason.UNSPECIFIED
  const queuePaused = () => queuePauseReason() !== AgentInputQueuePauseReason.UNSPECIFIED
  // ONE in-flight mark for queue pause changes, shared by the banner's Resume,
  // the composer's toggle, and `TileRenderer`'s `advanceFocusedInputQueue`.
  // Neither button updates optimistically -- `queuePaused()` moves only when
  // the Worker's snapshot lands -- so both still read "Resume" for the whole
  // round trip, which is what invites a second press. The state converges
  // either way, because the RPC carries an absolute boolean; the cost is that
  // `runQueueRpc` raises one warn toast per failure, so two presses of one
  // intent raise two toasts.
  //
  // A plain signal, NOT `createLoadingSignal`. That hook holds `loading` true
  // for a one-second debounce after `stop()`, which steadies a spinner but
  // would leave this toggle dead for a second after a flip that normally
  // settles in milliseconds.
  const pauseInFlight = () => actionState().pauseInFlight() || actionState().advanceInFlight()
  // Never rejects: `runQueueRpc` already warned the user about a failure.
  const setQueuePaused = async (agentId: string, paused: boolean): Promise<void> => {
    const state = actionStates.forAgent(agentId)
    if (state.pauseInFlight() || state.advanceInFlight())
      return
    const callback = props.onSetQueuePaused
    if (!callback)
      return
    state.setPauseInFlight(true)
    try {
      await callback(agentId, paused)
    }
    catch {}
    finally {
      state.setPauseInFlight(false)
    }
  }

  const currentProviderLabel = () => agentProviderLabel(props.agent?.agentProvider)

  // The reason the composer is dead, resolved ONCE. Both surfaces that state it
  // -- the editor's placeholder and the [+] menu's attach item -- take this
  // resolved string rather than the raw prop, so an absent reason cannot become
  // two different defaults applied in two leaves.
  //
  // There is no separate note above the box. The placeholder sits INSIDE the
  // box the reason is about, so a note above it repeated the same sentence a
  // few pixels higher.
  const disabled = () => !!props.disabledReason
  // The queue controls -- the pause banner and the composer's pause toggle --
  // belong to a composer that takes input. A read-only subagent tab takes no
  // message, so its queue can hold none, and an interrupt that paused that queue
  // must not offer a Resume that the tab cannot use.
  const queueControlsShown = () => !disabled()
  const preferences = usePreferences()
  // The retry confirmation belongs to the dialog below, not to the queue-edit
  // session: it holds the input the user asked to retry, and no edit is open.
  const [uncertainRetry, setUncertainRetry] = createSignal<{ agentId: string, item: QueuedAgentInput }>()
  const recoveryRequired = () => requiresLoginRecovery(props.inputQueue)
  const openInputRecovery = () => {
    const recovery = props.inputQueue?.processRecovery
    if (queueControlsShown() && !pauseInFlight() && validRecovery(recovery))
      props.onRecoverInputProcess?.(recovery)
  }
  const toggleInputQueuePause = () => {
    if (!recoveryRequired() && queueControlsShown())
      void setQueuePaused(props.agentId, !queuePaused())
  }
  const canRetry = (agentId: string, item: QueuedAgentInput) => {
    const items = props.inputQueue?.items ?? []
    const head = items[queueHeadIndex(items)]
    return agentId === props.agentId && queueControlsShown() && !recoveryRequired()
      && head?.id === item.id && head.version === item.version && head.state === item.state
      && !head.editOwnerClientId && isDeliveryFailedState(head.state)
  }
  createEffect(() => {
    const retry = uncertainRetry()
    if (retry && !canRetry(retry.agentId, retry.item))
      setUncertainRetry()
  })
  // The queue-edit session owns the open edit and everything it holds.
  const queueEdit = createQueueEditSession({
    agentId: () => props.agentId,
    inputQueue: () => props.inputQueue,
    clientId: () => props.queueClientId,
    onBeginQueueEdit: () => active()
      ? props.onBeginQueueEdit
      : undefined,
  })

  /**
   * The schedule draft, under the composer's draft key: the agent id for the
   * ordinary composer, and the queue-edit key while an edit is open. The text
   * and the attachments use the same key, so one agent's schedule cannot leak
   * into another's composer, and an edit's schedule cannot leak into the
   * ordinary draft that waits behind it. `scheduleDrafts.ts` holds the store
   * outside the panel, so a draft survives the panel's unmount.
   *
   * A key without a draft shows its default: the schedule that the edited item
   * holds, or no schedule for the ordinary composer. A queue snapshot that
   * re-states the edited item therefore cannot overwrite a schedule that the
   * user applied, and the edit session drops the edit's draft when the edit
   * ends.
   */
  const editingInput = () => queueEdit.activeEditingInput()
  const [documentDraftKey, setDocumentDraftKey] = createSignal<string | null>(null)
  const [persistEditorDraft, setPersistEditorDraft] = createSignal<(key: string, updateMetadata?: () => void) => boolean>()
  const scheduleIdentity = createMemo(
    () => [
      queueEdit.attachmentDraftKey(),
      scheduleDraftEpoch(),
    ] as const,
    undefined,
    {
      equals: (previous, next) => previous?.[0] === next[0] && previous?.[1] === next[1],
    },
  )
  type ScheduleIdentity = ReturnType<typeof scheduleIdentity>
  const [hydratedScheduleIdentity, setHydratedScheduleIdentity] = createSignal<ScheduleIdentity>()
  const [scheduleReadFailure, setScheduleReadFailure] = createSignal<{ identity: ScheduleIdentity, cause: unknown }>()
  const scheduleFetch = createGuardedFetch<ScheduleIdentity, void>({
    fetch: ([key]) => hydrateScheduleDraft(key),
    applySuccess: (_result, identity) => setHydratedScheduleIdentity(identity),
    onError: (cause, identity) => setScheduleReadFailure({ identity, cause }),
  })
  createEffect(on(scheduleIdentity, (identity) => {
    const [key] = identity
    if (isScheduleDraftReady(key)) {
      batch(() => {
        setScheduleReadFailure(undefined)
        setHydratedScheduleIdentity(identity)
      })
      void scheduleFetch.run(null)
      return
    }
    void scheduleFetch.run(identity)
  }))
  const alignedScheduleKeys = new Set<string>()
  let alignedScheduleEpoch = untrack(scheduleDraftEpoch)
  createEffect(on(active, (isActive, wasActive) => {
    if (!isActive) {
      setUncertainRetry(undefined)
      const focused = document.activeElement
      if (panelRef && focused instanceof HTMLElement && panelRef.contains(focused))
        focused.blur()
      dismissPopoversInSubtree(panelRef)
      return
    }
    if (wasActive === false) {
      const identity = untrack(scheduleIdentity)
      if (!isScheduleDraftReady(identity[0])) {
        alignedScheduleKeys.delete(identity[0])
        setHydratedScheduleIdentity(undefined)
        void scheduleFetch.run(identity)
      }
    }
  }))
  const scheduleHydrated = () => {
    const identity = scheduleIdentity()
    const failure = scheduleReadFailure()
    // Retry remounts both the composer and editor, which share this read.
    if (failure?.identity === identity)
      throw failure.cause
    return hydratedScheduleIdentity() === identity && documentDraftKey() === queueEdit.attachmentDraftKey()
  }

  // Restore one lifetime for text and metadata after both reads finish when a
  // schedule override actually exists and has not yet been aligned in this epoch.
  // Skipping unscheduled or already-aligned keys keeps warm A -> B tab switches
  // free of redundant Markdown serialization, IndexedDB writes, and broadcasts.
  createEffect(on(
    () => [
      queueEdit.attachmentDraftKey(),
      scheduleDraftEpoch(),
      scheduleHydrated(),
      persistEditorDraft(),
    ] as const,
    ([key, epoch, ready, persist]) => {
      if (epoch !== alignedScheduleEpoch) {
        alignedScheduleEpoch = epoch
        alignedScheduleKeys.clear()
      }
      if (!ready || !persist)
        return
      if (untrack(() => getScheduleDraft(key)) === undefined || alignedScheduleKeys.has(key))
        return
      if (persist(key))
        alignedScheduleKeys.add(key)
    },
  ))

  const scheduleDraft = () => {
    const draft = getScheduleDraft(queueEdit.attachmentDraftKey())
    if (draft !== undefined)
      return draft
    const editing = editingInput()
    return editing
      ? datetimeLocalOf(editing.scheduledAt)
      : EMPTY_SCHEDULE
  }

  const editorHeight = useEditorMinHeight({
    agentId: () => props.agentId,
    containerHeight: () => props.containerHeight,
    panelRef: () => panelRef,
  })
  const editorMinHeightSignal = editorHeight.editorMinHeight
  const isDragging = editorHeight.isDragging
  const handleResizeStart = editorHeight.handleResizeStart
  const resetEditorHeight = editorHeight.resetEditorHeight

  // The user's in-progress answer to the active control request. It lives HERE,
  // above both control slots, so a rebuild of a control component cannot discard
  // it; `controlResponseHandling` saves and restores it per request instance.
  const answerState = createControlAnswerState()

  const sideChats = useContext(SideChatsContext)
  const canAskSideChat = () => props.agent !== undefined && sideChats?.acceptsAgent(props.agent) === true
  const agentTitle = () => props.tabTitle?.(props.agentId) || agentProviderLabel(props.agent?.agentProvider)
  const openSideChat = (question = '', onOpened?: () => void): boolean => {
    const workerId = props.agent?.workerId
    if (!sideChats || !workerId)
      return false
    return openBtwSideChat(sideChats, {
      agentId: props.agentId,
      agentTitle: agentTitle(),
      workerId,
      workingDir: props.agent?.workingDir,
    }, question, onOpened)
  }

  // Editor content ref for programmatic get/set of editor markdown.
  let editorContentRef: EditorContentRef | undefined
  let editorFocusFn: (() => void) | undefined
  let openPicker: ((mode: PickerMode) => void) | undefined
  let editorInsertFn: EditorInsert | undefined
  // Whether the MarkdownEditor has fully initialized (draft loaded, cursor restored).
  const [editorReady, setEditorReady] = createSignal(false)

  // Current (optimistically-updated) selections, derived from the option-group
  // catalog the agent reports: each well-known axis's `currentValue`. The proto
  // AgentInfo no longer carries scalar model/effort/permissionMode fields, so the
  // settings dropdown and plan-mode toggle read them from here.
  const currentModel = () => optionGroup(props.agent?.optionGroups, OPTION_ID_MODEL)?.currentValue || ''
  // Every axis's confirmed value as one generic map keyed by group id, derived from
  // the catalog (the proto AgentInfo carries no scalar model/effort/permission fields).
  const currentOptionValues = () => optionValuesFromGroups(props.agent?.optionGroups)
  // The permission presets a control request's pill group may apply, offered
  // under the same rule as the composer `[+]` menu's permission items (`usablePresets`):
  // a preset is offered only when the live catalog carries every axis it sets. The one
  // `apply` handler is the shared `onSettingChange`, so a pill selection and the
  // menu item cannot diverge in what they switch.
  //
  // The Worker publishes the presets of the agent's provider with the agent.
  const isSubagent = () => Boolean(props.agent?.parentAgentId)
  const providerPresets = createMemo(() => isSubagent() ? {} : permissionPresetsFromProto(props.agent?.permissionPresets))
  const permissionPresets = createMemo(() => permissionPresetController(props.agent, props.onSettingChange))

  /**
   * Whether `chord` asks to steer the message into the running turn. "Send and
   * steer" gives the steer to the primary chord, and the alternate chord (Alt
   * or Option added) then sends plainly; off swaps the two.
   */
  const chordSteers = (chord: SendChord) => (chord === 'primary') === preferences.steerOnSend()

  // The plan-mode toggle reads the current option values from its `agent` view,
  // derived here from the option groups.
  const ctrl = useControlResponseHandling(
    {
      get agentId() { return props.agentId },
      get agent() {
        return {
          optionValues: currentOptionValues(),
          ...(props.agent?.agentProvider !== undefined
            ? { agentProvider: props.agent.agentProvider }
            : {}),
        }
      },
      get controlRequests() { return props.controlRequests },
      get questionsOpen() { return props.questionsOpen },
      get onQuestionsOpenChange() { return props.onQuestionsOpenChange },
      get onControlAnswer() { return props.onControlAnswer },
      get onControlAnswerGroup() { return props.onControlAnswerGroup },
      get onSettingChange() { return props.onSettingChange },
      get onSendMessage() { return props.onSendMessage },
      get settingsLoading() { return props.settingsLoading },
      get agentActivity() { return props.agentActivity },
      get canInterrupt() { return props.canInterrupt },
    },
    answerState,
    () => editorContentRef,
    editorHeight.resetEditorHeight,
    () => getAttachments(queueEdit.attachmentDraftKey()),
    async (content, fileAttachments, chord) => {
      const command = content.trim()
      const sideCommand = /^\/btw(?=\s|$)/.test(command)
      if (sideCommand && !queueEdit.activeEditingInput() && !ctrl.activeControlRequest()) {
        if (!canAskSideChat()) {
          showWarnToast('Side chats are unavailable for this agent.')
          return false
        }
        if (fileAttachments?.length || hasPendingAttachmentReads(untrack(queueEdit.attachmentDraftKey))) {
          showWarnToast('Remove the attachments before asking in a side chat.')
          return false
        }
        // The command leaves the composer only when the side chat is open. With unsent text in the chat before,
        // that is after the user agreed to discard it.
        let sending = true
        const clearLater = () => {
          if (!sending && editorContentRef?.get().trim() === command)
            editorContentRef.set('')
        }
        const opened = openSideChat(command.slice('/btw'.length).trim(), clearLater)
        sending = false
        return opened
      }
      if (!scheduleHydrated())
        return false
      // The message would leave without the file, and the clear below would discard it.
      if (hasPendingAttachmentReads(untrack(queueEdit.attachmentDraftKey))) {
        showWarnToast(ATTACHMENT_READ_PENDING_WARNING)
        return false
      }
      const state = actionState()
      // Capture the composer's identity BEFORE anything awaits: an agent
      // switch mid-flight must neither clear another agent's schedule draft
      // nor attribute this send to the newly focused tab.
      const editingAtSend = queueEdit.activeEditingInput()
      const storedSchedule = editingAtSend?.scheduledAt
      const sentDraftKey = untrack(queueEdit.attachmentDraftKey)
      const check = checkSchedule(untrack(scheduleDraft), new Date(), storedSchedule)
      // An unanswered ordinary send may still use its original expired
      // schedule. The request layer checks that case and sends it atomically.
      if (check.verdict === 'invalid' || (check.verdict === 'notFuture' && editingAtSend)) {
        showWarnToast(`Could not schedule the message. ${scheduleRefusalMessage(check.verdict)}`)
        return false
      }
      // An edit that kept the stored schedule leaves it to the Worker, so a
      // deadline that a provider moved during the edit survives the save.
      const editSchedule = check.verdict === 'unchanged'
        ? undefined
        : check.wire
      state.sending.start()
      state.setEnqueueInFlight(true)
      try {
        // The token holds the open edit and its agent. The panel can move to
        // another agent while the update is in flight, so the RPC and the
        // completion both take the pair the session answered, not the props.
        const updateQueueItem = props.onUpdateQueueItem
        const update = updateQueueItem
          ? queueEdit.markUpdateStarted()
          : undefined
        if (updateQueueItem && update) {
          try {
            await updateQueueItem(update.agentId, update.input, content, fileAttachments ?? [], editSchedule)
          }
          catch (error) {
            queueEdit.markUpdateFailed(update)
            throw error
          }
          queueEdit.markUpdateCompleted(update)
        }
        else if (check.verdict === 'notFuture') {
          const retried = await props.onRetryPendingSend?.(content, fileAttachments ?? [], check.wire) ?? false
          if (!retried) {
            showWarnToast(`Could not schedule the message. ${scheduleRefusalMessage('notFuture')}`)
            return false
          }
        }
        else if (check.wire === '' && props.onSendMessageNow && chordSteers(chord)) {
          // An open edit and a schedule took the branches above: only a new
          // message that goes now can join the running turn.
          await props.onSendMessageNow(content, fileAttachments, chord === 'primary'
            ? 'default'
            : 'requested')
        }
        else {
          await props.onSendMessage(content, fileAttachments, check.wire)
        }
        // A successful send clears ONLY the draft that it sent, its schedule and
        // its files, even when the panel moved to another agent or unmounted while
        // the send was in flight.
        clearScheduleDraft(sentDraftKey)
        clearAttachments(sentDraftKey)
      }
      finally {
        state.sending.stop()
        state.setEnqueueInFlight(false)
      }
      return undefined
    },
  )

  const activeDraftKey = createMemo(() => props.agentId
    ? ctrl.activeControlDraftKey() ?? queueEdit.attachmentDraftKey()
    : undefined)
  const canInsertSideAnswer = () => active()
    && !ctrl.activeControlRequest() && !editingInput()
    && activeDraftKey() === props.agentId && documentDraftKey() === props.agentId
  /** An answer goes only into the message draft of this agent, and never into an answer or a queued message. */
  const sideAnswerDestination = (): SelectionDestination | undefined => canInsertSideAnswer()
    ? {
        title: agentTitle(),
        formatSourcePath: path => path,
        insert: (text) => {
          const draft = editorContentRef?.get()
          return editorContentRef?.set(draft ? `${draft}\n\n${text}` : text) !== false
        },
      }
    : undefined
  const drainPendingQueueEdit = (key: string | null) => {
    if (!key)
      return
    const pending = queueEdit.takePendingText(key)
    if (pending !== undefined)
      editorContentRef?.set(pending)
  }
  createEffect(on(active, (isActive, wasActive) => {
    if (isActive && wasActive === false && untrack(editorReady)) {
      const docKey = untrack(documentDraftKey)
      if (docKey && docKey === untrack(activeDraftKey))
        drainPendingQueueEdit(docKey)
    }
  }))

  /**
   * UTF-8 bytes of the text that the shown message or answer holds: the live document, and
   * for a question also the typed text of its other pages. The state gets the text of the
   * shown page only when the user leaves the page or submits.
   */
  const composerTextBytes = () => {
    const text = utf8ByteLength(editorContentRef?.get() ?? '')
    if (!ctrl.isAskUserQuestion())
      return text
    const otherPages = Object.entries(answerState.customTexts())
      .filter(([page]) => Number(page) !== answerState.currentPage())
    return otherPages.reduce((sum, [, customText]) => sum + utf8ByteLength(customText), text)
  }

  const att = useChatAttachments({
    draftKey: () => activeDraftKey() ?? '',
    agentProvider: () => props.agent?.agentProvider ?? AgentProvider.CLAUDE_CODE,
    providerLabel: currentProviderLabel,
    capabilitiesOverride: () => ctrl.activeControlRequest()
      ? ANY_FILE_ATTACHMENT_CAPABILITIES
      : undefined,
    textBytes: composerTextBytes,
    siblingAttachments: ctrl.siblingAttachments,
  })
  const attachments = att.attachments
  const acceptAttribute = att.acceptAttribute
  const removeAttachment = att.removeAttachment
  /**
   * Whether the composer holds text or a file. It reads the debounced `hasContent` signal,
   * so it serves the display. `hasPendingInput` is the live check.
   */
  const hasComposerInput = () => hasContent() || attachments().length > 0

  /**
   * Why the composer refuses attachments now, or undefined when it accepts them. This is
   * the ONE rule: the `[+]` menu and the toast of a refused paste or drop state its reason.
   */
  const attachmentRefusal = (): string | undefined => {
    if (props.disabledReason)
      return props.disabledReason
    if (enqueueInFlight())
      return 'Queueing input…'
    if (!ctrl.activeControlRequest())
      return undefined
    if (answerState.responsePending())
      return 'Submitting answer…'
    if (!answerState.ready())
      return 'Loading your saved answer…'
    return ctrl.editorPurpose() === 'none'
      ? 'Answer the agent before you attach a file.'
      : undefined
  }
  const acceptsAttachments = () => attachmentRefusal() === undefined
  /**
   * What a file drop does now. A drop with Shift sends a chat message only: a send answers
   * the shown request, files alone refuse a permission or a plan, and nobody can take a
   * refusal back.
   */
  const fileDropMode = (): FileDropMode => {
    if (!acceptsAttachments())
      return 'refuse'
    return ctrl.activeControlRequest()
      ? 'attach'
      : 'attachOrSend'
  }
  createEffect(() => {
    props.onFileDropModeChange?.(active()
      ? fileDropMode()
      : 'refuse')
  })

  /**
   * Runs `add` while the composer accepts attachments, and answers how many files joined
   * the draft that the composer still shows. `dropFiles` sends the composer when the number
   * is not zero. So a draft that took the composer over during the read makes the answer 0:
   * that send would carry a draft that the user did not see.
   */
  const addWhileAccepted = async (add: () => Promise<number>): Promise<number> => {
    if (!acceptsAttachments())
      return 0
    const draftKey = untrack(activeDraftKey)
    const added = await add()
    return untrack(activeDraftKey) === draftKey
      ? added
      : 0
  }
  const addFiles = (files: AttachmentFiles | Promise<AttachmentFiles>, isPastedImage?: boolean) =>
    addWhileAccepted(() => att.addFiles(files, isPastedImage))
  let triggerSend: (() => void | Promise<void>) | undefined
  /** Adds the dropped files. A drop with Shift also sends them, where `ChatDropZone` offers it. */
  const dropFiles = async (dataTransfer: DataTransfer, shiftKey: boolean): Promise<void> => {
    const added = await addWhileAccepted(() => att.addDroppedDataTransfer(dataTransfer))
    if (shiftKey && added > 0 && untrack(fileDropMode) === 'attachOrSend')
      void triggerSend?.()
  }

  // The draft that opened the file dialog. A control request can take the composer over
  // while the dialog is open, so the change event must not trust the shown draft.
  let fileDialogDraftKey: string | undefined
  const openFileDialog = () => {
    fileDialogDraftKey = activeDraftKey()
    fileInputRef?.click()
  }
  const handleFileInputChange = () => {
    if (!fileInputRef)
      return
    const selected = [...(fileInputRef.files ?? [])]
    // Without this reset, a second selection of the same file reports no change.
    fileInputRef.value = ''
    const openedFor = fileDialogDraftKey
    fileDialogDraftKey = undefined
    if (openedFor !== undefined && openedFor !== activeDraftKey()) {
      showWarnToast('The composer changed while the file dialog was open. Attach the files again.')
      return
    }
    if (selected.length > 0)
      void addFiles(selected)
  }

  /**
   * Whether an EMPTY composer still submits something.
   *
   * One definition, read by the editor's own Enter handling and by the keyboard
   * layer's emptiness context. Two copies would eventually disagree, and the
   * disagreement has a name: `$mod+Enter` would steer the input queue at the
   * exact moment a control request waits for an approval this submits.
   *
   * A request that hides the composer (editor purpose `none`) counts too, although
   * the hidden editor submits nothing. Such a request draws its own field, and
   * `$mod+Enter` in that field must reach the field and not the input queue.
   */
  const allowEmptySend = () =>
    (!!ctrl.activeControlRequest() && !ctrl.isAskUserQuestion()) || attachments().length > 0

  /**
   * Whether submitting right now would send anything.
   *
   * Reads the LIVE ProseMirror document through `editorContentRef.get()`, not
   * the `hasContent` signal beside it. That signal is fed by Milkdown's
   * `markdownUpdated` listener, which is debounced 200 ms (see
   * `markdownEditor/editorSetup.ts`), so for a fifth of a second after every
   * keystroke it still reads empty -- and `handleSend` re-serializes the
   * document for exactly this reason. A context built on the signal would let
   * the steer shortcut claim `$mod+Enter` from a user who just typed, and
   * `preventDefault` would stop the message ever reaching the editor.
   *
   * `hasContent` is deliberately left alone: the Send button, the height reset
   * and the ask-user-question clearing all tolerate the lag.
   */
  // Before `editorContentRef` lands (while the editor loads its draft or if its
  // build fails), report pending input so `chatInputEmpty` stays false and the
  // default queue shortcut never steals a keypress from a loading draft.
  const hasPendingInput = () => !editorContentRef || editorContentRef.get() !== '' || allowEmptySend()

  // Clear interrupt loading when the button hides.
  createEffect(on(ctrl.showInterrupt, (show) => {
    if (!show) {
      actionState().interrupting.stop()
    }
  }))

  // oxlint-disable-next-line solid/reactivity -- one-time ref registration, handler is stable
  props.dropFilesRef?.(dropFiles)

  const branchGitView = createMemo(() => {
    const tab = props.gitTab ?? {}
    return repoGitView(tab, props.repoGitStore, tab)
  })
  /**
   * The agent's worker home directory, for every tilde-compressed path this
   * panel shows: the branch chip's tooltip, the `[+]` menu's branch row, and
   * the info card's Directory and plan-file rows.
   *
   * From the WORKER STORE, because `AgentInfo` carries no home directory: a
   * worker reports its own once, through GetWorkerSystemInfo. `TileRenderer`
   * reads the same route for `ChatView`, so the chip and the sidebar row beside
   * it shorten the same directory alike.
   */
  const workerHomeDir = () => workerInfoStore.getHomeDir(props.agent?.workerId ?? '')
  /**
   * The checkout that the branch chip and the `[+]` menu's branch row identify.
   *
   * ONE value for both, because a user switches between the two surfaces with
   * one preference toggle and must not read two different answers. It is
   * required whole at each boundary, so neither surface repairs a missing kind
   * and no third layer applies a second default.
   */
  const workingTree = createMemo<WorkingTreeInfo>(() => {
    const git = branchGitView()
    const workerId = props.agent?.workerId
    const os = workerInfoStore.getOs(workerId ?? '')
    return {
      isWorktree: git?.isWorktree ?? false,
      name: git?.branchLabel ?? '',
      directory: git?.toplevel ?? '',
      homeDir: workerHomeDir(),
      ...(workerId
        ? { workerId }
        : {}),
      // Omitted rather than `flavor: flavorFromOs(undefined)`, which answers 'posix'
      // and would stop a Windows path compressing while the OS is unknown.
      ...(os
        ? {
            flavor: flavorFromOs(os),
          }
        : {}),
      ...(git?.diffStats !== undefined
        ? { stats: git.diffStats }
        : {}),
    }
  })
  const info = useAgentInfoCard({
    onPreviousAttempt: (agentId) => {
      const workerId = props.agent?.workerId
      if (workerId)
        setPreviousAttempt({ agentId, workerId })
    },
    get agent() { return props.agent },
    get agentSessionInfo() { return props.agentSessionInfo },
    get tabDetails() { return props.tabDetails },
    get branchName() { return branchGitView()?.branchLabel },
    get gitView() { return branchGitView() },
    get homeDir() { return workerHomeDir() },
    get workerName() { return workerInfoStore.getName(props.agent?.workerId ?? '') },
  })
  const modelContextWindow = createMemo(() =>
    selectedModelContextWindow(props.agent?.optionGroups, currentModel())?.tokens,
  )
  createEffect(() => {
    if (!active())
      return
    const agentId = props.agentId
    const draftKey = activeDraftKey()
    const content = editorContentRef
    const focus = editorFocusFn
    // Register the editor once it displays the current draft (and, for a
    // control request, once its saved page and answer state have restored).
    if (
      !draftKey
      || (ctrl.activeControlRequest() && !answerState.ready())
      || documentDraftKey() !== draftKey
      || !editorReady()
      || !content
      || !focus
    ) {
      return
    }
    const release = untrack(() => registerEditorRef(agentId, {
      get: content.get,
      set: content.set,
      focus,
      insert: text => editorInsertFn?.(text, 'inline'),
      prepend: text => editorInsertFn?.(text, 'prepend'),
      composerMode: () => (ctrl.activeControlRequest()
        ? 'control'
        : editingInput()
          ? 'queue-edit'
          : 'message'),
      openCharacterPicker: mode => openPicker?.(mode),
      writable: () => !disabled()
        && ctrl.editorPurpose() !== 'none'
        && (!ctrl.activeControlRequest() || (answerState.ready() && !answerState.responsePending())),
    }))
    onCleanup(release)
  })

  const agentSettings = (): AgentSettingsSnapshot | undefined => {
    const onChange = props.onSettingChange
    if (!props.agent || !onChange)
      return undefined
    return {
      targetId: `agent:${props.agentId}`,
      provider: props.agent.agentProvider,
      optionGroups: props.agent.optionGroups,
      optionValues: currentOptionValues(),
      permissionPresets: providerPresets(),
      disabledReason: props.settingsLoading ? 'Applying a settings change…' : undefined,
      applySetting: onChange,
      onFeedback: showInfoToast,
    }
  }

  const chatCompletionTarget = createMemo<CompletionTargetContext>(() => ({
    workerId: props.agent?.workerId,
    agentId: props.agentId,
    workingDir: props.agent?.workingDir,
    additionalDirs: props.agent?.additionalDirs,
    provider: props.agent?.agentProvider,
    workspaceId: props.workspaceId,
    isDraft: false,
    allowClientBuiltins: !editingInput() && !ctrl.activeControlRequest(),
    supportsSideQuestion: canAskSideChat(),
    supportsCharacterPicker: !sending() && !enqueueInFlight() && scheduleHydrated(),
    getAgentSettings: !isSubagent() && !editingInput() && !ctrl.activeControlRequest() && !disabled()
      ? agentSettings
      : undefined,
  }))

  const chatCompletion = createMemo<CompletionConfig>(() => {
    const purpose = ctrl.editorPurpose()
    const allowSkills = !disabled() && !isSubagent() && purpose !== 'answer' && purpose !== 'feedback'
    const triggers: CompletionTriggerKind[] = allowSkills
      ? ['skill', 'mention', 'emoji', 'character']
      : ['mention', 'emoji', 'character']
    return {
      triggers,
      getTarget: chatCompletionTarget,
      active: () => active(),
      placement: 'above',
    }
  })

  // Prefetch the live agent's command catalog while active so provider-specific
  // trigger prefixes (such as `$` for Codex) are ready before the first keystroke.
  createEffect(() => {
    if (!active() || disabled() || isSubagent())
      return
    const target = chatCompletionTarget()
    if (!target.workerId || !target.agentId)
      return
    const abort = new AbortController()
    onCleanup(() => abort.abort())
    void loadAgentCommands(target, { signal: abort.signal }).catch(() => {})
  })

  // Register the chat panel and layout observer only while active so a hidden
  // kept-alive panel never intercepts shortcuts or triggers layout notifications.
  createEffect(() => {
    if (!active() || !panelRef)
      return
    const el = panelRef
    registerChatPanel(el, {
      send: () => triggerSend?.(),
      hasPendingInput,
    })
    const stopObservingLayout = observeComposerLayout(el, () => {
      props.onLayoutChange?.()
    })
    onCleanup(() => {
      stopObservingLayout()
      unregisterChatPanel(el)
    })
  })

  // The body of the agent-info card. Rendered by the status bar's info popover
  // and by the `[+]` menu's "Agent Info" submenu, so it is written once: the
  // two surfaces must show the same rows.
  const agentInfoRows = () => <div class={styles.infoRows}>{info.infoHoverCardContent()}</div>

  // The context-usage / rate-limit info dropdown. Extracted so its call sites can't drift
  // on the trigger button, the rate-limit countdown, or the hover-card body. Closes over
  // `info`/`props`/`modelContextWindow`, so it needs no props of its own.
  const AgentInfoTrigger: Component = () => (
    <DropdownMenu
      // A card of labelled rows. `card` carries the surface with it, so this
      // and the `[+]` menu's copy of the same card cannot inset their rows
      // differently.
      as="card"
      trigger={triggerProps => (
        <button
          type="button"
          class={styles.infoTrigger}
          data-testid="agent-info-trigger"
          {...triggerProps}
        >
          <ContextUsageGrid
            size={iconSize.xs}
            {...(props.agentSessionInfo?.contextUsage !== undefined
              ? { contextUsage: props.agentSessionInfo.contextUsage }
              : {})}
            {...(() => {
              const ctxWindow = modelContextWindow()
              return ctxWindow !== undefined
                ? { modelContextWindow: ctxWindow }
                : {}
            })()}
            {...(props.agentSessionInfo?.autoCompact !== undefined
              ? { autoCompact: props.agentSessionInfo.autoCompact }
              : {})}
          />
          <Show when={info.urgentRateLimit()}>
            {rl => (
              <Tooltip
                {...(() => {
                  const text = rateLimitResetTooltip(rl().info)
                  return text !== undefined
                    ? { text }
                    : {}
                })()}
              >
                <span class={styles.rateLimitCountdown}>
                  {rl().countdown ?? rateLimitStatusLabel(rl().info.status)}
                </span>
              </Tooltip>
            )}
          </Show>
        </button>
      )}
      data-testid="agent-info-popover"
    >
      {agentInfoRows()}
    </DropdownMenu>
  )

  // A stable reference the status bar can hold. Passing `<AgentInfoTrigger />`
  // through the prop instead would rebuild the trigger, and close its popover,
  // every time the panel's `agent` prop takes a new identity.
  const renderAgentInfoTrigger = () => <AgentInfoTrigger />

  return (
    <div
      ref={panelRef}
      class={styles.editorPanelWrapper}
      data-testid="agent-editor-panel"
      data-agent-id={props.agentId}
      data-chat-panel
      hidden={!active()}
      inert={!active() || undefined}
    >
      <div
        class={`${styles.editorResizeHandle} ${isDragging()
          ? styles.editorResizeHandleActive
          : ''}`}
        data-testid="editor-resize-handle"
        on:pointerdown={handleResizeStart}
        on:dblclick={resetEditorHeight}
      />
      <div
        class={styles.inputArea}
        data-no-status-bar={preferences.showComposerStatusBar()
          ? undefined
          : ''}
      >
        <AgentInputQueuePauseBanner
          recoveryRequired={queueControlsShown() && recoveryRequired()}
          onFailover={props.onFailover}
          providerLabel={currentProviderLabel()}
          onRecover={validRecovery(props.inputQueue?.processRecovery) && props.onRecoverInputProcess
            ? openInputRecovery
            : undefined}
          paused={queuePaused() && queueControlsShown()}
          busy={pauseInFlight()}
          reason={queuePauseReason()}
          waitingInputs={props.inputQueue?.items.length ?? 0}
          onResume={toggleInputQueuePause}
        />
        <FailedTurnFailoverBanner
          agentId={props.agentId}
          failedTurnSeq={props.failedTurnSeq}
          failedTurnSummary={props.failedTurnSummary}
          startupFailed={props.agent?.status === AgentStatus.STARTUP_FAILED}
          recoveryRequired={recoveryRequired()}
          onFailover={props.onFailover}
        />
        <Show when={sideChats?.forComposer(props.agentId)?.id} keyed>
          {chatId => (
            <ContextSelectionComposer.Provider value={sideAnswerDestination}>
              <SideChatCard chatId={chatId} variant="composer" />
            </ContextSelectionComposer.Provider>
          )}
        </Show>
        <TurnRetryOfferBanner
          offer={props.onRetryTurn ? props.turnRetryOffer : undefined}
          provider={props.agent?.agentProvider}
          optionGroups={props.agent?.optionGroups}
          // The banner calls this only while it shows an offer, and it shows
          // none without onRetryTurn. The fallback only satisfies the type.
          onRetry={(turnId, model) => props.onRetryTurn?.(turnId, model) ?? Promise.resolve(false)}
        />
        <PromptSuggestionChip
          agentId={props.agentId}
          suggestion={props.onDismissPromptSuggestion ? props.promptSuggestion : undefined}
          idle={props.agentActivity === AgentActivityState.IDLE}
          editorEmpty={editorReady() && !disabled() && !hasContent() && (editorContentRef?.get() ?? '') === ''}
          onDismiss={() => props.onDismissPromptSuggestion?.()}
        />
        <PendingQuestionsBanner
          count={ctrl.pendingQuestionCount()}
          shown={ctrl.pendingQuestionCount() > 0 && !ctrl.activeControlRequest()}
          onAnswer={ctrl.openQuestions}
        />
        <AgentInputQueue
          clientId={props.queueClientId ?? ''}
          queuedInputDispatch={props.agent?.queuedInputDispatch ?? QueuedInputDispatch.NONE}
          {...(props.tabTitle !== undefined
            ? { tabTitle: props.tabTitle }
            : {})}
          {...(props.inputQueue !== undefined
            ? { snapshot: props.inputQueue }
            : {})}
          {...(props.inputQueueRevealTime !== undefined
            ? { revealTimeOf: props.inputQueueRevealTime }
            : {})}
          {...(() => {
            const activeEditInputId = queueEdit.activeEditingInput()?.id
            return activeEditInputId !== undefined
              ? { activeEditInputId }
              : {}
          })()}
          onEdit={(item, takeover) => {
            queueEdit.loadQueueEdit(item, takeover, false)
          }}
          onDelete={(item) => {
            fireQueueRpc(props.onDeleteQueueItem?.(props.agentId, item).then(() => queueEdit.clearQueueEditArtifacts(item)))
          }}
          onCancelEdit={(item) => {
            fireQueueRpc(props.onCancelQueueEdit?.(props.agentId, item).then(() => queueEdit.clearQueueEditArtifacts(item)))
          }}
          onMove={(item, beforeInputId) => fireQueueRpc(props.onMoveQueueItem?.(props.agentId, item, beforeInputId))}
          onRetry={(item, confirmUncertain) => {
            if (!canRetry(props.agentId, item))
              return
            if (confirmUncertain)
              setUncertainRetry({ agentId: props.agentId, item })
            else
              fireQueueRpc(props.onRetryQueueItem?.(props.agentId, item, false))
          }}
          onSteer={item => fireQueueRpc(props.onSteerQueueItem?.(props.agentId, item))}
          onPreempt={item => fireQueueRpc(props.onPreemptQueueItem?.(props.agentId, item))}
        />
        <input
          ref={fileInputRef}
          type="file"
          multiple
          accept={acceptAttribute()}
          disabled={!acceptsAttachments()}
          style={{ display: 'none' }}
          onChange={handleFileInputChange}
          data-testid="file-input"
        />
        <MarkdownEditor
          surface="chat"
          completion={chatCompletion()}
          {...(canAskSideChat() && !editingInput() && !ctrl.activeControlRequest()
            ? { placeholder: 'Send a message or type /btw <question>…' }
            : {})}
          active={active()}
          prepareDraft={prepareScheduleDraft}
          isDraftReadySync={isScheduleDraftReady}
          draftMetadataRecords={scheduleDraftMetadataRecords}
          onDocumentDraftReady={setDocumentDraftKey}
          suppressAutoFocus={() => !active() || props.suppressAutoFocus?.() === true}
          draftKey={activeDraftKey()}
          onSend={ctrl.activeControlRequest()
            ? ctrl.handleControlSend
            : ctrl.handleSend}
          onAfterSend={queueEdit.handleAfterSend}
          onLayoutChange={() => {
            if (active())
              props.onLayoutChange?.()
          }}
          onDraftKeyChanged={(key) => {
            if (!active())
              return
            drainPendingQueueEdit(key)
          }}
          disabled={disabled()}
          hideInput={ctrl.editorPurpose() === 'none'}
          {...(props.disabledReason !== undefined
            ? { disabledPlaceholder: props.disabledReason }
            : {})}
          onTogglePlanMode={ctrl.togglePlanMode}
          {...(() => {
            // Read ONCE: a signal read in the condition and again in the value re-samples it.
            const pinned = editorMinHeightSignal()
            return pinned !== undefined
              ? { pinnedHeight: pinned }
              : {}
          })()}
          maxHeight={editorHeight.maxEditorHeight()}
          onContentHeightChange={setEditorContentHeight}
          onContentChange={(has) => {
            setHasContent(has)
            // When the editor becomes empty and the manual height override
            // is at (or below) the minimum, clear it so the editor snaps
            // back to its natural single-line size.
            if (!has) {
              const h = editorMinHeightSignal()
              if (h !== undefined && h <= EDITOR_MIN_HEIGHT)
                editorHeight.resetEditorHeight()
            }
            if (has && ctrl.isAskUserQuestion() && ctrl.editorTextReplacesOptions()) {
              const page = answerState.currentPage()
              answerState.setSelections(prev => (prev[page] ?? []).length > 0
                ? { ...prev, [page]: [] }
                : prev)
            }
          }}
          imperative={{
            persistDraftRef: fn => setPersistEditorDraft(() => fn),
            sendRef: (fn) => {
              triggerSend = fn
            },
            focusRef: (fn) => {
              editorFocusFn = fn
              props.focusRef?.(fn)
            },
            contentRef: (get, set) => {
              editorContentRef = { get, set }
            },
            characterPickerRef: (fn) => { openPicker = fn },
            insertRef: (fn) => {
              editorInsertFn = fn
            },
            onReady: () => {
              // The key of the document that the editor just opened, which can be the
              // draft of a control request. `activeDraftKey` states what the panel wants.
              if (active())
                drainPendingQueueEdit(documentDraftKey())
              setEditorReady(true)
            },
          }}
          // Either the handlers for a paste and a drop, or the reason for the toast of a
          // refused one. `MarkdownEditor` reads both at event time, and it keeps a file out
          // of the document in either case.
          // `addFiles`'s second argument marks a pasted image, which changes its filename.
          {...(() => {
            const refusal = attachmentRefusal()
            return refusal === undefined
              ? {
                  attachments: {
                    onPaste: files => void addFiles(files, true),
                    onDrop: (dataTransfer, shiftKey) => void dropFiles(dataTransfer, shiftKey),
                  } satisfies MarkdownEditorAttachments,
                }
              : { attachmentRefusal: refusal }
          })()}
          {...(() => {
            // Read ONCE: the placeholder is reactive and must not be re-sampled between check and value.
            const placeholder = ctrl.editorPlaceholder()
            return placeholder !== undefined
              ? { placeholder }
              : {}
          })()}
          allowEmptySend={allowEmptySend()}
          // The keyed owner is what reacts in this slot. `createComponent`
          // untracks the element that this prop getter builds, so the editor's
          // inserting effect never observes the request. The `<Show>` alone
          // rebuilds the banner, and it hands the component ONE request instance
          // for its whole life.
          //
          // A plain conditional passes `request` as a reactive prop instead.
          // Every memo in the component's body then re-runs against the removed
          // request. The match on the prompt kind is one such memo.
          banner={(
            <>
              <Show when={ctrl.activeControlRequest()} keyed>
                {request => (
                  <ControlRequestContent
                    completionTarget={chatCompletionTarget()}
                    request={request}
                    copyRequest={ctrl.activeQuestionPage()?.request ?? request}
                    answerState={answerState}
                    optionsDisabled={ctrl.editorTextReplacesOptions() && hasComposerInput()}
                    controlSurface={ctrl.activeControlSurface()}
                    {...(props.agent?.workerId
                      ? { workerId: props.agent.workerId }
                      : {})}
                    {...(request.nonBlocking
                      ? { onAnswerLater: ctrl.closeQuestions }
                      : {})}
                    {...(ctrl.showInterrupt()
                      ? {
                          onInterrupt: () => props.onInterrupt?.(),
                        }
                      : {})}
                  />
                )}
              </Show>
              {/* Outside the keyed owner, because the normal chat shows it also. */}
              <Show when={attachments().length > 0 && (!ctrl.activeControlRequest() || ctrl.editorPurpose() !== 'none')}>
                <div class={composerAttachments}>
                  <AttachmentStrip attachments={attachments} onRemove={removeAttachment} />
                </div>
              </Show>
            </>
          )}
          plus={(
            // The `[+]` menu stays available during control requests (settings/mode
            // remain adjustable); "Attach file" follows `attachmentRefusal()`.
            <ComposerPlusMenu
              restartAction={props.restartAction}
              optionGroups={props.agent?.optionGroups}
              optionValues={currentOptionValues()}
              onAttachFile={openFileDialog}
              workingTree={workingTree()}
              enterKeyMode={preferences.enterKeyMode}
              onToggleEnterMode={() => {
                const next = preferences.enterKeyMode() === 'enter-sends'
                  ? 'cmd-enter-sends'
                  : 'enter-sends'
                preferences.setEnterKeyMode(next)
              }}
              showStatusBar={preferences.showComposerStatusBar}
              onToggleStatusBar={() => {
                void preferences.setShowComposerStatusBar(!preferences.showComposerStatusBar())
              }}
              steerOnSend={preferences.steerOnSend}
              onToggleSteerOnSend={() => {
                void preferences.setSteerOnSend(!preferences.steerOnSend())
              }}
              permissionPresets={providerPresets()}
              {...(!isSubagent() && props.onSettingChange !== undefined
                ? { onSettingChange: props.onSettingChange }
                : {})}
              {...(props.disabledReason !== undefined
                ? { disabledReason: props.disabledReason }
                : {})}
              {...(() => {
                const refusal = attachmentRefusal()
                return refusal !== undefined
                  ? { attachmentRefusal: refusal }
                  : {}
              })()}
              {...(props.settingsLoading !== undefined
                ? { settingsLoading: props.settingsLoading }
                : {})}
              {...(props.branchActions !== undefined
                ? { branchActions: props.branchActions }
                : {})}
              {...(props.branchWorkerId !== undefined
                ? { branchWorkerId: props.branchWorkerId }
                : {})}
              {...(props.branchDisabledReason !== undefined
                ? { branchDisabledReason: props.branchDisabledReason }
                : {})}
              // The stable function, not a rendered element — see the prop's doc.
              {...(info.showInfoTrigger()
                ? { agentInfo: agentInfoRows }
                : {})}
            />
          )}
          // Control requests use the full footer width.
          // Read the active request once so the layout and handlers use the same request.
          // The response callback retains that request after the store removes it.
          // The surface stays a LIVE read beside it, because it settles later:
          // it reclassifies the request once its source message loads.
          actions={(() => {
            const request = ctrl.activeControlRequest()
            return request
              ? {
                  layout: 'fullWidth' as const,
                  node: () => (
                    <div class={styles.controlActionCluster}>
                      <ControlRequestActions
                        completionTarget={chatCompletionTarget()}
                        request={request}
                        answerState={answerState}
                        onDecide={ctrl.decideFor(request)}
                        onSubmitQuestionGroup={ctrl.submitQuestionGroup}
                        onRejectQuestion={ctrl.rejectQuestion}
                        onRecordResponse={() => ctrl.recordResponse(request)}
                        // A file that is still being read counts already. The footer then offers to
                        // send feedback, and no longer to allow the call.
                        hasEditorContent={ctrl.editorPurpose() !== 'none' && (hasComposerInput() || hasPendingAttachmentReads(activeDraftKey() ?? ''))}
                        onTriggerSend={() => { void triggerSend?.() }}
                        editorContentRef={() => editorContentRef}
                        controlSurface={ctrl.activeControlSurface()}
                        {...(props.agentSessionInfo?.contextUsage !== undefined
                          ? { contextUsage: props.agentSessionInfo.contextUsage }
                          : {})}
                        {...(props.agentSessionInfo?.autoCompact !== undefined
                          ? { autoCompact: props.agentSessionInfo.autoCompact }
                          : {})}
                        {...(() => {
                          const presets = permissionPresets()
                          return presets !== undefined
                            ? { presets }
                            : {}
                        })()}
                        {...(() => {
                          const ctxWindow = modelContextWindow()
                          return ctxWindow !== undefined
                            ? { modelContextWindow: ctxWindow }
                            : {}
                        })()}
                      />
                    </div>
                  ),
                }
              : {
                  layout: 'corner' as const,
                  node: () => (
                    <div class={styles.actionCluster} data-testid="composer-actions">
                      <Show when={queueControlsShown() && !recoveryRequired()}>
                        <AgentInputQueuePauseButton paused={queuePaused()} busy={pauseInFlight()} onToggle={toggleInputQueuePause} />
                      </Show>
                      <Show when={ctrl.showInterrupt()}>
                        {/*
                          The tooltip is the ONLY name this button has below
                          `sm`, where `hideInNarrowComposer` hides the word: a
                          `display: none` label reaches neither a screen reader
                          nor a by-name lookup.
                        */}
                        <Tooltip
                          text={interrupting()
                            ? 'Interrupting…'
                            : 'Interrupt'}
                          ariaLabel
                        >
                          <button
                            type="button"
                            class={actionButtonClass(true)}
                            onMouseDown={keepFocusOnPress}
                            onClick={handleInterruptClick}
                            disabled={interrupting()}
                            data-testid="interrupt-button"
                          >
                            <Show when={interrupting()} fallback={<Icon icon={Square} size="sm" />}>
                              <Spinner />
                            </Show>
                            <span class={hideInNarrowComposer}>
                              {interrupting()
                                ? 'Interrupting…'
                                : 'Interrupt'}
                            </span>
                          </button>
                        </Tooltip>
                      </Show>
                      {/*
                        A paused queue does not drain, so this press parks the
                        message rather than delivering it. The button says so at
                        the moment of the press, which is the only moment that
                        reaches a user who never looked at the banner.

                        The visible word stays INSIDE the accessible name
                        ("Queue" within "Add to Queue"), because a name that
                        drops the visible label breaks both a voice-control user
                        and every by-name lookup.
                      */}
                      {/*
                        The schedule trigger sits immediately before Send. It
                        never appears in the control-response cluster: a
                        control answer is a reply the user owes NOW, so it
                        inherits no ordinary schedule. Disabled with the
                        composer and while an enqueue or update is in flight,
                        so a schedule cannot change under a queued send.
                      */}
                      <Show when={queueEdit.attachmentDraftKey()} keyed>
                        {draftKey => (
                          <ComposerScheduleControl
                            value={scheduleDraft()}
                            {...(() => {
                              const stored = editingInput()?.scheduledAt
                              return stored !== undefined
                                ? { existingStored: stored }
                                : {}
                            })()}
                            onApply={value => persistEditorDraft()?.(draftKey, () => storeScheduleDraft(draftKey, value))}
                            disabled={disabled() || sending() || enqueueInFlight() || !scheduleHydrated()}
                          />
                        )}
                      </Show>
                      <Tooltip
                        text={queuePaused()
                          ? 'Add to Queue'
                          : 'Send'}
                        ariaLabel
                      >
                        <button
                          type="button"
                          class={actionButtonClass()}
                          disabled={!hasComposerInput() || disabled() || sending() || !scheduleHydrated()}
                          onMouseDown={keepFocusOnPress}
                          onClick={() => { void triggerSend?.() }}
                          data-testid="send-button"
                        >
                          <Show when={sending()} fallback={<Icon icon={SendHorizontal} size="sm" />}>
                            <Spinner data-testid="send-spinner" />
                          </Show>
                          <span class={hideInNarrowComposer}>
                            {queuePaused()
                              ? 'Queue'
                              : 'Send'}
                          </span>
                        </button>
                      </Tooltip>
                    </div>
                  ),
                }
          })()}
        />
      </div>
      <Show when={preferences.showComposerStatusBar()}>
        <ComposerStatusBar
          canAskSideChat={canAskSideChat()}
          onOpenSideChat={sideChats && props.agent?.workerId && !editingInput() && !ctrl.activeControlRequest()
            ? () => openSideChat()
            : undefined}
          workingTree={workingTree()}
          optionValues={currentOptionValues()}
          {...(props.agent !== undefined
            ? { agent: props.agent }
            : {})}
          {...(props.onSettingChange !== undefined
            ? { onSettingChange: props.onSettingChange }
            : {})}
          {...(props.branchActions !== undefined
            ? { branchActions: props.branchActions }
            : {})}
          {...(props.branchWorkerId !== undefined
            ? { branchWorkerId: props.branchWorkerId }
            : {})}
          {...(props.branchDisabledReason !== undefined
            ? { branchDisabledReason: props.branchDisabledReason }
            : {})}
          {...(props.disabledReason !== undefined
            ? { disabledReason: props.disabledReason }
            : {})}
          {...(info.showInfoTrigger()
            ? { infoTrigger: renderAgentInfoTrigger }
            : {})}
        />
      </Show>
      <Show when={previousAttempt()} keyed>
        {attempt => (
          <PreviousAttemptDialog
            agentId={attempt.agentId}
            workerId={attempt.workerId}
            agentTitle={props.tabTitle?.(props.agentId)}
            workingDir={props.agent?.workingDir}
            onClose={() => setPreviousAttempt(undefined)}
          />
        )}
      </Show>
      <Show when={uncertainRetry()}>
        {retry => (
          <ConfirmDialog
            title="Send this message again?"
            confirmLabel="Retry"
            onConfirm={() => {
              const pending = uncertainRetry()
              if (!pending || pending !== retry())
                return
              setUncertainRetry()
              if (pending.item.state === AgentInputState.DELIVERY_UNCERTAIN && canRetry(pending.agentId, pending.item))
                fireQueueRpc(props.onRetryQueueItem?.(pending.agentId, pending.item, true))
            }}
            onCancel={() => setUncertainRetry()}
            data-testid="retry-uncertain-input-dialog"
          >
            The agent may already have this message. If you retry, the agent can get it twice.
          </ConfirmDialog>
        )}
      </Show>
    </div>
  )
}
