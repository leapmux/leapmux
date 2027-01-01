import type { Component, ParentComponent } from 'solid-js'
import type { ClassifiedEntry } from './chatEntryCache'
import type { ChatFindLiveMessage } from './ChatFindBar'
import type { ChatRowItem } from './chatRowItem'
import type { SeekOutcome } from './chatSeek'
import type { MessageBubbleHost, MessageSideChat } from './MessageBubble'
import type { MessageContextResolver } from './messageContextResolver'
import type { MessageUiKey } from './messageUiKeys'
import type { ChatRow } from './model/row'
import type { RenderReadiness } from './renderReadiness'
import type { ChatHistoryBridge, StepTarget } from './timeline/chatNavigator'
import type { ChatTimelineSource } from './timeline/createChatTimeline'
import type { EpisodeHeaderNavigation } from './timeline/EpisodeHeader'
import type { ReadPositionDeps, StoredReadPosition } from './timeline/readPosition'
import type { ChatLoadedRows, ChatScrollState, PaginationCallbacks, UseChatScrollResult } from './useChatScroll'
import type { ChatVirtualizerRange } from './useChatVirtualizer'
import type { ArtifactGroupLeafSelection } from '~/components/artifacts/artifactGroupData'
import type { FileAttachment } from '~/components/chat/attachments'
import type { SelectionComment, SelectionCommentTargetOf } from '~/components/common/selectionComment'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import type { ArtifactAddress, ArtifactGroupAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { FindMatcherOptions } from '~/lib/search/documentHighlights'
import type { TodoItem } from '~/models/todo'
import type { LiveGenerationProgress, LiveModelAPIRetry } from '~/stores/agentSession.store'
import type { BackgroundTaskItem } from '~/stores/chatBackgroundTasks'
import type { LiveCompaction } from '~/stores/chatCompaction'
import type { GoalSurface } from '~/stores/chatGoal'

import type { LandingRefillPages, ViewportHistoryIntent } from '~/stores/chatTypes'
import type { ChatHistoryPosition } from '~/stores/navigationHistory.types'
import type { AgentRestartAction, ArtifactViewMode, StartupCloseAction } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import ArrowDown from 'lucide-solid/icons/arrow-down'
import { createComputed, createEffect, createMemo, createSignal, createUniqueId, For, Match, on, onCleanup, onMount, Show, Switch, untrack, useContext } from 'solid-js'
import { workspaceArtifactDiscovery } from '~/components/artifacts/artifactDiscovery'
import { resolveArtifactQuoteContext } from '~/components/artifacts/artifactQuoteContext'
import { toReviewDraftAttachments } from '~/components/chat/attachments'
import { Icon } from '~/components/common/Icon'
import { SelectionActionsProvider } from '~/components/common/SelectionActionsProvider'
import { SelectionQuotePopover } from '~/components/common/SelectionQuotePopover'
import { Spinner } from '~/components/common/Spinner'
import { StableFor } from '~/components/common/StableFor'
import { Tooltip } from '~/components/common/Tooltip'
import { FloatingCommentOverlay } from '~/components/review/FloatingCommentOverlay'
import { useSideChatStarter } from '~/components/sidechat/sideChatStarter'
import { usePreferences } from '~/context/PreferencesContext'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { ReviewCommentAnchorSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { useIsMobileLayout } from '~/hooks/useIsMobileLayout'
import { messageSpanIdentity } from '~/lib/messageSpan'
import { SEARCH_PART_FIELD } from '~/lib/search/chatPartFields'
import { onSyntaxThemeChange } from '~/lib/syntaxThemeStore'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { searchStore } from '~/stores/search.store'
import { useUnsavedComment } from '~/stores/unsavedComments'
import { motion } from '~/styles/tokens'
import { AgentStartupBanner } from './AgentStartupBanner'
import { createChatCommentTargetResolver } from './chatCommentTarget'
import { createClassifiedEntryCache, createRequestRowPresence, heightKeyForEntry, renderKeyForEntry } from './chatEntryCache'
import { ChatExpansion } from './ChatExpansion'
import { ChatFindBar } from './ChatFindBar'
import { createChatFonts } from './chatFonts'
import { ChatHiddenPremeasure } from './chatHiddenPremeasure'
import { ROW_ALIGN_OFFSET_PX } from './chatLayoutShift'
import { createMessageUiState } from './chatMessageUiState'
import { createOrderedTailReveal } from './chatOrderedReveal'
import { createPendingRows, isPendingRowId, messageIdOfRow, pendingRowId } from './chatPendingRows'
import { createChatPremeasureBands } from './chatPremeasureBands'
import { revisionKeyMember } from './chatRevisionKey'
import { createRowAdmission } from './chatRowAdmission'
import { kindScopedLayoutKey } from './chatRowGeometry'
import { createRowHeightCache } from './chatRowHeightCache'
import { createRowHeightPersistence } from './chatRowHeightPersistence'
import { READ_DIVIDER_GAP_PX, sameChatRowItems } from './chatRowItem'
import { createChatRowWidth } from './chatRowWidth'
import { createScrollActivity } from './chatScrollActivity'
import { firstServerRowIndexAtOrAfterSeq, nearestServerRowIndexBySeq } from './chatScrollAnchor'
import { isListScrollKey } from './chatScrollInput'
import { ChatScrollRail } from './ChatScrollRail'
import { applyChatSearchHighlights, clearChatSearchHighlights, updateActiveChatSearchHighlight } from './chatSearchHighlight'
import { createDelayedSet, createFlingSkeletonRegistry, createLingerSet } from './chatSkeletonCrossfade'
import * as styles from './ChatView.css'
import { computeOverscanPx, createViewportSizeObserver, measureSpaceToken } from './chatViewportGeometry'
import { TocLayoutShiftProvider } from './markdownToc/tocLayoutShiftContext'
import { MessageBubble } from './MessageBubble'
import { MessageContextMenuHostProvider } from './MessageContextMenuHost'
import { createMessageRenderCacheStore } from './messageRenderCache'
import { messageRowChrome } from './messageRowLayout'
import { expandedUiKeyFor, MESSAGE_UI_KEY, messageUiDefault } from './messageUiKeys'
import { rowDrawsResult, rowHasRequestRow } from './model/derivations'
import { createRowReadinessRegistry, useReplacingReadiness } from './renderReadiness'
import { searchableTextForRow } from './results/rowText'
import { REQUEST_ROW_EXPAND_KEYS, rowExpandKey } from './results/toolRowState'
import { agentRegistryTitle } from './results/tools/agent'
import { dispatchParts } from './results/tools/index'
import { extractedRow } from './rowExtraction'
import { cachedChatRow, cachedSpanHeaderCall } from './rowModelCache'
import { ChatOutline } from './timeline/ChatOutline'
import { createChatTimeline } from './timeline/createChatTimeline'
import { EpisodeHeader, episodeTurnAt } from './timeline/EpisodeHeader'
import { ReadDivider } from './timeline/ReadDivider'
import { createReadPosition } from './timeline/readPosition'
import { useChatScroll } from './useChatScroll'
import { useChatVirtualizer } from './useChatVirtualizer'
import { ChatRowSkeleton } from './widgets/ChatRowSkeleton'
import { CompactionIndicator } from './widgets/CompactionIndicator'
import { ModelAPIRetryIndicator } from './widgets/ModelAPIRetryIndicator'
import { SpanLineGapBridges } from './widgets/SpanLineGapBridges'
import { SpanLines } from './widgets/SpanLines'
import { reservedRowContentColumnStyle, rowBleedLeftStyle } from './widgets/SpanLines.geometry'
import { ThinkingIndicator } from './widgets/ThinkingIndicator'

const READER_INPUT_EVENTS = [
  'pointerdown',
  'keydown',
  'wheel',
  'touchstart',
] as const

/**
 * Quiet period after the last scroll before syntax highlighting (and the premeasure
 * warm-up) resumes. Exported so a test can measure the boundary from this value rather
 * than a hand-copied literal.
 */
export const SYNTAX_HIGHLIGHT_SCROLL_IDLE_MS = 160
/**
 * How long the floating scroll rail stays lit after the last scroll activity. Every
 * viewport and pointer fades it the same way. Much longer than the syntax-highlight
 * pause on purpose: that one only has to outlast a repaint, while this is a navigation
 * affordance the reader must have time to see, aim at, and tap a jump dot on. A mouse
 * that rests on the strip holds it lit past this window -- see the rail's `hovered`.
 */
export const RAIL_VISIBLE_IDLE_MS = 1200
// How long an outgoing skeleton lingers (fading via rowSkeletonClosing) after
// its real content takes over, so the swap reads as a crossfade instead of a
// pop. The shared motion token keeps this unmount timer and the CSS fade
// duration in lockstep (see tokens.ts).
export const SKELETON_CROSSFADE_MS = motion.medium
// How long a wait must last before its loading affordance is painted: the loading
// skeleton of a row whose content is pending, and the indicators for staged rows and
// for the first view. A fast wait (a freshly appended tail that measures in a frame)
// settles well under this, so nothing flashes; only a genuinely slow wait surfaces an
// affordance. See createDelayedSet. A mounted row that an expand-collapse or a
// diff-view switch resizes does not hide at all: it keeps its measured height until
// the next read of its element commits the new one (see RowHeightCache.heightOf).
export const SKELETON_SHOW_DELAY_MS = 500
/**
 * How long the row width must hold before a hidden copy renders at it. A window resize
 * reports a new width in each frame; without the wait, each frame would render a band of
 * hidden copies at a width that the next frame drops.
 */
export const STAGING_WIDTH_SETTLE_MS = 150

/**
 * The inset (px) of the virtual spacer in the scroll coordinates of the list element: the
 * top padding of the list and the row gap above the spacer (see `messageList`). The flex
 * spacer between them has no height while the list overflows the view (see
 * chatLayoutShift for a shorter list). A value that is not in px reads as 0, as an
 * unresolved `var()` does in jsdom.
 */
function readSpacerInset(listEl: HTMLElement): number {
  const style = getComputedStyle(listEl)
  return (Number.parseFloat(style.paddingTop) || 0) + (Number.parseFloat(style.rowGap) || 0)
}

/** Imperative scroll API published by ChatView via `onScrollApiReady`. */
export interface ChatScrollApi {
  noteScrollRange: () => void
  readHistoryIntent: () => ViewportHistoryIntent | undefined
  getScrollState: () => ChatScrollState | undefined
  startupBannerVisible: () => boolean
  forceScrollToBottom: () => void
  pageScroll: (direction: -1 | 1) => void
  step: (target: StepTarget, direction: -1 | 1) => void
  toggleOutline: () => void
  isOutlineOpen: () => boolean
  navigateBack: () => void
  jumpToMessage?: (seq: bigint, messageId: string, options?: { recordHistory?: boolean, cause?: 'visit' | 'cycle' }) => Promise<'found' | 'missing' | 'interrupted'>
  seekFromHistory?: (position: ChatHistoryPosition, signal: AbortSignal) => Promise<SeekOutcome>
  revealSearchMatch?: (seq: bigint, messageId: string, partId?: string, query?: string, partField?: string, options?: { recordHistory?: boolean, cause?: 'visit' | 'cycle' }) => Promise<'found' | 'missing' | 'interrupted'>
  openFind?: (initialQuery?: string) => void
  noteReaderInput: () => void
}

/**
 * Pagination / windowing inputs: the boolean state signals PLUS the load/jump/trim
 * callbacks (PaginationCallbacks). Grouped into one prop so adding a windowing flag
 * touches a single typed surface instead of the flat prop list. The host builds this
 * once; the wiring block unpacks it into useChatScroll's flat ACCESSOR options (the
 * hook takes accessors where ChatView passes plain values, so the two layers can't
 * share the same object -- see PaginationCallbacks).
 */
export interface ChatPaginationProps extends PaginationCallbacks {
  /** Whether there are older messages available to fetch. */
  hasOlderMessages?: boolean
  /** Whether a fetch for older messages is in progress. */
  fetchingOlder?: boolean
  /** Whether newer messages exist beyond the in-memory window (scrolled away from the tail). */
  hasNewerMessages?: boolean
  /** Whether a fetch for newer messages / jump-to-latest is in progress. */
  fetchingNewer?: boolean
  /** Whether the window is within a page of the raw ceiling (can't grow); see chatStore.atWindowCeiling. */
  atWindowCeiling?: boolean
}

/**
 * Agent-lifecycle inputs: status + startup phase, plus the in-flight working / thinking
 * telemetry. Together they drive the empty-state startup banner and the thinking
 * indicator. Grouped so the lifecycle surface is one typed object on the prop list.
 *
 * The telemetry members allow an explicit `undefined`: the host (TileRenderer) supplies
 * them through per-field getters whose answers are legitimately absent while the agent
 * runs, and presence is checked at every read, so undefined is the live "absent for now"
 * state rather than a construction mistake.
 */
export interface AgentLifecycleProps {
  /** A compaction can remain active after the model turn ends. */
  liveCompaction?: LiveCompaction | undefined
  liveModelAPIRetry?: LiveModelAPIRetry | undefined
  /** Whether the agent is actively working (for showing the thinking indicator). */
  agentWorking?: boolean
  /** Live counters from one Worker revision. */
  progress?: LiveGenerationProgress
  /**
   * Agent status. STARTING shows a loader with the provider name in the empty-state
   * area; STARTUP_FAILED shows the server error in --danger. The editor beneath remains
   * interactive during STARTING so the user can type ahead.
   */
  agentStatus?: AgentStatus | undefined
  restartAction?: AgentRestartAction | undefined
  /** Closes the tab from the startup-error panel. Absent when the tab cannot be closed. */
  closeAction?: StartupCloseAction | undefined
  /** Error text from the backend's AgentStatusChange.startup_error. */
  startupError?: string | undefined
  /** Phase label from AgentStatusChange.startup_message while STARTING (e.g. "Checking Git status…"). */
  startupMessage?: string | undefined
  /** Open the pending startup confirmation prompt for this tab (defined only when one is pending and actionable). */
  onOpenStartupPrompt?: (() => void) | undefined
  /** Human-readable label for the agent provider (e.g. "Claude Code"). */
  providerLabel?: string
  /** Full registry (active + past) for the chip and the popover it opens. */
  backgroundTasks?: BackgroundTaskItem[]
  onOpenSubagent?: (item: BackgroundTaskItem) => void
  /** Open an image a chat row rendered in its own tab. */
  onOpenImage?: (image: { seq: bigint, index: number, filePath?: string, title: string }) => void
  /**
   * Record the reader's authorization for an action that automatic review denied.
   * The callback is absent while the agent cannot accept approval.
   */
  onApproveAutoReviewDenial?: ((messageId: string, reviewId: string) => Promise<void>) | undefined
  /** The agent's to-do list for the todos chip + popover. */
  todos?: TodoItem[]
  /** The root session goal for the Goals & To-dos popover. */
  goal?: GoalSurface | undefined
}

/**
 * The timeline data ({@link ChatTimelineSource}) plus the read-position callbacks
 * the host wires per agent.
 */
export interface ChatTimelineProps extends ChatTimelineSource {
  readPosition: Pick<ReadPositionDeps, 'get' | 'advance' | 'now'> & {
    enabled: boolean
    synced?: StoredReadPosition | undefined
  }
}

interface ChatViewProps {
  artifactWorkspaceId?: string | undefined
  artifactWorkspaceArchived?: boolean | undefined
  artifactWorkerId?: string | undefined
  /** The Worker that holds this transcript, for side chats. A view without `artifactWorkerId` can have it too. */
  sourceWorkerId?: string | undefined
  onOpenArtifact?: ((address: ArtifactAddress, mode?: ArtifactViewMode) => void) | undefined
  onOpenArtifactAsChild?: ((address: ArtifactAddress, title?: string, mode?: ArtifactViewMode) => void) | undefined
  onOpenArtifactGroup?: ((address: ArtifactGroupAddress, initialSelection?: ArtifactGroupLeafSelection) => void) | undefined
  onOpenArtifactGroupAsChild?: ((address: ArtifactGroupAddress, title?: string) => void) | undefined
  /**
   * Stable agent id. Forwarded to ThinkingIndicator so the random
   * spinner verb persists across re-mounts caused by layout-tree
   * restructures (tile split / make-grid / close-grid).
   */
  agentId?: string
  /**
   * Whether this view is a SUBAGENT's own transcript rather than the transcript
   * that spawned it. Reaches the message classifier, where the same wire shape
   * means different things on the two sides: a user message stamped with the
   * spawning tool_use id is the prompt sent TO a subagent in the parent, and an
   * ordinary message inside the child.
   */
  isChildTranscript?: boolean
  messages: AgentChatMessage[]
  /**
   * Whether this ChatView is the active tab in its tile. Forwarded to the
   * thinking indicator so it can suspend its compass simulation when the
   * user can't see it (every agent tab is mounted, including hidden ones).
   */
  tabActive?: boolean
  /** Workspace working directory for relativizing file paths in tool messages. */
  workingDir?: string | undefined
  /** Worker's home directory for tilde (~) path simplification. */
  homeDir?: string
  /** Pagination / windowing state + callbacks (see ChatPaginationProps). */
  pagination?: ChatPaginationProps
  /**
   * Seq-space timeline data: landmarks, sequence range, on-demand labels, and read position.
   * No timeline surface mounts before `timeline.loaded` is true.
   */
  timeline?: ChatTimelineProps
  /** Saved scroll state for viewport restoration on tab switch. */
  savedViewportScroll?: ChatScrollState | undefined
  /** Called when saved scroll state should be cleared after restoration. */
  onClearSavedViewportScroll?: () => void
  /**
   * Called on unmount with the final viewport scroll state, so a remount over the
   * same store (tile split/merge, workspace switch) can restore the reading
   * position through savedViewportScroll. Not called when the pane is hidden at
   * unmount (its tab-switch save must survive).
   */
  onSaveViewportScroll?: (state: ChatScrollState) => void
  onViewportChange?: (height: number, followRequested: boolean) => void
  landingRefillPages?: LandingRefillPages | undefined
  /**
   * Receives the imperative scroll API once the chat viewport mounts.
   * The host (TileRenderer) needs this for tab-switch viewport save,
   * send-message scroll-to-bottom, and keyboard PageUp/PageDown.
   */
  onScrollApiReady?: (api: ChatScrollApi) => void
  /** Monotonic counter that increments on every addMessage (including thread merges). */
  messageVersion?: number
  selectionDestination?: SelectionDestination | undefined
  /** Shared message and entity resolver for this agent. */
  messageContext?: MessageContextResolver | undefined
  /** Agent status / startup / thinking telemetry (see AgentLifecycleProps). */
  agentLifecycle?: AgentLifecycleProps
  /**
   * The title of a tab that the browser holds, by its id. A message from another
   * agent states its sender by the title of the sender's tab, which may live in
   * another workspace.
   */
  tabTitle?: (tabId: string) => string | undefined
  /** Focus an open Browser tab referred to by a `leapmux-browser-pick` card. */
  onFocusBrowserTab?: (tabId: string) => void
  /** Promote a picked element's crop image from its owning Browser tab into Artifacts. */
  onSavePickCrop?: ((tabId: string, pickId: string) => Promise<void>) | undefined
  /** Draft comment ID to highlight/open after jumping from the Review Drawer. */
  focusedDraftCommentId?: string | undefined
  onFocusedDraftCommentHandled?: (() => void) | undefined
  /** Optional global history bridge for layered chat origin backing and jump reporting. */
  globalHistory?: ChatHistoryBridge | undefined
}

/**
 * A state in which the reader waits for staged rows: the first view, or an edge of the
 * list with staged rows beyond it.
 */
type ChatListWait = 'first-view' | 'staged-top' | 'staged-bottom'

/** One of the loading indicators that float over the chat list: a spinner and its label. */
function ChatListLoadingIndicator(props: { when: boolean, class: string, label: string }) {
  return (
    <Show when={props.when}>
      <div class={props.class}>
        <Spinner />
        {props.label}
      </div>
    </Show>
  )
}

export const ChatView: Component<ChatViewProps> = (props) => {
  const prefs = usePreferences()
  const chatInstanceID = createUniqueId()
  const draftComments = useContext(DraftCommentsContext)
  const unsavedComment = useUnsavedComment<SelectionCommentTargetOf<'chatMessage'> | SelectionCommentTargetOf<'artifact'>>(
    draftComments?.unsavedComments,
    () => props.agentId && `chat:${props.agentId}`,
  )
  const pendingChatComment = () => unsavedComment().target()
  // The scroll container (also handed to scroll.attachListRef below). Read
  // non-reactively by isRowNearViewport at worker-dispatch time.
  let listEl: HTMLElement | undefined
  let messageListContentEl: HTMLDivElement | undefined
  const agentTitle = () => (props.agentId ? props.tabTitle?.(props.agentId) : undefined) || props.agentLifecycle?.providerLabel || 'Agent'
  const resolveChatCommentTarget = createChatCommentTargetResolver({
    agentId: () => props.agentId ?? '',
    agentTitle,
  })
  const selectionSideChat = useSideChatStarter({
    workerId: () => props.agentId ? props.sourceWorkerId : undefined,
    label: agentTitle,
    origin: () => ({ agentId: props.agentId, workingDir: props.workingDir }),
    surroundings: (anchor) => {
      const view = listEl?.getBoundingClientRect()
      const message = anchor?.target.case === 'chatMessage'
        ? messageListContentEl?.querySelector(`[data-message-id="${CSS.escape(anchor.target.value.messageId)}"]`)?.getBoundingClientRect()
        : undefined
      if (!view || !message)
        return { bottomLimit: view?.bottom }
      // Only the part of the message in the view can stay visible.
      const top = Math.max(message.top, view.top)
      return {
        content: new DOMRect(message.left, top, message.width, Math.max(0, Math.min(message.bottom, view.bottom) - top)),
        bottomLimit: view.bottom,
      }
    },
  })
  const messageSideChat = (message: AgentChatMessage): MessageSideChat | undefined => {
    const sideChat = selectionSideChat()
    // A message without a sequence has no place that the Worker can find.
    if (!sideChat || sideChat.disabledReason() !== undefined || message.seq < 1n)
      return undefined
    return {
      agentTitle: sideChat.agentTitle(),
      ask: (text, element) => sideChat.start({
        anchor: create(ReviewCommentAnchorSchema, {
          target: {
            case: 'chatMessage',
            value: { agentId: props.agentId ?? '', agentTitle: agentTitle(), messageSeq: message.seq, messageId: message.id },
          },
        }),
        excerpt: text,
        rect: element.getBoundingClientRect(),
        element,
      }),
    }
  }
  const chatSelectionComment = createMemo((): SelectionComment | undefined => {
    // Without a Worker, a comment has no place to go.
    if (!draftComments || !props.artifactWorkerId || !props.agentId)
      return undefined
    return {
      disabledReason: () => props.artifactWorkspaceArchived ? 'Unarchive this workspace to add comments.' : undefined,
      start: (target) => {
        const anchorCase = target.anchor.target.case
        if (anchorCase !== 'chatMessage' && anchorCase !== 'artifact')
          return false
        unsavedComment().setTarget(target as SelectionCommentTargetOf<'chatMessage'> | SelectionCommentTargetOf<'artifact'>)
        return true
      },
    }
  })

  const chatDraftsBySeq = createMemo(() => {
    const bySeq = new Map<string, ReturnType<NonNullable<typeof draftComments>['draftsForChat']>[number]['comment'][]>()
    if (!draftComments || !props.artifactWorkerId || !props.agentId)
      return bySeq
    for (const entry of draftComments.draftsForChat(props.artifactWorkerId, props.agentId)) {
      const target = entry.comment.anchor?.target
      if (target?.case !== 'chatMessage')
        continue
      const key = target.value.messageSeq.toString()
      const list = bySeq.get(key) ?? []
      list.push(entry.comment)
      bySeq.set(key, list)
    }
    return bySeq
  })

  const savePendingChatOrArtifactComment = async (
    target: SelectionCommentTargetOf<'chatMessage'> | SelectionCommentTargetOf<'artifact'>,
    body: string,
    attachments: readonly FileAttachment[],
  ): Promise<boolean> => {
    if (!draftComments || !props.artifactWorkerId || !props.agentId)
      return false
    await draftComments.addComment(props.artifactWorkerId, {
      comment: {
        anchor: target.anchor,
        quotedHunk: target.quotedHunk,
        body,
        attachments: toReviewDraftAttachments(attachments),
      },
    })
    return true
  }

  const pendingInlineArtifactTarget = createMemo((): SelectionCommentTargetOf<'artifact'> | undefined => {
    const target = pendingChatComment()
    return target?.anchor.target.case === 'artifact'
      ? target as SelectionCommentTargetOf<'artifact'>
      : undefined
  })

  const pendingInlineArtifactContainer = createMemo((): HTMLElement | undefined => {
    const target = pendingInlineArtifactTarget()
    if (!target || !messageListContentEl)
      return undefined
    const a = target.anchor.target.value
    return messageListContentEl.querySelector<HTMLElement>(
      `[data-artifact-id="${CSS.escape(a.artifactId)}"][data-artifact-revision="${CSS.escape(a.artifactRevisionId)}"]`,
    ) ?? messageListContentEl
  })

  // Prepare + cache the window's messages by id so <For> receives stable object
  // references for unchanged rows. createClassifiedEntryCache owns the cache, the
  // freshness rule and the incremental prune.
  const entries = createClassifiedEntryCache({
    messages: () => props.messages,
    requestRevision: identity => props.messageContext?.request(identity)?.revision,
    contentVersionById: id => props.messageContext?.contentVersion(id) ?? 0,
    // The shared resolver's merged payload, so the entry the list MEASURES, the bubble
    // that draws it and the toolbar beside it all read one object for one row.
    resolvedMessage: message => props.messageContext?.resolvedMessage(message),
    role: message => props.messageContext?.role(message) ?? 'other',
    isChildTranscript: () => !!props.isChildTranscript,
    showHiddenMessages: () => prefs.showHiddenMessages(),
  })
  const visibleEntries = entries.visibleEntries
  const hasVisibleEntries = entries.hasVisibleEntries
  function artifactDiscoveryOptions(entry: ClassifiedEntry, replay: boolean, retry: boolean) {
    const resolver = props.messageContext
    const message = entry.message
    const isTool = entry.category.kind === 'tool_use' || entry.category.kind === 'tool_result'
    const identity = messageSpanIdentity(message)
    const request = isTool
      ? resolver?.request(identity)
      : undefined
    const span = isTool && resolver !== undefined
      ? {
          request: request?.resolved,
          role: entry.freshness.role,
          visibleRows: { request: request !== undefined },
        }
      : undefined
    return {
      replay,
      retry,
      ...(span === undefined
        ? {}
        : { span }),
    }
  }
  function offerArtifact(entry: ClassifiedEntry, replay: boolean, retry: boolean, observe = false) {
    const workspaceId = props.artifactWorkspaceId
    const workerId = props.artifactWorkerId
    if (!workspaceId || !workerId || entry.pending)
      return
    const discovery = workspaceArtifactDiscovery(workspaceId)
    const options = artifactDiscoveryOptions(entry, replay, retry)
    if (observe)
      return discovery.observe(workerId, entry.message, entry, options)
    discovery.offer(workerId, entry.message, entry, options)
    return undefined
  }
  const hydratedEntries = new WeakSet<ClassifiedEntry>()
  createEffect(() => {
    for (const entry of visibleEntries()) {
      const replay = !hydratedEntries.has(entry)
      hydratedEntries.add(entry)
      offerArtifact(entry, replay, false)
    }
  })
  // Whether the transcript draws the REQUEST of a span as its own row, also for a request
  // outside the loaded window (see createRequestRowPresence). A row of the span reads it
  // as `visibleRows.request`, and the height key of a tool row holds it (see
  // requestRowKey). One decision, by the list that draws the rows: no second walk of the
  // window classifies the messages again.
  const requestRowDrawn = createRequestRowPresence({
    entries: visibleEntries,
    windowEntry: entries.getEntry,
    request: identity => props.messageContext?.request(identity),
    role: message => props.messageContext?.role(message) ?? 'other',
    isChildTranscript: () => !!props.isChildTranscript,
  })

  // The measured heights of the rows. ChatView owns the cache, because the admission, the
  // virtualizer, the staging bands, and the persistence all read it. Its eviction keeps the
  // heights of the loaded rows: a loaded row that lost its height would leave the list.
  // The cache asks for the loaded rows only when it evicts, after the setup below (see
  // the loaded entry index).
  const heightCache = createRowHeightCache({
    loadedIds: loadedRowIds,
  })

  // Lifted per-message UI state (diff-view override + boolean flag map), keyed by
  // message id so a toggle survives <For> re-renders and a window trim. Owned by
  // createMessageUiState (its own tested unit); see that module for why it
  // deliberately outlives the windowed list and is cap-bounded instead of pruned.
  // The cap protects the currently-rendered rows (the mounted rows of the height cache)
  // so an on-screen row's choice is never the eviction target. The state is keyed by the
  // message, and a pending row draws its request's message and reads its state.
  const {
    getLocalDiffView,
    setLocalDiffView,
    getMessageUiBool,
    setMessageUiBool,
    getBlockUiState,
    setBlockUiState,
    getUiVersion,
  } = createMessageUiState({
    protectedIds: () => new Set(Array.from(heightCache.mountedIds, messageIdOfRow)),
  })
  const renderCacheStore = createMessageRenderCacheStore()
  // A syntax theme change invalidates every cached body at once: they all carry
  // the previous syntax theme's token styles. The two module-level caches already register
  // here; this one held its entries per ROW, and the rows stay live, so nothing
  // dropped the previous generation's copies.
  onCleanup(onSyntaxThemeChange(() => renderCacheStore.clear()))
  const [textSelectionActive, setTextSelectionActive] = createSignal(false)

  // Reactive handle on the same element for the scroll rail (which attaches its own
  // passive listener + ResizeObserver in a createEffect keyed on it).
  const [scrollEl, setScrollEl] = createSignal<HTMLDivElement | undefined>()

  // In-chat Find state + temporary auto-expansion tracking for collapsed thinking/tool/plan blocks.
  const isMobileLayout = useIsMobileLayout()
  const [findOpen, setFindOpen] = createSignal(false)
  const [findFocusNonce, setFindFocusNonce] = createSignal(0)
  const [findInitialQuery, setFindInitialQuery] = createSignal<string | undefined>(undefined)
  const [searchMatchSeqs, setSearchMatchSeqs] = createSignal<readonly bigint[]>([])
  const [activeSearchMatchSeq, setActiveSearchMatchSeq] = createSignal<bigint | undefined>(undefined)
  const [activeFindQuery, setActiveFindQuery] = createSignal('')
  const [activeFindOpts, setActiveFindOpts] = createSignal<FindMatcherOptions>({})
  const [findHighlightTick, setFindHighlightTick] = createSignal(0)
  const autoExpandedByFind = new Map<string, Set<MessageUiKey>>()

  const restoreAutoExpandedByFind = (): void => {
    for (const [msgId, keys] of autoExpandedByFind) {
      for (const key of keys) {
        setMessageUiBool(msgId, key, false)
      }
    }
    autoExpandedByFind.clear()
  }

  const expandKeysForSearchPartField = (partField?: string): readonly MessageUiKey[] => {
    switch (partField) {
      case SEARCH_PART_FIELD.THINKING:
        return [MESSAGE_UI_KEY.THINKING]
      case SEARCH_PART_FIELD.PLAN:
        return [MESSAGE_UI_KEY.PLAN_EXECUTION]
      case SEARCH_PART_FIELD.TOOL_CALL:
        return REQUEST_ROW_EXPAND_KEYS
      case SEARCH_PART_FIELD.TOOL_OUTPUT:
      case SEARCH_PART_FIELD.ERROR:
      case SEARCH_PART_FIELD.NOTIFICATION:
        return [MESSAGE_UI_KEY.TOOL_RESULT_EXPANDED]
      case SEARCH_PART_FIELD.REPLY:
      case SEARCH_PART_FIELD.PROMPT:
        return []
      default:
        return [
          MESSAGE_UI_KEY.THINKING,
          MESSAGE_UI_KEY.TOOL_RESULT_EXPANDED,
          MESSAGE_UI_KEY.PLAN_EXECUTION,
          MESSAGE_UI_KEY.AGENT_PROMPT,
        ]
    }
  }

  const liveSearchPartFieldForRow = (row: ChatRow | null | undefined): string => {
    if (!row)
      return ''
    switch (row.kind) {
      case 'assistant-thinking':
        return SEARCH_PART_FIELD.THINKING
      case 'plan-execution':
      case 'assistant-plan':
        return SEARCH_PART_FIELD.PLAN
      case 'tool':
        return rowDrawsResult(row) ? SEARCH_PART_FIELD.TOOL_OUTPUT : SEARCH_PART_FIELD.TOOL_CALL
      case 'notification':
      case 'artifactPublication':
      case 'artifactGroupPublication':
        return SEARCH_PART_FIELD.NOTIFICATION
      case 'user':
      case 'control-response':
        return SEARCH_PART_FIELD.PROMPT
      case 'assistant-text':
        return SEARCH_PART_FIELD.REPLY
      default:
        return ''
    }
  }

  const autoExpandMessageForFind = (messageId: string, partField?: string): void => {
    const keysToExpand = expandKeysForSearchPartField(partField)
    if (keysToExpand.length === 0)
      return
    const defaultCtx = { expandAgentThoughts: prefs.expandAgentThoughts() }
    let expandedAny = false
    for (const key of keysToExpand) {
      const effective = getMessageUiBool(messageId, key) ?? messageUiDefault(key, defaultCtx)
      if (!effective) {
        setMessageUiBool(messageId, key, true)
        expandedAny = true
        let set = autoExpandedByFind.get(messageId)
        if (!set) {
          set = new Set<MessageUiKey>()
          autoExpandedByFind.set(messageId, set)
        }
        set.add(key)
      }
    }
    if (expandedAny) {
      setFindHighlightTick(t => t + 1)
    }
  }

  const openFind = (initialQuery?: string): void => {
    if (initialQuery !== undefined) {
      setFindInitialQuery(initialQuery)
      setActiveFindQuery(initialQuery)
    }
    setFindOpen(true)
    setFindFocusNonce(n => n + 1)
  }

  const closeFind = (): void => {
    setFindOpen(false)
    setFindInitialQuery(undefined)
    setSearchMatchSeqs([])
    setActiveSearchMatchSeq(undefined)
    setActiveFindQuery('')
    restoreAutoExpandedByFind()
    clearChatSearchHighlights(chatInstanceID, listEl)
  }

  const clearRevealHighlights = (): void => {
    setActiveSearchMatchSeq(undefined)
    setActiveFindQuery('')
    restoreAutoExpandedByFind()
    clearChatSearchHighlights(chatInstanceID, listEl)
  }

  onCleanup(() => {
    clearChatSearchHighlights(chatInstanceID, listEl)
  })

  // Inter-row gaps from the design tokens the non-virtual layout used, resolved
  // to pixels once mounted so the offset map keeps span-line bridges aligned (D6).
  const [gapSmallPx, setGapSmallPx] = createSignal(8)
  const [gapLargePx, setGapLargePx] = createSignal(20)
  onMount(() => {
    setGapSmallPx(measureSpaceToken('--space-2', 8))
    setGapLargePx(measureSpaceToken('--space-5', 20))
  })

  // Inner content width of the message list: the width of each row, as the browser lays
  // it out. One signal for all rows. It is 0 while the list has no layout box.
  // We observe the SCROLL CONTAINER (messageList), NOT the inner content element.
  // "ResizeObserver loop completed with undelivered notifications" fires whenever
  // ANY observed element resizes DURING RO delivery -- the early-return in the
  // callback can't prevent it because the notification already happened. The
  // virtualizer's flush (itself an RO microtask) resizes the spacer on every row
  // measure, which grows the CONTENT element's height; observing that element
  // would hand our observer an undeliverable notification on every measure. The
  // scroll container's content-box height is fixed (content scrolls, it doesn't
  // grow), so it only resizes on a real viewport/sidebar change. Its content-box
  // width (padding excluded) IS the bubble wrap width. The write is still
  // deferred to a microtask as defense-in-depth.
  //
  // The row width: the one width of the height key and of the hidden premeasure copies,
  // and whether a copy may measure at it (see createChatRowWidth). Before the first width
  // above 0, `held` is `undefined`: the key then holds no width, so no stored height
  // matches it, and no hidden copy renders.
  const rowWidth = createChatRowWidth(STAGING_WIDTH_SETTLE_MS)
  // Message-list viewport dimensions (the scroll container's content-box width & height),
  // tracked from the same observer. Width drives the outline panel/sheet breakpoint;
  // height drives the viewport-relative overscan and scrollbar-owner resolution.
  const [listWidth, setListWidth] = createSignal(0)
  const [viewportHeight, setViewportHeight] = createSignal(0)
  // The inset of the virtual spacer (see readSpacerInset). It is read again at each size
  // change of the list, which a new padding causes. A new gap alone causes none, so the
  // inset then waits for the next size change.
  const [spacerInsetPx, setSpacerInsetPx] = createSignal(0)
  const measureSpacerInset = () => {
    if (listEl)
      setSpacerInsetPx(readSpacerInset(listEl))
  }
  const viewportSizeObserver = createViewportSizeObserver({
    onWidth: (width) => {
      setListWidth(width)
      rowWidth.report(width)
      measureSpacerInset()
    },
    onHeight: (height) => {
      setViewportHeight(height)
      measureSpacerInset()
    },
  })
  onCleanup(() => viewportSizeObserver.disconnect())
  // The two font families of the chat. A row measures its text in them, so the height
  // key holds both, and whether their faces are loaded (see createChatFonts). One list
  // serves the loads and the key, so the two cannot differ.
  const chatFontFamilies = (): readonly string[] => [
    prefs.uiFontFamily() ?? '',
    prefs.monoFontFamily(),
  ]
  const chatFonts = createChatFonts(chatFontFamilies)
  // Whether a hidden copy may render: the rows have a width, that width is settled, and the
  // fonts of the chat are ready. A copy that renders earlier measures a height that the
  // row does not take.
  const stagingEnabled = (): boolean => rowWidth.measurable() && chatFonts.ready()

  // DOM heights are width-sensitive, so the measured-height cache key folds the effective
  // layout width into EVERY row -- width genuinely rewraps every kind. The fonts are in the
  // key for the same reason: another family, and a font that arrives late, wrap the text of
  // every row again. Kind-SPECIFIC height inputs (diffView, expandAgentThoughts)
  // are NOT folded in here -- a global toggle of one of those would needlessly re-measure the
  // whole viewport. They are scoped per row instead (see kindScopedLayoutKey below).
  const globalEpochKey = createMemo(() =>
    JSON.stringify([
      rowWidth.held() ?? null,
      props.workingDir ?? '',
      props.homeDir ?? '',
      ...chatFontFamilies(),
      chatFonts.loaded(),
    ]),
  )
  // The row's EFFECTIVE diff-view (its per-message override, else the global default). Read
  // per row only for diff-capable kinds, so a global unified<->split toggle re-keys only
  // those rows -- and skips a row whose local override already pins its value. (A per-message
  // override ALSO bumps that row's uiVersion, so it re-keys the row either way; reading the
  // override HERE is what lets a GLOBAL toggle leave an already-overridden row untouched.)
  const effectiveDiffView = (id: string): string => getLocalDiffView(id) ?? prefs.diffView()
  // Whether the row of a message reads as expanded for `key`, as the row itself reads it:
  // its own state, else the shared default. Uses the SAME default resolver the renderers
  // use (messageUiDefault), so the cache key can't disagree with the render.
  const messageExpanded = (messageId: string, key: MessageUiKey): boolean =>
    getMessageUiBool(messageId, key) ?? messageUiDefault(key, {
      expandAgentThoughts: prefs.expandAgentThoughts(),
    })
  // The row's EFFECTIVE thinking-expand state (its per-message override, else the global
  // expandAgentThoughts default), under the key the renderers use (expandedUiKeyFor).
  const effectiveThinkingExpanded = (entry: ClassifiedEntry): boolean =>
    messageExpanded(entry.message.id, expandedUiKeyFor(entry.category.kind))

  // The revision of the call that heads an EXPANDED request row: the result of its span,
  // when the browser holds one. A collapsed header is one line, so the newer call changes
  // its words and never the height of the row (see ToolMessage). An expanded header wraps,
  // so its height follows the words, and its height key must change when they do.
  const expandedHeaderKey = (entry: ClassifiedEntry): string => {
    if ((entry.category.kind !== 'tool_use' && entry.category.kind !== 'tool_result') || entry.message.spanId === '')
      return ''
    if (!REQUEST_ROW_EXPAND_KEYS.some(key => messageExpanded(entry.message.id, key)))
      return ''
    const resolver = props.messageContext
    const identity = messageSpanIdentity(entry.message)
    const request = resolver?.request(identity)
    const row = extractedRow(cachedChatRow({
      renderCache: renderCacheStore.forRow(renderKeyForEntry(entry)),
      spanId: entry.message.spanId,
      spanType: entry.message.spanType,
      sources: {
        request: () => request?.resolved,
        role: () => entry.freshness.role,
        visibleRows: () => ({
          request: requestRowDrawn(identity),
        }),
      },
    }, entry.message.agentProvider, entry.resolved, entry.category, entry.message.completion))
    if (row?.kind !== 'tool' || (rowDrawsResult(row) && rowHasRequestRow(row)))
      return ''
    const drawsResult = rowDrawsResult(row)
    if (!messageExpanded(entry.message.id, rowExpandKey(drawsResult, dispatchParts(row.call))))
      return ''

    const result = drawsResult
      ? undefined
      : resolver?.result(identity)
    const header = result !== undefined && result.message.id !== entry.message.id
      ? cachedSpanHeaderCall(result, request?.resolved ?? entry.resolved)
      : undefined
    const call = header ?? row.call
    const title = call.kind === 'agent'
      ? agentRegistryTitle(call.request, key => resolver?.backgroundTask(key)?.title)
      : undefined
    const resultKey = header !== undefined && result !== undefined
      ? `|${revisionKeyMember('header', result.revision)}`
      : ''
    const requestKey = header !== undefined && request !== undefined && request.message.id !== entry.message.id
      ? `|${revisionKeyMember('header-request', request.revision)}`
      : ''
    const titleKey = title === undefined
      ? ''
      : `|agent-title:${JSON.stringify(title)}`
    return resultKey + requestKey + titleKey
  }

  // Whether the transcript draws the REQUEST of a tool row's span as its own row. A result
  // row beside its request row draws no header and no request side, so its height follows
  // this fact. The fact follows the transcript and not the loaded window (see
  // createRequestRowPresence), so an older page that brings the request row in changes
  // no key.
  const requestRowKey = (entry: ClassifiedEntry): string => {
    if ((entry.category.kind !== 'tool_use' && entry.category.kind !== 'tool_result') || entry.message.spanId === '')
      return ''
    return requestRowDrawn(messageSpanIdentity(entry.message))
      ? '|request-row'
      : ''
  }

  const previewHeightKey = (entry: ClassifiedEntry): string =>
    `${heightKeyForEntry(entry, getUiVersion(entry.message.id))}|${globalEpochKey()}${kindScopedLayoutKey(
      entry.category.kind,
      () => effectiveDiffView(entry.message.id),
      () => effectiveThinkingExpanded(entry),
    )}${requestRowKey(entry)}`

  // Forward references for units created after messageItems/virtualizer that readPosition
  // queries only inside effects or reader-input handlers.
  let scrollHook: Pick<UseChatScrollResult, 'isFollowing' | 'viewAnchor' | 'paneHidden' | 'atBottom'> | undefined
  let computeSeenSeq: (() => bigint | undefined) | undefined

  // A copy of the host's callbacks. The view reports its last position while it is disposed, and a
  // read of `props.timeline` there can run the owner of the view again inside that disposal.
  let readPositionHost: ChatTimelineProps['readPosition'] | undefined
  createComputed(() => {
    readPositionHost = props.timeline?.readPosition
  })
  const readPosition = createReadPosition({
    get: () => readPositionHost?.get() ?? Promise.reject(new Error('No timeline read position configured')),
    advance: seq => readPositionHost?.advance(seq) ?? Promise.reject(new Error('No timeline read position configured')),
    seenSeq: () => computeSeenSeq?.(),
    maxSeq: () => props.timeline?.maxSeq ?? 0n,
    enabled: () => Boolean(props.timeline?.readPosition.enabled),
    shown: () => Boolean(props.timeline?.loaded) && props.tabActive !== false && !(scrollHook?.paneHidden() ?? false),
    synced: () => props.timeline?.readPosition.synced,
    now: () => (readPositionHost?.now ?? Date.now)(),
  })

  // Minimal per-row descriptors of the rows of the loaded MESSAGES: the rows of the loaded
  // window that are not hidden, index-aligned with visibleEntries(). The pending rows join
  // them below (see `loadedItems`).
  const messageItems = createMemo<ChatRowItem[]>(
    () => {
      const returnSeq = readPosition.returnPoint()?.seq
      const entries = visibleEntries()
      // When older pages remain unfetched and the first visible row is already past returnSeq,
      // the boundary lies in an earlier page — do not place the divider inside this window.
      let dividerMarked = returnSeq !== undefined
        && Boolean(props.pagination?.hasOlderMessages)
        && entries.length > 0
        && entries[0]!.message.seq > returnSeq
      return entries.map((e) => {
        const markDivider = !dividerMarked && returnSeq !== undefined && e.message.seq > returnSeq
        if (markDivider)
          dividerMarked = true
        return {
          id: e.rowId,
          // Recorded onto a captured anchor so a trimmed-away row can be ordered against
          // the survivors for the nearest-survivor restore (scrollTopNearAnchor).
          seq: e.message.seq,
          hasSpanLines: e.parsedSpanLines.length > 0,
          // The rendering kind of the row. Two adjacent bands share one border (see the
          // virtualizer's gapAfter). Reuses this entry's EXISTING classification -- the same
          // category the row renderer consumes below -- so the message is classified once.
          kind: e.category.kind,
          // The per-row measured-height cache key. heightKeyForEntry (chatEntryCache)
          // reads height-affecting freshness signals off the entry's own signature,
          // globalEpochKey covers width/dirs, and kindScopedLayoutKey folds in the
          // GLOBAL prefs (diffView / expandAgentThoughts) only for the kinds they can
          // resize -- so a global toggle re-measures just those, not the whole window.
          // Reading getUiVersion HERE subscribes this memo to the row's per-message UI
          // toggle, so stale premeasured heights are ignored the moment visible state
          // changes.
          heightKey: `${previewHeightKey(e)}${expandedHeaderKey(e)}`,
          ...(markDivider
            ? { dividerAbove: true }
            : {}),
        }
      })
    },
    [],
    // Suppress the recompute of every reader when a recompute leaves the rows identical
    // (same geometry fields at every index) -- see sameChatRowItems.
    { equals: sameChatRowItems },
  )

  // The LOADED rows: the rows of the loaded messages, and the pending row of each tool
  // call that still runs, right after its request row (see chatPendingRows). The row
  // admission selects the rows of the virtualizer from them (see `virtualItems` below).
  const pendingRows = createPendingRows({
    entries: visibleEntries,
    items: messageItems,
    tailLoaded: () => props.messageContext !== undefined && !props.pagination?.hasNewerMessages,
    resultOf: identity => props.messageContext?.result(identity)?.message,
    previewHeightKey,
    progressOf: identity => props.messageContext?.progress(identity),
  })

  // Whether the reader follows the live tail: the virtualizer keeps the bottom of the
  // content in place across a geometry change then. Before the hook exists, a fresh list
  // follows.
  const isFollowingTail = (): boolean => scrollHook?.isFollowing() ?? true

  // Which loaded rows the virtualizer gets: one contiguous range of measured rows (see
  // chatRowAdmission). A loaded row outside it is staged: only a hidden copy renders it.
  const admission = createRowAdmission({
    rows: pendingRows.items,
    replacements: pendingRows.replacements,
    heights: heightCache,
    // No view height while the scroll hook counts the pane as hidden. The hook shows a
    // place only in the flush of the show of the pane, and the size observer can report
    // the height of the shown pane before that flush. A target that reached its rows in
    // between would change the range, and the rows would paint at the scroll position of
    // the rows before.
    //
    // The hook is created after this unit, so the first run reads no signal of it. That
    // run has no target, and only a target reads the view height: the hook makes each
    // request, and a request runs the computation again.
    viewHeight: () => (scrollHook?.paneHidden()
      ? 0
      : viewportHeight()),
    // Before the hook exists, the view shows no row, and the getter gives nothing.
    viewAnchor: () => scrollHook?.viewAnchor(),
    tailLoaded: () => !props.pagination?.hasNewerMessages,
  })
  const loadedItems = admission.rows
  createEffect(on(admission.retiredRows, pendingRows.retire))
  const loadedEntries = createMemo(() => {
    const retired = admission.retiredRows()
    const entries = pendingRows.entries()
    return retired.length === 0
      ? entries
      : entries.filter(entry => !retired.includes(entry.rowId))
  })
  // The height cache, scroll hook and crossfade slice share this index.
  const visibleEntryById = createMemo(() => new Map(loadedEntries().map(entry => [entry.rowId, entry])))

  // The height cache calls this after setup, when it evicts a row.
  function loadedRowIds(): Iterable<string> {
    return untrack(visibleEntryById).keys()
  }

  // The admitted rows: the entries and the items of the virtualizer, index-aligned.
  const admittedEntries = createMemo(() => {
    const { start, end } = admission.range()
    return loadedEntries().slice(start, end)
  })
  const virtualItems = createMemo<ChatRowItem[]>(
    () => {
      const { start, end } = admission.range()
      return loadedItems().slice(start, end)
    },
    [],
    // Suppress the geom rebuild + layout-shift pass when a recompute leaves the offset
    // map identical (same geometry fields at every index) -- see sameChatRowItems.
    { equals: sameChatRowItems },
  )

  // Overscan scales with the live viewport height (clamped) -- see computeOverscanPx.
  const overscanPx = () => computeOverscanPx(viewportHeight())

  // Which rows of the list still wait for an asynchronous body: a Markdown body that the
  // Markdown worker renders, or an edit diff over two texts whose hunks the diff
  // worker computes. Such a row stays hidden behind its loading skeleton, and the
  // measurer reads no height from it. The height of the row is known: a reload hydrates
  // persisted heights for rows whose content no cache holds yet.
  const rowReadiness = createRowReadinessRegistry()

  const virt = useChatVirtualizer({
    items: virtualItems,
    heightCache,
    gapSmallPx,
    gapLargePx,
    overscanPx,
    scrollElement: () => listEl,
    spacerInsetPx,
    pinBottom: () => isFollowingTail(),
    // False while loaded rows wait above the admitted rows: the top of the list is then not
    // the top of the loaded rows, and a placement on its first row shows no inset above it.
    listStartsAtLoadedTop: () => admission.range().start === 0,
  })

  const tocLayoutShiftVersion = createMemo<number>((version) => {
    void virt.geometryVersion()
    void virt.layoutShift()
    return version + 1
  }, 0)

  // Reload warm-start: hydrate persisted measured heights (keyed by height-
  // key digest, so content/width changes self-invalidate) and keep the
  // stored snapshot fresh. It reads the rows of the loaded MESSAGES, so a stored height
  // admits a row that no hidden copy rendered. A pending row lives only while its call
  // runs, so no stored height serves it. See chatRowHeightPersistence for the model.
  createRowHeightPersistence({
    storageId: () => props.agentId,
    loadedItems: messageItems,
    heights: heightCache,
    storesRow: rowId => !isPendingRowId(rowId),
  })

  createEffect(() => {
    // `renderKeyForEntry`, which is the CONTENT key rather than the measurement one
    // `heightKeyForEntry` builds. It folds no `uiVersion`, so an expand or a
    // diff-view toggle re-measures the row and KEEPS everything the cache holds for
    // it -- its extracted model, its normalized command body and its rendered
    // markdown, none of which the click changed. An edit's diff is not in this
    // cache: the diff worker client keeps it in its own cache, keyed by content.
    renderCacheStore.prune(visibleEntries().map(renderKeyForEntry))
  })

  // Two scroll-activity windows over the SAME gesture stream, differing in length AND in
  // which events feed them (see createScrollActivity):
  //   - highlightActivity takes every scroll. Stick-to-bottom writes also pause highlighting
  //     and premeasure warm-up.
  //   - railActivity opens on scroll input. Motion after the reader lifts their finger
  //     extends the window until the view goes quiet. The scroll hook ignores its own writes.
  const highlightActivity = createScrollActivity({ idleMs: SYNTAX_HIGHLIGHT_SCROLL_IDLE_MS })
  const railActivity = createScrollActivity({ idleMs: RAIL_VISIBLE_IDLE_MS })
  const syntaxHighlightingPaused = highlightActivity.active

  // Staging bands: the loaded rows that get a hidden copy -- the rows that a waiting
  // target needs, the rows just outside the rendered range, and an idle warm-up of the
  // others (see createChatPremeasureBands). ChatView renders ChatHiddenPremeasure from
  // premeasureCandidates.
  // The warm-up enable policy stays here because it reads ChatView scroll state:
  // while the pane is visible and quiet. The bands add the width, its settle, and the
  // fonts through `stagingEnabled`. syntaxHighlightingPaused doubles as the
  // "scroll recently active" condition -- see highlightActivity (createScrollActivity),
  // which opens on EVERY scroll and closes after its idle window. With no row in the list,
  // the rendered range is empty at index 0, and the warm-up would measure the oldest rows
  // while the first view waits for the newest, so it waits for the first view.
  const premeasure = createChatPremeasureBands({
    visibleEntries: loadedEntries,
    loadedItems,
    heights: heightCache,
    // The rendered range of the virtualizer, moved to the indexes of the loaded rows.
    renderedRange: (): ChatVirtualizerRange => {
      const rendered = virt.range()
      const offset = admission.range().start
      return { start: rendered.start + offset, end: rendered.end + offset }
    },
    wantedRows: admission.wantedRows,
    stagingEnabled,
    tabActive: () => props.tabActive !== false,
    warmupEnabled: () => (props.tabActive ?? true)
      && !syntaxHighlightingPaused()
      && !admission.awaitingFirstView(),
  })
  const { premeasureCandidates } = premeasure

  /**
   * Whether a row currently intersects the viewport plus half a screen of
   * slack — the priority band for worker dispatch (`rowOffscreen` capability):
   * rows outside it dispatch their markdown/highlight jobs at low priority.
   * Deliberately non-reactive: the worker gate re-reads it at each dispatch
   * opportunity, so it needs the CURRENT scroll position, not a subscription.
   * The row offsets are content coordinates, so the viewport top converts to them.
   *
   * A staged row has no offset. It counts as near when the reader waits for it, or
   * reaches it next: a row of the target band or of the look-ahead band. So its Markdown
   * and its diff do not wait behind the rows of the warm-up band.
   */
  const isRowNearViewport = (id: string): boolean => {
    const el = listEl
    if (!el)
      return true // no DOM yet: don't deprioritize anything
    const index = virt.indexOfId(id)
    if (index < 0)
      return untrack(premeasure.priorityIds).has(id)
    const rowTop = virt.offsetOfIndex(index)
    const rowBottom = rowTop + virt.heightOfIndex(index)
    const slack = el.clientHeight / 2
    const viewportTop = untrack(() => virt.contentTopOf(el.scrollTop))
    return rowBottom >= viewportTop - slack && rowTop <= viewportTop + el.clientHeight + slack
  }

  /**
   * The per-row bindings a MessageBubble needs from ChatView, bundled into one
   * typed object with per-field getters. Built once per row in `renderMessageBubble`
   * and passed as a static `host` prop so each consumer tracks only the getter it
   * reads and a change to one field (such as `onApproveAutoReviewDenial`) does not
   * notify unrelated getters (such as `artifact` or `messages`).
   * Defined after `virt` so getHeightDebug can read it without a
   * use-before-define.
   */
  const createMessageHost = (
    entry: ClassifiedEntry,
    artifactVisible: () => boolean,
    artifactMounted: () => boolean,
  ): MessageBubbleHost => ({
    get messages() { return props.messageContext },
    get onOpenSubagent() { return props.agentLifecycle?.onOpenSubagent },
    get onOpenImage() { return props.agentLifecycle?.onOpenImage },
    get onApproveAutoReviewDenial() { return props.agentLifecycle?.onApproveAutoReviewDenial },
    get tabTitle() { return props.tabTitle },
    get onFocusBrowserTab() { return props.onFocusBrowserTab },
    get onSavePickCrop() { return props.onSavePickCrop },
    get artifact() {
      const workspaceId = props.artifactWorkspaceId
      const workerId = props.artifactWorkerId
      if (!workspaceId || !workerId)
        return undefined
      const queue = workspaceArtifactDiscovery(workspaceId)
      return {
        workerId,
        workspaceId,
        messageId: entry.message.id,
        messageSeq: entry.message.seq,
        workspaceArchived: props.artifactWorkspaceArchived,
        lookup: (locator: string) => queue.state(workerId, entry.message)?.blocks.get(locator),
        canSave: () => !props.artifactWorkspaceArchived && !entry.pending && entry.message.artifactDiscoveryFingerprint.length === 32,
        saving: (locator: string) => queue.saving(workerId, entry.message.id, locator),
        save: async (locator: string) => {
          const isTool = entry.category.kind === 'tool_use' || entry.category.kind === 'tool_result'
          const resolver = props.messageContext
          if (isTool && resolver !== undefined && resolver.request(messageSpanIdentity(entry.message)) === undefined) {
            await resolver.loadRequest(entry.message, entry.original)?.catch((error: unknown) => {
              if (!(error instanceof DOMException && error.name === 'AbortError'))
                console.warn('Cannot load the tool request for artifact save', { spanId: entry.message.spanId, error })
            })
          }
          return queue.saveBlock(workerId, entry.message, locator, entry, artifactDiscoveryOptions(entry, false, false))
        },
        failed: () => queue.state(workerId, entry.message)?.status === 'failed',
        retry: () => offerArtifact(entry, false, true),
        open: props.onOpenArtifact,
        openAsChild: props.onOpenArtifactAsChild,
        openGroup: props.onOpenArtifactGroup,
        openGroupAsChild: props.onOpenArtifactGroupAsChild,
        visible: artifactVisible,
        mounted: artifactMounted,
        contentWidthPx: () => rowWidth.held(),
      }
    },
    // A GETTER, for the reason `renderCache` below is one, and with a second effect
    // that matters more: `diffViewOverrides` is ONE signal holding a map for every
    // row, cloned on write, so an eager read here subscribed every consumer of
    // `props.host` to it. Toggling one row's diff view then re-ran the span-retaining
    // effect in EVERY mounted bubble, each disposing its lease, re-taking it and
    // re-issuing `loadRequest`.
    get localDiffView() {
      return getLocalDiffView(entry.message.id)
    },
    // Getters defer closure allocation until a row actually reads each callback.
    //
    // A toggle (a diff-view switch, an expand/collapse) only writes the state. The row
    // resizes, and the layout shift keeps the content at the viewport top in place.
    get onSetLocalDiffView() {
      return (view: 'unified' | 'split') => setLocalDiffView(entry.message.id, view)
    },
    get getMessageUiState() {
      return (key: MessageUiKey) => getMessageUiBool(entry.message.id, key)
    },
    get setMessageUiState() {
      return (key: MessageUiKey, value: boolean) => {
        const tracked = autoExpandedByFind.get(entry.message.id)
        if (tracked) {
          tracked.delete(key)
          if (tracked.size === 0)
            autoExpandedByFind.delete(entry.message.id)
        }
        setMessageUiBool(entry.message.id, key, value)
      }
    },
    get getBlockUiState() {
      return (blockKey: string) => getBlockUiState(entry.message.id, blockKey)
    },
    get setBlockUiState() {
      return (blockKey: string, value: string) =>
        setBlockUiState(entry.message.id, blockKey, value)
    },
    get getHeightDebug() {
      return () => virt.heightDebugOfId(entry.rowId)
    },
    // A GETTER so the row key and LRU lookup run only when a consumer actually
    // reads `renderCache`, rather than eagerly for every mounted row.
    get renderCache() {
      return renderCacheStore.forRow(renderKeyForEntry(entry))
    },
    // These three are agent-scoped accessors that already exist, so reading them costs
    // nothing and they stay plain fields. `rowOffscreen` and `rowNearView` close over the
    // row, so they are getters like the five above.
    syntaxHighlightingPaused,
    textSelectionActive,
    requestRowDrawn,
    get rowOffscreen() {
      return () => !isRowNearViewport(entry.rowId)
    },
    get pendingRowOpen() {
      return () => pendingRows.isOpen(entry.message.id) && !admission.retiredRows().includes(pendingRowId(entry.message.id))
    },
    get pendingPreview() {
      return () => pendingRows.preview(entry.message.id)
    },
    // isRowNearViewport reads the scroll position and the height of the pane with no
    // subscription. The two reads before it run the test again when its answer can differ
    // with no change of the geometry: when a scroll ends, for the position where it
    // stopped, and when the pane changes its height. The test does not run during a
    // scroll, so a fling starts no image read for the rows that it passes.
    get rowNearView() {
      return () => {
        syntaxHighlightingPaused()
        viewportHeight()
        return isRowNearViewport(entry.rowId)
      }
    },
  })

  // The rendered window: only the admitted rows in/near the viewport.
  const windowSlice = createMemo(() => {
    const all = admittedEntries()
    const r = virt.range()
    return all.slice(r.start, r.end)
  })

  // Re-collect CSS highlight ranges only when query, options, messages, virtualized
  // window, or expansion tick change; active-match stepping reuses cached ranges below.
  createEffect(() => {
    const q = activeFindQuery()
    const opts = activeFindOpts()
    const _msgs = props.messages
    const _range = virt.range()
    const _tick = findHighlightTick()
    const container = scrollEl()
    if (!q || !container) {
      clearChatSearchHighlights(chatInstanceID, container)
      return
    }
    const rafId = requestAnimationFrame(() => {
      applyChatSearchHighlights(chatInstanceID, container, {
        query: q,
        options: opts,
        activeSeq: untrack(activeSearchMatchSeq),
      })
    })
    onCleanup(() => cancelAnimationFrame(rafId))
  })

  createEffect(on(activeSearchMatchSeq, (seq) => {
    const q = untrack(activeFindQuery)
    const container = untrack(scrollEl)
    if (!q || !container)
      return
    if (updateActiveChatSearchHighlight(chatInstanceID, container, seq) === null) {
      applyChatSearchHighlights(chatInstanceID, container, {
        query: q,
        options: untrack(activeFindOpts),
        activeSeq: seq,
      })
    }
  }, { defer: true }))

  const liveFindMessages = createMemo<readonly ChatFindLiveMessage[]>(() => {
    if (!findOpen())
      return []
    const resolver = props.messageContext
    const out: ChatFindLiveMessage[] = []
    for (const entry of visibleEntries()) {
      const identity = messageSpanIdentity(entry.message)
      const request = resolver?.request(identity)
      const row = extractedRow(cachedChatRow({
        renderCache: renderCacheStore.forRow(renderKeyForEntry(entry)),
        spanId: entry.message.spanId,
        spanType: entry.message.spanType,
        sources: {
          request: () => request?.resolved,
          role: () => entry.freshness.role,
          visibleRows: () => ({
            request: requestRowDrawn(identity),
          }),
        },
      }, entry.message.agentProvider, entry.resolved, entry.category, entry.message.completion))
      const text = searchableTextForRow(row)
        || (typeof entry.message.replyText === 'string' ? entry.message.replyText : '')
      if (text) {
        out.push({
          seq: entry.message.seq,
          id: entry.message.id,
          text,
          partField: liveSearchPartFieldForRow(row),
        })
      }
    }
    return out
  })

  // The rows at the two ends of the live text selection, as ids, or null when an end lies outside
  // this list. Read again at each `selectionchange`, because a Selection is not reactive.
  const [selectionEndRows, setSelectionEndRows] = createSignal<{ first: string, last: string } | null>(null, {
    equals: (a, b) => a === b || (a !== null && b !== null && a.first === b.first && a.last === b.last),
  })
  // The id of this list's row that holds `node`. The walk crosses shadow roots, because code blocks
  // and diffs render inside one.
  const rowIdOf = (node: Node | null): string | undefined => {
    for (let at: Node | null = node; at && at !== listEl; at = at.parentNode instanceof ShadowRoot
      ? at.parentNode.host
      : at.parentNode) {
      if (at instanceof HTMLElement && at.dataset.chatRowId !== undefined) {
        return listEl?.contains(at)
          ? at.dataset.chatRowId
          : undefined
      }
    }
    return undefined
  }
  const readSelectionEndRows = () => {
    const selection = window.getSelection()
    const anchor = rowIdOf(selection?.anchorNode ?? null)
    const focus = rowIdOf(selection?.focusNode ?? null)
    if (anchor === undefined || focus === undefined) {
      setSelectionEndRows(null)
      return
    }
    setSelectionEndRows(virt.indexOfId(anchor) <= virt.indexOfId(focus)
      ? { first: anchor, last: focus }
      : { first: focus, last: anchor })
  }
  createEffect(() => {
    if (props.tabActive === false) {
      setSelectionEndRows(null)
      return
    }
    untrack(readSelectionEndRows)
    document.addEventListener('selectionchange', readSelectionEndRows)
    onCleanup(() => document.removeEventListener('selectionchange', readSelectionEndRows))
  })

  // The mounted rows: the window, and every row that the live text selection spans. A selected row
  // stays mounted while the reader scrolls it out of the window, because unmounting it removes the
  // selected text from the document, and the selection with it. `textSelectionActive` is the
  // selection popover's own answer to "does a selection with text lie in this list", which also
  // holds for a WebKit selection inside a shadow root, whose Selection reports itself collapsed.
  const visibleSlice = createMemo(() => {
    const inWindow = windowSlice()
    const ends = textSelectionActive()
      ? selectionEndRows()
      : null
    if (!ends)
      return inWindow
    const first = virt.indexOfId(ends.first)
    const last = virt.indexOfId(ends.last)
    if (first < 0 || last < 0)
      return inWindow
    const all = admittedEntries()
    const r = virt.range()
    const before = all.slice(first, Math.min(last + 1, r.start))
    const after = all.slice(Math.max(first, r.end), last + 1)
    return before.length === 0 && after.length === 0
      ? inWindow
      : [
          ...before,
          ...inWindow,
          ...after,
        ]
  })

  // A row still loading: not mounted yet, or holding an asynchronous body (Markdown, an
  // edit diff) whose worker result has not landed. The height of such a row is KNOWN
  // (every row of the list is measured): it was hydrated after a reload, or measured
  // before its content left the cache.
  const rowLoading = (id: string): boolean => !rowReadiness.isReady(id)

  // In-order reveal of an append burst: a ready tail row is held hidden until
  // every earlier still-loading row in its cohort has shown, so a later appended
  // message never pops in ahead of an earlier one -- even if it finishes loading
  // first. Scoped to the tail cohort (see createOrderedTailReveal), so scrolling
  // back through already-loaded history is left untouched.
  const orderedRevealHeld = createOrderedTailReveal(
    () => visibleSlice().map(entry => entry.rowId),
    rowLoading,
  )

  // A row is hidden pending reveal when it is still loading OR being held so an
  // earlier appended sibling reveals first. The row hides immediately so
  // it cannot overflow its slot. Its loading skeleton is
  // deferred separately (see skeletonSlice) so a fast load doesn't flash a shimmer.
  //
  // Shared by the row itself and its gap-bridge overlay entry: a content-pending or
  // order-held row stays invisible until it is ready to reveal, so its pending content
  // can't paint beyond its slot and overlap what follows (a later row, or the in-flow
  // tail UI). Rows with no pending content stay visible so a zero attach read cannot
  // hide content forever.
  const rowHiddenPendingReveal = (id: string): boolean =>
    rowLoading(id) || orderedRevealHeld().has(id)

  // Fling-skeleton phases for the rendered rows, collected into one reactive set so the
  // gap-bridge overlay (rendered outside the rows) can see which rows are skeletons.
  const flingSkeletons = createFlingSkeletonRegistry(virt.fastScrollActive, SKELETON_CROSSFADE_MS)
  // Whether a row's span column is NOT currently painted, so its gap bridge must hide: a
  // row hidden pending reveal (rowHiddenPendingReveal) OR a fling skeleton, whose inline
  // placeholder renders no SpanLines. Otherwise the bridge dangles as a rail segment above
  // a skeleton with nothing to connect to, until the real row upgrades in.
  const rowSpanColumnHidden = (id: string): boolean =>
    rowHiddenPendingReveal(id) || flingSkeletons.skeletonIds().has(id)

  // Every chat-row bubble takes the readiness scope of its row copy, so that an
  // asynchronous body inside it reports to the row instead of drawing a skeleton of
  // its own and letting the row commit a height without the body's content.
  const renderMessageBubble = (entry: ClassifiedEntry, readiness: RenderReadiness, premeasureMode = false) => {
    const artifactMounted = createMemo(() => !premeasureMode && (props.tabActive ?? true))
    const artifactVisible = createMemo(() => artifactMounted() && virt.isInViewport(entry.rowId))
    if (!premeasureMode) {
      createEffect(() => {
        if (!artifactVisible())
          return
        const release = offerArtifact(entry, false, false, true)
        if (release)
          onCleanup(release)
      })
    }
    const host = createMessageHost(entry, artifactVisible, artifactMounted)
    return (
      <MessageBubble
        message={entry.message}
        prepared={entry}
        host={host}
        workingDir={props.workingDir}
        homeDir={props.homeDir}
        selectionDestination={props.selectionDestination}
        sideChat={premeasureMode ? undefined : messageSideChat(entry.message)}
        premeasureMode={premeasureMode}
        pending={entry.pending}
        readiness={readiness}
      />
    )
  }

  // Rows hidden pending reveal -- the CANDIDATES for a loading skeleton. Filter
  // preserves the stable entry references, so downstream <For>s only mount/unmount
  // on membership changes.
  //
  // A row that has not mounted yet is no candidate. It counts as loading (see
  // rowLoading), but the row <For> mounts it later in the same update: during a
  // fling, the overlay would build its skeleton at once and discard it in that update.
  const pendingRevealSlice = createMemo(() =>
    visibleSlice().filter(entry => rowReadiness.isMounted(entry.rowId) && rowHiddenPendingReveal(entry.rowId)))

  // Only rows still hidden after SKELETON_SHOW_DELAY_MS actually paint a skeleton (see
  // createDelayedSet): a fast load (a tail append) reveals with a plain fade-in
  // and no distracting shimmer; a slow wait still surfaces a skeleton as a loading
  // affordance. The row itself is hidden immediately regardless (rowHiddenPendingReveal)
  // so it can never overflow its slot.
  const { delayedIds: skeletonIds } = createDelayedSet(
    () => pendingRevealSlice().map(entry => entry.rowId),
    SKELETON_SHOW_DELAY_MS,
    // The overlay skeleton skips the delay in two cases:
    //  - A fling is in progress.
    //  - A fling skeleton upgrades into a row whose content is still rendering. That
    //    hides the row, and the row's fading skeleton copy with it, so the overlay
    //    takes over at once: the reader never sees the skeleton give way to a blank gap.
    id => virt.fastScrollActive() || flingSkeletons.upgradingIds().has(id),
  )
  // The rows currently PAINTING a skeleton overlay: the pending rows whose skeleton has
  // been shown -- either the wait exceeded SKELETON_SHOW_DELAY_MS, or a fast fling promoted
  // it immediately (see createDelayedSet's showImmediately). Fast scrolling into rows whose
  // content is pending skeletonises at once so it never flashes blank gaps; a quiet load (a
  // tail append) waits out the delay so it reveals with a plain fade-in and no distracting
  // shimmer. Because the fling promotes into this same set (not a separate bypass), a row
  // shown mid-fling stays shown when the fling settles before its delay would have fired,
  // instead of flickering skeleton -> blank -> skeleton.
  const skeletonSlice = createMemo(() =>
    pendingRevealSlice().filter(entry => skeletonIds().has(entry.rowId)))

  // Crossfade for the SHOWN skeletons: when a row leaves the skeleton set (its content
  // arrived, or the ordered reveal released it, and the real row starts its opacity
  // fade-in), its skeleton lingers for one
  // SKELETON_CROSSFADE_MS beat in a fading-out wrapper instead of popping away. A row
  // that re-enters cancels its linger — the live overlay covers it again. The linger
  // state machine (start-on-leave / cancel-on-re-enter / clear-on-cleanup) lives in
  // createLingerSet. Only rows that actually showed a skeleton linger; a fast reveal
  // (never skeletonised) just fades in with nothing to fade out.
  const { lingeringIds: lingeringSkeletonIds } = createLingerSet(
    () => skeletonSlice().map(entry => entry.rowId),
    SKELETON_CROSSFADE_MS,
  )
  // Lingering ids resolved back to entries (stable references, so the fade-out
  // <For> keys correctly); a row windowed away mid-linger simply drops out.
  const lingeringSkeletonSlice = createMemo(() => {
    const byId = visibleEntryById()
    return [
      ...lingeringSkeletonIds(),
    ]
      .map(id => byId.get(id))
      .filter((entry): entry is ClassifiedEntry => entry !== undefined)
  })

  // The rail window only matters when a rail could render. On a conversation with no timeline
  // prop, or before the landmarks RPC seeds, no rail mounts and railActivity.active() has no
  // subscriber -- so feeding it arms a 1200ms timer that fires into a dead signal on every
  // wheel, touch, and keypress for nothing. Gate the feed on rail presence to skip that work
  // entirely when there is no rail to light.
  const noteRailInput = () => {
    if (props.timeline !== undefined)
      railActivity.noteInput()
  }
  /** Motion without a pointer or touch down can extend an open rail window. */
  const noteRailCoast = () => {
    if (props.timeline !== undefined)
      railActivity.noteScroll()
  }

  // The loaded visible rows, for the scroll hook: a place of the reader can wait for a row
  // that is staged, which the virtualizer does not hold. Each member reads untracked: the
  // hook asks at the time of a command.
  const loadedRows: ChatLoadedRows = {
    has: id => untrack(visibleEntryById).has(id),
    nearestId: (seq) => {
      const items = untrack(loadedItems)
      const index = nearestServerRowIndexBySeq(items, seq)
      return index < 0
        ? undefined
        : items[index]?.id
    },
    firstAtOrAfterId: (seq) => {
      const items = untrack(loadedItems)
      const index = firstServerRowIndexAtOrAfterSeq(items, seq)
      return index < 0
        ? undefined
        : items[index]?.id
    },
    exactId: (seq) => {
      const items = untrack(loadedItems)
      const index = firstServerRowIndexAtOrAfterSeq(items, seq)
      const row = items[index]
      return row?.seq === seq
        ? row.id
        : undefined
    },
    first: () => untrack(loadedItems)[0],
  }

  // The unmount save runs while Solid disposes this owner. Capture the callback now,
  // so that cleanup does not resolve merged component props during that disposal.
  const saveViewportScrollOnCleanup = untrack(() => props.onSaveViewportScroll)
  const scroll = useChatScroll({
    messages: () => props.messages,
    messageVersion: () => props.messageVersion,
    agentWorking: () => props.agentLifecycle?.agentWorking,
    agentStatus: () => props.agentLifecycle?.agentStatus,
    hasOlderMessages: () => props.pagination?.hasOlderMessages,
    fetchingOlder: () => props.pagination?.fetchingOlder,
    onLoadOlderMessages: purpose => props.pagination?.onLoadOlderMessages?.(purpose),
    onTrimOldMessages: minKeep => props.pagination?.onTrimOldMessages?.(minKeep),
    hasNewerMessages: () => props.pagination?.hasNewerMessages,
    fetchingNewer: () => props.pagination?.fetchingNewer,
    landingRefillPages: () => props.landingRefillPages,
    onSetLandingRefillPages: pages => props.pagination?.onSetLandingRefillPages?.(pages),
    atWindowCeiling: () => props.pagination?.atWindowCeiling,
    onLoadNewerMessages: purpose => props.pagination?.onLoadNewerMessages?.(purpose),
    onJumpToLatest: signal => props.pagination?.onJumpToLatest?.(signal),
    onJumpToOldest: signal => props.pagination?.onJumpToOldest?.(signal),
    onJumpToSeq: (seq, signal) => props.pagination?.onJumpToSeq?.(seq, signal),
    virtualizer: virt,
    admission,
    loadedRows,
    savedViewportScroll: () => props.savedViewportScroll,
    onClearSavedViewportScroll: () => props.onClearSavedViewportScroll?.(),
    ...(saveViewportScrollOnCleanup !== undefined
      ? { onSaveViewportScroll: saveViewportScrollOnCleanup }
      : {}),
    // A fling sends only scroll events after the finger lifts. The hook reports this motion
    // so the rail stays visible until scrolling stops.
    onMomentumScroll: () => noteRailCoast(),
    tabActive: () => props.tabActive !== false,
  })
  // Now that the scroll hook (which owns follow mode) exists, point the virtualizer's
  // bottom pin and the getter of the admission at it (see `scrollHook` above).
  scrollHook = scroll
  createEffect(() => {
    const report = props.onViewportChange
    const height = viewportHeight()
    if (report && !scroll.paneHidden() && props.tabActive && height > 0)
      report(height, scroll.followRequestedTracked())
  })

  // Timeline reactive state: landmarks, episodes, rail geometry, single-source scrollbar
  // ownership (using viewportHeight()'s content-box coordinate space), navigator, label
  // warming, outline toggle, day clock, and read-divider placement.
  const timeline = createChatTimeline({
    timeline: () => props.timeline,
    agentWorking: () => Boolean(props.agentLifecycle?.agentWorking),
    virtualItems,
    scrollEl,
    viewportHeight,
    listWidth,
    hasOlderMessages: () => Boolean(props.pagination?.hasOlderMessages),
    hasNewerMessages: () => Boolean(props.pagination?.hasNewerMessages),
    stagedOlder: () => admission.stagedOlder(),
    stagedNewer: () => admission.stagedNewer(),
    awaitingFirstView: () => admission.awaitingFirstView(),
    returnPoint: () => readPosition.returnPoint(),
    virt,
    scroll,
    globalHistory: untrack(() => props.globalHistory),
  })
  computeSeenSeq = timeline.computeSeenSeq

  createEffect(() => {
    if (props.tabActive === false)
      timeline.closeOutline({ restoreFocus: false })
  })

  // The states in which the reader waits for staged rows, each as one fixed id while it
  // holds. An id is in the delayed set once its state lasted SKELETON_SHOW_DELAY_MS: most
  // staged rows measure within a few frames, so the delay keeps an indicator from flashing.
  const { delayedIds: delayedWaits } = createDelayedSet(
    () => {
      const waits: ChatListWait[] = []
      if (admission.awaitingFirstView())
        waits.push('first-view')
      if (scroll.atStagedTopEdge())
        waits.push('staged-top')
      if (scroll.atStagedBottomEdge())
        waits.push('staged-bottom')
      return waits
    },
    SKELETON_SHOW_DELAY_MS,
  )
  // "Loading older messages…" and "Loading newer messages…": the view is clamped against
  // the loaded edge and waits for a fetch, or it is at an edge of the list and waits for
  // staged rows there.
  const loadingOlderShown = (): boolean => scroll.stalledOlder() || delayedWaits().has('staged-top')
  const loadingNewerShown = (): boolean => scroll.stalledNewer() || delayedWaits().has('staged-bottom')

  // The rail's seq-space limits (window-aware min/max) are resolved once in the store's
  // getTimelineData (see resolveRailRange). The rail takes the window that it scrolls live from
  // the admitted rows (see timelineData).

  /**
   * Wrap a genuine USER scroll input so BOTH activity windows see it. The `onScroll`
   * handler below is deliberately not wrapped: a `scroll` event is not proof of user
   * intent, so the two windows must treat it differently.
   */
  const noteScrollInput = <Args extends unknown[]>(handler: (...args: Args) => void): ((...args: Args) => void) =>
    // The returned function IS an event handler (assigned to onPointerDown/Up/Cancel and the
    // passive wheel/touch listeners below), so reading props.timeline via noteRailInput at call
    // time reads the current value -- the linter cannot trace the factory's call sites.
    (...args: Args) => {
      highlightActivity.noteInput()
      noteRailInput()
      handler(...args)
    }

  /**
   * The same, for a press that has not moved yet.
   *
   * The highlight pause takes it -- a press is the reader arriving, and that is
   * exactly when the highlighter should get out of the way -- but the RAIL does
   * not. A bare tap scrolls nothing, and lighting the rail for it put a scrollbar
   * on screen every time the reader touched the transcript to dismiss the
   * keyboard. The rail lights on the first MOVE instead, which is when there is
   * a scroll position worth showing.
   */
  const notePressOnly = <Args extends unknown[]>(handler: (...args: Args) => void): ((...args: Args) => void) =>
    (...args: Args) => {
      highlightActivity.noteInput()
      handler(...args)
    }

  const pointerMoveIsScroll = (event: PointerEvent): boolean => {
    // A mouse hover is not a scroll. A mouse drag, and any touch or pen move,
    // is: those are the inputs that change the scroll position.
    if (event.pointerType === 'mouse')
      return event.buttons !== 0
    return true
  }

  const scrollHandlers = {
    // The one asymmetric handler. A `scroll` event alone is NOT user intent -- the
    // stick-to-bottom writes scrollTop for footer and row commits. The highlight pause
    // WANTS those (that churn is exactly when highlighting and the premeasure warm-up must
    // not run), so it keeps taking noteInput. The RAIL takes none of them here. It
    // stays visible through `onMomentumScroll`, which only extends a window opened by input.
    onScroll: () => {
      highlightActivity.noteInput()
      scroll.handlers.onScroll()
    },
    onKeyDown: (event: KeyboardEvent) => {
      // Only a key that scrolls the list opens the two windows, by the rule that the scroll
      // hook's key handler also follows (isListScrollKey). A shortcut with a modifier, such
      // as Ctrl+End or Cmd+PageDown, and a key in a text field open neither.
      if (isListScrollKey(event)) {
        highlightActivity.noteInput()
        noteRailInput()
      }
      scroll.handlers.onKeyDown(event)
    },
    onPointerDown: notePressOnly(scroll.handlers.onPointerDown),
    // The first MOVE is what lights the rail: from here the press is a scroll.
    onPointerMove: (event: PointerEvent) => {
      if (pointerMoveIsScroll(event)) {
        highlightActivity.noteInput()
        noteRailInput()
      }
      scroll.handlers.onPointerMove(event)
    },
    onPointerUp: notePressOnly(scroll.handlers.onPointerUp),
    onPointerCancel: notePressOnly(scroll.handlers.onPointerCancel),
  }

  // Wheel and touch listeners attach PASSIVE, imperatively: nothing in their
  // path calls preventDefault (createScrollInput's wheel policy only steers
  // pagination; the overscroll drag never cancels), but as JSX props they
  // register as non-passive listeners, which forces the compositor to block on
  // the main thread before starting the scroll — precisely the inputs where
  // scroll-start latency is felt. Solid's JSX prop syntax has no per-listener
  // options, so the container ref wires these. `scroll` (not cancelable —
  // passive is moot), keydown (NEEDS preventDefault: Home/End/Page keys own
  // their scroll), and the pointer handlers (never scroll-blocking) stay JSX
  // props above.
  const attachPassiveScrollListeners = (el: HTMLElement): void => {
    const passive = { passive: true } as const
    // A native focus reveal can move the list. End coast eligibility at the
    // capture phase of focus, before descendant focus handling.
    el.addEventListener('focus', railActivity.stopCoasting, { capture: true })
    el.addEventListener('wheel', noteScrollInput(scroll.handlers.onWheel), passive)
    // `touchstart` and the two enders are presses, not scrolls: a finger landing
    // on the transcript moves nothing, and `touchmove` lights the rail the moment
    // it does. See `notePressOnly`.
    el.addEventListener('touchstart', notePressOnly(scroll.handlers.onTouchStart), passive)
    el.addEventListener('touchmove', noteScrollInput(scroll.handlers.onTouchMove), passive)
    el.addEventListener('touchend', notePressOnly(scroll.handlers.onTouchEnd), passive)
    el.addEventListener('touchcancel', notePressOnly(scroll.handlers.onTouchCancel), passive)
  }

  const attachContainerInputListeners = (el: HTMLElement): void => {
    const opts = { capture: true, passive: true } as const
    const onInput = () => readPosition.noteInput()
    for (const event of READER_INPUT_EVENTS)
      el.addEventListener(event, onInput, opts)
    onCleanup(() => {
      for (const event of READER_INPUT_EVENTS)
        el.removeEventListener(event, onInput, opts)
    })
  }

  // Re-stick to the bottom after a TAIL SIBLING of the virtual spacer grows or shrinks.
  // A dedicated ResizeObserver on the tail-siblings wrapper (outside the virtual spacer,
  // so row measurements never re-enter it) tracks every CSS transition, mount, unmount,
  // and wrap frame. `restickAfterCommit` keeps synchronous-turn microtask coverage for
  // prop changes before the frame's ResizeObserver delivery.
  const restickAfterCommit = () => queueMicrotask(() => scroll.restickIfAtBottom())
  const attachTailSiblingsRef = (el: HTMLDivElement): void => {
    if (typeof ResizeObserver === 'undefined')
      return
    const observer = new ResizeObserver(() => {
      scroll.restickIfAtBottom()
    })
    observer.observe(el)
    onCleanup(() => observer.disconnect())
  }

  // Startup banner (AgentStartupBanner phase labels + error text): a late phase-label
  // or error change does NOT move the auto-scroll signature (agentStatus stays
  // STARTING/STARTUP_FAILED across phases, and the banner text isn't in the signature).
  createEffect(on(() => [
    props.agentLifecycle?.startupMessage,
    props.agentLifecycle?.startupError,
    !!props.agentLifecycle?.restartAction,
    !!props.agentLifecycle?.closeAction,
    Boolean(props.agentLifecycle?.onOpenStartupPrompt),
  ], restickAfterCommit))

  // Thinking indicator and compaction tail siblings: while agentWorking stays true or
  // compaction toggles, progress counts, status chips, or the compaction notice can
  // appear, disappear, or wrap the verb row -- changes that do not move the auto-scroll
  // signature and that onExpandTick only catches during expand/mount/collapse.
  createEffect(on(() => {
    const tailHidden = Boolean(props.pagination?.hasNewerMessages)
    const compaction = tailHidden ? undefined : props.agentLifecycle?.liveCompaction
    return [
      props.agentLifecycle?.progress?.thinkingTokens,
      props.agentLifecycle?.progress?.output?.bytes,
      props.agentLifecycle?.backgroundTasks?.length,
      props.agentLifecycle?.todos?.length,
      props.agentLifecycle?.goal?.current?.status,
      Boolean(compaction),
      compaction?.trigger,
    ]
  }, restickAfterCommit))
  createEffect(on(() => {
    const retry = props.pagination?.hasNewerMessages ? undefined : props.agentLifecycle?.liveModelAPIRetry
    return [
      retry?.phase,
      retry?.attempt,
      retry?.maxAttempts,
      retry?.retryDelayMs,
      retry?.errorStatus,
      retry?.error,
    ]
  }, restickAfterCommit))

  const noteNavigationInput = () => {
    readPosition.noteInput()
    noteRailInput()
    if (timeline.outlineSheet())
      timeline.closeOutline()
  }

  const canStepNextToBottom = () =>
    !timeline.navigator.canStep('prompt', 1)
    && timeline.navigator.currentSeq() !== undefined
    && (!scroll.atBottom() || timeline.railHasMoreNewer())

  const stepPromptOrBottom = (dir: -1 | 1) => {
    noteNavigationInput()
    if (dir === 1 && canStepNextToBottom()) {
      timeline.navigator.jumpToBottom()
      return
    }
    timeline.navigator.step('prompt', dir)
  }

  const episodeHeaderNavigation: EpisodeHeaderNavigation = {
    canGoBack: () => timeline.navigator.canGoBack(),
    onBack: () => {
      noteNavigationInput()
      timeline.navigator.back()
    },
    canStepPreviousPrompt: () => timeline.navigator.canStep('prompt', -1),
    canStepNextPrompt: () => timeline.navigator.canStep('prompt', 1) || canStepNextToBottom(),
    nextPromptJumpsToBottom: canStepNextToBottom,
    onStepPrompt: stepPromptOrBottom,
  }

  onMount(() => {
    props.onScrollApiReady?.({
      noteScrollRange: scroll.noteScrollRange,
      getScrollState: scroll.getScrollState,
      startupBannerVisible: () => !props.pagination?.hasNewerMessages && scroll.atBottom(),
      readHistoryIntent: scroll.readHistoryIntent,
      forceScrollToBottom: () => {
        timeline.navigator.clearOrigin()
        scroll.forceScrollToBottom()
      },
      pageScroll: (direction) => {
        readPosition.noteInput()
        scroll.pageScroll(direction)
      },
      step: (target, direction) => {
        if (target === 'prompt') {
          stepPromptOrBottom(direction)
          return
        }
        noteNavigationInput()
        timeline.navigator.step(target, direction)
      },
      toggleOutline: () => {
        readPosition.noteInput()
        timeline.toggleOutline()
      },
      isOutlineOpen: () => timeline.loaded() && timeline.outlineOpen(),
      navigateBack: () => {
        noteNavigationInput()
        timeline.navigator.back()
      },
      jumpToMessage: async (seq, messageId, options) => {
        const outcome = await timeline.navigator.jumpToLoadedMessage(seq, () => scroll.jumpToLoadedMessage(seq, messageId), options)
        if (outcome !== 'failed')
          return 'found'
        return loadedRows.exactId?.(seq) === messageId
          ? 'interrupted'
          : 'missing'
      },
      seekFromHistory: async (position, signal) => {
        if (signal.aborted)
          return 'failed'
        switch (position.kind) {
          case 'tail':
            return scroll.jumpToTail(signal)
          case 'anchor':
            return scroll.jumpToAnchor({
              seq: BigInt(position.seq),
              offsetWithinRow: position.offsetWithinRow,
            }, signal)
          case 'message':
            return scroll.jumpToSeq(BigInt(position.seq), undefined, undefined, signal)
        }
      },
      revealSearchMatch: async (seq, messageId, _partId, query, partField, options) => {
        autoExpandMessageForFind(messageId, partField)
        const outcome = await timeline.navigator.jumpToLoadedMessage(seq, () => scroll.jumpToLoadedMessage(seq, messageId), options)
        setActiveSearchMatchSeq(seq)
        if (query !== undefined) {
          setActiveFindQuery(query)
        }
        setFindHighlightTick(t => t + 1)
        if (outcome !== 'failed')
          return 'found'
        return loadedRows.exactId?.(seq) === messageId
          ? 'interrupted'
          : 'missing'
      },
      openFind: (initialQuery) => {
        openFind(initialQuery)
      },
      noteReaderInput: () => {
        readPosition.noteInput()
      },
    })
  })

  // One positioned skeleton slot, shared by the band of the rows whose content is
  // pending and the crossfade (lingering) band below -- they differ only by the closing
  // class, so the translateY-offset / height / seed wiring lives in one
  // place instead of two copies that could drift.
  //
  // The slot carries the measured height of the row, and the skeleton fills it (see
  // ChatRowSkeleton). The border of a band row then lies inside that height, as
  // it does in the row that the slot stands in for.
  const positionedRowSkeleton = (entry: ClassifiedEntry, closing = false) => (
    <div
      // A band row's decoration is the ROW's own background and border, and the row
      // this slot stands in for is invisible -- so without the chrome here the
      // shimmer bars sit on the bare panel and the band appears only at the
      // crossfade. Carries the class and NOT `data-band`: the marker is an e2e
      // hook, and a second visible element with it would break the seam check that
      // walks every [data-band] in DOM order.
      //
      // The CLOSING copy stays bare on purpose. The real row is already visible
      // underneath and paints its own band, so an opaque surface on the fading copy
      // would cover the revealed text for the length of the crossfade.
      data-chat-skeleton-for={entry.rowId}
      class={closing
        ? `${styles.virtualRow} ${styles.rowSkeletonClosing}`
        : messageRowChrome(styles.virtualRow, entry.category.kind, entry.message.source).class}
      style={{
        transform: `translateY(${virt.offsetOfId(entry.rowId) ?? 0}px)`,
        height: `${virt.heightOfId(entry.rowId)}px`,
      }}
    >
      <ChatRowSkeleton seed={entry.rowId} />
    </div>
  )

  const ChatRowProviders: ParentComponent = rowProps => (
    <ChatExpansion active={props.tabActive ?? true}>
      <MessageContextMenuHostProvider>{rowProps.children}</MessageContextMenuHostProvider>
    </ChatExpansion>
  )

  return (
    <div
      ref={attachContainerInputListeners}
      class={styles.container}
      data-testid="chat-container"
      data-chat-instance-id={chatInstanceID}
      onKeyDown={(e) => {
        if (e.key === 'Escape' && !findOpen() && (activeFindQuery() || autoExpandedByFind.size > 0)) {
          e.preventDefault()
          clearRevealHighlights()
        }
      }}
    >
      {/* One shared menu for every row below. The host renders a trigger-less
          popover and is `display: contents`, so it adds no box to this column --
          see ~/styles/popover.css.ts. */}
      <ChatRowProviders>
        <Show when={timeline.loaded() && timeline.currentEpisode()}>
          {ep => (
            <EpisodeHeader
              episode={ep()}
              turn={timeline.navigator.currentSeq() !== undefined
                ? episodeTurnAt(ep(), timeline.navigator.currentSeq()!)
                : undefined}
              atMs={timeline.currentLandmarkAtMs()}
              nowMs={timeline.nowMs()}
              promptLabel={ep().start
                ? props.timeline!.labelFor(ep().start!.seq)
                : undefined}
              outlineOpen={timeline.outlineOpen()}
              outlineId={timeline.outlineId}
              onToggleOutline={timeline.handleOutlineToggleClick}
              returnPoint={readPosition.returnPoint()}
              onJumpToReturnPoint={() => {
                const rp = readPosition.returnPoint()
                if (rp) {
                  noteNavigationInput()
                  void timeline.navigator.jumpTo(rp.seq + 1n, {
                    alignOffsetPx: ROW_ALIGN_OFFSET_PX + READ_DIVIDER_GAP_PX,
                    landing: 'at-or-after',
                  })
                }
              }}
              onDismissReturnPoint={() => readPosition.dismiss()}
              navigation={timeline.railOwner() === 'rail' || timeline.navigator.canGoBack()
                ? episodeHeaderNavigation
                : undefined}
              onOpenFind={props.artifactWorkerId && props.agentId
                ? () => openFind()
                : undefined}
              toggleRef={timeline.setEpisodeHeaderToggleEl}
            />
          )}
        </Show>
        <Show when={findOpen() && props.artifactWorkerId && props.agentId}>
          <ChatFindBar
            workerId={props.artifactWorkerId!}
            agentId={props.agentId!}
            initialQuery={findInitialQuery()}
            focusNonce={findFocusNonce()}
            liveMessages={liveFindMessages}
            onMatchesChange={(seqs, activeSeq, q, opts) => {
              if (seqs !== untrack(searchMatchSeqs))
                setSearchMatchSeqs(seqs)
              setActiveSearchMatchSeq(activeSeq)
              setActiveFindQuery(q)
              setActiveFindOpts(opts)
            }}
            onNavigateMatch={(match, q, opts) => {
              setActiveSearchMatchSeq(match.seq)
              setActiveFindQuery(q)
              setActiveFindOpts(opts)
              autoExpandMessageForFind(match.messageId, match.partField)
              void Promise.resolve(timeline.navigator.jumpTo(match.seq)).finally(() => {
                setFindHighlightTick(t => t + 1)
              })
            }}
            onSearchEverywhere={(q) => {
              if (isMobileLayout())
                searchStore.openMobile(q)
              else
                searchStore.openDialog(q)
            }}
            onClose={closeFind}
          />
        </Show>
        <div class={styles.messageListWrapper}>
          <div
            ref={(el) => {
              listEl = el
              measureSpacerInset()
              setScrollEl(el)
              scroll.attachListRef(el)
              viewportSizeObserver.observe(el)
              attachPassiveScrollListeners(el)
            }}
            // Hide the native scrollbar when the rail is active and either can draw a thumb
            // from a server anchor, or there is no scrollable local-only overflow that would
            // need the native scrollbar as a fallback.
            class={`${styles.messageList} ${timeline.hideNativeScrollbar()
              ? styles.messageListRailActive
              : ''}`}
            data-chat-scroll-container="true"
            tabIndex={0}
            {...scrollHandlers}
          >
            {/*
            AgentStartupBanner is rendered in two places below: once in the
            empty-state fallback and once trailing the message list. They
            are NOT redundant — the outer <Show> only renders one branch at
            a time, so at most one banner is in the DOM for any given state.
          */}
            <Show
              when={hasVisibleEntries() || props.agentLifecycle?.agentWorking || props.agentLifecycle?.liveModelAPIRetry
                || props.pagination?.hasOlderMessages || props.pagination?.hasNewerMessages
                || props.pagination?.fetchingOlder || props.pagination?.fetchingNewer}
              fallback={(
                <Switch fallback={<div class={styles.emptyChat}>Send a message to start</div>}>
                  <Match when={props.agentLifecycle?.agentStatus === AgentStatus.STARTING || props.agentLifecycle?.agentStatus === AgentStatus.STARTUP_FAILED}>
                    <AgentStartupBanner
                      restartAction={props.agentLifecycle?.restartAction}
                      closeAction={props.agentLifecycle?.closeAction}
                      status={props.agentLifecycle?.agentStatus}
                      providerLabel={props.agentLifecycle?.providerLabel}
                      startupError={props.agentLifecycle?.startupError}
                      startupMessage={props.agentLifecycle?.startupMessage}
                      onOpenStartupPrompt={props.agentLifecycle?.onOpenStartupPrompt}
                      containerClass={styles.emptyChat}
                    />
                  </Match>
                </Switch>
              )}
            >
              <div class={styles.messageListSpacer} />
              <SelectionActionsProvider comment={chatSelectionComment} sideChat={selectionSideChat}>
                <SelectionQuotePopover
                  class={styles.messageListSelectionRoot}
                  destination={props.selectionDestination}
                  active={props.tabActive}
                  resolveQuoteContext={resolveArtifactQuoteContext}
                  resolveCommentTarget={resolveChatCommentTarget}
                  onSelectionActiveChange={setTextSelectionActive}
                >
                  <div ref={messageListContentEl} class={styles.messageListContent}>
                    {/*
                  Virtualized list: only rows in/near the viewport are mounted,
                  absolutely positioned by translateY inside a spacer sized to
                  the height of the rows of the list: the admitted rows (see
                  chatRowAdmission).

                  Sizing the spacer to ONLY the height of those rows is mechanism
                  #1 of the NO-SKIP INVARIANT (see FLING_OVERSCAN_LOOKAHEAD_MS in
                  useChatScroll): the browser clamps scrollTop to this height, so a
                  fast fling cannot scroll past the edge of the list into rows that
                  are not measured, or into unloaded history. It stalls there, and
                  never skips: the admission adds the staged rows as they are
                  measured, and with no staged row on that side, the buffer filler
                  loads more.

                  The layer inside the spacer moves every row by the layout shift
                  (see chatLayoutShift), and the spacer height follows it, so a
                  geometry change keeps the content under the reader in place with
                  no scrollTop write. The virtualizer writes both elements itself
                  when it removes the shift (virt.rebase), so it holds them.
                */}
                    <div
                      class={styles.virtualSpacer}
                      style={{ height: `${virt.spacerHeight()}px` }}
                      ref={(el) => {
                        virt.attachSpacer(el)
                        onCleanup(() => virt.attachSpacer(undefined))
                      }}
                    >
                      <div
                        class={styles.virtualLayer}
                        style={{ transform: `translateY(${virt.layoutShift()}px)` }}
                        ref={(el) => {
                          virt.attachLayer(el)
                          onCleanup(() => virt.attachLayer(undefined))
                        }}
                      >
                        {/* Inter-row rail segments, outside the paint-contained rows
                      (before the row list, so rows paint over any overlap). Keyed
                      on the same stable entry references as the row list, so
                      geometry changes move anchors in place instead of
                      recreating the overlay DOM. */}
                        <SpanLineGapBridges
                          entries={windowSlice()}
                          precedingEntry={admittedEntries()[virt.range().start - 1]}
                          topOf={id => virt.offsetOfId(id) ?? 0}
                          hiddenOf={rowSpanColumnHidden}
                          gapAboveOf={id => (timeline.readDividerPlacement()?.rowId === id
                            ? 0
                            : virt.gapAboveOf(id))}
                        />
                        <Show when={timeline.readDividerPlacement()}>
                          {div => (
                            <ReadDivider
                              topPx={div().topPx}
                              heightPx={div().heightPx}
                              atMs={div().atMs}
                              nowMs={timeline.nowMs()}
                            />
                          )}
                        </Show>
                        {/*
                    Loading skeletons: a row hidden for its pending content whose
                    wait has exceeded SKELETON_SHOW_DELAY_MS paints its slot as
                    shimmer lines instead of blank space (a fast load never
                    reaches here — it just fades in). Rendered OUTSIDE the rows — a
                    hidden row's opacity:0 would swallow any child — and positioned
                    by the same offsets, so they vanish seamlessly the moment the
                    content of the real row arrives and it fades in.
                  */}
                        <For each={skeletonSlice()}>
                          {entry => positionedRowSkeleton(entry)}
                        </For>
                        {/*
                    Crossfade tail: skeletons whose row just became ready fade OUT
                    here while the real row's opacity fades in — the two
                    overlap for one beat, so the swap never pops.
                  */}
                        <For each={lingeringSkeletonSlice()}>
                          {entry => positionedRowSkeleton(entry, true)}
                        </For>
                        {/*
                    StableFor, not For: a row that stays must never move in the DOM.
                    A move collapses a selection inside the row, and the selected
                    rows stay mounted while the reader scrolls far from them (see
                    visibleSlice), which puts new rows in front of them.
                  */}
                        <TocLayoutShiftProvider version={tocLayoutShiftVersion}>
                          <StableFor each={visibleSlice()}>
                            {(entry) => {
                              const { message, parsedSpanLines, rowId } = entry
                              // Offset is resolved by the row's own id, not by
                              // range().start + localIndex(): the id is the stable,
                              // unique key into the offset map, so it cannot disagree with
                              // the slice bounds during a scroll/measure flush.
                              const top = () => virt.offsetOfId(rowId) ?? 0
                              // Fling skeleton: a MEASURED row entering the window
                              // during a FAST user scroll mounts as line placeholders at
                              // its known height instead of paying full bubble
                              // construction on the scroll-critical path, then upgrades
                              // in place (skeleton -> crossfade -> real) once the scroll
                              // settles. While the skeleton shows, the row carries that
                              // height itself, and the skeleton fills it, so the border of
                              // a band row lies inside the height (see ChatRowSkeleton).
                              // The row sizes to its content again when it upgrades.
                              // The per-row phase machine lives in
                              // createRowUpgradePhase (see rowSkeletonUpgradeOverlay for
                              // the crossfade copy). trackRow also registers this row's phase
                              // in flingSkeletons.skeletonIds so the gap-bridge overlay hides
                              // this row's bridge while the skeleton shows.
                              const upgradePhase = flingSkeletons.trackRow(rowId)
                              // This copy's asynchronous bodies (Markdown, an edit diff)
                              // report here while their worker result is pending. The row
                              // stays hidden meanwhile (see rowLoading). A fling skeleton
                              // reports here too, as replacing its content, which keeps the
                              // row visible until the bubble upgrades. attachRow takes the
                              // same scope: the measurer reads nothing from the copy while
                              // it is pending or replacing, and measures it again once it
                              // is measurable.
                              const readiness = rowReadiness.trackRow(rowId)
                              // A fling skeleton stands in for the bubble until the row
                              // upgrades, and draws the height that the virtualizer holds
                              // for the row. A read of it would confirm that height under a
                              // key that the bubble may not fit (the key can change
                              // mid-fling), so the skeleton counts as content that the
                              // bubble replaces.
                              useReplacingReadiness(() => ({ readiness }), () => upgradePhase() === 'skeleton')

                              // An assistant message / thought paints a full-bleed band
                              // BEHIND the row: the band is the row's own background and
                              // border, so paint containment can't clip it and the span
                              // rails and toolbar sit on top of the gray. Read once --
                              // reclassifying a row replaces its entry, which remounts
                              // this row. data-band is the e2e hook, because every style
                              // class is a hashed name.
                              const chrome = messageRowChrome(styles.virtualRow, entry.category.kind, message.source)
                              const [rowEl, setRowEl] = createSignal<HTMLDivElement | undefined>(undefined)
                              const rowDrafts = createMemo(() => (entry.pending
                                ? []
                                : chatDraftsBySeq().get(message.seq.toString()) ?? []))
                              const rowPendingTarget = createMemo(() => {
                                if (entry.pending)
                                  return undefined
                                const pending = pendingChatComment()
                                if (pending?.anchor.target.case !== 'chatMessage')
                                  return undefined
                                return pending.anchor.target.value.messageSeq === message.seq ? pending : undefined
                              })

                              return (
                                <div
                                  class={chrome.class}
                                  data-band={chrome.band}
                                  data-chat-row-id={rowId}
                                  style={{
                                    transform: `translateY(${top()}px)`,
                                    // Absolute rows do not reserve flow height for
                                    // siblings — see rowHiddenPendingReveal for why a
                                    // row whose content is pending stays invisible.
                                    visibility: rowHiddenPendingReveal(rowId)
                                      ? 'hidden'
                                      : undefined,
                                    opacity: rowHiddenPendingReveal(rowId)
                                      ? '0'
                                      : '1',
                                    height: upgradePhase() === 'skeleton'
                                      ? `${virt.heightOfId(rowId)}px`
                                      : undefined,
                                  }}
                                  // A pending row draws no message of its own, so its element
                                  // carries no sequence: a reader that finds a row element by
                                  // its sequence finds the request row. Its list item shares
                                  // the request's sequence (see chatPendingRows).
                                  data-seq={entry.pending
                                    ? undefined
                                    : message.seq.toString()}
                                  data-message-id={entry.pending
                                    ? undefined
                                    : message.id}
                                  ref={(el) => {
                                    setRowEl(el)
                                    virt.attachRow(rowId, el, readiness)
                                    onCleanup(() => {
                                      setRowEl(undefined)
                                      virt.detachRow(el)
                                    })
                                  }}
                                >
                                  <Show
                                    when={upgradePhase() !== 'skeleton'}
                                    fallback={<ChatRowSkeleton seed={rowId} />}
                                  >
                                    {(() => {
                                      // Constructed lazily: while the skeleton shows,
                                      // the bubble (markdown, tokens, toolbars) is
                                      // never built for this row.
                                      const bubble = renderMessageBubble(entry, readiness)
                                      return (
                                        <>
                                          {/*
                                    data-span-columns carries how many rails
                                    this row draws (0 when it draws none, e.g. a
                                    subagent spawn with nothing else open). Every
                                    column class is a hashed vanilla-extract
                                    name, so an e2e spec has no other stable way
                                    to read the rail count of one row.
                                  */}
                                          {/*
                                    Both arms publish ROW_BLEED_LEFT_VAR: how far
                                    the panel's left edge is from where this row's
                                    content starts. The rails push that start
                                    right by a width only the row knows, so a
                                    bleeding child reads it instead of assuming
                                    the bare gutter.
                                  */}
                                          <Show
                                            when={parsedSpanLines.length > 0}
                                            fallback={(
                                              <div
                                                data-span-columns={parsedSpanLines.length}
                                                style={reservedRowContentColumnStyle(0)}
                                              >
                                                {bubble}
                                              </div>
                                            )}
                                          >
                                            <div class={styles.railedRow} data-span-columns={parsedSpanLines.length}>
                                              <SpanLines lines={parsedSpanLines} />
                                              <div class={styles.railedRowContent} style={rowBleedLeftStyle(parsedSpanLines.length)}>
                                                {bubble}
                                              </div>
                                            </div>
                                          </Show>
                                          <Show when={upgradePhase() === 'crossfade'}>
                                            <div class={`${styles.rowSkeletonUpgradeOverlay} ${styles.rowSkeletonClosing}`}>
                                              <ChatRowSkeleton seed={rowId} />
                                            </div>
                                          </Show>
                                          <Show when={!entry.pending && (rowDrafts().length > 0 || rowPendingTarget() !== undefined)}>
                                            <FloatingCommentOverlay
                                              container={rowEl}
                                              workerId={() => props.artifactWorkerId ?? ''}
                                              comments={rowDrafts}
                                              contentVersion={() => props.messageContext?.contentVersion(rowId) ?? 0}
                                              contentReady={() => readiness.measurable()}
                                              pendingTarget={rowPendingTarget}
                                              onSavePending={(body, attachments) => {
                                                const target = rowPendingTarget()
                                                return target
                                                  ? savePendingChatOrArtifactComment(target, body, attachments)
                                                  : Promise.resolve(false)
                                              }}
                                              onCancelPending={() => unsavedComment().close()}
                                              pendingDraft={unsavedComment()}
                                              focusedCommentId={() => props.focusedDraftCommentId}
                                              onFocusedCommentHandled={props.onFocusedDraftCommentHandled}
                                              disabled={props.artifactWorkspaceArchived}
                                            />
                                          </Show>
                                        </>
                                      )
                                    })()}
                                  </Show>
                                </div>
                              )
                            }}
                          </StableFor>
                        </TocLayoutShiftProvider>
                      </div>
                    </div>
                    <Show when={pendingInlineArtifactTarget() !== undefined}>
                      <FloatingCommentOverlay
                        container={pendingInlineArtifactContainer}
                        workerId={() => props.artifactWorkerId ?? ''}
                        comments={() => []}
                        pendingTarget={pendingInlineArtifactTarget}
                        onSavePending={(body, attachments) => {
                          const target = pendingInlineArtifactTarget()
                          return target
                            ? savePendingChatOrArtifactComment(target, body, attachments)
                            : Promise.resolve(false)
                        }}
                        onCancelPending={() => unsavedComment().close()}
                        pendingDraft={unsavedComment()}
                        disabled={props.artifactWorkspaceArchived}
                      />
                    </Show>
                    {/*
                  The thinking indicator belongs at the live tail. While
                  windowed away from the tail (hasNewerMessages), the
                  bottom of the in-memory list isn't the real bottom, so hide
                  them — the scroll-to-bottom button jumps back to the tail.
                */}
                    <div
                      ref={attachTailSiblingsRef}
                      class={styles.tailSiblings}
                    >
                      <Show when={!props.pagination?.hasNewerMessages}>
                        <CompactionIndicator compaction={props.agentLifecycle?.liveCompaction} />
                        {/* Each optional indicator prop is omitted (not undefined) while the lifecycle scope holds none. */}
                        <ThinkingIndicator
                          {...(props.agentId !== undefined
                            ? { id: props.agentId }
                            : {})}
                          visible={props.agentLifecycle?.agentWorking ?? false}
                          {...(props.agentLifecycle?.progress?.thinkingTokens !== undefined
                            ? { thinkingTokens: props.agentLifecycle.progress.thinkingTokens }
                            : {})}
                          {...(props.agentLifecycle?.progress?.output?.bytes !== undefined
                            ? { outputBytes: props.agentLifecycle.progress.output.bytes }
                            : {})}
                          {...(props.agentLifecycle?.progress?.output?.minimum !== undefined
                            ? { outputBytesMinimum: props.agentLifecycle.progress.output.minimum }
                            : {})}
                          paused={props.tabActive === false}
                          {...(props.agentLifecycle?.backgroundTasks !== undefined
                            ? { backgroundTasks: props.agentLifecycle.backgroundTasks }
                            : {})}
                          {...(props.agentLifecycle?.onOpenSubagent !== undefined
                            ? { onOpenSubagent: props.agentLifecycle.onOpenSubagent }
                            : {})}
                          {...(props.agentLifecycle?.todos !== undefined
                            ? { todos: props.agentLifecycle.todos }
                            : {})}
                          {...(props.agentLifecycle?.goal !== undefined
                            ? { goal: props.agentLifecycle.goal }
                            : {})}
                          onExpandTick={() => scroll.restickIfAtBottom()}
                        />
                        <ModelAPIRetryIndicator retry={props.agentLifecycle?.liveModelAPIRetry} />
                        {/*
                      The startup banner is tail-anchored like the progress
                      UI above: while windowed away from the live tail (hasNewerMessages)
                      the in-memory bottom isn't the real bottom, so it stays gated --
                      otherwise a STARTING restart would paint the banner mid-history.
                    */}
                        <AgentStartupBanner
                          restartAction={props.agentLifecycle?.restartAction}
                          closeAction={props.agentLifecycle?.closeAction}
                          status={props.agentLifecycle?.agentStatus}
                          providerLabel={props.agentLifecycle?.providerLabel}
                          startupError={props.agentLifecycle?.startupError}
                          startupMessage={props.agentLifecycle?.startupMessage}
                          onOpenStartupPrompt={props.agentLifecycle?.onOpenStartupPrompt}
                          containerClass={styles.startupPanelInline}
                        />
                      </Show>
                    </div>
                  </div>
                </SelectionQuotePopover>
              </SelectionActionsProvider>
            </Show>
          </div>
          {/*
          History loading indicators: absolute OVERLAYS pinned to the top / bottom of
          the viewport, NOT in the scroll flow. In-flow they would shift the virtualized
          content by their height as fetching toggles -- a shift the layout shift can't
          see -- bouncing a scrolled reader and wedging the load. See loadingOlderIndicator.

          They follow scroll.stalledOlder() / stalledNewer(), not the raw fetching flags, so
          a fetch shows them ONLY when the view is clamped against the loaded edge waiting
          on it -- a background pre-fetch (the common case) stays silent. They show also
          while the reader waits at an edge of the list for staged rows (see
          loadingOlderShown).
        */}
          <ChatListLoadingIndicator
            when={loadingOlderShown()}
            class={styles.loadingOlderIndicator}
            label="Loading older messages…"
          />
          <ChatListLoadingIndicator
            when={loadingNewerShown()}
            class={styles.loadingNewerIndicator}
            label="Loading newer messages…"
          />
          {/*
          The first view: loaded rows exist, and none is in the list yet, because a row
          of the view is not measured. The complete view then shows in one step.
        */}
          <ChatListLoadingIndicator
            when={delayedWaits().has('first-view')}
            class={styles.loadingFirstViewIndicator}
            label="Loading messages…"
          />
          {/*
          Hide the scroll-to-bottom button while the newer-loading indicator is up: both
          float at bottom-center, so the indicator takes the slot for the brief wait and
          the button reappears once the rows arrive (or the fetch times out).
        */}
          <Show when={!loadingNewerShown() && (!scroll.atBottom() || props.pagination?.hasNewerMessages) && !(timeline.loaded() && timeline.outlineOpen() && timeline.outlineSheet())}>
            <Tooltip text="Scroll to Bottom" ariaLabel>
              <button
                type="button"
                class={`outline icon ${styles.scrollToBottomButton}`}
                onClick={() => {
                  timeline.navigator.clearOrigin()
                  scroll.scrollToBottom()
                }}
              >
                <Icon icon={ArrowDown} size="lg" />
              </button>
            </Tooltip>
          </Show>
          <Show when={timeline.loaded()}>
            <ChatOutline
              id={timeline.outlineId}
              open={timeline.outlineOpen()}
              animateExit={timeline.outlineSheet() && props.tabActive !== false}
              episodes={timeline.episodes()}
              currentSeq={timeline.navigator.currentSeq()}
              returnPoint={readPosition.returnPoint()}
              nowMs={timeline.nowMs()}
              sheet={timeline.outlineSheet()}
              labelFor={seq => props.timeline!.labelFor(seq)}
              warmLabels={timeline.warmLabels}
              warmAllPromptLabels={timeline.warmAllPromptLabels}
              onJump={(seq) => {
                noteNavigationInput()
                void timeline.navigator.jumpTo(seq)
              }}
              onClose={timeline.closeOutline}
            />
            <ChatScrollRail
              scrollEl={scrollEl()}
              prepared={timeline.prepared}
              metrics={timeline.railMetrics}
              range={{ minSeq: timeline.data()!.minSeq, maxSeq: timeline.data()!.maxSeq }}
              entries={timeline.entries()}
              returnPointSeq={readPosition.returnPoint()?.seq}
              nowMs={timeline.nowMs()}
              hidden={timeline.railOwner() !== 'rail'}
              scrollActive={railActivity.active()}
              onActivity={() => railActivity.noteInput()}
              hasMoreOlder={timeline.railHasMoreOlder()}
              hasMoreNewer={timeline.railHasMoreNewer()}
              navigator={timeline.navigator}
              scrollState={scroll.getScrollState}
              previewScrollTo={top => scroll.previewScrollTo(top)}
              onSeekInterrupt={() => scroll.takeReaderInput()}
              labelFor={seq => props.timeline!.labelFor(seq)}
              warmLabels={timeline.warmLabels}
              searchMatchSeqs={searchMatchSeqs()}
              activeSearchMatchSeq={activeSearchMatchSeq()}
            />
          </Show>
        </div>
        {/* No hidden copy renders before the rows have a width: a copy measures at the width of the rows. */}
        <Show when={rowWidth.held()}>
          {width => (
            <ChatHiddenPremeasure
              candidates={premeasureCandidates()}
              contentWidthPx={width()}
              renderBubble={(entry, readiness) => renderMessageBubble(entry, readiness, true)}
              onMeasure={premeasure.onMeasure}
            />
          )}
        </Show>
      </ChatRowProviders>
    </div>
  )
}
