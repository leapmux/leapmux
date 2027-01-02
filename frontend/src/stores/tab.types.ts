import type { AgentActivityState, AgentStartupPrompt, AgentStatus, AvailableOptionGroup, PermissionPreset, QueuedInputDispatch } from '~/generated/proto/leapmux/v1/agent_pb'
import type { ArtifactAddress, ArtifactGroupAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import type { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import type { TabAttentionKind as ProtoTabAttentionKind } from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { TabStatusView } from '~/lib/tabStatus'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ComputerSessionMode } from '~/generated/proto/leapmux/v1/computer_pb'

/**
 * Module note: tab types live here so the store, op emitters, helpers,
 * and consumers can all import them without pulling in the store
 * factory (which transitively imports SolidJS reactivity primitives).
 * Importing only the types keeps the bundle dependency graph shallow.
 */

/**
 * The display state of a terminal whose worker channel the client lost. Only
 * the client can observe it, so it is no TerminalStatus value.
 *
 * `terminalDisplayStatus` in `~/stores/tab.helpers` derives it on each read, and
 * no tab or metadata row stores it.
 */
export const TERMINAL_DISCONNECTED = 'disconnected' as const

/** A terminal status as a tab shows it: the worker's status, or the client's own disconnected state. */
export type TerminalDisplayStatus = TerminalStatus | typeof TERMINAL_DISCONNECTED

export type FileDisplayMode = 'render' | 'source' | 'split'
export type FileViewMode = 'working' | 'head' | 'staged' | 'merge-base' | 'unified-diff' | 'split-diff'
export type FileDiffBase = 'head-vs-working' | 'head-vs-staged' | 'merge-base-vs-working' | 'merge-base-vs-head'
export type FileOpenSource = 'all' | 'branch' | 'changed' | 'staged' | 'unstaged'

const FILE_DISPLAY_MODES: Record<FileDisplayMode, true> = {
  render: true,
  source: true,
  split: true,
}

const FILE_VIEW_MODES: Record<FileViewMode, true> = {
  'working': true,
  'head': true,
  'staged': true,
  'merge-base': true,
  'unified-diff': true,
  'split-diff': true,
}

const FILE_DIFF_BASES: Record<FileDiffBase, true> = {
  'head-vs-working': true,
  'head-vs-staged': true,
  'merge-base-vs-working': true,
  'merge-base-vs-head': true,
}

const FILE_OPEN_SOURCES: Record<FileOpenSource, true> = {
  all: true,
  branch: true,
  changed: true,
  staged: true,
  unstaged: true,
}

export function isFileDisplayMode(value: unknown): value is FileDisplayMode {
  return typeof value === 'string' && Object.hasOwn(FILE_DISPLAY_MODES, value)
}

export function isFileViewMode(value: unknown): value is FileViewMode {
  return typeof value === 'string' && Object.hasOwn(FILE_VIEW_MODES, value)
}

export function isFileDiffBase(value: unknown): value is FileDiffBase {
  return typeof value === 'string' && Object.hasOwn(FILE_DIFF_BASES, value)
}

export function isFileOpenSource(value: unknown): value is FileOpenSource {
  return typeof value === 'string' && Object.hasOwn(FILE_OPEN_SOURCES, value)
}

/** Whether `value` is a known non-UNSPECIFIED `AgentProvider` enum integer. */
export function isValidAgentProvider(value: unknown): value is AgentProvider {
  return typeof value === 'number'
    && Number.isInteger(value)
    && value !== AgentProvider.UNSPECIFIED
    && typeof AgentProvider[value] === 'string'
}

/** A session mode that a Computer tab can open with. */
export type ComputerSessionModeChoice = Exclude<ComputerSessionMode, ComputerSessionMode.UNSPECIFIED>

export function isComputerSessionModeChoice(value: unknown): value is ComputerSessionModeChoice {
  return value === ComputerSessionMode.PHYSICAL || value === ComputerSessionMode.VIRTUAL
}

export type TabAttentionKind = 'input' | 'error' | 'exit' | 'completed' | 'activity'

export interface TabAttentionEvent {
  kind: TabAttentionKind
  at: number
  exitCode?: number | undefined
}

/**
 * Optional fields across these interfaces are `T | undefined` (the proto
 * convention): a tab row is ASSEMBLED from a metadata record whose absent
 * fields read as undefined and whose keys are all written present -- see
 * `assemble` in tabView.ts and its `Complete<T>` -- so explicit undefined is
 * a legitimate stored value, distinct from nothing.
 */

/**
 * Fields every tab carries regardless of kind. The
 * variant of each kind extends BaseTab with its own kind-specific fields and
 * narrows `type` to a literal so consumers can `switch (tab.type)` or use the
 * guards below, such as `isAgentTab`.
 */
export interface BaseTab {
  id: string
  /**
   * Owning workspace. The projection resolves it from `tileId` and does not read
   * the `workspace_id` of the `LayoutTabRecord`. Present on every assembled tab,
   * which is what lets a caller act on a tab without first asking which workspace
   * it is in.
   */
  workspaceId: string
  title?: string | undefined
  /**
   * Last-known display label restored from IndexedDB (`KEY_TAB_TITLES`) before
   * the hosting Worker hydrates live metadata. Used only as a pre-hydration
   * fallback so live `title`, `ptyTitle`, `filePath`, and `browserTitle` always
   * take precedence.
   */
  cachedTitle?: string | undefined
  hasNotification?: boolean | undefined
  attentionEvent?: TabAttentionEvent | undefined
  /** Worker-authoritative cross-device attention sequence (`TabAttentionState`). */
  attentionSeq?: bigint | undefined
  /** Worker-authoritative acknowledged attention sequence (`TabAttentionState`). */
  ackSeq?: bigint | undefined
  /** Worker-authoritative attention kind (`TabAttentionState`). */
  attentionKind?: ProtoTabAttentionKind | undefined
  /** Optional process exit code carried by `TabAttentionState`. */
  attentionExitCode?: number | undefined
  /** Epoch milliseconds when the latest `TabAttentionState` occurred. */
  attentionOccurredAtMs?: bigint | undefined
  /** Epoch milliseconds until which the user or an agent hides the entry that needs attention. */
  attentionSnoozedUntilMs?: bigint | undefined
  /** An agent asked for this snooze, and not the user. */
  attentionSnoozedByAgent?: boolean | undefined
  position?: string | undefined
  pinned?: boolean | undefined
  createdRev?: bigint | undefined
  tileId?: string | undefined
  workerId?: string | undefined
  parentTabId?: string | undefined
  nativeRootAgentId?: string | undefined
  /** Per-tab notification policy (`NORMAL`, `DELEGATED`, `MUTED`). */
  attentionMode?: TabAttentionMode | undefined
  workingDir?: string | undefined
  createdAt?: string | undefined
  /**
   * Absolute working-tree root of the tab's enclosing git repository
   * (from `git rev-parse --show-toplevel`). Used to group origin-less
   * repos ("local" repos) in the sidebar tree; the same toplevel means the
   * same repo, different toplevels mean different repos.
   */
  gitToplevel?: string | undefined
  /**
   * The status that a process reported for this tab through
   * `leapmux tab status set`, which the tab shows beside its title.
   * `tabView` joins it from the tab status store; see `createTabStatusStore`.
   */
  tabStatus?: TabStatusView | undefined
}

/**
 * AGENT tab. Populated on hydration (`protoToAgentTabFields`) and refreshed by
 * each AgentStateLevel from the Worker (`agentStateLevelMetadata`), so the tab is
 * the single source of truth for every per-agent reader.
 */
export interface AgentTab extends BaseTab {
  replacesAgentId?: string | undefined
  replacedByAgentId?: string | undefined
  attemptNumber?: number | undefined
  supportsSideQuestion?: boolean | undefined
  failedTurnSeq?: bigint | undefined
  failedTurnSummary?: string | undefined
  todoInProgress?: number | undefined
  todoCurrent?: string | undefined
  /** The scratch folder that the agent started in. */
  scratchId?: string | undefined
  automationRunStartedAt?: string | undefined
  additionalDirs?: string[] | undefined
  type: TabType.AGENT
  agentProvider?: AgentProvider | undefined
  agentStatus?: AgentStatus | undefined
  /** Worker-published live activity level joined from `AgentActivityStore`, when known. */
  agentActivityState?: AgentActivityState | undefined
  agentSessionId?: string | undefined
  resumeHandle?: string | undefined
  // Current (optimistically-updated) selections, keyed by option-group id. Every
  // axis -- model, effort, permission mode, and provider-specific options alike --
  // lives here; there are no special-cased per-axis fields.
  optionValues?: Record<string, string> | undefined
  // Full option-group catalog (model/effort/permission/provider axes) reported by the agent.
  optionGroups?: AvailableOptionGroup[] | undefined
  /**
   * The standard permission presets of the agent's provider, as the Worker
   * publishes them with the agent (`AgentInfo.permissionPresets`).
   */
  permissionPresets?: PermissionPreset[] | undefined
  /**
   * Error string carried while AgentStatus.STARTUP_FAILED so the chat
   * startup banner can render the agent's failure reason.
   */
  startupError?: string | undefined
  /** Phase label carried while AgentStatus.STARTING (e.g. "Starting Claude…"). */
  startupMessage?: string | undefined
  /** Pending one-time startup confirmation prompt while AgentStatus.STARTING (`null` clears). */
  startupPrompt?: AgentStartupPrompt | null | undefined
  /**
   * Subagent linkage. parentAgentId is set only for virtual child agents
   * (subagent transcripts fed by the parent provider's process). A child tab
   * never owns a process; close is tab-only and the registry resolves through
   * the root.
   */
  parentAgentId?: string | undefined
  /** Whether this agent accepts a message sent directly to it (composer gate). */
  acceptsMessages?: boolean | undefined
  /** Whether this agent's turn can be interrupted from its own tab (the worker's AgentInfo.accepts_interrupt). */
  acceptsInterrupt?: boolean | undefined
  /** Whether the source provider can fork the agent's conversation history. */
  supportsFork?: boolean | undefined
  supportsAgentRestart?: boolean | undefined
  /** The role of the agent. Empty without one. */
  roleId?: string | undefined
  /** The agent started without the entries and the instructions of its workspace. */
  withoutWorkspaceMemory?: boolean | undefined
  /** Nobody hears that a turn or the program of this agent ends (`AgentInfo.quiet_turn_end`). */
  quietTurnEnd?: boolean | undefined
  /**
   * How a queued input reaches the agent while its turn runs: Steer, Preempt,
   * or neither. The worker computes it from the live provider, and the client
   * reads UNSPECIFIED as NONE.
   */
  queuedInputDispatch?: QueuedInputDispatch | undefined
  /**
   * The ROOT owner agent id (top of the parentAgentId chain). Equals the tab's
   * own id for a root. Set on hydration from AgentInfo.root_agent_id; the
   * background-task registry and the root's NOTIFY events key off it.
   */
  rootAgentId?: string | undefined
  /** Synced cross-device read cursor sequence from Worker AgentStateLevel. */
  readSeq?: bigint | undefined
  /** Synced cross-device read timestamp (epoch ms) from Worker AgentStateLevel. */
  readAtMs?: bigint | undefined
}

/** TERMINAL tab. Worker-driven PTY + screen snapshot. */
export interface TerminalTab extends BaseTab {
  type: TabType.TERMINAL
  /** The status that the worker reported. A surface shows `terminalDisplayStatus`. */
  status?: TerminalStatus | undefined
  /** The scratch folder that the terminal started in. */
  scratchId?: string | undefined
  automationRunStartedAt?: string | undefined
  /** Working directory the shell was originally spawned in. */
  shellStartDir?: string | undefined
  /** Resolved shell binary path running in this terminal (for example, `/bin/zsh`). */
  shell?: string | undefined
  /** Last-known screen snapshot for fast visual restore. */
  screen?: Uint8Array | undefined
  // `lastOffset` is deliberately NOT here -- see `TerminalMeta.lastOffset`.
  cols?: number | undefined
  rows?: number | undefined
  /** Error string from TerminalStatusChange when status is STARTUP_FAILED. */
  startupError?: string | undefined
  /** Phase label from TerminalStatusChange.startup_message while status is STARTING (e.g. "Starting zsh…"). */
  startupMessage?: string | undefined
  /**
   * True once the terminal has emitted any non-whitespace output to the
   * xterm buffer. Drives the "Starting terminal…" overlay — kept visible
   * over the mounted xterm until the shell has actually painted its
   * prompt (not just the moment the PTY was spawned). Preseeded true on
   * reconnect when a screen snapshot is restored.
   */
  contentReady?: boolean | undefined
  /** PTY-driven title from worker-side OSC parsing; tab strip falls back before generic label. */
  ptyTitle?: string | undefined
  progressState?: import('~/generated/proto/leapmux/v1/terminal_pb').TerminalProgress_State | undefined
  progressPercent?: number | undefined
}

/**
 * FILE tab. Path + display mode are the canonical inputs; per-file
 * git status flows through the repo-keyed {@link createRepoGitStore}.
 */
export interface FileTab extends BaseTab {
  type: TabType.FILE
  filePath?: string | undefined
  displayMode?: string | undefined
  fileViewMode?: FileViewMode | undefined
  fileDiffBase?: FileDiffBase | undefined
  fileOpenSource?: FileOpenSource | undefined
  /** The base branch when the tab opened. The choice of the checkout wins over it. */
  fileBaseRef?: string | undefined
  initialFileViewMode?: FileViewMode | undefined
  initialFileDiffBase?: FileDiffBase | undefined
}

/**
 * An IMAGE tab displays one tool image or Mermaid diagram from a chat message.
 *
 * A REFERENCE, not the bytes: `(agentId, seq, imageIndex)` addresses the image
 * and the client resolves it from the chat store, or with one
 * `GetAgentMessages` lookup. Copying
 * a screenshot into tab state would put it in a layer that is swept, mirrored
 * and persisted for reasons that have nothing to do with images.
 */
export interface ImageTab extends BaseTab {
  type: TabType.IMAGE
  imageAgentId?: string | undefined
  imageSeq?: bigint | undefined
  imageIndex?: number | undefined
}

export type ArtifactViewMode = 'preview' | 'data' | 'source' | 'compare'

const ARTIFACT_VIEW_MODES: Record<ArtifactViewMode, true> = {
  preview: true,
  data: true,
  source: true,
  compare: true,
}

export function isArtifactViewMode(value: unknown): value is ArtifactViewMode {
  return typeof value === 'string' && Object.hasOwn(ARTIFACT_VIEW_MODES, value)
}

export interface ArtifactTab extends BaseTab {
  type: TabType.ARTIFACT
  artifactAddress?: ArtifactAddress | undefined
  artifactOriginAgentId?: string | undefined
  artifactRevisionOrdinal?: bigint | undefined
  artifactViewMode?: ArtifactViewMode | undefined
}

export interface ArtifactGroupTab extends BaseTab {
  type: TabType.ARTIFACT_GROUP
  artifactGroupAddress?: ArtifactGroupAddress | undefined
  artifactOriginAgentId?: string | undefined
}

/** Whether `tab` is an ordinary live tab that may own child tabs (AGENT or TERMINAL only). */
export function canParentTab(tab: Tab): boolean {
  return tab.parentTabId !== undefined && (tab.type === TabType.AGENT || tab.type === TabType.TERMINAL)
}

export interface ArtifactsTab extends BaseTab {
  type: TabType.ARTIFACTS
}

export type UsageViewMode = 'overview' | 'limits' | 'sessions'

export interface UsageTab extends BaseTab {
  type: TabType.USAGE
}

/** The list of the saved side chats of every online Worker. */
export interface SideChatsTab extends BaseTab {
  type: TabType.SIDE_CHATS
}

export type UtilityTab = BaseTab & (
  | { type: TabType.MEMORY | TabType.OVERVIEW | TabType.SEARCH }
  | { type: TabType.AUTOMATION, automationId?: string | undefined }
  | { type: TabType.PREVIOUS_ATTEMPT, attemptAgentId?: string | undefined }
)

export function isUtilityTabType(type: TabType): type is UtilityTab['type'] {
  return type === TabType.MEMORY || type === TabType.OVERVIEW || type === TabType.SEARCH
    || type === TabType.AUTOMATION || type === TabType.PREVIOUS_ATTEMPT
}

/** The host of these views stores the tab. Their content can span several Workers. */
export function isMultiWorkerTabType(type: TabType): boolean {
  return type === TabType.ARTIFACTS || type === TabType.USAGE || type === TabType.SIDE_CHATS
    || type === TabType.MEMORY || type === TabType.SEARCH || type === TabType.OVERVIEW
}

/**
 * BROWSER tab. One browser session that its Worker runs: a Chromium browser
 * context with one or more pages. The live page reaches the pane through the
 * Worker's WatchBrowser stream, never through this record.
 *
 * These fields come from `BrowserTabPayload`. The Worker publishes the
 * payload again when the page navigates or the user binds an agent.
 */
export interface BrowserTab extends BaseTab {
  type: TabType.BROWSER
  /** The URL that the tab opened, and later the last committed URL of its active page. */
  url?: string | undefined
  /** The agent or terminal tab that opened this tab; empty or absent when a user opened it. */
  ownerTabId?: string | undefined
  /** The agent that may drive this tab besides its owner; empty or absent when none is bound. */
  boundAgentId?: string | undefined
  /** The network Worker, or empty or absent for the Worker that runs the browser. */
  networkWorkerId?: string | undefined
  profileId?: string | undefined
  /** True when the tab runs in hermetic offline artifact preview mode. */
  offline?: boolean | undefined
}

/**
 * COMPUTER tab. One interactive desktop session managed by a Worker's
 * `leapmux-computer-use` companion. Live video, audio, and control state stream
 * via `WatchComputer` on `CHANNEL_CLASS_MEDIA`.
 */
export interface ComputerTab extends BaseTab {
  type: TabType.COMPUTER
  /** Physical or virtual session mode. */
  mode?: ComputerSessionMode | undefined
  /** Preferred initial display id, or empty for the primary display. */
  displayId?: string | undefined
  /** The agent or terminal tab that opened this tab; empty when a user opened it. */
  ownerTabId?: string | undefined
  /** The agent bound to this tab; empty when none is bound. */
  boundAgentId?: string | undefined
}

/**
 * Discriminated union of every tab kind. Narrow with `switch (tab.type)`
 * or the per-kind guards below.
 */
export type Tab = AgentTab | TerminalTab | FileTab | ImageTab | ArtifactTab | ArtifactGroupTab | ArtifactsTab | BrowserTab | ComputerTab | UsageTab | SideChatsTab | UtilityTab

export function isAgentTab(t: Tab): t is AgentTab {
  return t.type === TabType.AGENT
}

export function isTerminalTab(t: Tab): t is TerminalTab {
  return t.type === TabType.TERMINAL
}

/** The scratch folder that a tab started in, or an empty string. Only an agent and a terminal start in one. */
export function tabScratchId(t: Tab): string {
  return isAgentTab(t) || isTerminalTab(t)
    ? t.scratchId ?? ''
    : ''
}

export function isFileTab(t: Tab): t is FileTab {
  return t.type === TabType.FILE
}

export function isImageTab(t: Tab): t is ImageTab {
  return t.type === TabType.IMAGE
}

export function isArtifactsTab(t: Tab): t is ArtifactsTab {
  return t.type === TabType.ARTIFACTS
}

export function isBrowserTab(t: Tab): t is BrowserTab {
  return t.type === TabType.BROWSER
}

export function isComputerTab(t: Tab): t is ComputerTab {
  return t.type === TabType.COMPUTER
}

export function isUsageTab(t: Tab): t is UsageTab {
  return t.type === TabType.USAGE
}

export function isSideChatsTab(t: Tab): t is SideChatsTab {
  return t.type === TabType.SIDE_CHATS
}

/** The tab kinds that show saved artifacts. The Hub confirms their close before the Worker releases what they show. */
export type ArtifactViewerTabType = TabType.ARTIFACT | TabType.ARTIFACT_GROUP

export function isArtifactViewerTabType(type: TabType): type is ArtifactViewerTabType {
  return type === TabType.ARTIFACT || type === TabType.ARTIFACT_GROUP
}

export function isArtifactViewerTab(t: Tab): t is ArtifactTab | ArtifactGroupTab {
  return isArtifactViewerTabType(t.type)
}

/**
 * True for the tab kinds whose contents live in a worker-side `TabPayload`
 * rather than in the Hub's layout state.
 *
 * AGENT and TERMINAL metadata comes from their dedicated Worker RPCs,
 * ListAgents and ListTerminals. Ordinary creation supplies its identity in the
 * creation descriptor. The Hub must never receive a private payload in plaintext.
 * The Worker registers, replays and revokes the payload for each of these tabs.
 *
 * Two user-facing rules follow from the same property. Such a tab has no
 * server-side name to rename, because its title comes from the payload. And its
 * close stops no agent and no shell: a FILE or IMAGE close drops a viewer, and a
 * BROWSER or COMPUTER close ends a session that a user can open again -- which is
 * why `LastTabCloseDialog` reads `willStop` from this predicate.
 *
 * File closes call Worker CloseTab, which can also remove a worktree; image closes
 * release the payload without touching any worktree.
 * Artifact closes use Hub confirmation for the exact viewer before the Worker
 * releases its saved reference. The UI blocks tab closes in archived workspaces.
 */
export function isPayloadBackedTabType(type: TabType): boolean {
  return type === TabType.FILE || type === TabType.IMAGE || isArtifactViewerTabType(type) || type === TabType.BROWSER || type === TabType.COMPUTER || isMultiWorkerTabType(type) || isUtilityTabType(type)
}

export interface AgentRestartAction {
  agentId: string
  kind: 'process' | 'gateway'
  label: 'Restart Agent…' | 'Restart Hermes Gateway…'
  disabled: boolean
  run: () => void
}

/** Closes a tab from the panel that reports its failed start. */
export interface StartupCloseAction {
  /** Whether the tab closes already. */
  disabled: boolean
  run: () => void
}

export interface SidebarTabRevealRequest {
  expectedWorktreeBranch?: string | undefined
  workspaceId: string
  tabKey: string
  revision: number
}

/** A group of repository roles shown below the user's roles in the tab Role submenu. */
export interface TabRoleMenuGroup {
  label: string
  roles: readonly { id: string, name: string }[]
}

/** The submenu **Role** of an agent tab. */
export interface TabRoleMenu {
  /** The role of the agent. Empty without one. */
  value: string
  roles: readonly { id: string, name: string }[]
  /** Stable key for the tab's machine and folder so the submenu resets loaded repository roles if they change. */
  folderKey?: string | undefined
  /** Loads repository roles from `.leapmux/conf/roles.yaml` of the tab's folder when the Role submenu opens. */
  loadRepositoryGroup?: ((signal: AbortSignal) => Promise<TabRoleMenuGroup | undefined>) | undefined
  onSelect: (roleId: string) => void
  onManage: (repositoryGroup?: TabRoleMenuGroup) => void
}
export interface TabDestination {
  workspaceTitle?: string | undefined
  tileId: string
  label: string
  detail: string
  move: () => void
}

export interface TabItemOps {
  destinations?: (tab: Tab) => readonly TabDestination[]
  onFailover?: (tab: AgentTab) => void
  restartAction?: (tab: AgentTab) => AgentRestartAction | undefined
  /** Undefined while there is no role to give. */
  roleMenu?: (tab: AgentTab) => TabRoleMenu | undefined
  onClose?: (tab: Tab) => void
  onCloseTabs?: (tabs: readonly Tab[]) => void
  onTogglePin?: (tab: Tab) => void
  onRename?: (tab: Tab, title: string) => void
  /**
   * Register a tab-rename editing accessor with the shell so automatic
   * composer and terminal focus yields while a sidebar rename input is open.
   */
  registerEditing?: (isEditing: () => boolean) => () => void
  /**
   * Whether the sidebar tab tree is inside an open mobile drawer that dismisses
   * on tab selection. Drives single-tap deferral and cancels pending taps or
   * active renames when the drawer closes.
   */
  mobileDrawerOpen?: boolean
  onChooseParent?: (tab: Tab) => void
  onDetach?: (tab: Tab) => void
  onSetAttentionMode?: (tab: Tab, mode: TabAttentionMode) => void
  onNewWithSameSettings?: (tab: AgentTab | TerminalTab) => void
  onOpenChild?: (tab: Tab) => void
  onFork?: (tab: Tab) => void
  onReopenClosedTab?: (workspaceId: string) => void
  canReopenClosedTab?: (workspaceId: string) => boolean
  onRevealSource?: (tab: Tab) => void
  onLocateTab?: (tab?: Tab) => void
  sidebarFocusRequest?: { workspaceId: string, tabKey: string | null, placeKey?: string, focus: boolean, rename?: boolean | undefined } | undefined
  onSidebarRevealHandled?: () => void
  sidebarTabReveal?: SidebarTabRevealRequest | undefined
  onSidebarTabRevealHandled?: (revision: number) => void
  closingKeys?: Set<string>
}
