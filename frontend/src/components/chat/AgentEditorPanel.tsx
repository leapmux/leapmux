import type { Component } from 'solid-js'
import type { AgentComposerActionStateStore } from './agentComposerActionState'
import type { SteerRequest } from './agentInputQueuePolicy'
import type { FileAttachment, PendingAttachmentFile } from './attachments'
import type { ControlAnswerGroupHandler, ControlAnswerHandler, EditorContentRef } from './controls/types'
import type { EditorFocusRequest } from './markdownEditor/MarkdownEditor'
import type { PermissionPresetController, ProviderSettingChangeHandler } from './providerSettings'
import type { BeginQueueEdit } from './queueEditSession'
import type { WorkingTreeInfo } from '~/components/common/WorkingTree'
import type { BranchMenuActions } from '~/components/workspace/branchActions'
import type { AgentInfo, AgentInputProcessRecovery, AgentInputQueueSnapshot, QueuedAgentInput } from '~/generated/proto/leapmux/v1/agent_pb'
import type { SendChord } from '~/lib/editor/keyboardPlugins'
import type { AgentSessionInfo } from '~/stores/agentSession.store'
import type { PromptSuggestion } from '~/stores/chatPromptSuggestion'
import type { TurnRetryOffer } from '~/stores/chatTurnRetryOffer'
import type { ControlRequest } from '~/stores/control.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { AgentRestartAction, Tab } from '~/stores/tab.types'
import Pause from 'lucide-solid/icons/pause'
import Play from 'lucide-solid/icons/play'
import SendHorizontal from 'lucide-solid/icons/send-horizontal'
import Square from 'lucide-solid/icons/square'
import { createEffect, createMemo, createSignal, on, onCleanup, onMount, Show, untrack } from 'solid-js'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { usePreferences } from '~/context/PreferencesContext'
import { AgentActivityState, AgentInputQueuePauseReason, AgentInputState, AgentProvider, QueuedInputDispatch } from '~/generated/proto/leapmux/v1/agent_pb'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { EDITOR_MIN_HEIGHT } from '~/lib/editor/editorMinHeight'
import { keepFocusOnPress } from '~/lib/focusRetention'
import { flavorFromOs } from '~/lib/paths'
import { rateLimitResetTooltip, rateLimitStatusLabel } from '~/lib/rateLimitUtils'
import { dismissSoftKeyboard } from '~/lib/softKeyboard'
import { validRecovery } from '~/models/agentInputRecovery'
import { requestInstanceId } from '~/stores/control.store'
import { registerEditorRef } from '~/stores/editorRef.store'
import { registerChatPanel, unregisterChatPanel } from '~/stores/focusedChatPanel.store'
import { repoGitView } from '~/stores/repoGit'
import { optionValuesFromGroups } from '~/stores/tab.helpers'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { hideInNarrowComposer } from '~/styles/shared.css'
import { iconSize } from '~/styles/tokens'
import { createAgentComposerActionStateStore } from './agentComposerActionState'
import { useAgentInfoCard } from './AgentInfoCard'
import { AgentInputQueue } from './AgentInputQueue'
import { AgentInputQueuePauseBanner } from './AgentInputQueuePauseBanner'
import { isDeliveryFailedState, queueHeadIndex, requiresLoginRecovery } from './agentInputQueuePolicy'
import { ANY_FILE_ATTACHMENT_CAPABILITIES, clearAttachments as clearCachedAttachments, totalAttachmentSize } from './attachments'
import { AttachmentStrip } from './AttachmentStrip'
import * as styles from './ChatView.css'
import { ComposerPlusMenu } from './composer/ComposerPlusMenu'
import { ComposerScheduleControl } from './composer/ComposerScheduleControl'
import { ComposerStatusBar } from './composer/ComposerStatusBar'
import { clearScheduleDraft, getScheduleDraft, hydrateScheduleDraft, prepareScheduleDraft, scheduleDraftEpoch, scheduleDraftMetadataRecords, setScheduleDraft as storeScheduleDraft } from './composer/scheduleDrafts'
import { checkSchedule, datetimeLocalOf, EMPTY_SCHEDULE, scheduleRefusalMessage } from './composer/scheduleSend'
import { ControlRequestActions, ControlRequestContent } from './ControlRequestBanner'
import { useControlResponseHandling } from './controlResponseHandling'
import { actionButtonClass } from './controls/ControlActionRow'
import { createControlAnswerState } from './controls/types'
import { MarkdownEditor } from './markdownEditor/MarkdownEditor'
import { PendingQuestionsBanner } from './PendingQuestionsBanner'
import { PromptSuggestionChip } from './PromptSuggestionChip'
import { activePermissionPreset, permissionPresetsFromProto, usablePresets } from './providerSettings'
import { createQueueEditSession } from './queueEditSession'
import {
  OPTION_ID_MODEL,
  optionGroup,
  selectedModelContextWindow,
} from './settingsGroups'
import { storedSecretsActions } from './storedSecrets'
import { StoredSecretsDialog } from './StoredSecretsDialog'
import { TurnRetryOfferBanner } from './TurnRetryOfferBanner'
import { useChatAttachments } from './useChatAttachments'
import { useEditorMinHeight } from './useEditorMinHeight'
import { ContextUsageGrid } from './widgets/ContextUsageGrid'

