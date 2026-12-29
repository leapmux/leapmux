import type { Accessor } from 'solid-js'
import type { WorkerReconnect } from './createWorkerReconnect'
import type { LocalLinkActivationSource } from './localLinkActivation'
import type { StartWorkspaceArgs } from './useWorkspaceCreation'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { ArtifactCatalogWorkerTarget, OpenArtifactTabInfo } from '~/components/artifacts/artifactCatalog'
import type { useCheckoutTabMove } from '~/components/shell/useCheckoutTabMove'
import type { WorkerLifecycleMenu } from '~/components/shell/workerLifecycle'
import type { DirectoryRevealRequest } from '~/components/tree/directoryReveal'
import type { BranchReviewRequest } from '~/components/tree/FilesSection'
import type { AddTunnelTarget } from '~/components/workers/AddTunnelDialog'
import type { SshHostActions } from '~/components/workers/sshHostActions'
import type { WorkerRenameTarget } from '~/components/workers/WorkerSectionContent'
import type { AttentionItem, AttentionQueueActions } from '~/components/workspace/attentionQueue'
import type { BranchRefActions } from '~/components/workspace/branchActions'
import type { WorkspaceDeletion } from '~/components/workspace/DeleteWorkspaceDialog'
import type { ReviewDebt, ReviewDebtActions } from '~/components/workspace/reviewDebt'
import type { WorkspaceRepositories } from '~/components/workspace/workspaceRepositories'
import type { WorkspaceStartActions } from '~/components/workspace/workspaceStartActions'
import type { PendingPlaceActions } from '~/components/workspace/WorkspaceTabTree'
import type { PendingReason } from '~/components/workspace/workspaceTabTree.model'
import type { ArtifactAddress, ArtifactGroupAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { Sidebar } from '~/generated/proto/leapmux/v1/section_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { TodoItem } from '~/models/todo'
import type { ArchivedWorkspacesStore } from '~/stores/archivedWorkspaces.store'
import type { BackgroundTaskDisplayItem, BackgroundTaskItem } from '~/stores/chatBackgroundTasks'
import type { GoalSurface } from '~/stores/chatGoal'
import type { createRepoGitStore, GitFilterTab } from '~/stores/repoGit.store'
import type { createSectionStore } from '~/stores/section.store'
import type { TabItemOps, UsageViewMode } from '~/stores/tab.types'
import type { TabView } from '~/stores/tabView'
import type { WorkspaceTitlesStore } from '~/stores/workspaceTitles.store'

/**
 * Turns an interface of optional/required properties into always-present
 * `T[K] | undefined` properties so reactive getters on `SectionDefContext`
 * (`useSidebarCore.createCtx`) satisfy `exactOptionalPropertyTypes`.
 */
export type Getterized<T> = {
  [K in keyof T]-?: T[K] | undefined
}

/**
 * Required sidebar props shared identically across `SidebarElementsOpts`,
 * `SidebarCommonProps`, and `SectionDefContext`.
 */
export interface SidebarSharedRequiredProps {
  sectionStore: ReturnType<typeof createSectionStore>
  activeWorkspaceId: string | null
  onSelectWorkspace: (id: string) => void
  /** Show the launcher without a workspace. Its first tab creates the workspace. */
  onStartWorkspace: (args?: StartWorkspaceArgs) => void
  fileTreePath: string
  onFileSelect: (path: string) => void
  gitStatusStore: ReturnType<typeof createRepoGitStore>
  /** Always provided via a reactive getter; undefined when no file tab is active. */
  activeFilePath: string | undefined
  showGoalsAndTodos: boolean
  activeTodos: TodoItem[]
  /** Absent when the active provider has no session-goal feature. */
  activeGoal: GoalSurface | undefined
  showBackgroundTasks: boolean
  activeBackgroundTasks: BackgroundTaskDisplayItem[]
  /** The worker could not answer for this root's registry. */
  activeBackgroundTasksFailed: boolean
  attentionItems: readonly AttentionItem[]
  attentionActions: AttentionQueueActions
  /** What the user still has to review, over every live workspace. */
  reviewDebt: Accessor<ReviewDebt>
  /** The repositories of the workspaces, for the groups and the filter of the sidebar. */
  workspaceRepositories: WorkspaceRepositories
  /** Whether the first entries of Needs Attention are there. */
  attentionSettled: () => boolean
  showArtifacts: boolean
  /** Whether the Usage section is visible: the `showSidebarUsageStrip` preference. */
  showUsage: boolean
  /** Whether the active tab's working dir is on disk and safe to query. */
  activeTabReady: boolean
  workers: Worker[]
  sshHosts: ManagedSshHost[]
  /** Whether the desktop shell runs its own bundled sidecar. See `~/lib/workerLocality`. */
  localSolo: boolean
  /** Reactive ID of Desktop Distributed mode's running local Worker, or empty. */
  localWorkerId: string
  workerInfoFn: (id: string) => WorkerInfo | null
  /** See `WorkspaceTabTreeProps.isWorkerStreamOnline`. */
  isWorkerStreamOnline: (workerId: string) => boolean
  onAddTunnel: (target: AddTunnelTarget) => void
  onDeregisterWorker: (worker: Worker) => void
  /** Open the "register a new worker" dialog from the Workers section header. */
  onRegisterWorker: () => void
  workerReconnect: WorkerReconnect
  sshHostActions: SshHostActions
}

/**
 * Optional sidebar props shared across `SidebarElementsOpts`,
 * `SidebarCommonProps`, and (getterized in) `SectionDefContext`.
 */
export interface SidebarSharedOptionalProps {
  fileRoots?: { paths: string[], choose: (path: string) => void } | undefined
  inspectingDraft?: boolean | undefined
  onFileOpenAsChild?: ((path: string, openSource?: GitFilterTab) => void) | undefined
  onOpenChildTab?: ((tabId: string) => void) | undefined
  onOpenBackgroundTask?: ((item: BackgroundTaskItem) => void) | undefined
  onSelectAttentionItem?: ((item: AttentionItem) => void) | undefined
  onDismissAttentionItem?: ((item: AttentionItem) => void) | undefined
  tabItemOps?: TabItemOps | undefined
  /** Branch-menu callbacks, unbound. Each branch row binds them to its own ref. */
  branchActions?: BranchRefActions | undefined
  /** Open a new agent / terminal at one of a workspace's checkouts or folders. */
  workspaceStartActions?: WorkspaceStartActions | undefined
  reviewDebtActions?: ReviewDebtActions | undefined
  /** A request to show the **Branch** tab of Files and give its list the focus. */
  branchReview?: BranchReviewRequest | undefined
  onBranchReviewHandled?: ((request: BranchReviewRequest) => void) | undefined
  /** Imperative request to expand, focus, and cue a directory in the Files tree. */
  directoryReveal?: DirectoryRevealRequest | undefined
  /** Called once DirectoryTree handles or cancels a directory reveal request. */
  onDirectoryRevealHandled?: ((nonce: number) => void) | undefined
  /** Activate a local link clicked inside sidebar Markdown (Goals & To-dos). */
  onActivateLocalLink?: ((rawHref: string, source: LocalLinkActivationSource) => void) | undefined
  // Artifacts section
  artifactWorkers?: readonly ArtifactCatalogWorkerTarget[] | undefined
  openArtifacts?: ReadonlyMap<string, OpenArtifactTabInfo> | undefined
  activeArtifactTarget?: { workerId: string, artifactId: string, kind?: 'artifact' | 'group' | undefined } | undefined
  workspaceArchived?: boolean | undefined
  onOpenArtifact?: ((workerId: string, address: ArtifactAddress, title?: string) => void) | undefined
  onOpenArtifactAsChild?: ((workerId: string, address: ArtifactAddress, title?: string) => void) | undefined
  onOpenArtifactGroup?: ((workerId: string, address: ArtifactGroupAddress, title?: string) => void) | undefined
  onOpenArtifactGroupAsChild?: ((workerId: string, address: ArtifactGroupAddress, title?: string) => void) | undefined
  onOpenArtifactsLibrary?: ((workerId: string, workingDir: string) => void) | undefined
  onRevealArtifactOrigin?: ((workerId: string, agentId: string, messageSeq: bigint, messageId: string, signal?: AbortSignal) => void | Promise<boolean>) | undefined
  /** Cached display-name lookup for Workers before full `WorkerInfo` hydrates. */
  workerNameFn?: ((id: string) => string) | undefined
  workerLifecycle?: WorkerLifecycleMenu | undefined
  onRestartHermesGateway?: ((workerId: string) => void) | undefined
  /** Rename a Worker or SSH host inline from the Workers sidebar section. */
  onRenameWorker?: ((target: WorkerRenameTarget) => Promise<void>) | undefined
  /** Open the Customize Worker appearance dialog for a Worker. */
  onEditWorkerAppearance?: ((workerId: string) => void) | undefined
  /** Open build details for a Worker and show the available recovery options. */
  onOpenVersionMismatch?: ((workerId: string) => void) | undefined
  /** Diagnostic PendingPlace reason resolver for Workspaces sidebar tabs. */
  resolvePendingReason?: ((workerId: string) => PendingReason) | undefined
  /** Inline remediation callbacks for diagnostic PendingPlace rows. */
  pendingActions?: PendingPlaceActions | undefined
  /** Open or focus the deduplicated Usage tab in the requested mode. */
  onOpenUsageTab?: ((initialMode?: UsageViewMode) => void) | undefined
}

/**
 * Section wiring props required from `AppShell` (`SidebarElementsOpts`),
 * optional on `SidebarCommonProps` for standalone tests, and getterized in
 * `SectionDefContext`.
 */
export interface SidebarSectionWiringProps {
  view: TabView
  displayedTabKey: string | null
  onTabClick: (type: number, id: string) => void
  /** Tile ids in top-left-first traversal order for `workspaceId`. */
  getTileOrderForWorkspace: (workspaceId: string) => readonly string[]
  onFileOpen: (path: string, openSource?: GitFilterTab) => void
  hasActiveFileTab: boolean
  /** Signal bumped on agent turn-end; drives directory tree refresh. */
  turnEndTrigger: number
}

/**
 * Reactive tab-context & archive-derived props synthesized by
 * `buildCommonSidebarProps` and shared by `SidebarCommonProps` and
 * `SectionDefContext`.
 */
export interface SidebarDerivedTabContextProps {
  workerId: string
  workingDir: string
  gitToplevel: string
  homeDir: string
  allowFileMention: boolean
  onOpenTerminal: ((dirPath: string) => void) | undefined
}

/** Workspace list & lifecycle props shared by `SidebarElementsOpts` and `SidebarCommonProps`. */
export interface SidebarWorkspaceListProps {
  workspaces: readonly Workspace[]
  /** Loads the archived workspaces, which the Hub does not push. */
  archive: ArchivedWorkspacesStore
  /** The titles of the workspaces, which only the Workers keep. */
  workspaceTitles: WorkspaceTitlesStore
  loadSections: () => Promise<void>
  onRefreshWorkspaces: () => void | Promise<void>
  onDeleteWorkspace: (deletedId: string) => void
  onPostArchiveWorkspace?: (workspaceId: string) => void
  onPendingWorkspaceMove?: (clientSeq: bigint, workspaceId: string, sectionId: string, position: string) => void
  onDropPendingWorkspaceMove?: (clientSeq: bigint) => void
  /** Move the tabs of a checkout to a new workspace. See `useCheckoutTabMove`. */
  moveCheckout?: ReturnType<typeof useCheckoutTabMove>['moveCheckout'] | undefined
  isSyncConnected?: () => boolean
  /** Register/unregister each sidebar's section-expand function with AppShell. */
  onExpandSectionRef?: ((side: Sidebar, fn: (sectionId: string) => void) => (() => void) | void) | undefined
}

/** Workspace confirmation callbacks required from `AppShell` and optional on `SidebarCommonProps`. */
export interface SidebarWorkspaceConfirmProps {
  onConfirmDelete: (workspaceId: string) => Promise<WorkspaceDeletion | undefined>
  onConfirmArchive: (workspaceId: string) => Promise<boolean>
  onConfirmEmptyArchive: (count: number) => Promise<boolean>
  onConfirmArchiveCheckout: () => Promise<boolean>
}