export interface AgentEditorPanelProps {
  onSubmittedDraftCleared?: () => void
  /** See `MarkdownEditorProps.suppressAutoFocus`. Forwarded unchanged. */
  suppressAutoFocus?: () => boolean
  agentId: string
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
  /** Ref to expose the addFiles function for external callers (e.g. ChatDropZone). */
  addFilesRef?: (fn: (files: FileList | File[] | PendingAttachmentFile[]) => Promise<number>) => void
  /** Ref to expose directory-aware drop handling for external callers (e.g. ChatDropZone). */
  addDropDataTransferRef?: (fn: (dataTransfer: DataTransfer) => Promise<number>) => void
  /**
   * Ref to expose the triggerSend function for external callers. The send
   * awaits an RPC, so it answers a promise that the caller discards.
   */
  triggerSendRef?: (fn: () => void | Promise<void>) => void
  /** Notifies the host whenever the composer's attachment eligibility changes. */
  onAcceptsAttachmentsChange?: (accepts: boolean) => void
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
  let panelRef: HTMLDivElement | undefined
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
  // The worker of the agent whose stored secrets the dialog shows, or undefined
  // while it is shut. The Worker states the capability for a running root agent
  // only (AgentInfo.supports_stored_secrets).
  const [storedSecretsWorker, setStoredSecretsWorker] = createSignal<string>()
  const openStoredSecrets = () => {
    const agent = props.agent
    if (agent?.supportsStoredSecrets && agent.workerId)
      setStoredSecretsWorker(agent.workerId)
  }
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
  // The queue-edit session owns the open edit and everything it holds. The
  // panel creates it BEFORE `useChatAttachments`, because `attachmentDraftKey`
  // is that hook's input, and calls `bindAttachments` below with that hook's
  // outputs. See `bindAttachments` for the rule.
  const queueEdit = createQueueEditSession({
    agentId: () => props.agentId,
    inputQueue: () => props.inputQueue,
    clientId: () => props.queueClientId,
    onBeginQueueEdit: () => props.onBeginQueueEdit,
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
  createEffect(on(scheduleIdentity, identity => void scheduleFetch.run(identity)))
  const scheduleHydrated = () => {
    const identity = scheduleIdentity()
    const failure = scheduleReadFailure()
    // Retry remounts both the composer and editor, which share this read.
    if (failure?.identity === identity)
      throw failure.cause
    return hydratedScheduleIdentity() === identity && documentDraftKey() === queueEdit.attachmentDraftKey()
  }

  // Restore one lifetime for text and metadata after both reads finish.
  createEffect(on(
    () => [
      queueEdit.attachmentDraftKey(),
      scheduleHydrated(),
      persistEditorDraft(),
    ] as const,
    ([key, ready, persist]) => {
      if (ready)
        persist?.(key)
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

  // Editor content ref for programmatic get/set of editor markdown.
  let editorContentRef: EditorContentRef | undefined
  let editorFocusFn: (() => void) | undefined
  let editorInsertFn: ((text: string) => void) | undefined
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
  const providerPresets = createMemo(() => permissionPresetsFromProto(props.agent?.permissionPresets))
  const permissionPresets = createMemo<PermissionPresetController | undefined>(() => {
    const usable = usablePresets(providerPresets(), props.agent?.optionGroups)
    // The preset the session already has on. A control request's pill group
    // opens on it, and only this scope holds both halves it needs -- the live
    // catalog and the confirmed values.
    const active = activePermissionPreset(usable, props.agent?.optionGroups, currentOptionValues())
    return Object.keys(usable).length > 0
      ? {
          ...usable,
          ...(props.onSettingChange !== undefined
            ? { apply: props.onSettingChange }
            : {}),
          ...(active !== undefined
            ? { active }
            : {}),
        }
      : undefined
  })

  /**
   * Whether `chord` asks to steer the message into the running turn. "Send and
   * steer" gives the steer to the primary chord, and the alternate chord (Alt
   * or Option added) then sends plainly; off swaps the two.
   */
  const chordSteers = (chord: SendChord) => (chord === 'primary') === preferences.steerOnSend()

  // The plan-mode toggle reads the current option values from its `agent` view,
  // derived here from the option groups.
  // Assigned immediately after `useChatAttachments` below; the callbacks inside
  // `useControlResponseHandling` only invoke it on user sends.
  let attRef: ReturnType<typeof useChatAttachments> | undefined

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
    () => attRef?.attachments() ?? [],
    async (content, fileAttachments, chord) => {
      if (!scheduleHydrated())
        return false
      const state = actionState()
      // Capture the composer's identity BEFORE anything awaits: an agent
      // switch mid-flight must neither clear another agent's schedule draft
      // nor attribute this send to the newly focused tab.
      const editingAtSend = queueEdit.activeEditingInput()
      const storedSchedule = editingAtSend?.scheduledAt
      const sentScheduleDraftKey = untrack(queueEdit.attachmentDraftKey)
      const check = checkSchedule(untrack(scheduleDraft), new Date(), storedSchedule)
      // An unanswered ordinary send may still use its original expired
      // schedule. The request layer checks that case and sends it atomically.
      if (check.verdict === 'invalid' || (check.verdict === 'notFuture' && editingAtSend)) {
        showWarnToast('Could not schedule the message', scheduleRefusalMessage(check.verdict))
        return false
      }
      // An edit that kept the stored schedule leaves it to the Worker, so a
      // deadline that a provider moved during the edit survives the save.
      const editSchedule = check.verdict === 'unchanged'
        ? undefined
        : check.wire
      const sentAttachmentDraftKey = attRef
        ? untrack(attRef.activeDraftKey)
        : ''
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
            showWarnToast('Could not schedule the message', scheduleRefusalMessage('notFuture'))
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
        // A successful send clears ONLY the schedule draft that it sent, even
        // when the panel moved to another agent while the send was in flight.
        clearScheduleDraft(sentScheduleDraftKey)
        if (attRef && untrack(attRef.activeDraftKey) === sentAttachmentDraftKey)
          attRef.clearAllAttachments()
        else if (sentAttachmentDraftKey)
          clearCachedAttachments(sentAttachmentDraftKey)
      }
      finally {
        state.sending.stop()
        state.setEnqueueInFlight(false)
      }
      return undefined
    },
  )

  const activeDraftKey = createMemo(() => {
    if (!props.agentId)
      return undefined
    const page = ctrl.activeQuestionPage()
    if (page)
      return `${props.agentId}-ctrl-${requestInstanceId(page.request)}-q-${page.questionIndex}`
    const request = ctrl.activeControlRequest()
    if (!request)
      return queueEdit.attachmentDraftKey()
    // Keyed on the request INSTANCE, so a re-ask that reuses the id opens an
    // empty editor rather than the text the user typed for the instance that
    // went away. `cleanupControlRequestDrafts` composes the same key.
    const pageSuffix = ctrl.isAskUserQuestion()
      ? `-q-${answerState.currentPage()}`
      : ''
    return `${props.agentId}-ctrl-${requestInstanceId(request)}${pageSuffix}`
  })

  const siblingControlAttachments = (): FileAttachment[] => {
    const surface = ctrl.activeControlSurface()
    if (surface?.kind !== 'question')
      return []
    const current = answerState.currentPage()
    const siblings: FileAttachment[] = []
    for (let flatPage = 0; flatPage < surface.questions.length; flatPage++) {
      if (flatPage === current)
        continue
      siblings.push(...(answerState.pageAttachments?.(flatPage) ?? []))
    }
    return siblings
  }
  const siblingControlAttachmentCount = () => siblingControlAttachments().length
  const siblingControlAttachmentBytes = () => totalAttachmentSize(siblingControlAttachments())

  const att = useChatAttachments({
    agentId: () => activeDraftKey() ?? '',
    agentProvider: () => props.agent?.agentProvider ?? AgentProvider.CLAUDE_CODE,
    providerLabel: currentProviderLabel,
    capabilitiesOverride: () => ctrl.activeControlRequest()
      ? ANY_FILE_ATTACHMENT_CAPABILITIES
      : undefined,
    extraCount: siblingControlAttachmentCount,
    extraBytes: siblingControlAttachmentBytes,
  })
  attRef = att
  queueEdit.bindAttachments({
    activeDraftKey: att.activeDraftKey,
    invalidateReads: att.invalidateReads,
  })
  const attachments = att.attachments
  const acceptAttribute = att.acceptAttribute
  const addFiles = att.addFiles
  const removeAttachment = att.removeAttachment

  /**
   * The ONE predicate for whether the composer accepts attachments right now.
   * Normal chat accepts attachments unless disabled or an enqueue is in flight;
   * an active control request accepts attachments when its editor is active
   * (`editorPurpose !== 'none'`), its persisted answer is ready, and no submit
   * is in flight.
   */
  const acceptsAttachments = () => !disabled() && !enqueueInFlight() && (
    !ctrl.activeControlRequest()
    || (ctrl.editorPurpose() !== 'none' && answerState.ready() && !answerState.responsePending())
  )
  createEffect(() => {
    props.onAcceptsAttachmentsChange?.(acceptsAttachments())
  })

  const clearSingleSelectOnAttach = (addedCount: number, expectedDraftKey: string | undefined) => {
    if (addedCount <= 0 || !expectedDraftKey)
      return
    if (untrack(att.activeDraftKey) !== expectedDraftKey || untrack(activeDraftKey) !== expectedDraftKey)
      return
    if (untrack(ctrl.isAskUserQuestion) && untrack(ctrl.editorTextReplacesOptions)) {
      const page = untrack(answerState.currentPage)
      answerState.setSelections(prev => (prev[page] ?? []).length > 0
        ? { ...prev, [page]: [] }
        : prev)
    }
  }
  const addFilesAndSyncSelection = async (
    files: FileList | File[] | PendingAttachmentFile[],
    isPastedImage?: boolean,
  ): Promise<number> => {
    if (!acceptsAttachments())
      return 0
    const keyAtStart = untrack(activeDraftKey)
    const addedCount = await addFiles(files, isPastedImage)
    clearSingleSelectOnAttach(addedCount, keyAtStart)
    return addedCount
  }
  const addDroppedDataTransferAndSyncSelection = async (dataTransfer: DataTransfer): Promise<number> => {
    if (!acceptsAttachments())
      return 0
    const keyAtStart = untrack(activeDraftKey)
    const addedCount = await att.addDroppedDataTransfer(dataTransfer)
    clearSingleSelectOnAttach(addedCount, keyAtStart)
    return addedCount
  }
  const handleFileInputChange = () => {
    if (!fileInputRef)
      return
    if (!acceptsAttachments()) {
      fileInputRef.value = ''
      return
    }
    if (fileInputRef.files?.length) {
      const selected = [...fileInputRef.files]
      fileInputRef.value = ''
      void addFilesAndSyncSelection(selected)
    }
  }
  const addFilesWhenReady = (...args: Parameters<typeof addFiles>) => addFilesAndSyncSelection(...args)
  const addDropDataTransferWhenReady = (dataTransfer: DataTransfer) => addDroppedDataTransferAndSyncSelection(dataTransfer)

  /**
   * Whether an EMPTY composer still submits something.
   *
   * One definition, read by the editor's own Enter handling and by the keyboard
   * layer's emptiness context. Two copies would eventually disagree, and the
   * disagreement has a name: `$mod+Enter` would steer the input queue at the
   * exact moment a control request waits for an approval this submits.
   */
  const allowEmptySend = () => {
    if (ctrl.activeControlRequest()) {
      if (ctrl.editorPurpose() === 'none')
        return false
      return !ctrl.isAskUserQuestion() || attachments().length > 0
    }
    return attachments().length > 0
  }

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

  // Expose addFiles for external callers (e.g. ChatDropZone).
  // oxlint-disable-next-line solid/reactivity -- one-time ref registration, addFilesWhenReady is stable
  props.addFilesRef?.(addFilesWhenReady)
  // oxlint-disable-next-line solid/reactivity -- one-time ref registration, handler is stable
  props.addDropDataTransferRef?.(addDropDataTransferWhenReady)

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
    const os = workerInfoStore.getOs(props.agent?.workerId ?? '')
    return {
      isWorktree: git?.isWorktree ?? false,
      name: git?.branchLabel ?? '',
      directory: git?.toplevel ?? '',
      homeDir: workerHomeDir(),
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
    get agent() { return props.agent },
    get agentSessionInfo() { return props.agentSessionInfo },
    get branchName() { return branchGitView()?.branchLabel },
    get gitView() { return branchGitView() },
    get homeDir() { return workerHomeDir() },
    get workerName() { return workerInfoStore.getName(props.agent?.workerId ?? '') },
  })
  const modelContextWindow = createMemo(() =>
    selectedModelContextWindow(props.agent?.optionGroups, currentModel())?.tokens,
  )
  createEffect(() => {
    const agentId = props.agentId
    const draftKey = activeDraftKey()
    const content = editorContentRef
    const focus = editorFocusFn
    // Register the editor once it displays the current draft.
    if (!draftKey || documentDraftKey() !== draftKey || !editorReady() || !content || !focus)
      return
    const release = untrack(() => registerEditorRef(agentId, {
      get: content.get,
      set: content.set,
      focus,
      insert: text => editorInsertFn?.(text),
      writable: () => !disabled(),
    }))
    onCleanup(release)
  })
  let triggerSend: (() => void | Promise<void>) | undefined

  // Registering the chat panel at mount keeps `chatInputEmpty` false until
  // `editorContentRef` lands while `MarkdownEditor` builds asynchronously.
  onMount(() => {
    if (panelRef) {
      registerChatPanel(panelRef, {
        send: () => triggerSend?.(),
        hasPendingInput,
      })
    }
    onCleanup(() => {
      if (panelRef)
        unregisterChatPanel(panelRef)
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
          providerLabel={currentProviderLabel()}
          onRecover={validRecovery(props.inputQueue?.processRecovery) && props.onRecoverInputProcess
            ? openInputRecovery
            : undefined}
          paused={queuePaused() && queueControlsShown()}
          busy={pauseInFlight()}
          reason={queuePauseReason()}
          onResume={toggleInputQueuePause}
        />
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
          prepareDraft={prepareScheduleDraft}
          draftMetadataRecords={scheduleDraftMetadataRecords}
          onDocumentDraftReady={setDocumentDraftKey}
          {...(props.suppressAutoFocus !== undefined
            ? { suppressAutoFocus: props.suppressAutoFocus }
            : {})}
          draftKey={(() => {
            const key = activeDraftKey()
            const controlRequestId = ctrl.activeQuestionPage()?.request.requestId ?? ctrl.activeControlRequest()?.requestId
            return {
              agentId: props.agentId,
              ...(key !== undefined
                ? { key }
                : {}),
              ...(controlRequestId !== undefined
                ? { controlRequestId }
                : {}),
            }
          })()}
          onSend={ctrl.activeControlRequest()
            ? ctrl.handleControlSend
            : ctrl.handleSend}
          onAfterSend={queueEdit.handleAfterSend}
          onSubmittedDraftCleared={() => props.onSubmittedDraftCleared?.()}
          onDraftKeyChanged={(key) => {
            const pending = queueEdit.takePendingTextForDraftKey(key)
            if (pending !== undefined)
              editorContentRef?.set(pending)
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
              props.triggerSendRef?.(fn)
            },
            focusRef: (fn) => {
              editorFocusFn = fn
              props.focusRef?.(fn)
            },
            contentRef: (get, set) => {
              editorContentRef = { get, set }
            },
            insertRef: (fn) => {
              editorInsertFn = fn
            },
            onReady: () => {
              const pending = queueEdit.takePendingText()
              if (pending !== undefined)
                editorContentRef?.set(pending)
              setEditorReady(true)
            },
          }}
          // `acceptsAttachments` decides whether the composer accepts files right
          // now (normal chat or an eligible control request). `MarkdownEditor`
          // reads these handlers at event time and blocks raw Base64 file pastes
          // even when `attachments` is absent.
          // `addFiles`'s second argument marks a pasted image, which changes its filename.
          {...(acceptsAttachments()
            ? {
                attachments: {
                  onPaste: files => void addFilesAndSyncSelection(files, true),
                  onDrop: dataTransfer => void addDroppedDataTransferAndSyncSelection(dataTransfer),
                },
              }
            : {})}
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
            <Show when={ctrl.activeControlRequest()} keyed>
              {request => (
                <ControlRequestContent
                  request={request}
                  copyRequest={ctrl.activeQuestionPage()?.request ?? request}
                  answerState={answerState}
                  optionsDisabled={ctrl.editorTextReplacesOptions() && (hasContent() || attachments().length > 0)}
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
          )}
          aboveInput={(
            <Show when={!ctrl.activeControlRequest() || ctrl.editorPurpose() !== 'none'}>
              <AttachmentStrip attachments={attachments} onRemove={removeAttachment} />
            </Show>
          )}
          plus={(
            // The `[+]` menu stays available during control requests (settings/mode
            // remain adjustable); "Attach file" follows `acceptsAttachments()`.
            <ComposerPlusMenu
              restartAction={props.restartAction}
              optionGroups={props.agent?.optionGroups}
              optionValues={currentOptionValues()}
              onAttachFile={() => fileInputRef?.click()}
              canAttach={acceptsAttachments()}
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
              {...(props.onSettingChange !== undefined
                ? { onSettingChange: props.onSettingChange }
                : {})}
              {...(props.disabledReason !== undefined
                ? { disabledReason: props.disabledReason }
                : {})}
              {...(enqueueInFlight()
                ? { attachmentDisabledReason: 'Queueing input…' }
                : answerState.responsePending()
                  ? { attachmentDisabledReason: 'Submitting answer…' }
                  : {})}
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
              {...(props.agent?.supportsStoredSecrets
                ? { onOpenStoredSecrets: openStoredSecrets }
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
                        request={request}
                        answerState={answerState}
                        onDecide={ctrl.decideFor(request)}
                        onSubmitQuestionGroup={ctrl.submitQuestionGroup}
                        onRejectQuestion={ctrl.rejectQuestion}
                        onRecordResponse={() => ctrl.recordResponse(request)}
                        hasEditorContent={ctrl.editorPurpose() !== 'none' && (hasContent() || attachments().length > 0)}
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
                          disabled={(!hasContent() && attachments().length === 0) || disabled() || sending() || !scheduleHydrated()}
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
      <Show when={storedSecretsWorker()} keyed>
        {workerId => (
          <StoredSecretsDialog
            providerLabel={currentProviderLabel()}
            actions={storedSecretsActions(workerId, props.agentId)}
            onClose={() => setStoredSecretsWorker()}
          />
        )}
      </Show>
    </div>
  )
}
