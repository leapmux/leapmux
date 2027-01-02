import type { Component } from 'solid-js'
import type { AppShellDialogStates, ChangeBranchState, CommandPaletteState, ConfirmPayload, DeleteAutomationPayload, DeleteBranchState, DeleteWorkspacePayload, EmptyArchiveConfirmPayload, KeyPinConfirmState, NewTabTarget, OpenChildArtifactState, OpenChildFileState, PromptReviewState, WorkspaceConfirmPayload } from './AppShellDialogs'
import type { ArchivedPreviewState } from './ArchivedPreviewDialog'
import type { PaletteSkill, PaletteSkillTarget } from './commandPalette'
import type { LaunchLocation } from './launchContext'
import type { NavigationControlsProps } from './NavigationControls'
import type { OverviewSelection } from './OverviewOverlay'
import type { SidebarElementsOpts } from './SidebarElements'
import type { TabContext } from './tabContext'
import type { ClosedTabReopener } from './useClosedTabReopen'
import type { NavigationHistoryController } from './useNavigationHistory'
import type { TabSelectOptions } from './useTabOperations'
import type { AnyArtifactLink } from '~/components/artifacts/artifactLinks'
import type { SystemBrowserTarget } from '~/components/browser/openInSystemBrowser'
import type { EditorFocusRequest } from '~/components/chat/markdownEditor/MarkdownEditor'
import type { SelectionDestination, SelectionSource } from '~/components/common/selectionDestination'
import type { ReviewJump, ReviewJumpTarget } from '~/components/review/reviewJump'
import type { SetGoalState } from '~/components/shell/AppShellDialogs'
import type { SideChatHost } from '~/components/sidechat/sideChatHost'
import type { DirectoryRevealRequest } from '~/components/tree/directoryReveal'
import type { BranchReviewRequest } from '~/components/tree/FilesSection'
import type { AttentionItem, AttentionQueueActions, TabAttentionItem } from '~/components/workspace/attentionQueue'
import type { BranchRefActions } from '~/components/workspace/branchActions'
import type { AutomationDeletionResult, WorkspaceDeletion } from '~/components/workspace/DeleteWorkspaceDialog'
import type { ReviewDebtActions, WorkspaceReviewDebt } from '~/components/workspace/reviewDebt'
import type { WorkspaceStartActions, WorkspaceStartAt } from '~/components/workspace/workspaceStartActions'
import type { WorkspaceTabOrder } from '~/components/workspace/workspaceTabOrder'
import type { BranchRef, PendingReason } from '~/components/workspace/workspaceTabTree.model'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { ArtifactAddress, ArtifactGroupAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { UserSyncBootstrap, UserSyncDelta } from '~/generated/proto/leapmux/v1/user_sync_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { LinkConfirmState, UntrustedLinkTrustAction } from '~/hooks/createLinkConfirm'
import type { ChangeBranchMode } from '~/hooks/useGitModeState'
import type { CatalogFallbackReceipt } from '~/hooks/useWorkspaceConnection'
import type { AgentSettingsSnapshot } from '~/lib/completion/agentSettings'
import type { CompletionMentionEntity } from '~/lib/completion/sources/mentionSource'
import type { FileAnchored } from '~/lib/draftCommentFileAnchor'
import type { LayoutState } from '~/lib/layout'
import type { LayoutBaseline } from '~/lib/layout/layoutSync'
import type { UntrustedLinkHandler } from '~/lib/untrustedLinks'
import type { WorkerTrustScope } from '~/lib/workerTrustScope'
import type { FatalCloseInfo } from '~/lib/wsCloseCodes'
import type { GoalAction, GoalSurface } from '~/stores/chatGoal'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import type { DraftCommentsStore, WorkspaceDraftComment } from '~/stores/draftComments.store'
import type { AgentTab, ArtifactViewMode, FileOpenSource, Tab, TabItemOps, TerminalTab, UsageViewMode } from '~/stores/tab.types'
import type { TabView } from '~/stores/tabView'
import type { UsageWorkerTarget } from '~/stores/usage.store'
import { useLocation, useNavigate, useSearchParams } from '@solidjs/router'
import { batch, createComputed, createEffect, createMemo, createRoot, createSignal, on, onCleanup, onMount, Show, untrack } from 'solid-js'
import { createStore, reconcile } from 'solid-js/store'
import { workspaceClient } from '~/api/clients'
import { isTunnelAvailable, localWorkerId } from '~/api/platformBridge'
import { workspaceBootstrapTimeoutMs } from '~/api/transport'
import { channelManager, watchSideChat, workerAgent, workerArtifact, workerFile, workerPrivate } from '~/api/workerRpc'
import { createOpenArtifactTabsIndex, createWorkspaceArtifactsPresence, createWorkspaceArtifactWorkers, libraryArtifactAddress } from '~/components/artifacts/artifactCatalog'
import { artifactGroupLinkAddress, artifactLinkAddress, clearArtifactContinuation, isArtifactGroupLink, isArtifactLinkHash, parseAnyArtifactLinkHash, takeArtifactContinuation } from '~/components/artifacts/artifactLinks'
import { createOriginalArtifactViewers } from '~/components/artifacts/originalArtifactViewers'
import { snoozeEntry } from '~/components/automation/automationActions'
import { isDirPinned } from '~/components/automation/AutomationRunRow'
import { closeAutomationDialog, closeAutomationForm, editAutomation, newAutomation, openAutomationDialog, provideAutomationShell, provideAutomationTabOpener, refOf } from '~/components/automation/automationShell'
import { automationState } from '~/components/automation/automationState'
import { openInSystemBrowser } from '~/components/browser/openInSystemBrowser'
import { createAgentComposerActionStateStore } from '~/components/chat/agentComposerActionState'
import { getAttachments, hasPendingAttachmentReads } from '~/components/chat/attachments'
import { permissionDecision } from '~/components/chat/controls/controlDecision'
import { controlAcceptsComposerText, savedControlCurrentPage } from '~/components/chat/controls/controlResponseState'
import { countFailoverPendingInputs, FailoverAgentDialog } from '~/components/chat/FailoverAgentDialog'
import { provideMentionActivation } from '~/components/chat/markdownMentionChips'
import { AttemptTabOpener, PreviousAttemptDialog } from '~/components/chat/PreviousAttemptDialog'
import { permissionPresetController, permissionPresetsFromProto } from '~/components/chat/providerSettings'
import { createLandmarkLabelCache } from '~/components/chat/timeline/landmarkLabels'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { BootSplash } from '~/components/common/BootSplash'
import { ContextSelectionComposer } from '~/components/common/ContextSelectionActions'
import { DesktopResetRecovery } from '~/components/common/DesktopResetRecovery'
import { Dialog } from '~/components/common/Dialog'
import { dismissNotificationToast, showInfoToast, showNotificationToast, showStickyWarnToast, showWarnToast, showWarnToastWithLoggedCause } from '~/components/common/Toast'
import { UntrustedLinkConfirmProvider } from '~/components/common/untrustedLinkConfirm'
import { createMemoryNames } from '~/components/memory/memoryNames'
import { createMemoryNotices, snoozeMemoryNotice } from '~/components/memory/memoryNotices'
import { answerQuestion, createMemoryQuestions } from '~/components/memory/memoryQuestions'
import { checkoutOf, repositoriesOf } from '~/components/memory/memoryRepositories'
import { memoryShell, openMemory, openNoticeReview, openQuestion, provideMemoryShell, provideMemoryTabOpener } from '~/components/memory/memoryShell'
import { isRoleGone, roleDisplayName, roleMenuOf } from '~/components/memory/roleMenu'
import { createWorkspaceMemory } from '~/components/memory/workspaceMemory'
import { DraftCommentsDrawer } from '~/components/review/DraftCommentsDrawer'
import { FloatingCommentOverlay } from '~/components/review/FloatingCommentOverlay'
import { FloatingCommentOverlayContext } from '~/components/review/floatingCommentOverlayContext'
import { DockedSearchPanel } from '~/components/search/DockedSearchPanel'
import { GlobalSearchDialog } from '~/components/search/GlobalSearchDialog'
import { DevtoolsInvitation } from '~/components/shell/DevtoolsInvitation'
import { isWorkspaceMutatable } from '~/components/shell/sectionUtils'
import { openBtwSideChat } from '~/components/sidechat/btwSideChat'
import { reportSideChatsChanged } from '~/components/sidechat/sideChatCatalog'
import { SideChatFloatingLayer } from '~/components/sidechat/SideChatFloatingLayer'
import { SideChatHostContext } from '~/components/sidechat/sideChatHost'
import { TerminalKeyBar } from '~/components/terminal/TerminalKeyBar'
import { focusedTerminalId, focusTerminalInstance, setTerminalScreenSink, writeToFocusedTerminal } from '~/components/terminal/TerminalView'
import { ApproveWorkerDialog } from '~/components/workers/ApproveWorkerDialog'
import { createTabTunnelActions } from '~/components/workers/tabTunnelActions'
import { WorkerLifecycleDialog } from '~/components/workers/WorkerLifecycleDialog'
import { buildAttentionQueue, isTabSnoozed, questionSnoozedUntil } from '~/components/workspace/attentionQueue'
import { createAttentionSettled } from '~/components/workspace/attentionSettled'
import { automationDeadlines } from '~/components/workspace/automationAttention'
import { openAutomationEntry } from '~/components/workspace/AutomationAttentionActions'
import { checkoutKeyOfFolder, tabGitToplevelForKey } from '~/components/workspace/branchKeys'
import { isWorkspaceExpanded, setWorkspacesExpanded } from '~/components/workspace/expandedWorkspaces'
import { takesPermissionPreset } from '~/components/workspace/permissionAnswers'
import { reviewDebt } from '~/components/workspace/reviewDebt'
import { reviewScratchFolders } from '~/components/workspace/scratchFolders'
import { createSnoozeClock } from '~/components/workspace/snoozeClock'
import { sectionFilterQuery, setSectionFilterQuery } from '~/components/workspace/workspaceListState'
import { createWorkspaceRepositories } from '~/components/workspace/workspaceRepositories'
import { createWorkspaceTabOrder } from '~/components/workspace/workspaceTabOrder'
import { evictWorkspaceTreeCollapse } from '~/components/workspace/workspaceTabTreeCollapse'
import { useAuth } from '~/context/AuthContext'
import { CommandTerminalContext } from '~/context/CommandTerminalContext'
import { usePreferences } from '~/context/PreferencesContext'
import { TabTunnelProvider } from '~/context/TabTunnelContext'
import { TunnelProvider } from '~/context/TunnelContext'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { useWorkspace } from '~/context/WorkspaceContext'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { SectionType, Sidebar } from '~/generated/proto/leapmux/v1/section_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { AgentSettleCause } from '~/generated/proto/leapmux/v1/watch_pb'
import { WorkerLifecycleAction } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { createDialogState } from '~/hooks/createDialogState'
import { createLinkConfirm } from '~/hooks/createLinkConfirm'
import { createLoadingSignal } from '~/hooks/createLoadingSignal'
import { createLocalWorkerController } from '~/hooks/createLocalWorkerController'
import { handleTerminalBell, handleTerminalNotification } from '~/hooks/terminalEvents'
import { AvailableProvidersContext, createAvailableProvidersStore } from '~/hooks/useAvailableProviders'
import { useChatAutoFocus } from '~/hooks/useChatAutoFocus'
import { useHistoryEscapeGuard } from '~/hooks/useHistoryEscapeGuard'
import { useHistoryMouseButtons } from '~/hooks/useHistoryMouseButtons'
import { useIsMobileLayout } from '~/hooks/useIsMobileLayout'
import { useDesktopCapabilities } from '~/hooks/useLocalSolo'
import { useShortcuts } from '~/hooks/useShortcuts'
import { useVisualViewportInset } from '~/hooks/useVisualViewportInset'
import { useWorkspaceConnection } from '~/hooks/useWorkspaceConnection'
import { createVisibleTileSelection, isTabOnScreen, resolveDisplayedTileItem } from '~/hooks/watchPlan'
import { fileModesOf, writtenView } from '~/lib/anchorPlacement'
import { scheduleDeferredFrame } from '~/lib/animationFrame'
import { assertNever } from '~/lib/assertNever'
import { effectiveTabAttentionMode, isTabAttentionSuppressed } from '~/lib/attentionPolicy'
import { BOOT_PHASE_READY, BOOT_SPLASH_ENTER_MS, setBootPhase, setBootShell } from '~/lib/bootSplashTheme'
import { onStorageAccountChange, storageAccountId } from '~/lib/browserStorage'
import { createBrowserTabIdentity } from '~/lib/browserTabIdentity'
import { createCheckoutDiscovery } from '~/lib/checkoutDiscovery'
import { provideCompletionMentions } from '~/lib/completion/sources/mentionSource'
import { invalidateAgentCommandsCache, loadAgentCommands, peekCachedAgentCommands } from '~/lib/completion/sources/skillSource'
import { hasWorkspaceDesktopChrome } from '~/lib/desktopChrome'
import { attachDismissSoftKeyboardOnTap } from '~/lib/dismissSoftKeyboardOnTap'
import { extractFileAnchor, resolveFileAnchorJump } from '~/lib/draftCommentFileAnchor'
import { fatalCloseMessage } from '~/lib/fatalCloseMessage'
import { hubOrigin } from '~/lib/hubSite'
import { randomUUID } from '~/lib/idGenerator'
import { createImperativeRef } from '~/lib/imperativeRef'
import { readWorkerKeyPin } from '~/lib/keyPinStore'
import { canNotifyOnTabCompletion, canParentTab, getLayoutBridge, ordinaryTabRecord, tabParentEligibility, tabWorkspaces } from '~/lib/layout'
import { createLogger } from '~/lib/logger'
import { isTabMentionKind, tabMentionKind } from '~/lib/mentions/mentionUri'
import { touchMruProvider } from '~/lib/mruAgentProviders'
import { setDashboardTitle, setPendingWorkspaceTitle, setWorkspaceTitle } from '~/lib/pageTitle'
import { flavorFromOs, relativeUnder } from '~/lib/paths'
import { prefersReducedMotion } from '~/lib/prefersReducedMotion'
import { createActiveClientStore } from '~/lib/presence/activeClient'
import { claimPresenceWhenReady, mountPresenceHeartbeat } from '~/lib/presence/heartbeat'
import { createTerminalPresence } from '~/lib/presence/terminalPresence'
import { sameKeys } from '~/lib/sameKeys'
import { stringParam } from '~/lib/searchParam'
import { sendAgentInput } from '~/lib/sendAgentInput'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import { executeCommand } from '~/lib/shortcuts/commands'
import { emitAccountStateChanged, emitUserSettingsPush } from '~/lib/sync/accountStateBus'
import { printConsoleBanner } from '~/lib/systemInfo'
import { tabPayloadView } from '~/lib/tabPayload'
import { runTabSwitchTrace } from '~/lib/tabSwitchPerf'
import { DEFAULT_TERMINAL_COLS, DEFAULT_TERMINAL_ROWS } from '~/lib/terminal'
import { interceptUntrustedLinkClicks } from '~/lib/untrustedLinkClicks'
import { isWorkerKnownOnline, onlineWorkerIdSet, workerOnlineState } from '~/lib/workerLiveness'
import { isLocalWorker } from '~/lib/workerLocality'
import { filterWorkspaces } from '~/lib/workspaceSort'
import { workspaceTitleText } from '~/lib/workspaceTitle'
import { activityInterruptsWork, createAgentActivityStore } from '~/stores/agentActivity.store'
import { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import { createAgentSessionStore } from '~/stores/agentSession.store'
import { createArchivedWorkspacesStore } from '~/stores/archivedWorkspaces.store'
import { automationsStore } from '~/stores/automations.store'
import { browserStore } from '~/stores/browser.store'
import { createChatStore } from '~/stores/chat.store'
import { childTabBackgroundTasks, createTabTaskScope, shouldShowBackgroundTasksSection } from '~/stores/chatBackgroundTasks'
import { shouldShowGoalsAndTodosSection } from '~/stores/chatGoal'
import { CheckoutPinsContext, createCheckoutPinsStore } from '~/stores/checkoutPins.store'
import { createClosedTabsPersistence } from '~/stores/closedTabs.persistence'
import { createClosedTabStore } from '~/stores/closedTabs.store'
import { computerStore } from '~/stores/computer.store'
import { createControlStore, requestInstanceId } from '~/stores/control.store'
import { startOverviewVisit } from '~/stores/digest.store'
import { createDraftCommentsStore, DraftCommentsContext } from '~/stores/draftComments.store'
import { createDraftTabsPersistence, useDraftBeforeUnloadGuard } from '~/stores/draftTabs.persistence'
import { createDraftTabStore, draftTabLabel } from '~/stores/draftTabs.store'
import { getEditorRef, prependToAgentEditor } from '~/stores/editorRef.store'
import { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import { endFocusRequest, endFocusRequestOfOtherTab, keepsFocusElsewhere, requestPromptFocus } from '~/stores/focusRequest.store'
import { createLayoutStore, getAllTileIds, useLayoutFocusSweep } from '~/stores/layout.store'
import { createMemoryStore, provideMemory } from '~/stores/memory.store'
import { createQuakeTerminalStore, quakeKeyForTab, quakeKeyId } from '~/stores/quakeTerminal.store'
import { focusedRepoKeyFromTab, gitStatusProbePath, repoGitView, repoKey, repoKeyFromTab, repoKeyParts } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { reviewBaseOf } from '~/stores/reviewBases'
import { createReviewMarksStore, fileOfCheckout, ReviewMarksContext } from '~/stores/reviewMarks.store'
import { searchStore } from '~/stores/search.store'
import { createSectionStore } from '~/stores/section.store'
import { createSideChatsStore, SideChatsContext } from '~/stores/sideChats.store'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { agentTabToInfo, isTabReadyForGitStatus, isTabWorking, optionValuesFromGroups, rootAgentIdFor, tabDisplayLabel, tabKey } from '~/stores/tab.helpers'
import { isAgentTab, tabScratchId } from '~/stores/tab.types'
import { attentionTabKindFromProto, createTabAttentionAckStore } from '~/stores/tabAttentionAck.store'
import { createTabMetadataStore, tabPayloadMetadata, useMetadataSweep } from '~/stores/tabMetadata.store'
import { commitTabParent, emitSetTabAttentionMode, hasLiveTabRecord, promoteTabToNormalWithAck, submitTabOrder, useConfirmedAttentionPromotionAck } from '~/stores/tabOps'
import { createTabSelectionStore, useSelectionSweep } from '~/stores/tabSelection.store'
import { createTabStatusStore } from '~/stores/tabStatus.store'
import { createTabTunnelStore } from '~/stores/tabTunnel.store'
import { createTabView } from '~/stores/tabView'
import { createTilePlacement } from '~/stores/tilePlacement'
import { usageStore } from '~/stores/usage.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { createWorkerOnlineStore } from '~/stores/workerOnline.store'
import { createWorkerStreamStatusStore } from '~/stores/workerStreamStatus.store'
import { createWorkspaceStore } from '~/stores/workspace.store'
import { createWorkspaceTitlesStore } from '~/stores/workspaceTitles.store'
import { srOnly } from '~/styles/shared.css'
import { createAgentInputRecoveryOperations } from './agentInputRecoveryOperations'
import { createAgentRestart } from './agentRestart'
import { AgentTabHoverProvider } from './AgentTabHoverProvider'
import { jumpToAttemptMessage, jumpToTerminal, showSideChatSource } from './anchorJumps'
import * as styles from './AppShell.css'
import { AppShellDialogs } from './AppShellDialogs'
import { createAutomationSelection } from './automationSelection'
import { createBranchDeletionRecovery } from './branchDeletionRecovery'
import { agentCommandsToPaletteSkills, paletteContent, skillTargetToCompletionContext } from './commandPalette'
import { createCommandTerminals } from './commandTerminals'
import { createSearchController } from './createSearchController'
import { createWorkerReconnect } from './createWorkerReconnect'
import { CustomTitlebar } from './CustomTitlebar'
import * as titlebarStyles from './CustomTitlebar.css'
import { DesktopLayout } from './DesktopLayout'
import { createDrawerFileOpen } from './drawerFileOpen'
import { followActiveTabSelection } from './fileTreeSelection'
import { FloatingWindowLayer } from './FloatingWindowLayer'
import { goalSurfaceOf } from './goalSurface'
import { GridPopoverHostProvider } from './GridPopoverHost'
import { handleBranchChanged } from './handleBranchChanged'
import { lastingLaunchLocation, tabLaunchLocation } from './launchContext'
import { LauncherFullViewOverlay } from './LauncherFullViewOverlay'
import { createLocalLinkActivator } from './localLinkActivation'
import { createMobileOverlayState, MobileLayout } from './MobileLayout'
import { mruAgentEditorDeps } from './mruAgentEditorDeps'
import { openSubagentTab } from './openSubagentTab'
import { OverviewOverlay } from './OverviewOverlay'
import { canFastPathRunPaletteSkillWith, preparePaletteSkillWith, resolvePaletteSkillTargetsWith, runPaletteSkillWith } from './paletteSkillPolicy'
import { openPinnedCheckoutDialog, usePinnedCheckoutDialogGuard } from './pinnedCheckoutDialogGuard'
import { preferencesCoverWorkspace, PreferencesSlot } from './PreferencesTab'
import { QuakeTerminalPanel } from './QuakeTerminalPanel'
import { RecoveredDrafts } from './RecoveredDrafts'
import { renameTab } from './renameTab'
import { resolveActiveWorkspace } from './resolveActiveWorkspace'
import { createTabSelectionRestorer } from './restoreTabSelection'
import { forgetRetiredAgents } from './retiredTabCleanup'
import { createPendingSearchJumps } from './searchHitTargets'
import { SectionDragProvider } from './SectionDragContext'
import { createShellMentionActivator } from './shellMentionActivation'
import { bootstrapWatchdogKey, isShellReady } from './shellReady'
import { createLeftSidebarElement, createRightSidebarElement } from './SidebarElements'
import { createSideChatAgents } from './sideChatTarget'
import { createTabBusyProbe } from './tabBusyProbe'
import { tabDestinations } from './tabDestinations'
import { TabDragProvider } from './TabDragContext'
import { focusTile as focusTileShared, removeEmptyFloatingWindow } from './tileLifecycle'
import { createTileRenderer } from './TileRenderer'
import { createTurnEndRefreshGate } from './turnEndRefresh'
import { useAgentOperations } from './useAgentOperations'
import { useAgentSettled } from './useAgentSettled'
import { useCheckoutTabMove } from './useCheckoutTabMove'
import { useClosedTabReopen } from './useClosedTabReopen'
import { useCrossWorkspaceMove } from './useCrossWorkspaceMove'
import { useDelegatedFailOpen } from './useDelegatedFailOpen'
import { useFloatingWindowOps } from './useFloatingWindowOps'
import { useFocusInvariant } from './useFocusInvariant'
import { useLauncher } from './useLauncher'
import { useLayoutRuntime } from './useLayoutRuntime'
import { useNavigationHistory } from './useNavigationHistory'
import { reviewedCheckouts, useReviewedCheckouts } from './useReviewedCheckouts'
import { closePreferences, isPreferencesTopmostDialog } from './UserMenuState'
import { useTabCreation } from './useTabCreation'
import { useTabDeepLink } from './useTabDeepLink'
import { useTabHydrators } from './useTabHydrators'
import { useTabOperations } from './useTabOperations'
import { useTabPersistence } from './useTabPersistence'
import { useTerminalOperations } from './useTerminalOperations'
import { useTileMove } from './useTileMove'
import { useUserEvents } from './useUserEvents'
import { useVisibleFocusedAttentionAutoAck } from './useVisibleFocusedAttentionAutoAck'
import { useWorkerPrivateStreams } from './useWorkerPrivateStreams'
import { useWorkerSection } from './useWorkerSection'
import { useWorkspaceCreation } from './useWorkspaceCreation'
import { useWorkspaceDraftSweep } from './useWorkspaceDraftSweep'
import { useWorkspaceLoader } from './useWorkspaceLoader'
import { createUtilityPanes, UtilityTabs } from './UtilityTabs'
import { createWarmWorkspacePool, DEFAULT_WARM_WORKSPACE_CAPACITY } from './warmWorkspacePool'
import { createWorkerLifecycle } from './workerLifecycle'
import { WorkspaceCenterFallback } from './WorkspaceCenterFallback'
import { createWorkspaceDeletion } from './workspaceDeletion'
import { createWorkspaceSwitcher, pruneWorkspaceMru, readWorkspaceMru } from './workspaceSwitcher'

const log = createLogger('shell')

export const AppShell: Component = () => {
  const auth = useAuth()
  const { hubUserId } = auth
  const workspace = useWorkspace()
  const preferences = usePreferences()
  const [searchParams, setSearchParams] = useSearchParams()
  const location = useLocation()
  const navigate = useNavigate()

  printConsoleBanner()

  const workspaceStore = createWorkspaceStore()
  const sectionStore = createSectionStore()
  onCleanup(auth.onAccountEnd(sectionStore.reset))
  onCleanup(sectionStore.reset)

  // User-wide active-client tracker fed by PresenceUpdate events off
  // `/ws/userevents`. `useUserEvents` feeds it and `handleAgentSettled` reads
  // it so only one client plays the turn-end ding-dong sound.
  const activeClient = createActiveClientStore()
  onCleanup(auth.onAccountEnd(activeClient.clear))

  // Above the layout runtime, which calls the worker section and the loaders from
  // its user events. Neither one reads anything that the runtime creates.
  const keyPinConfirmDialog = createDialogState<KeyPinConfirmState>()
  const workerSection = useWorkerSection({
    inspectLaunch,
    onWorkerLifecycle: reviewWorkerUpdate,
    wakeWorkerStreams,
    workerTrustScope: auth.workerTrustScope,
    keyPinConfirmDialog,
    deferInitialLoadToSync: () => true,
  })

  const [tabLocationStatus, setLocationStatus] = createSignal<{ text: string }>()
  let navHistoryRef: NavigationHistoryController | undefined
  const buildNavigationControlsProps = (source: 'titlebar' | 'mobile'): NavigationControlsProps => ({
    canGoBack: () => navHistoryRef?.canGoBack() ?? false,
    canGoForward: () => navHistoryRef?.canGoForward() ?? false,
    backLabel: () => navHistoryRef?.backDestination()?.title,
    forwardLabel: () => navHistoryRef?.forwardDestination()?.title,
    onBack: () => { navHistoryRef?.goBack(source) },
    onForward: () => { navHistoryRef?.goForward(source) },
    entries: () => navHistoryRef?.resolvedHistoryEntries() ?? { forward: [], current: undefined, back: [] },
    onJumpToVisit: (visitId) => { navHistoryRef?.jumpToVisit(visitId, 'popover') },
    popoverOpenRequest: () => navHistoryRef?.openHistoryPopoverSignal() ?? 0,
  })
  const setTabLocationStatus = (text: string) => setLocationStatus({ text })

  // Workspace & section loading. Keyed by `auth.storageAccount()` (Hub origin
  // + user ID) rather than raw `hubUserId()` so switching between two Hubs
  // with a colliding user ID resets `workspaceStore` and `sectionStore` before
  // `resolveActiveWorkspace` or `pruneWorkspaceMru` runs for the incoming Hub.
  const {
    loadWorkspaces,
    loadSections,
    applyWorkspacesDelta,
    applySectionsDelta,
    recordPendingWorkspaceMove,
    handleMoveSection,
    handleMoveSectionServer,
  } = useWorkspaceLoader({
    announceReorder: () => setTabLocationStatus('Workspace moved.'),
    userId: () => auth.storageAccount() ?? undefined,
    workspaceStore,
    sectionStore,
    deferInitialLoadToSync: () => true,
  })

  // The only writer of WorkspaceContext's activeWorkspaceId. It flips the
  // signal and records non-null selections in workspace MRU — see
  // workspaceSwitcher for why the write has to happen there rather than in an
  // effect. Terminal scrollback is NOT captured here: a workspace switch is
  // only one of the ways a terminal's view goes away, so the capture lives in
  // `disposeTerminalInstance`, the teardown chokepoint every path reaches.
  let selectionIntent = 0
  const switchWorkspace = createWorkspaceSwitcher({
    setActiveWorkspaceId: (next) => {
      selectionIntent++
      workspace.setActiveWorkspaceId(next)
    },
  })

  // Reset the active workspace synchronously right after `useWorkspaceLoader`
  // resets `workspaceStore` on an in-place account switch. `switchWorkspace(null)`
  // clears only the in-memory selection without touching persisted MRU.
  createComputed(() => {
    auth.storageAccount()
    untrack(() => switchWorkspace(null))
  })

  const storageAligned = () => {
    const account = auth.storageAccount()
    return account !== null && storageAccountId() === account
  }

  // A successful profile refresh gives failed lists another chance to load.
  // The account ID still controls when the stores and connection reset.
  createEffect(on(auth.user, (current, previous) => {
    if (!current?.id || current.id !== previous?.id)
      return
    if (workspaceStore.state.error !== null)
      void loadWorkspaces()
    if (sectionStore.state.error !== null)
      void loadSections()
    if (workerSection.registry.error() !== null)
      void workerSection.refetchWorkers()
  }))

  // The Hub pushes the active workspaces only. The archive loads when the user opens it. It
  // reads the live layout, and the runtime reads its layouts, so a signal joins the two.
  const [liveLayoutState, setLiveLayoutState] = createSignal<() => LayoutState | null>(() => null)
  const [pendingArchiveOrder, setPendingArchiveOrder] = createSignal<(id: string) => boolean>(() => false)
  const archivedWorkspaces = createArchivedWorkspacesStore({
    orderPending: id => pendingArchiveOrder()(id),
    userId: hubUserId,
    sectionStore,
    liveWorkspaces: () => workspaceStore.state.workspaces,
    liveLayout: () => liveLayoutState()(),
    activeWorkspaceId: () => workspace.activeWorkspaceId(),
  })
  /** Every workspace that this browser holds: the live ones, then the archived ones. */
  const allWorkspaces = createMemo<readonly Workspace[]>(() => {
    const archived = archivedWorkspaces.archivedIds()
    const live = workspaceStore.state.workspaces
    if (!archived?.size && !archivedWorkspaces.rows().length)
      return live
    return [...live.filter(row => !archived?.has(row.id)), ...archivedWorkspaces.rows()]
  })
  // Section assignments include archived workspaces whose rows have not loaded.
  const workspaceIds = createMemo<ReadonlySet<string>>(() => new Set([
    ...workspaceStore.state.workspaces.map(row => row.id),
    ...sectionStore.assignments().keys(),
  ]), new Set<string>(), { equals: sameKeys })

  // The titles of the workspaces, which the Workers keep and the Hub never sees.
  const workspaceTitles = createWorkspaceTitlesStore({
    workspaces: allWorkspaces,
    workspacesLoaded: () => workspaceStore.state.loaded,
    workers: workerSection.workers,
    workersLoaded: workerSection.workersLoaded,
  })
  // The shared memory, which the Workers keep also.
  const memoryStore = createMemoryStore({ workers: workerSection.workers, workersLoaded: workerSection.workersLoaded })
  provideMemory(memoryStore)
  const workspaceTitle = (id: string): string | undefined => {
    const row = allWorkspaces().find(w => w.id === id)
    return row && workspaceTitleText(workspaceTitles.titleOf(row))
  }

  let reconnectUserEvents: () => Promise<void>
  const layoutRuntime = useLayoutRuntime({
    storageAccount: auth.storageAccount,
    onAccountEnd: auth.onAccountEnd,
    getWorkspaceId: () => workspace.activeWorkspaceId() ?? null,
    canWriteWorkspace: isWorkspaceMutatableById,
    archivedLayouts: archivedWorkspaces.layouts,
    archive: archivedWorkspaces,
    reconnect: () => reconnectUserEvents(),
  })
  setLiveLayoutState(() => layoutRuntime.liveLayoutState)
  setPendingArchiveOrder(() => layoutRuntime.archiveOrderPending)
  const {
    layoutState,
    confirmedLayoutState,
    projection,
    effectiveClientId,
    setEffectiveClientId,
    layoutStream,
    applySyncBootstrap,
    applySyncDelta,
    retryablePinEdits,
    retryPinEdit,
    ownClientId,
  } = layoutRuntime

  const announceFatalClose = (info: FatalCloseInfo) => {
    showStickyWarnToast(fatalCloseMessage(info))
  }

  const [registeredWorkers, setRegisteredWorkers] = createSignal<ReadonlySet<string>>()
  onCleanup(auth.onAccountEnd(() => setRegisteredWorkers(undefined)))
  const applyAccountSync = (msg: UserSyncBootstrap | UserSyncDelta) => {
    if (msg.workspaces)
      applyWorkspacesDelta(msg.workspaces.workspaces)
    if (msg.sections) {
      applySectionsDelta(
        msg.sections.sections,
        msg.sections.items,
        msg.sections.rev,
        Number(msg.ackedClientSeqs.sections ?? 0n),
        msg.ackedClientSeqs['workspace-order'] ?? 0n,
      )
    }
    if (msg.workers) {
      workerSection.applyWorkersDelta(msg.workers.workers)
      setRegisteredWorkers(new Set(msg.workers.workers.map(worker => worker.id)))
    }
    if (msg.userSettings) {
      emitUserSettingsPush({
        accountKey: auth.storageAccount() ?? '',
        values: msg.userSettings.values,
        ackedClientSeq: Number(msg.ackedClientSeqs.prefs ?? 0n),
      })
    }
  }

  let reconnectRetiredAgent: string | undefined
  const userEvents = useUserEvents({
    userId: () => hubUserId() ?? '',
    accountKey: auth.storageAccount,
    activeClient,
    onSubscriberClientId: setEffectiveClientId,
    layoutStream,
    onSyncBootstrap: applyShellSyncBootstrap,
    onSyncDelta: applyShellSyncDelta,
    onAccountStateChanged: (changed) => {
      emitAccountStateChanged({
        accountKey: auth.storageAccount() ?? '',
        domain: changed.domain,
      })
    },
    onFatalClose: (info) => {
      void channelManager.closeAll()
      announceFatalClose(info)
    },
  })
  reconnectUserEvents = userEvents.reconnect
  onCleanup(channelManager.onFatalClose(announceFatalClose))

  // Stores for what the Hub layout does NOT carry. Tab metadata is keyed by tab id —
  // globally unique across the account — so one flat store holds every
  // workspace's worker-sourced fields with no active/inactive split.
  const tabMetadata = createTabMetadataStore()
  // The status each tab shows beside its title, as its Worker reports it on the
  // private-event stream. Its own store, keyed by tab id, because a status can
  // arrive before its tab does; `tabView` joins it in.
  const tabStatuses = createTabStatusStore()
  const tabTunnels = createTabTunnelStore()
  const tabAttentionAck = createTabAttentionAckStore({ metadata: tabMetadata })
  onCleanup(auth.onAccountEnd(tabAttentionAck.reset))
  useConfirmedAttentionPromotionAck({
    confirmedState: confirmedLayoutState,
    metadata: tabMetadata,
    attentionAck: tabAttentionAck,
  })
  // The workers whose private stream this client lost. `useWorkerPrivateStreams`
  // writes it, and each surface that shows a terminal status reads it.
  const workerOnline = createWorkerOnlineStore()
  const workerStreamStatus = createWorkerStreamStatusStore()
  onCleanup(auth.onAccountEnd(workerStreamStatus.reset))
  const isWorkerOnlineForPolicy = (workerId: string) =>
    !workerId
    || (
      workerOnlineState(workerSection.workers(), workerId) === true
      && workerOnline.isOnline(workerId)
      && workerStreamStatus.status(workerId) !== 'disconnected'
      && workerStreamStatus.status(workerId) !== 'key_pin_rejected'
    )
  // The quake store is built BEFORE the tab view, and the back-reference to the
  // view is filled in after. The order is load-bearing and the reverse does not
  // work: `createMemo` runs its body once at CREATION time to collect
  // dependencies, so the view's detached-terminal memo calls
  // `detachedTerminals()` inside `createTabView` -- before a store declared
  // above it. It read `undefined`, and the whole shell failed to mount.
  //
  // This direction has no such window. The store touches nothing at
  // construction: `tabForKey` is called only from an event -- a keyboard
  // command, a metadata sweep, or a Control CLI request arriving on the
  // private-event stream -- and by then the assignment below already ran.
  let tabViewRef: TabView | undefined
  // The focused tab's quake key, filled in once `tileRenderer` exists. Same
  // forward-reference shape as `tabViewRef` above and for the same reason: the
  // watch plan is built hundreds of lines before the tile renderer that knows
  // which tab has focus, and a `const` read from there would be in its temporal
  // dead zone.
  let activeQuakeKeyIdRef: (() => string | null) | undefined
  // The same kind of forward reference: `useWorkspaceConnection` runs before the
  // terminal operations exist, and a reconnect can only come after this setup.
  let resendUnsentSizesRef: ((workerId: string) => void) | undefined
  // The same kind of forward reference: the draft comments need the tab view, and the tab view needs this store.
  let draftCommentsRef: DraftCommentsStore | undefined
  const quakeStore = createQuakeTerminalStore({
    metadata: tabMetadata,
    tabForKey: key => tabViewRef?.findTabInWorkingDir(key.workerId, key.workingDir),
    // Only when focus is inside THIS entry's own shell. A close from the
    // transcript, from another tab, or from another device through the
    // Control CLI must not move the caret out of the place where the user
    // works. The store asks before the panel retracts, so `inert` blurred
    // nothing yet.
    //
    // Compared by TERMINAL id, not by "is focus inside the panel?": one panel
    // element holds every directory's xterm, so the DOM question is true
    // whenever ANY of them has the caret. A background directory's close would
    // then pull focus out of the foreground shell the user types in.
    focusComposer: (_keyId, terminalId) => {
      if (terminalId !== undefined && focusedTerminalId() === terminalId)
        focusEditor()
    },
    // Read at fire time: the user can change the duration while a panel is
    // retracting, and the dispose must wait out the animation the panel is
    // actually running.
    closeDelayMs: () => (prefersReducedMotion()
      ? 0
      : preferences.quakeAnimationMs() + 50),
    onTerminalReleased: terminalId => draftCommentsRef?.unsavedComments.dropTabs(new Set([terminalId])),
    // A cold open refuses an archived workspace, the same rule every other
    // "open a terminal" path applies. Declared here rather than at each keyboard
    // command, so the Control CLI cannot answer differently.
    isWorkspaceMutatable: isWorkspaceMutatableById,
  })
  // The Worker's answer to "is this agent working", pushed on change and seeded
  // on hydration. Replaced a client-side derivation over six inputs; see the
  // store's own header. Declared before `createTabView` so `tabView` can join
  // each agent's live activity level onto its `AgentTab`.
  const agentActivityStore = createAgentActivityStore()
  const controlStore = createControlStore()
  const delegatedFailOpen = useDelegatedFailOpen({
    renderedTabs: () => projection()?.renderedTabs ?? [],
    metadata: tabMetadata,
    getControlRequests: agentId => controlStore.getRequests(agentId),
    agentActivityStore,
    isWorkerOnline: isWorkerOnlineForPolicy,
    isWorkerStreamReady: workerStreamStatus.isReady,
    isWorkspaceArchived,
  })
  const [workspaceOrder, provideWorkspaceOrder] = createSignal<(id: string) => WorkspaceTabOrder>()
  const tabView = createTabView({
    orderedKeys: (id, tile) => workspaceOrder()?.(id).keysForTile(tile),
    projection,
    state: layoutState,
    confirmedState: confirmedLayoutState,
    metadata: tabMetadata,
    statuses: tabStatuses,
    detachedTerminals: () => quakeStore.detachedTerminals(),
    // A hoisted function declaration, which its own definition keeps hoisted
    // for exactly this kind of earlier caller.
    isWorkspaceMutatable: isWorkspaceMutatableById,
    pendingAckSeq: tabAttentionAck.pendingAckSeq,
    agentActivity: agentActivityStore,
    isWorkerOnline: workerOnline.isOnline,
    workerName: workerInfoStore.getName,
    isDelegatedFailOpen: delegatedFailOpen.isFailOpen,
    hasLiveControlRequests: tabId => controlStore.getRequests(tabId).length > 0,
  })
  tabViewRef = tabView
  // What the Workers section lists and stops: the tunnels that processes in
  // tabs opened. A stable object, so the provider below takes it as it is.
  const tabTunnelActions = createTabTunnelActions({ store: tabTunnels, view: tabView })
  // Which tab is selected, per workspace and per tile. Client-local and
  // deliberately unsynced; survives a workspace switch in memory and a reload
  // via useTabPersistence.
  const tilePlacement = createTilePlacement()
  onCleanup(auth.onAccountEnd(tilePlacement.clear))
  const drafts = createDraftTabStore({
    placement: tilePlacement,
    onBeforeSelectDraft: () => navHistoryRef?.captureDeparting(),
  })
  const draftsLoaded = createDraftTabsPersistence(drafts, { onAccountEnd: auth.onAccountEnd })
  useDraftBeforeUnloadGuard(drafts)
  const closedTabs = createClosedTabStore()
  createClosedTabsPersistence(closedTabs, { onAccountEnd: auth.onAccountEnd })
  let closedTabReopen!: ClosedTabReopener
  const selection = createTabSelectionStore(
    tabView,
    tabMetadata,
    drafts.selectReal,
    () => navHistoryRef?.captureDeparting(),
  )
  const landmarkLabels = createLandmarkLabelCache()
  const chatStore = createChatStore({ landmarkLabels })
  const agentInputQueueStore = createAgentInputQueueStore(agentId => tabView.getAgentTab(agentId) !== undefined)
  const agentSessionStore = createAgentSessionStore()
  const layoutStore = createLayoutStore({
    placement: tilePlacement,
    drafts,
    getWorkspaceId: () => workspace.activeWorkspaceId(),
    projection,
    onBeforeFocusChange: () => navHistoryRef?.captureDeparting(),
  })
  const floatingWindowStore = createFloatingWindowStore({
    placement: tilePlacement,
    drafts,
    getWorkspaceId: () => workspace.activeWorkspaceId(),
    projection,
  })
  useFocusInvariant({ layoutStore, floatingWindowStore })
  const repoGitStore = createRepoGitStore()
  onCleanup(auth.onAccountEnd(repoGitStore.clearAll))
  onCleanup(onStorageAccountChange(repoGitStore.clearAll))
  const reviewMarks = createReviewMarksStore(repoGitStore)
  useReviewedCheckouts({ tabs: () => tabView.all(), isWorkspaceArchived, repoGit: repoGitStore })
  const checkoutDiscovery = createCheckoutDiscovery()
  const canReadCheckoutWorker = (workerId: string) => {
    const status = workerStreamStatus.status(workerId)
    return status !== 'disconnected' && status !== 'key_pin_rejected'
  }
  let checkoutConnections = new Map<string, boolean>()
  createEffect(() => {
    const connections = new Map(workerSection.workers().map(worker => [worker.id, worker.online && canReadCheckoutWorker(worker.id)]))
    for (const [id, wasReachable] of checkoutConnections) {
      // A private stream can finish bootstrapping on the channel already
      // serving directory reads. Invalidate only when that channel is lost.
      if (wasReachable && !connections.get(id))
        checkoutDiscovery.invalidate(id)
    }
    checkoutConnections = connections
  })
  onCleanup(checkoutDiscovery.clear)
  onCleanup(auth.onAccountEnd(checkoutDiscovery.clear))
  onCleanup(onStorageAccountChange(checkoutDiscovery.clear))
  const pins = createCheckoutPinsStore({
    discoverCheckouts: checkoutDiscovery.read,
    repoGit: repoGitStore,
    retryablePinEdits,
    retryPinEdit,
    online: workerId => workerOnlineState(workerSection.workers(), workerId) === true,
    visible: id => isWorkspaceExpanded(id) || workspace.activeWorkspaceId() === id,
    inspectable: id => isWorkspaceExpanded(id) && workspace.activeWorkspaceId() === id && isWorkspaceMutatableById(id),
    selectWorkspace: (id) => {
      if (workspace.activeWorkspaceId() !== id && isWorkspaceMutatableById(id))
        handleSelectWorkspace(id)
    },
  })
  const recoverBranchDeletion = createBranchDeletionRecovery(workerOnline.isOnline, async (workerId, path) => {
    await repoGitStore.refresh(workerId, path)
    pins.refreshWorker(workerId)
  })
  onCleanup(auth.onAccountEnd(pins.clearAccount))
  onCleanup(onStorageAccountChange(pins.clearAccount))
  const [fileTreePath, setFileTreePath] = createSignal('')
  // The watchdog gave up waiting for the bootstrap. Distinct from "not ready":
  // it only says the wait is over, never that the workspace arrived.
  const [bootstrapTimedOut, setBootstrapTimedOut] = createSignal(false)
  const [newAgentLoadingProvider, setNewAgentLoadingProvider] = createSignal<AgentProvider | null>(null)
  const [newShellLoading, setNewShellLoading] = createSignal(false)
  const settingsLoading = createLoadingSignal(workspaceBootstrapTimeoutMs())
  // Dialog handles owned by AppShell. `lastTabConfirm` is owned by
  // useTabOperations (it drives the close flow) and joined into the
  // shared `dialogs` record below once tabOps exists.
  const reparentDialog = createDialogState<Tab>()
  const openChildFileDialog = createDialogState<OpenChildFileState>()
  const openChildArtifactDialog = createDialogState<OpenChildArtifactState>()
  const archivedPreviewDialog = createDialogState<ArchivedPreviewState>()
  const commandPaletteDialog = createDialogState<CommandPaletteState>()
  const promptReviewDialog = createDialogState<PromptReviewState>()
  const confirmDeleteWsDialog = createDialogState<DeleteWorkspacePayload>()
  const confirmDeleteAutomationDialog = createDialogState<DeleteAutomationPayload>()
  const confirmArchiveWsDialog = createDialogState<WorkspaceConfirmPayload>()
  const confirmArchiveCheckoutDialog = createDialogState<ConfirmPayload>()
  const confirmEmptyArchiveDialog = createDialogState<EmptyArchiveConfirmPayload>()
  const confirmLinkDialog = createDialogState<LinkConfirmState>()
  // ONE prompt for every untrusted link, whoever wrote it: an OSC 8 hyperlink
  // a program printed into a terminal, and an anchor an agent wrote into
  // markdown. Both carry the same risk -- text that states one address over a
  // link that opens another -- so both must answer it the same way.
  const applyLinkTrust = (trust: UntrustedLinkTrustAction) => {
    if (trust.kind === 'disable-all') {
      void preferences.setConfirmUntrustedLinks(false)
      return
    }
    void preferences.addTrustedLinkDomains(trust.patterns)
  }
  const confirmLink = createLinkConfirm(confirmLinkDialog, applyLinkTrust)
  const readLinkPolicy = () => ({
    confirm: preferences.confirmUntrustedLinks(),
    trustedDomains: preferences.trustedLinkDomains(),
  })
  const untrustedLinkHandler: UntrustedLinkHandler = {
    confirm: confirmLink,
    policy: readLinkPolicy,
  }
  // The session-goal editor. Carries the agent it acts on and the objective to
  // start from, so REPLACE opens with the current text rather than an empty box.
  const setGoalDialog = createDialogState<SetGoalState>()
  const changeBranchDialog = createDialogState<ChangeBranchState>()
  const deleteBranchDialog = createDialogState<DeleteBranchState>()
  // Both branch surfaces -- the sidebar's branch row and the composer's branch
  // chip -- run the same actions from the same BranchRef, so the adapters are
  // defined once. A field added to either dialog state then reaches both.
  const openChangeBranchDialog = (ref: BranchRef, initialMode: ChangeBranchMode) => openPinnedCheckoutDialog(changeBranchDialog, pins, {
    checkoutPinId: ref.checkoutPinId,
    workerId: ref.workerId,
    gitToplevel: ref.gitToplevel,
    workspaceId: ref.workspaceId,
    branchName: ref.branchName,
    isWorktree: ref.isWorktree,
    initialMode,
  })

  usePinnedCheckoutDialogGuard([changeBranchDialog, deleteBranchDialog], pins, showWarnToast)
  // Every untrusted anchor the app renders, wherever it lands. `document.body`
  // rather than a chat container, because a dialog and a tooltip portal out of
  // the tree that rendered them, and an anchor that escaped this listener would
  // open with no prompt at all. The listener runs in the CAPTURE phase and
  // stops nothing that the policy would open anyway -- see
  // `interceptUntrustedLinkClicks`.
  onMount(() => onCleanup(interceptUntrustedLinkClicks(document.body, confirmLink, readLinkPolicy)))

  // Publish `--vvh` / `--vv-shift` (the visible region's size and place) for
  // the mobile layout, and report whether the soft keyboard is up. No-op on a
  // fine-pointer device, which has no keyboard to take screen space.
  const softKeyboardUp = useVisualViewportInset()
  // One recognizer for every surface: a short still tap outside an editor
  // puts the on-screen keyboard away, while taps on terminal content keep or
  // raise it. `dismissSoftKeyboard` is a no-op when no keyboard is covering
  // the screen.
  onCleanup(attachDismissSoftKeyboardOnTap())

  // Mobile layout state. The overlay state is the ONE owner of "which
  // overlay is up" (drawers, tab sheet); exclusion between them is structural
  // in createMobileOverlayState, not a close-the-other call at each toggle.
  const isMobileLayout = useIsMobileLayout()
  const tileDisplay = { drafts, selection, view: tabView }
  const { visibleKeyForTile, visibleAgentIds } = createVisibleTileSelection({
    ...tileDisplay,
    layoutStore,
    isMobileLayout,
    floatingTileIds: () => floatingWindowStore.state.windows.flatMap(win => getAllTileIds(win.layoutRoot)),
  })
  const displayedItem = createMemo(() => {
    const tileId = layoutStore.focusedTileId()
    return tileId
      ? resolveDisplayedTileItem(tileId, tileDisplay)
      : undefined
  })
  const activeTab = createMemo(() => {
    const item = displayedItem()
    return item?.kind === 'crdt'
      ? item.tab
      : null
  })
  function applyShellSyncBootstrap(msg: UserSyncBootstrap, next?: LayoutBaseline) {
    batch(() => {
      const focused = activeTab()
      applyAccountSync(msg)
      applySyncBootstrap(msg, next)
      if (focused && isAgentTab(focused) && !layoutRuntime.liveLayoutState()?.tabs[focused.id]) {
        reconnectRetiredAgent = focused.id
        queueMicrotask(() => {
          reconnectRetiredAgent = undefined
        })
      }
    })
  }
  const replaceRetiredAgentInHistory = (retiredId: string, replacementId: string, fallbackWorkspaceId: string) => {
    const live = tabView.getById(TabType.AGENT, replacementId)
    navHistoryRef?.replaceTabId(
      retiredId,
      replacementId,
      live?.workspaceId ?? fallbackWorkspaceId,
      live?.workerId,
    )
  }

  function applyShellSyncDelta(msg: UserSyncDelta, next?: LayoutBaseline) {
    batch(() => {
      const focused = activeTab()
      applyAccountSync(msg)
      const replacements = applySyncDelta(msg, next)
      for (const change of replacements) {
        const retiredId = change.tab?.tabId
        const replacementId = change.replacementTab?.tabId
        if (!retiredId || !replacementId)
          continue
        replaceRetiredAgentInHistory(
          retiredId,
          replacementId,
          change.after?.workspaceId ?? change.before?.workspaceId ?? '',
        )
      }
      if (!focused || !isAgentTab(focused))
        return
      const fact = replacements.find(change => change.tab?.tabId === focused.id)
      if (fact?.replacementTab)
        revealAgentReplacement(fact.replacementTab.tabId, focused.workspaceId)
    })
  }
  const mobileOverlayState = createMobileOverlayState()
  const {
    overlay: mobileOverlay,
    toggleDrawer: toggleMobileDrawer,
    closeSheet: closeMobileSheet,
    closeAll: closeMobileOverlay,
    applySwipe: applyMobileSwipe,
  } = mobileOverlayState

  // Refresh Git file status and the directory tree after eligible agent turns end.
  const [turnEndTrigger, setTurnEndTrigger] = createSignal(0)

  // No reconciler. `tabView` joins the projection with `tabMetadata` on read, so
  // there is no second copy of tile_id / position / worker_id to drift, nothing
  // to drop or re-add on a remote change, and no active-workspace filter — every
  // workspace's tabs are derived from the same state at the same time.
  //
  // A tab whose tile_id identifies a node this client does not have yet is handled
  // inside `tabView`, by holding it at its last resolved placement. See
  // `lastResolved` in `tabView.ts` for how such a snapshot occurs.

  // Lazy hydrators for checkoutRoot on FILE/BROWSER tabs and for the optionGroups
  // of the agents whose composer is visible or whose permission prompt waits in the
  // sidebar; Option 1b WatchWorkerPrivateEvents owns all other tab metadata.
  const [missingCatalogs, setMissingCatalogs] = createStore<Record<string, CatalogFallbackReceipt | undefined>>({})
  onCleanup(onStorageAccountChange(() => setMissingCatalogs(reconcile({}))))
  useTabHydrators({
    catalogFallbackReplayId: (agentId, workerId) => {
      const receipt = missingCatalogs[agentId]
      return receipt?.workerId === workerId ? receipt.replayId : undefined
    },
    activeTab,
    hubUserId,
    view: tabView,
    metadata: tabMetadata,
    onlineWorkerIds: () => onlineWorkerIdSet(workerSection.workers()),
    discoverCheckouts: checkoutDiscovery.read,
    needsOptionCatalog: tab => isTabOnScreen(tab, workspace.activeWorkspaceId(), visibleKeyForTile),
    needsPermissionPresets: tab => controlStore.getRequests(tab.id).some(takesPermissionPreset),
    settingsPendingAxes: agentId => settingsLoading.pendingAxes(agentId),
  })

  // Mount input, focus, and visibility listeners that reclaim user-wide
  // presence when another client took over. `claimPresenceWhenReady` sends an
  // initial claim on `/ws/userevents` bootstrap only when this tab is visible
  // and focused, so background reconnects never steal leadership.
  const heartbeat = mountPresenceHeartbeat({
    enabled: userEvents.bootstrapped,
    isActiveLeader: () => {
      const effective = effectiveClientId()
      return effective !== '' && activeClient.active() === effective
    },
  })

  claimPresenceWhenReady({
    bootstrapped: userEvents.bootstrapped,
    pingNow: heartbeat.pingNow,
  })

  const terminalPresence = createTerminalPresence({
    bootstrapped: userEvents.bootstrapped,
    activeClientId: activeClient.active,
    effectiveClientId,
  })

  let focusInteractionRevision = 0
  const recordFocusInteraction = () => {
    focusInteractionRevision++
  }
  onMount(() => {
    // An early publication can focus its own pane before the Worker replies.
    // Only user input cancels activation in that interval.
    document.addEventListener('keydown', recordFocusInteraction, true)
    document.addEventListener('pointerdown', recordFocusInteraction, true)
    onCleanup(() => {
      document.removeEventListener('keydown', recordFocusInteraction, true)
      document.removeEventListener('pointerdown', recordFocusInteraction, true)
    })
  })

  let sidebarTabRevealRevision = 0
  const [sidebarTabReveal, setSidebarTabReveal] = createSignal<TabItemOps['sidebarTabReveal']>()
  onCleanup(auth.onAccountEnd(() => setSidebarTabReveal(undefined)))

  const creation = useTabCreation({
    userId: hubUserId,
    state: layoutState,
    activeWorkspaceId: () => workspace.activeWorkspaceId(),
    interactionRevision: () => focusInteractionRevision + drafts.selectionRevision(),
    view: tabView,
    metadata: tabMetadata,
    selection,
    layoutStore,
    floatingWindowStore,
    repoGitStore,
    settingsPendingAxes: id => settingsLoading.pendingAxes(id),
    selectWorkspace: id => handleSelectWorkspace(id),
    focusEditor,
    onTabActivated: (tab, expectedWorktreeBranch) => {
      setSidebarTabReveal({
        workspaceId: tab.workspaceId,
        tabKey: tabKey(tab),
        expectedWorktreeBranch,
        revision: ++sidebarTabRevealRevision,
      })
    },
  })

  const sshGatewayWorkerIds = createMemo<Set<string>>(() => {
    const online = onlineWorkerIdSet(workerSection.workers())
    const ids = new Set<string>()
    for (const id of online) {
      if (workerInfoStore.workerInfo(id)?.sshHostsEnabled === true)
        ids.add(id)
    }
    return ids
  }, new Set(), { equals: sameKeys })

  // Late-bound ref: set once useTabOperations is initialized (after useWorkspaceConnection).
  let isAgentClosing: (agentId: string) => boolean = () => false
  const canNotifyOnCompletion = (agentId: string, cause: AgentSettleCause) => {
    const bridge = getLayoutBridge()
    const settle = { cause, quietTurnEnd: tabMetadata.get(agentId)?.quietTurnEnd }
    return canNotifyOnTabCompletion(bridge?.speculativeState(), agentId, settle, bridge?.confirmedState())
  }
  const agentSettled = useAgentSettled({
    preferences: {
      turnEndSound: () => preferences.turnEndSound(),
      turnEndSoundVolume: () => preferences.turnEndSoundVolume(),
    },
    activeClient,
    effectiveClientId,
    isPresenceConnected: userEvents.bootstrapped,
    ownClientId,
    isAgentClosing: agentId => isAgentClosing(agentId),
    canNotify: canNotifyOnCompletion,
  })

  // The turn-end refresh, restricted and coalesced: which turn end can show in
  // the tree this client shows, and how many refreshes a burst costs. See
  // createTurnEndRefreshGate. `getCurrentTabContext` is a hoisted function
  // declaration for the same reason `focusEditor` below is one -- the gate only
  // ever CALLS it from a later event, so hoisting lets the gate sit beside the
  // consumer that reads it rather than 300 lines further down.
  const turnEndRefresh = createTurnEndRefreshGate({
    shownWorkerId: () => getCurrentTabContext().workerId,
    workerIdForAgent: agentId => tabView.getAgentTab(agentId)?.workerId ?? '',
    isAgentClosing: agentId => isAgentClosing(agentId),
    isAgentInActiveWorkspace: (agentId) => {
      const activeWs = workspace.activeWorkspaceId()
      if (!activeWs)
        return false
      const tab = tabView.getAgentTab(agentId)
      if (tab)
        return tab.workspaceId === activeWs
      const rootId = tabMetadata.get(agentId)?.rootAgentId
      return Boolean(rootId && tabView.getAgentTab(rootId)?.workspaceId === activeWs)
    },
    refresh: () => setTurnEndTrigger(v => v + 1),
  })
  onCleanup(() => turnEndRefresh.dispose())

  const onlineWorkerIds = createMemo(() => {
    const set = new Set<string>()
    for (const worker of workerSection.workers()) {
      if (workerOnlineState(workerSection.workers(), worker.id) === true)
        set.add(worker.id)
    }
    return set
  })
  const branchOf = (workerId: string, workingDir: string) => {
    const key = repoKey(workerId, workingDir)
    return repoGitStore.branches.get(key)?.branch || repoGitStore.get(key)?.branch || ''
  }
  const draftComments = createDraftCommentsStore({
    workspaceId: () => workspace.activeWorkspaceId() ?? '',
    isWorkspaceArchived: () => {
      const wsId = workspace.activeWorkspaceId()
      return wsId ? isWorkspaceArchived(wsId) : false
    },
    tabs: () => tabView.all(),
    mruTabs: () => tabView.mruOrder(workspace.activeWorkspaceId() ?? ''),
    activeTab,
    visibleAgentIds,
    onlineWorkerIds,
    workerName: id => workerInfoStore.workerInfo(id)?.name || id,
    acceptsComposerText: (agentId) => {
      const request = controlStore.shownRequest(agentId)
      const group = controlStore.shownQuestionGroup(agentId)
      const currentPage = savedControlCurrentPage(request, group)
      return controlAcceptsComposerText(request, group, currentPage)
    },
    activityState: agentId => agentActivityStore.publishedState(agentId),
    checkoutOf: source => tabGitToplevelForKey(source, repoGitStore),
    branchOf,
    repoRootOf: (workerId, workingDir) => {
      const key = repoKey(workerId, workingDir)
      return repoGitStore.branches.get(key)?.repoRoot || repoGitStore.get(key)?.repoRoot || ''
    },
  })
  draftCommentsRef = draftComments
  onCleanup(auth.onAccountEnd(draftComments.clearAll))
  onCleanup(onStorageAccountChange(draftComments.clearAll))

  const providerStore = createAvailableProvidersStore()
  const sideChats = createSideChatsStore({
    workspaceId: () => workspace.activeWorkspaceId() ?? '',
    agents: createSideChatAgents({
      mruTabs: () => tabView.mruOrder(workspace.activeWorkspaceId() ?? ''),
      visibleAgentIds,
      checkout: source => tabGitToplevelForKey(source, repoGitStore),
      isWorkerOnline: workerId => onlineWorkerIds().has(workerId),
      isBusy: agentId => activityInterruptsWork(agentActivityStore.publishedState(agentId)),
      branchLabel: branchOf,
      providers: workerId => providerStore.records(workerId),
      isWorkspaceArchived: () => isWorkspaceArchived(workspace.activeWorkspaceId() ?? ''),
    }),
    generateId: randomUUID,
    ask: (workerId, request) => workerAgent.askSideChat(workerId, request),
    stop: (workerId, request) => workerAgent.stopSideChat(workerId, request),
    steps: (workerId, request, signal) => workerAgent.listSideChatSteps(workerId, request, { signal }),
    watch: watchSideChat,
    notify: showInfoToast,
  })
  onCleanup(auth.onAccountEnd(sideChats.clearAll))
  onCleanup(onStorageAccountChange(sideChats.clearAll))

  // One WatchWorkerPrivateEvents subscription per online Worker (plus any
  // Worker with placed tabs, pins, SSH gateways, or pending close waiters).
  // Drives workerOnline, workerInfoStore, Option 1b tabMetadata levels,
  // agentActivityStore, controlStore, repoGitStore, tabStatuses, tabTunnels,
  // sshHosts, and cross-device notifications.
  /** The Workers that sent their first state since the page loaded. */
  const [workersWithState, setWorkersWithState] = createSignal<ReadonlySet<string>>(new Set())
  const privateStreams = useWorkerPrivateStreams({
    activeTab,
    workers: workerSection.workers,
    pins,
    state: layoutState,
    view: tabView,
    metadata: tabMetadata,
    quakeStore,
    tabStatuses,
    tabTunnels,
    chatStore,
    agentSessionStore,
    workerOnline,
    workerStreamStatus,
    repoGit: repoGitStore,
    reviewMarks,
    draftComments,
    onSideChatsChanged: reportSideChatsChanged,
    agentActivityStore,
    controlStore,
    sshGatewayWorkerIds,
    sshHosts: sshHostsStore,
    settingsPendingAxes: agentId => settingsLoading.pendingAxes(agentId),
    onAgentSettled: agentSettled.onAgentSettled,
    onAgentCommandsRevision: (workerId, agentId) => {
      invalidateAgentCommandsCache(workerId, agentId)
    },
    onAutomationRunFailed: agentSettled.playAlertSound,
    onTerminalRunFinished: (tabId) => {
      if (canNotifyOnCompletion(tabId, AgentSettleCause.PROCESS_EXIT))
        agentSettled.playAlertSound(tabId)
    },
    onAgentTurnEnd: (_workerId, agentId) => turnEndRefresh.notify(agentId),
    onTerminalSignal: (_workerId, evt) => {
      const badgeDeps = {
        metadata: tabMetadata,
        selection,
        getActiveWorkspaceId: () => workspace.activeWorkspaceId(),
        visibleKeyForTile,
        view: tabView,
        isDetachedOnScreen: (terminalId: string) => {
          const entry = quakeStore.entryForTerminal(terminalId)
          return entry !== undefined && entry.open && activeQuakeKeyIdRef?.() === entry.keyId
        },
        detachedOwnerOf: quakeStore.badgeTabFor,
        revealTabById: (tabId: string) => {
          const tab = tabView.all().find(candidate => candidate.id === tabId)
          if (tab)
            revealTab(tab)
        },
        allowOsNotification: (tabId: string) => {
          const tab = tabView.getTerminalTab(tabId)
            ?? tabView.getAgentTab(tabId)
            ?? tabView.all().find(candidate => candidate.id === tabId)
          if (!tab)
            return true
          return tabView.attentionPolicyFor(tab).allowTerminalOsNotification
        },
      }
      if (evt.signal.case === 'notification')
        handleTerminalNotification(evt.terminalId, evt.signal.value, badgeDeps)
      else if (evt.signal.case === 'bell')
        handleTerminalBell(evt.terminalId, badgeDeps)
    },
    onWorkerOnlineChange: (workerId, online) => {
      if (online)
        resendUnsentSizesRef?.(workerId)
    },
    onTabAttention: (workerId, attention) => {
      tabAttentionAck.observeConfirmedAttention(workerId, attention)
    },
    onTabRemoved: (workerId, tabType, tabId) => {
      tabAttentionAck.pruneTab(workerId, tabType, tabId)
    },
    onWorkerBootstrapComplete: (workerId, _workerBootId, attentionSnapshot) => {
      setWorkersWithState(prev => new Set([...prev, workerId]))
      tabAttentionAck.reconcileWorkerBootstrap(
        workerId,
        attentionSnapshot.confirmedAttention,
        attentionSnapshot.openTabKeys,
      )
    },
    // A hoisted function declaration: the tab operations it calls exist only
    // further down, and a reveal arrives from an event, after they do.
    revealTab,
    onExternalTabReveal: tab => (navHistoryRef ? navHistoryRef.withCause('external', () => revealTab(tab)) : revealTab(tab)),
    revealWorkspace: handleSelectWorkspace,
    loadArchivedWorkspace: archivedWorkspaces.loadWorkspace,
    loadArchivedWorkspaceOfTab: async (tabId) => {
      await archivedWorkspaces.loadWorkspaceOfTab(tabId)
    },
  })

  // Streaming connection management (FULL content for visible tabs and active Quake panels)
  const workspaceConnection = useWorkspaceConnection({
    setCatalogFallback: (agentId, receipt) => setMissingCatalogs(agentId, receipt),
    chatStore,
    agentInputQueueStore,
    view: tabView,
    metadata: tabMetadata,
    terminalWatch: privateStreams.terminalWatch,
    controlStore,
    agentSessionStore,
    agentActivityStore,
    quakeStore,
    settingsLoading,
    repoGitStore,
    workerOnline,
    getActiveQuakeKeyId: () => activeQuakeKeyIdRef?.() ?? null,
    getActiveWorkspaceId: () => workspace.activeWorkspaceId(),
    visibleKeyForTile,
  })

  function wakeWorkerStreams(workerId: string): void {
    workspaceConnection.reconnectNow(workerId)
    privateStreams.reconnectNow(workerId)
  }

  // The code of the link that `leapmux daemon worker register` printed. It stays in the
  // address until the user closes the dialog. An account that proves its identity at a
  // provider leaves the app for that, and returns to this address.
  const workerApprovalCode = () => auth.workerTrustScope().userId
    ? stringParam(searchParams.registerWorker)
    : undefined

  // The authenticated layout currently has one route, `/`. If it gains another
  // route, this check keeps the setup invitation, automatic workspace selection,
  // and page title updates on the workspace route. The layout stream and tab
  // metadata hydration run for the account.
  const isWorkspaceRoute = createMemo(() => hasWorkspaceDesktopChrome(location.pathname))

  // Where a disposing terminal's scrollback lands. Registered once, here,
  // because `TerminalView` owns the xterm instances but must not know about the
  // store graph — the same seam as `setLayoutBridge`. Every teardown path routes
  // through `disposeTerminalInstance`, so a workspace switch, a tab close, a
  // cross-workspace move and a floating-window close all preserve the buffer.
  // `patchExisting`, not `patch`: this fires from `disposeTerminalInstance`, and
  // the view's unmount defers that to a microtask -- so for a terminal closed on
  // another device it runs AFTER the sweep already reclaimed the row. Creating
  // the row again would strand a full serialized scrollback that nothing can
  // ever retire, because the sweep retires an id once and it can never be live
  // again.
  // The sink also rewinds lastOffset to the parsed offset the serialized
  // screen actually covers: the live cursor can sit ahead of the parser (a
  // write is queued before it parses), and a remount would otherwise trim the
  // never-painted span of the next catch-up delta as "already rendered".
  setTerminalScreenSink((tabId, screen, parsedOffset) => tabMetadata.patchExisting(tabId, {
    screen,
    ...(parsedOffset !== undefined
      ? { lastOffset: parsedOffset }
      : {}),
  }))
  onCleanup(() => setTerminalScreenSink(null))

  // Archived workspace IDs for archive-aware fallback selection and BootSplash
  // readiness. Degrades to an empty set on a `listSections` error so a failed
  // section load never blocks cold boot or workspace selection.
  const archivedWorkspaceIds = createMemo<ReadonlySet<string>>(() => {
    if (sectionStore.state.error !== null)
      return new Set()
    const archivedSection = sectionStore.getArchivedSection()
    if (!archivedSection)
      return new Set()
    return new Set(sectionStore.getItemsForSection(archivedSection.id).map(i => i.workspaceId))
  })

  const selectableWorkspaceCount = createMemo(() => {
    const archived = archivedWorkspaceIds()
    if (archived.size === 0)
      return allWorkspaces().length
    let count = 0
    for (const ws of allWorkspaces()) {
      if (!archived.has(ws.id))
        count++
    }
    return count
  })

  // Prune stale IDs from `KEY_WORKSPACE_MRU` only when the authoritative
  // workspace list finishes loading, rather than on every workspace switch or
  // dialog toggle.
  createEffect(() => {
    if (!storageAligned())
      return
    if (!hubUserId() || !workspaceStore.state.loaded || workspaceStore.state.loading || workspaceStore.state.error)
      return
    if (!sectionStore.state.loaded || sectionStore.state.error)
      return
    pruneWorkspaceMru(workspaceIds())
  })

  // Active workspace object
  const activeWorkspace = createMemo(() => {
    const id = workspace.activeWorkspaceId()
    if (!id)
      return null
    return allWorkspaces().find(s => s.id === id) ?? null
  })

  function isWorkspaceArchived(workspaceId: string): boolean {
    const sectionId = sectionStore.getSectionForWorkspace(workspaceId)
    if (!sectionId)
      return false
    const section = sectionStore.state.sections.find(s => s.id === sectionId)
    return section?.sectionType === SectionType.WORKSPACES_ARCHIVED
  }

  const isActiveWorkspaceArchived = createMemo(() => {
    const workspaceId = workspace.activeWorkspaceId()
    return !!workspaceId && isWorkspaceArchived(workspaceId)
  })

  // Whether ONE NAMED workspace can be mutated. Per id, because a dialog can
  // act on a workspace that the user does not look at.
  //
  // A function declaration, not a const: the quake store is built above and
  // asks this on a cold open, so hoisting is what lets the definition stay
  // beside the memo it mirrors instead of moving hundreds of lines up. Same
  // reason `focusEditor` below is one.
  function isWorkspaceMutatableById(workspaceId: string): boolean {
    // An ABSENT workspace -- deleted remotely while a dialog holds its id --
    // is not mutatable. That is the same refusal archival earns, and the same
    // one the caller needs.
    //
    // The presence test lives here, not in `isWorkspaceMutatable`, which takes
    // an archived flag and answers about archival alone. This function holds
    // the id, so only it can test for presence.
    if (!allWorkspaces().some(w => w.id === workspaceId))
      return false
    return isWorkspaceMutatable(isWorkspaceArchived(workspaceId))
  }

  /**
   * Desktop runtime locality capabilities.
   *
   * Every sidebar menu and local-app surface pairs `localSolo` with the
   * worker's `autoRegistered` flag and the reactive Distributed `localWorkerId`
   * through `isLocalWorker`.
   *
   * Asked of the Rust shell rather than derived from the URL: under
   * `task dev-desktop` the webview points at http://localhost:4328, so a URL
   * check misclassifies a solo run as non-solo.
   */
  const desktopCapabilities = useDesktopCapabilities()
  const workerReconnect = createWorkerReconnect({
    section: workerSection,
    desktopCapabilities,
    workerTrustScope: auth.workerTrustScope,
    workspaceConnection,
    privateStreams,
    wakeWorkerStreams,
  })
  const localSolo = () => desktopCapabilities()?.localSolo ?? false
  const distributedLocalWorkerId = () => localWorkerId(desktopCapabilities())

  // Whether the active workspace can be mutated.
  //
  // The presence test is HERE and not inside `isWorkspaceMutatable`, which now
  // answers about archival alone. An absent workspace -- deleted remotely while
  // this client still marks it active -- takes no mutation either, and without
  // this test the memo answered `true` for it: no section means not archived.
  // `isWorkspaceMutatableById` makes the same test for the same reason.
  const isActiveWorkspaceMutatable = createMemo(() =>
    !!activeWorkspace() && isWorkspaceMutatable(isActiveWorkspaceArchived()),
  )

  const activeTabType = createMemo(() => activeTab()?.type ?? null)

  // Dynamic page title: `[tab title] · [workspace name] – LeapMux [Web|Desktop]`.
  createEffect(() => {
    if (!isWorkspaceRoute())
      return
    const ws = activeWorkspace()
    if (!ws) {
      setDashboardTitle()
      return
    }
    const item = displayedItem()
    const tabTitle = item?.kind === 'crdt'
      ? tabDisplayLabel(item.tab)
      : item?.kind === 'draft'
        ? draftTabLabel(item.draft)
        : undefined
    const title = workspaceTitles.titleOf(ws)
    if (title.kind === 'loading')
      onCleanup(setPendingWorkspaceTitle(workspaceTitleText(title), tabTitle))
    else
      setWorkspaceTitle(workspaceTitleText(title), tabTitle)
  })

  // Automatic Git status refreshes from AppShell wait until the active tab's
  // working tree is ready. See isTabReadyForGitStatus for the startup checks.
  const activeTabReady = createMemo(() => {
    const tab = activeTab() ?? undefined
    return !!tab && isTabReadyForGitStatus(tab, agentTabToInfo(tab))
  })

  // Get worker, working directory, and home directory from the currently active
  // tab. A function declaration, not a const: the turn-end gate above closes
  // over it and only ever calls it from a later event.
  function getCurrentTabContext(): TabContext {
    const tab = activeTab()
    if (!tab) {
      return {
        workerId: '',
        workingDir: '',
        homeDir: '',
        gitToplevel: '',
      }
    }
    const location = tabLaunchLocation(tab)
    return {
      ...location,
      homeDir: workerInfoStore.getHomeDir(location.workerId),
      gitToplevel: tab.gitToplevel ?? '',
    }
  }

  /** Where a new Automation starts. */
  function getAutomationStart(): LaunchLocation {
    const tab = activeTab()
    if (!tab)
      return { workerId: '', workingDir: '' }
    return lastingLaunchLocation(
      tab,
      { git: repoGitView(tab, repoGitStore), homeDir: workerInfoStore.getHomeDir(tab.workerId ?? '') },
      tabView.all().filter(other => tabScratchId(other) !== '').map(other => ({ workerId: other.workerId ?? '', workingDir: other.workingDir ?? '' })),
    )
  }

  // The Files tree selects the working directory of the active tab, and keeps a
  // file that the user selected over an update of the same tab (see
  // `followActiveTabSelection`).
  //
  // No `'~'` fallback: this feeds the tree's `selectedPath`, which it compares
  // against the absolute paths the worker reports. A tilde resolves only on
  // the worker, so it matches no node and selects nothing -- an empty string
  // says that with no pretence, and the tree then reveals its own
  // `revealPath` instead.
  const activeTabIdentity = createMemo(() => {
    const tab = activeTab()
    return tab
      ? tabKey(tab)
      : ''
  })
  // Only Files and its diff filters use this choice. Launch and terminal
  // commands keep reading the active tab's primary directory.
  const fileRoot = createMemo(() => {
    const tab = activeTab()
    if (tab?.type !== TabType.AGENT)
      return undefined
    const root = tabMetadata.get(tab.id)?.inspectedRoot
    return root && tab.additionalDirs?.includes(root)
      ? root
      : undefined
  })
  const inspectionDraft = () => {
    const item = displayedItem()
    return item?.kind === 'draft'
      ? item.draft
      : undefined
  }
  const fileRoots = createMemo(() => {
    const initialTab = activeTab()
    if (initialTab?.type !== TabType.AGENT || !initialTab.workingDir || !initialTab.additionalDirs?.length)
      return undefined
    const paths = [initialTab.workingDir, ...initialTab.additionalDirs]
    return {
      paths,
      choose: (path: string) => {
        if (activeTab()?.id === initialTab.id && paths.includes(path)) {
          pins.stopInspecting()
          tabMetadata.patch(initialTab.id, { inspectedRoot: path })
        }
      },
    }
  })
  const filesSelectionIdentity = createMemo(() => {
    const draft = inspectionDraft()
    return draft
      ? `draft:${draft.id}`
      : activeTabIdentity()
  })
  createEffect(on([filesSelectionIdentity, auth.storageAccount], () => {
    pins.stopInspecting()
  }, { defer: true }))
  // A file that opens from the list of files selects its tab without `handleTabSelect`, which would end the request.
  createEffect(on(filesSelectionIdentity, (shown) => {
    if (shown)
      endFocusRequestOfOtherTab(activeTab()?.id ?? '')
  }, { defer: true }))

  const draftInspectionTarget = createMemo(() => {
    const draft = inspectionDraft()
    if (draft?.phase !== 'editing' || draft.review || (draft.mode !== 'agent' && draft.mode !== 'terminal'))
      return undefined
    if (draft.scratch)
      return undefined
    const form = draft.forms[draft.mode]
    if (!form.workerId || !form.workingDir || form.directoryChoice === 'suggested')
      return undefined
    if (form.checkoutPinId) {
      if (!pins.ready(form.checkoutPinId))
        return undefined
      return pins.forWorkspace(draft.workspaceId).find(pin =>
        pin.pinId === form.checkoutPinId && pin.workerId === form.workerId && pin.path === form.workingDir,
      )
    }
    return {
      workerId: form.workerId,
      path: form.workingDir,
      gitToplevel: '',
      pinId: undefined,
    }
  })
  const inspectedPin = createMemo(() => {
    const pin = pins.inspected()
    if (pin && (!inspectionDraft() || pin.pinId === draftInspectionTarget()?.pinId))
      return pin
    return undefined
  })
  const filesContext = createMemo<TabContext>(() => {
    const location = inspectedPin() ?? draftInspectionTarget()
    if (location) {
      return {
        workerId: location.workerId,
        workingDir: location.path,
        gitToplevel: location.gitToplevel ?? '',
        homeDir: workerInfoStore.getHomeDir(location.workerId),
      }
    }
    const ctx = getCurrentTabContext()
    const choice = fileRoot()
    if (choice && choice !== ctx.workingDir && fileRoots()?.paths.includes(choice))
      return { ...ctx, workingDir: choice, gitToplevel: '' }
    return ctx
  })
  const activeWorkingDir = createMemo(() => filesContext().workingDir)
  const getLocalActiveWorkingDir = () => {
    const { workingDir, workerId } = getCurrentTabContext()
    return workingDir && isLocalWorker(workerSection.workers(), workerId, localSolo(), distributedLocalWorkerId())
      ? workingDir
      : undefined
  }
  const activeTabFilePath = createMemo(() => {
    const tab = activeTab()
    return tab?.type === TabType.FILE
      ? tab.filePath ?? ''
      : ''
  })
  followActiveTabSelection({
    activeTabKey: filesSelectionIdentity,
    workingDir: activeWorkingDir,
    activeFilePath: activeTabFilePath,
    selection: fileTreePath,
    setSelection: setFileTreePath,
  })

  function filesRepoKey(ctx: TabContext) {
    const pin = inspectedPin()
    if (pin?.gitToplevel)
      return repoKey(pin.workerId, pin.path)
    const tab = pin || fileRoot() || inspectionDraft()
      ? { workerId: ctx.workerId }
      : activeTab() ?? {}
    return focusedRepoKeyFromTab(tab, ctx, repoGitStore)
  }

  // Refresh the selected Files root after the active tab starts, its turn
  // ends, or the user changes the inspection target.
  const refreshGitStatusForActiveTab = () => {
    if (inspectedPin()) {
      void pins.refreshInspection()
      return
    }
    // Git status can run repository filters. Browsing a draft folder
    // must wait for an explicit Files refresh or Inspect changes.
    if (!activeTabReady())
      return
    const ctx = filesContext()
    const path = gitStatusProbePath(ctx)
    const key = filesRepoKey(ctx)
    if (ctx.workerId && path) {
      void repoGitStore.refresh(ctx.workerId, path, key !== undefined
        ? { repoKey: key }
        : {})
    }
  }

  // Refresh git file status when a turn ends.
  createEffect(on(
    () => turnEndTrigger(),
    (_, prev) => {
      if (prev === undefined)
        return
      refreshGitStatusForActiveTab()
    },
  ))

  createEffect(() => repoGitStore.setFocusedKey(filesRepoKey(filesContext())))

  const [leftSidebarVisible, setLeftSidebarVisible] = createSignal(true)
  const [rightSidebarVisible, setRightSidebarVisible] = createSignal(true)

  // Imperative refs for editor/scroll/sidebar callbacks. Each child
  // registers its impl via `.set(fn)`; readers invoke via `ref()?.()`.
  const toggleLeftSidebarRef = createImperativeRef<() => void>()
  const toggleRightSidebarRef = createImperativeRef<() => void>()
  const expandLeftSidebarRef = createImperativeRef<() => void>()
  const expandRightSidebarRef = createImperativeRef<() => void>()
  const [directoryReveal, setDirectoryReveal] = createSignal<DirectoryRevealRequest | undefined>(undefined)
  let directoryRevealNonce = 0
  const expandSectionBySide = new Map<Sidebar, (sectionId: string) => void>()
  const workspaceCreation = useWorkspaceCreation({
    sectionStore,
    titles: workspaceTitles,
    drafts,
    layout: layoutStore,
    loadWorkspaces,
    loadSections,
    selectionIntent: () => selectionIntent,
    select: handleSelectWorkspace,
    clearSelection: () => {
      closeMobileOverlay()
      switchWorkspace(null)
    },
    startLink: {
      requested: () => searchParams.newWorkspace === 'true',
      workerId: () => stringParam(searchParams.workerId),
      clear: () => setSearchParams({ newWorkspace: undefined, workerId: undefined }, { replace: true }),
    },
    draftsLoaded,
  })
  const liveWorkspaces = createMemo(() => allWorkspaces().filter(({ id }) => !isWorkspaceArchived(id)))
  const repositories = createMemo(() => repositoriesOf(repoGitStore.repos()))
  let openMemoryFile: ((workerId: string, path: string, workingDir: string) => void) | undefined
  let resolveMemorySelectionDestination: ((source?: SelectionSource) => SelectionDestination | undefined) | undefined
  let activateMentionInShell: ((req: Parameters<Parameters<typeof provideMentionActivation>[0]['activate']>[0]) => void) | undefined
  const allLiveTabs = (): Tab[] => liveWorkspaces().flatMap(ws => tabView.forWorkspace(ws.id))
  const workerNameOf = (workerId?: string): string | undefined => {
    if (!workerId)
      return undefined
    return workerInfoStore.getName(workerId) || undefined
  }
  // Preferences and the memory view render beside the shell, so they read this from a module.
  provideMentionActivation({
    activate: req => activateMentionInShell?.(req),
    resolveMetadata: (mention, label) => {
      if (isTabMentionKind(mention.kind)) {
        const tab = allLiveTabs().find(t => t.id === mention.id)
        if (!tab) {
          return {
            workerName: workerNameOf(mention.params.worker),
            available: false,
            unavailableReason: 'Tab is closed',
          }
        }
        const workerOnline = !tab.workerId || isWorkerKnownOnline(workerSection.workers(), tab.workerId)
        return {
          title: tabDisplayLabel(tab),
          workerName: workerNameOf(tab.workerId),
          available: workerOnline,
          unavailableReason: workerOnline ? undefined : 'Worker is offline',
        }
      }
      if (mention.kind === 'worker') {
        const worker = workerSection.workers().find(w => w.id === mention.id)
        const online = Boolean(worker && isWorkerKnownOnline(workerSection.workers(), worker.id))
        return {
          title: workerNameOf(mention.id) ?? label,
          available: online,
          unavailableReason: worker ? (online ? undefined : 'Worker is offline') : 'Worker not found',
        }
      }
      if (mention.kind === 'workspace') {
        const title = workspaceTitle(mention.id)
        return {
          title: title ?? label,
          available: title !== undefined,
          unavailableReason: title === undefined ? 'Workspace not found' : undefined,
        }
      }
      if (mention.kind === 'memory') {
        const entry = memoryStore.entries().find(e => e.entryId === mention.id)
        return {
          title: entry?.entry?.title || label,
          available: Boolean(entry),
          unavailableReason: entry ? undefined : 'Memory entry unavailable',
        }
      }
      if (mention.kind === 'automation') {
        const found = automationsStore.find(mention.id)
        return {
          title: found?.automation.name || label,
          workerName: workerNameOf(found?.workerId ?? mention.params.worker),
          available: Boolean(found),
          unavailableReason: found ? undefined : 'Automation not found',
        }
      }
      if (mention.kind === 'file' || mention.kind === 'dir') {
        const workerId = mention.params.worker
        if (workerId && !isWorkerKnownOnline(workerSection.workers(), workerId)) {
          return {
            workerName: workerNameOf(workerId),
            available: false,
            unavailableReason: 'Worker is offline',
          }
        }
        return {
          workerName: workerNameOf(workerId),
          available: true,
        }
      }
      return {
        workerName: workerNameOf(mention.params.worker),
        available: true,
      }
    },
    insertSkillIntoComposer: (name) => {
      const { initial } = resolvePaletteSkillTargets()
      if (initial?.kind !== 'active-agent') {
        showInfoToast('Select an agent tab to insert the skill.')
        return
      }
      void loadAgentCommands(skillTargetToCompletionContext(initial)).then(({ commands }) => {
        const skill = agentCommandsToPaletteSkills(commands).find(item => item.command.name === name)
        if (!skill || skill.disabled || activeTab()?.id !== initial.agentId) {
          showInfoToast('This skill is unavailable in the active composer.')
          return
        }
        handlePreparePaletteSkill(skill, initial)
      }).catch((err: unknown) => showWarnToast('Could not load the skills for this agent.', err))
    },
  })
  // oxlint-disable-next-line solid/reactivity -- module-level provider callback read inside completion resolution
  provideCompletionMentions(() => {
    const out: CompletionMentionEntity[] = []
    const activeWsId = workspace.activeWorkspaceId()
    for (const tab of allLiveTabs()) {
      if (tab.type === TabType.ARTIFACT && tab.artifactAddress?.ref) {
        const { artifactId, revisionId } = tab.artifactAddress.ref
        out.push({ kind: 'artifact', id: artifactId, label: tabDisplayLabel(tab), workerId: tab.workerId, params: { rev: revisionId } })
      }
      if (tab.type === TabType.ARTIFACT_GROUP && tab.artifactGroupAddress?.ref)
        out.push({ kind: 'artifact-group', id: tab.artifactGroupAddress.ref.groupId, label: tabDisplayLabel(tab), workerId: tab.workerId })
      out.push({
        kind: tabMentionKind(tab.type),
        id: tab.id,
        label: tabDisplayLabel(tab),
        detail: tab.workingDir || undefined,
        workerId: tab.workerId || undefined,
        boost: tab.workspaceId === activeWsId ? 150 : 0,
      })
    }
    for (const ws of liveWorkspaces()) {
      out.push({
        kind: 'workspace',
        id: ws.id,
        label: workspaceTitle(ws.id) || ws.id,
        boost: ws.id === activeWsId ? 120 : 0,
      })
    }
    for (const w of workerSection.workers()) {
      const name = workerNameOf(w.id) || w.id
      out.push({
        kind: 'worker',
        id: w.id,
        label: name,
        detail: isWorkerKnownOnline(workerSection.workers(), w.id) ? 'Online' : 'Offline',
      })
    }
    for (const entry of memoryStore.entries()) {
      if (!entry.entry)
        continue
      out.push({
        kind: 'memory',
        id: entry.entryId,
        label: entry.entry.title || entry.entryId,
        detail: entry.entry.text.slice(0, 80) || undefined,
      })
    }
    for (const role of memoryStore.roles()) {
      if (role.deleted)
        continue
      out.push({
        kind: 'role',
        id: role.roleId,
        label: role.role?.name || role.roleId,
        detail: role.role?.whenToUse || undefined,
      })
    }
    for (const repo of Object.values(repoGitStore.repos())) {
      if (repo.branch) {
        out.push({
          kind: repo.isWorktree ? 'worktree' : 'branch',
          id: repo.isWorktree ? repo.toplevel : repo.branch,
          label: repo.branch,
          detail: repo.toplevel,
          workerId: repo.workerId,
          params: repo.isWorktree
            ? { branch: repo.branch }
            : { dir: repo.toplevel },
        })
      }
    }
    for (const item of automationsStore.all()) {
      out.push({
        kind: 'automation',
        id: item.automation.automationId,
        label: item.automation.name || item.automation.automationId,
        workerId: item.workerId,
      })
    }
    return out
  })
  provideMemoryShell({
    activeWorkspaces: () => workspaceStore.state.workspaces.map(row => ({ id: row.id, title: workspaceTitleText(workspaceTitles.titleOf(row)) })),
    workspaceTitle,
    workspacesLoaded: () => workspaceStore.state.loaded,
    repositories,
    incorporate: (repository, keys) => workspaceCreation.startWorkspace({
      mode: 'agent',
      startPoint: checkoutOf(repoGitStore.repos(), keys, id => isWorkerKnownOnline(workerSection.workers(), id)),
      incorporateMemoryOf: repository,
    }),
    tidyMemory: (workerId, spec) => newAutomation({ workerId, spec }),
    openTidyRuns: automation => openAutomationDialog({ kind: 'runs', automation }),
    activeFolder: () => {
      const tab = activeTab()
      if (!tab?.workerId || !tab.workingDir)
        return undefined
      if (tab.type === TabType.AGENT && tab.scratchId)
        return undefined
      return { workerId: tab.workerId, directory: tab.workingDir }
    },
    openFile: (workerId, path, workingDir) => {
      openMemoryFile?.(workerId, path, workingDir)
    },
    resolveSelectionDestination: source => resolveMemorySelectionDestination?.(source),
  })
  const memoryNames = createMemoryNames(memoryStore)
  const workspaceRepositories = createWorkspaceRepositories({
    workspaceIds: () => liveWorkspaces().map(({ id }) => id),
    tabsOf: id => tabView.forWorkspace(id),
    pinsOf: pins.forWorkspace,
    isPinned: id => liveWorkspaces().some(row => row.id === id && row.pinned),
    automationRepository: (id) => {
      const automation = workspaceTitles.automationOf({ id })
      return automation && {
        automationId: automation.automationId,
        repositoryKey: automationsStore.find(automation.automationId)?.automation.repositoryKey ?? null,
      }
    },
    repoGitStore,
    linkedWith: memoryNames.linkedWith,
  })
  const attentionSettled = createAttentionSettled({
    workers: workerSection.workers,
    workersLoaded: workerSection.workersLoaded,
    hasState: id => workersWithState().has(id),
    memoryLoaded: () => memoryStore.status().kind !== 'loading',
  })
  onCleanup(auth.onAccountEnd(workspaceCreation.reset))
  onCleanup(auth.onAccountEnd(closeAutomationForm))
  onCleanup(auth.onAccountEnd(closeAutomationDialog))
  onCleanup(onStorageAccountChange(workspaceCreation.reset))

  // Keep the active workspace pointed at one this user actually has. Runs on
  // load (nothing selected yet -> reopen where they left off) and whenever the
  // list changes underneath the selection (a delete locally or from another
  // device -> fall back to the next non-archived MRU sibling, or to nothing
  // when only archived or zero workspaces remain). Since the URL no longer
  // carries a workspace id, this effect is the whole of that policy;
  // `resolveActiveWorkspace` holds the reasoning, including why an incomplete
  // or failed load must never move the user.
  //
  // This serializes a cold load behind `listWorkspaces` and `listSections`:
  // nothing activates until both lists prove which non-archived workspaces
  // belong to this user. Adopting the saved id optimistically would recover
  // that wait and is deliberately not done — a stale id would address a
  // workspace the user no longer has, turning a silent fallback into a
  // permission-denied toast on every cold start.
  createEffect(() => {
    if (!isWorkspaceRoute())
      return
    // The user starts something new, so the launcher shows and no workspace is open.
    if (workspaceCreation.startingWorkspace())
      return
    if (!storageAligned())
      return
    const uid = hubUserId()
    const sectionsReady = sectionStore.state.loaded && !sectionStore.state.loading
    const archived = archivedWorkspaceIds()
    const active = workspace.activeWorkspaceId()
    const needsFallback = Boolean(uid)
      && workspaceStore.state.loaded
      && !workspaceStore.state.loading
      && !workspaceStore.state.error
      && sectionsReady
      && (!active || !allWorkspaces().some(w => w.id === active))
    const decision = resolveActiveWorkspace({
      activeWorkspaceId: active,
      userId: uid,
      workspaces: allWorkspaces(),
      workspaceState: workspaceStore.state,
      archivedWorkspaceIds: archived,
      sectionsReady,
      // Read workspace MRU only when fallback selection is actually needed so
      // routine workspace switches skip cloning and sanitizing `KEY_WORKSPACE_MRU`.
      savedWorkspaceIds: needsFallback
        ? readWorkspaceMru()
        : [],
    })
    switch (decision.kind) {
      case 'keep':
        break
      case 'adopt':
        switchWorkspace(decision.workspaceId)
        break
      case 'clear':
        switchWorkspace(null)
        break
      default:
        assertNever(decision)
    }
  })

  const [pendingRepoReveal, setPendingRepoReveal] = createSignal<string>()

  createEffect(() => {
    const id = pendingRepoReveal()
    if (!id)
      return
    if (!workspaceRepositories.enabled() || workspace.activeWorkspaceId() !== id) {
      setPendingRepoReveal(undefined)
      return
    }
    if (!workspaceRepositories.hasResolvedFolders(id))
      return
    untrack(() => {
      setPendingRepoReveal(undefined)
      workspaceRepositories.reveal(id)
    })
  })

  createEffect(() => {
    const workspaceId = workspaceCreation.workspaceToReveal()
    // The user stream can deliver the assignment while a section read is pending.
    if (!workspaceId || !sectionStore.getSectionForWorkspace(workspaceId) || workspaceStore.state.loading || sectionStore.state.error || workspaceStore.state.error)
      return
    const row = allWorkspaces().find(w => w.id === workspaceId)
    if (!row || workspace.activeWorkspaceId() !== workspaceId)
      return
    const section = sectionStore.getInProgressSection()
    if (!section)
      return
    untrack(() => {
      const current = sectionStore.captureSectionAccount()
      workspaceCreation.clearReveal()
      expandSectionBySide.get(section.sidebar)?.(section.id)
      setWorkspacesExpanded([row.id], true)
      const query = sectionFilterQuery(section.id) ?? ''
      if (workspaceRepositories.enabled()) {
        if (workspaceRepositories.hasResolvedFolders(row.id))
          workspaceRepositories.reveal(row.id)
        else
          setPendingRepoReveal(row.id)
      }
      if (!filterWorkspaces([row], query, workspaceTitles.titleOf, workspaceRepositories.searchableNames).length) {
        showInfoToast('The section filter hides the new workspace.', {
          label: 'Reveal',
          run: () => {
            if (current() && sectionFilterQuery(section.id) === query)
              setSectionFilterQuery(section.id, '')
          },
        })
      }
    })
  })
  const registerExpandSection = (side: Sidebar, fn: (sectionId: string) => void): (() => void) => {
    expandSectionBySide.set(side, fn)
    return () => {
      if (expandSectionBySide.get(side) === fn)
        expandSectionBySide.delete(side)
    }
  }
  const focusEditorRef = createImperativeRef<EditorFocusRequest>()
  const getScrollStateRef = createImperativeRef<() => SavedViewportScroll | undefined>()
  const forceScrollToBottomRef = createImperativeRef<() => void>()
  const [centerPanelHeight, setCenterPanelHeight] = createSignal(0)
  const agentComposerActionStates = createAgentComposerActionStateStore()

  const isWorkerAvailableForLaunch = (workerId: string) =>
    workerOnlineState(workerSection.workers(), workerId) === true && workerOnline.isOnline(workerId)

  const takeOverIfDelegated = (tab: Tab) => {
    if (!isWorkspaceMutatableById(tab.workspaceId))
      return
    if (effectiveTabAttentionMode(tab) !== TabAttentionMode.DELEGATED)
      return
    promoteTabToNormalWithAck(tab, tabAttentionAck, tabMetadata)
  }

  const agentOps = useAgentOperations({
    providerStore,
    creation,
    agentSessionStore,
    agentInputQueueStore,
    chatStore,
    controlStore,
    agentActivityStore,
    view: tabView,
    metadata: tabMetadata,
    selection,
    getActiveWorkspaceId: () => workspace.activeWorkspaceId(),
    settingsLoading,
    isActiveWorkspaceMutatable,
    activeWorkspace,
    getCurrentTabContext,
    isWorkerAvailableForLaunch,
    openAgentDraft,
    setNewAgentLoadingProvider,
    focusEditor,
    forceScrollToBottom: () => forceScrollToBottomRef()?.(),
    releaseAgentComposerActionState: agentComposerActionStates.releaseAgent,
    onDirectInput: takeOverIfDelegated,
  })

  // Late-bound so Ctrl+D on an exited terminal routes through tabOps.handleTabClose
  // (preserving worktree confirmation, focus migration, undo toast, and offline handling).
  let closeExitedTerminalTab: ((tab: TerminalTab) => Promise<boolean>) | undefined

  // Terminal operations hook
  const termOps = useTerminalOperations({
    creation,
    view: tabView,
    metadata: tabMetadata,
    activeWorkspace,
    isActiveWorkspaceMutatable,
    getCurrentTabContext,
    isWorkerAvailableForLaunch,
    openTerminalDraft,
    setNewTerminalLoading: () => {},
    setNewShellLoading,
    isQuakeTerminal: terminalId => quakeStore.isQuakeTerminal(terminalId),
    isWorkerStreamOnline: workerOnline.isOnline,
    onCloseExitedTab: tab => closeExitedTerminalTab?.(tab),
    onDirectInput: takeOverIfDelegated,
  })
  resendUnsentSizesRef = termOps.resendUnsentSizes

  // One definition of "this tab's registry rows", and one instance of it. The
  // tab chip and the close guard must not scope the same question differently,
  // so the renderer takes this object rather than building a second one from
  // hand-copied deps.
  const taskScope = createTabTaskScope({
    getAgentTab: (id: string) => tabView.getAgentTab(id),
    tasksForRoot: (rootId: string) => chatStore.backgroundTasks.get(rootId),
  })

  // The close guard asks the Worker for exact root-agent activity and running
  // terminal processes. The published activity in the reply updates the
  // display. The task scope supplies titles for agent warnings.
  const busyProbe = createTabBusyProbe({
    tasksFor: taskScope.tasksForTab,
    seedActivity: agentActivityStore.seedPublished,
  })

  // Tab operations (select, close, file open, worktree confirm).
  // Owns the LastTabConfirmDialog because the close-flow drives it; hoist
  // the handle into the shared `dialogs` record so AppShellDialogs sees
  // one flat dialog map.
  const utilityPanes = createUtilityPanes()
  const tabOps = useTabOperations({
    closeGuard: utilityPanes.guard,
    onCheckoutRemoved: pins.checkoutRemoved,
    onScratchClosed,
    onTabsClosed: (wsId, items, o) => closedTabReopen.recordClosedItems(wsId, items, o),
    openBrowserDraft,
    openComputerDraft,
    pins,
    creation,
    busyProbe,
    view: tabView,
    metadata: tabMetadata,
    selection,
    chatStore,
    layoutStore,
    floatingWindowStore,
    agentOps,
    termOps,
    activeTab: () => activeTab() ?? undefined,
    getCurrentTabContext,
    focusEditor,
    getScrollState: () => getScrollStateRef()?.(),
    getActiveWorkspaceId: () => workspace.activeWorkspaceId() ?? undefined,
    visibleKeyForTile,
    diffView: preferences.diffView,
    reviewBaseRef: (folder) => {
      const checkout = checkoutKeyOfFolder(folder, repoGitStore)
      return checkout
        ? reviewBaseOf(checkout)
        : ''
    },
    workerOnlineState: workerId => workerOnlineState(workerSection.workers(), workerId),
    onlineWorkerIds: () => onlineWorkerIdSet(workerSection.workers()),
    isWorkspaceArchived,
    onArchivedPreview: (preview) => {
      if (isMobileLayout())
        closeMobileOverlay()
      archivedPreviewDialog.open(preview)
    },
    onFocusExistingTab: () => archivedPreviewDialog.close(),
    withNavigationCause: (cause, fn) => (navHistoryRef ? navHistoryRef.withCause(cause, fn) : fn()),
    onFileNavigationTarget: (tab, target, runReveal) => {
      const sub = target.lineRange || target.fragment
        ? {
            kind: 'file' as const,
            filePath: tab.filePath,
            ...(target.lineRange ? { lineRange: target.lineRange } : {}),
            ...(target.fragment ? { fragment: target.fragment } : {}),
          }
        : undefined
      if (runReveal) {
        if (sub && navHistoryRef)
          navHistoryRef.withArrivalSubLocation(tab, sub, runReveal)
        else
          runReveal()
        return
      }
      if (sub)
        navHistoryRef?.recordSubLocationJump(tab, sub)
    },
  })

  const sideChatHost: SideChatHost = {
    openInTab: (workerId, chatId) => tabOps.handleOpenSideChatsTab({ workerId, chatId }),
    showSource: chatId => showSideChatSource(chatId, { sideChats, jumpToAnchor }),
    workers: () => workerSection.workers().map(({ id }) => ({
      workerId: id,
      name: workerInfoStore.getName(id) || id,
      online: onlineWorkerIds().has(id),
    })),
    isWorkspaceArchived,
    isWorkspaceWritable: isWorkspaceMutatableById,
  }
  provideMemoryTabOpener((target) => {
    const folder = target.folder ?? memoryShell()?.activeFolder?.()
    closeMobileOverlay()
    return tabOps.openMemoryTab(folder ? { ...target, folder } : target)
  })
  provideAutomationTabOpener((ref, mode) => {
    closeMobileOverlay()
    return tabOps.openAutomationTab(ref, mode, showWorkspace)
  })
  closeExitedTerminalTab = tab => tabOps.handleTabClose(tab)
  openMemoryFile = (workerId, path, workingDir) => void tabOps.handleFileOpen(path, undefined, { workerId, workingDir })

  /**
   * Focus the composer, unless a tab rename is open.
   *
   * ONE GUARD FOR EVERY AUTOMATIC FOCUS OF THE EDITOR, at the source rather than
   * at each caller. The inline rename input lives in the tab strip, and the
   * shell focuses the composer on its own after a new agent, after a dialog
   * closes and after the editor finishes building -- each of which would take
   * the keyboard from a rename in progress. Guarding here means a new caller
   * inherits the rule instead of having to know about it.
   *
   * A rename no longer COMMITS on a focus steal (see `TabBar`), so this is about
   * the caret rather than the text: without it the user's next keystrokes go to
   * the composer while the rename input still sits open on screen.
   *
   * Deliberately not `untrack`ed: every caller is an event handler or a
   * `requestAnimationFrame`, so this read is outside a tracked scope already.
   */
  // Filled in once `tileRenderer` exists, matching `activeQuakeKeyIdRef` above.
  let isFocusedChatOutlineOpenRef: (() => boolean) | undefined

  const isMobileOverlayOpen = () => isMobileLayout() && mobileOverlay() !== 'none'

  // Hoist this declaration so the hooks above can receive it during setup.
  // Callers invoke it after tabOps is initialized.
  // Checking tab rename, an open chat outline, and open mobile overlays keeps
  // automatic composer focus from stealing focus or raising the soft keyboard
  // behind an open sidebar or tab sheet.
  function focusEditor(isCurrent?: () => boolean): void {
    if (tabOps.isTabEditing() || isFocusedChatOutlineOpenRef?.() || isMobileOverlayOpen())
      return
    focusEditorRef()?.(isCurrent)
  }
  // Build the final dialog map now that tabOps owns its handle.
  const dialogs: AppShellDialogStates = {
    confirmDeleteWs: confirmDeleteWsDialog,
    confirmDeleteAutomation: confirmDeleteAutomationDialog,
    confirmArchiveWs: confirmArchiveWsDialog,
    confirmArchiveCheckout: confirmArchiveCheckoutDialog,
    confirmEmptyArchive: confirmEmptyArchiveDialog,
    lastTabConfirm: tabOps.lastTabConfirmDialog,
    busyTabConfirm: tabOps.busyTabConfirmDialog,
    keyPinConfirm: keyPinConfirmDialog,
    confirmLink: confirmLinkDialog,
    setGoal: setGoalDialog,
    changeBranch: changeBranchDialog,
    deleteBranch: deleteBranchDialog,
    reparentTab: reparentDialog,
    openChildFile: openChildFileDialog,
    openChildArtifact: openChildArtifactDialog,
    archivedPreview: archivedPreviewDialog,
    commandPalette: commandPaletteDialog,
    promptReview: promptReviewDialog,
  }
  // Bind the closing-agent check now that tabOps is available.
  isAgentClosing = (agentId: string) =>
    tabOps.closingTabKeys().has(tabKey({ type: TabType.AGENT, id: agentId }))

  // Fetch the worker-side half of a workspace's tabs: titles, agent status,
  // terminal screens, git fields. Structure needs no fetching — the projection
  // has every workspace's tabs already — so this is only ever about what the
  // Hub layout does not carry.
  //
  // `useTabHydrators` above already covers this, for EVERY workspace: its
  // predicates run over `view.all()`, which is the whole projection now, and it
  // carries the inflight-dedupe and per-worker exponential backoff that a
  // fetch-on-activation effect does not. Adding a second, unguarded path here
  // meant a worker that was still handshaking got hammered on every reactive
  // tick until it closed the channel, which took the page down with it.
  //
  // So there is nothing left to trigger per workspace, and no `onExpandWorkspace`
  // fetch: expanding a sidebar row reveals tabs the hydrator is already working
  // on.

  // Has the layout bootstrap delivered this workspace? Shared by the restore and
  // the persistence writers so the two cannot disagree: whatever the reader
  // waits for is exactly what the writer waits for, and no third signal can let
  // one run without the other. See `useTabPersistence`'s module doc.
  const hasWorkspace = (wsId: string) => Boolean(projection()?.workspaces.has(wsId))
  const hasProjectedTree = (wsId: string) => layoutStore.hasProjectedTreeFor(wsId)
  // Memoized because `layoutState()` returns a new object for each layout change
  // (about 60 per second during a ratio drag). The memo stops those changes from
  // reaching the sweep and persistence effects.
  const isBootstrapped = createMemo(() =>
    storageAligned()
    && userEvents.bootstrapped()
    && layoutState()?.userId === hubUserId(),
  )

  const resolvePendingReason = (workerId: string): PendingReason => {
    const hubState = workerOnlineState(workerSection.workers(), workerId)
    if (hubState === false)
      return 'offline'
    if (workerSection.workersLoaded() && hubState === undefined)
      return 'unavailable'
    const streamStatus = privateStreams.workerStreamStatus(workerId)
    if (streamStatus === 'key_pin_rejected')
      return 'key_pin_rejected'
    const notice = workerSection.buildNoticeFor(workerId)
    if (notice)
      return notice
    if (streamStatus === 'stalled')
      return 'stalled'
    if (privateStreams.isWorkerStreamPersistentlyDisconnected(workerId) && !channelManager.fatalCloseInfo())
      return 'disconnected'
    return 'loading'
  }

  // Both sidebar copies and the tile views share one owner for each workspace.
  const orders = new Map<string, { order: WorkspaceTabOrder, dispose: () => void }>()
  function clearOrders() {
    for (const entry of orders.values())
      entry.dispose()
    orders.clear()
  }
  onCleanup(clearOrders)
  onCleanup(auth.onAccountEnd(clearOrders))
  createEffect(() => {
    const workspaces = workspaceIds()
    for (const [id, entry] of orders) {
      if (!workspaces.has(id)) {
        entry.dispose()
        orders.delete(id)
      }
    }
  })
  function getWorkspaceTabOrder(id: string): WorkspaceTabOrder {
    const found = orders.get(id)
    if (found)
      return found.order
    const entry = createRoot((dispose) => {
      const resolvedPins = () => pins.forWorkspace(id)
      const order = createWorkspaceTabOrder({
        workspaceId: id,
        get tabs() { return tabView.forWorkspace(id) },
        repoGitStore,
        workerInfoFn: workerSection.workerInfoFn,
        resolvePendingReason,
        pins: resolvedPins,
      }, {
        synced: isBootstrapped,
        workers: registeredWorkers,
        online: worker => isWorkerKnownOnline(workerSection.workers(), worker) && canReadCheckoutWorker(worker),
        pinsPending: () => pins.pendingAddition(id) || retryablePinEdits().some(edit => edit.workspaceId === id),
        pins: resolvedPins,
        hydrated: tab => tabMetadata.get(tab)?.hydrated === true,
        checkoutRoot: tab => tabMetadata.get(tab)?.checkoutRoot,
        setRoot: (tab, checkoutRoot) => tabMetadata.patch(tab, { checkoutRoot }),
        refreshPins: pins.resolvePins,
        discoverCheckouts: checkoutDiscovery.read,
        discoveryGeneration: checkoutDiscovery.generation,
      })
      return { order, dispose }
    })
    orders.set(id, entry)
    return entry.order
  }
  provideWorkspaceOrder(() => getWorkspaceTabOrder)

  delegatedFailOpen.useAlerts({
    isLayoutBootstrapped: isBootstrapped,
    isWorkerBootstrapped: workerStreamStatus.hasBootstrapped,
    isSnoozed: (agentId) => {
      const tab = tabView.getAgentTab(agentId)
      return tab !== undefined && isTabSnoozed(tab, Date.now())
    },
    onFailOpenActivated: agentSettled.playAlertSound,
  })

  const launcher = useLauncher({
    metadata: tabMetadata,
    drafts,
    pins,
    view: tabView,
    selection,
    layout: layoutStore,
    focusTile: (tileId, workspaceId) => {
      focusTileShared(layoutStore, floatingWindowStore, tileId, workspaceId)
      if (isMobileLayout())
        closeMobileOverlay()
    },
    creation,
    activeWorkspace: workspace.activeWorkspaceId,
    workspaceLabel: workspaceTitle,
    writable: isWorkspaceMutatableById,
    ready: () => isBootstrapped() && sectionStore.state.loaded && !sectionStore.state.loading && !sectionStore.state.error && workspaceStore.state.loaded && !workspaceStore.state.loading && !workspaceStore.state.error,
    retry: workspaceCreation.refresh,
    selectWorkspace: handleSelectWorkspace,
    selectTab: tabOps.handleTabSelect,
    openChildFile: target => openChildFileDialog.open({
      tileId: target.tileId,
      expectedLeafRev: target.expectedLeafRev,
      workspaceId: target.workspaceId,
      workerId: target.workerId,
      workingDir: target.workingDir,
      path: '',
      focusedTabId: target.parentTabId ?? undefined,
      initialPlacement: target.parentTabId === null
        ? 'top-level'
        : 'child',
      exactWorker: true,
    }),
    browser: tabOps.submitBrowserDraft,
    computer: tabOps.submitComputerDraft,
    ensureWorkspace: workspaceCreation.ensureWorkspaceForDraft,
    onDraftClosed: (draft, atts, closeOpts) => closedTabReopen.recordClosedDraft(draft, atts, closeOpts),
    closedTabs,
    onDismissUndoToast: entryId => closedTabReopen.dismissUndoToastForEntry(entryId),
    onDraftPromoted: (draftId, tab) => navHistoryRef?.promoteDraftToTab(draftId, tab),
  })

  const openSubagentDeps = {
    view: tabView,
    layoutStore,
    hasFloatingTile: (tileId: string) => floatingWindowStore.getWindowForTile(tileId) !== null,
    selection,
    metadata: tabMetadata,
    speculativeTabs: () => getLayoutBridge()?.speculativeState()?.tabs ?? {},
    revealTab,
  }

  closedTabReopen = useClosedTabReopen({
    closedTabs,
    drafts,
    launcher,
    creation,
    view: tabView,
    metadata: tabMetadata,
    selection,
    layoutStore,
    floatingWindowStore,
    activeWorkspaceId: workspace.activeWorkspaceId,
    isWorkspaceMutatable: isWorkspaceMutatableById,
    workerOnlineState: workerId => workerOnlineState(workerSection.workers(), workerId),
    supportsAdditionalDirsOnResume: (workerId, provider) =>
      providerStore.records(workerId)?.find(r => r.provider === provider)?.supportsAdditionalDirsOnResume === true,
    isRoleGone: roleId => isRoleGone(memoryStore, roleId),
    hasRepositoryRole: async (workerId, workingDir, roleId) => {
      const { roles } = await memoryStore.rolesOfFolder(workerId, workingDir)
      return roles.some(view => view.roleId === roleId)
    },
    openSubagentDeps,
    onAccountEnd: auth.onAccountEnd,
  })

  const scratchNotice = 'scratch-retained'
  const dismissScratch = () => dismissNotificationToast(scratchNotice)
  onCleanup(auth.onAccountEnd(dismissScratch))
  onCleanup(onStorageAccountChange(dismissScratch))
  onCleanup(dismissScratch)
  function onScratchClosed(workspaceId: string, workerId: string, path: string) {
    const current = sectionStore.captureSectionAccount()
    dismissScratch()
    showNotificationToast({
      id: scratchNotice,
      title: 'Scratch files kept on the Worker',
      body: path,
      sourceTabTitle: undefined,
      destination: {
        label: 'View Folders',
        run: () => {
          if (current() && isWorkspaceMutatableById(workspaceId)) {
            launcher.open('agent', {
              workspaceId,
              workerId,
              workingDir: '',
              showInventory: true,
            })
          }
        },
      },
    })
  }

  function openAgentDraft(target: NewTabTarget) {
    launcher.open('agent', target)
  }
  function openTerminalDraft(target: NewTabTarget) {
    launcher.open('terminal', target)
  }
  function openBrowserDraft(target: NewTabTarget) {
    launcher.open('browser', target)
  }
  function openComputerDraft(target: NewTabTarget) {
    launcher.open('computer', target)
  }

  // Read back the per-client pointers a reload wiped, so the user lands on the
  // tab they left rather than watching the MRU fallback pick one and then jump.
  const tabSelectionRestorer = createTabSelectionRestorer({
    selection,
    layoutStore,
    floatingWindowStore,
    view: tabView,
    hasWorkspace,
    hasProjectedTree,
    isBootstrapped,
  })

  createEffect(() => {
    const wsId = workspace.activeWorkspaceId()
    if (!wsId || !hubUserId() || !storageAligned())
      return
    // The workspace list can select a workspace before the layout stream delivers it.
    // The restore reads the projection so this effect can retry after delivery.
    tabSelectionRestorer.restore(wsId)
  })

  /**
   * Has the bootstrap delivered the workspace on screen? The ONE question
   * the tiling area paints on — and, through `placementTileId`, the one
   * tab placement asks, so the render gate and the create guards agree by
   * construction instead of by coincidence.
   *
   * Asked of the projection rather than tracked in a flag, so nothing can
   * force it true. That distinction is the whole point: a workspace
   * RECORD can arrive without its tree (a split registration batch), and
   * `state.root` then falls back to a locally-minted placeholder leaf.
   * Painting that as real gives its action handlers a node the hub has
   * never heard of. Wait for the projected leaf before preparing
   * a placement that the Hub can validate.
   */
  const workspaceReady = createMemo(() => {
    const wsId = workspace.activeWorkspaceId()
    return !!wsId && hasWorkspace(wsId) && layoutStore.hasProjectedTree()
  })

  /**
   * The center's render gate, derived once for both layouts: boolean by
   * construction so a workspace-list refresh that swaps the ACTIVE
   * workspace's object identity (a rename, a lifecycle event) cannot
   * re-run the mobile tile-content insert and remount every pane — the
   * memo's output simply stays `true`.
   */
  const centerReady = createMemo(() => !!activeWorkspace() && workspaceReady())

  const centerNoWorkspace = createMemo(() => !workspace.activeWorkspaceId())
  const layoutRetry = createMemo(() => {
    const awaited = workspaceCreation.awaitedLayout()
    return awaited && awaited.workspaceId === workspace.activeWorkspaceId() && !workspaceReady()
      ? awaited.layoutRetry
      : undefined
  })

  /**
   * Hold BootSplash over the shell until lists and (when applicable) tabs are
   * real. AuthGuard already dropped its splash; without this overlay the
   * chrome paints empty and fills in — see `isShellReady`.
   */
  const shellReady = createMemo(() => isShellReady({
    workspacesLoaded: workspaceStore.state.loaded,
    sectionsLoaded: sectionStore.state.loaded,
    workspaceCount: selectableWorkspaceCount(),
    workspaceError: workspaceStore.state.error,
    activeWorkspaceId: workspace.activeWorkspaceId(),
    centerReady: centerReady(),
    bootstrapTimedOut: bootstrapTimedOut(),
    startingWorkspace: workspaceCreation.startingWorkspace(),
  }))

  // Advance the shell-only checklist rows. Auth already revealed them and set
  // `workspaces`; this moves to `tabs` once both lists finish, then `ready`
  // when the overlay may lift. Login sign-in mounts AppShell with phase still
  // on `ready` from the signed-out bootstrap, so onMount re-enters workspaces.
  onMount(() => {
    setBootShell(true)
    setBootPhase('workspaces')
  })
  onCleanup(() => {
    setBootShell(false)
  })

  // Latch the first time the shell may show. Mid-session `centerReady` dips
  // (workspace switch, layout gap) must not remount BootSplash or rewind the
  // checklist — DesktopLayout already gates the blank centre.
  const [shellRevealed, setShellRevealed] = createSignal(false)
  createEffect(() => {
    if (shellReady())
      setShellRevealed(true)
  })
  const shellChromeVisible = createMemo(() => shellRevealed() || shellReady())

  createEffect(() => {
    if (shellReady()) {
      setBootPhase(BOOT_PHASE_READY)
      return
    }
    if (shellRevealed())
      return
    if (workspaceStore.state.loaded && sectionStore.state.loaded)
      setBootPhase('tabs')
  })

  // Keep BootSplash mounted through the exit fade so the ready shell can
  // show underneath (crossfade). Reduced motion skips the wait and drops
  // the overlay in the same tick as shellReady. After the first reveal,
  // never remount the overlay for a later `shellReady` false.
  const [bootSplashMounted, setBootSplashMounted] = createSignal(true)
  createEffect(() => {
    if (!shellReady()) {
      if (!shellRevealed())
        setBootSplashMounted(true)
      return
    }
    if (prefersReducedMotion()) {
      setBootSplashMounted(false)
      return
    }
    const timer = window.setTimeout(setBootSplashMounted, BOOT_SPLASH_ENTER_MS, false)
    onCleanup(() => clearTimeout(timer))
  })

  // Watchdog: never leave the shell silent forever on a bootstrap that never
  // arrives.
  //
  // Every step `workspaceReady` waits on can fail without raising anything.
  // `listWorkspaces` is plain HTTP and can succeed while the userevents socket
  // wedges or the hub restarts between the two calls; `useUserEvents` drops a
  // bootstrap whose user id does not match with nothing but a console warning; a
  // blocked network reconnects on a backoff forever. In every one of those
  // states `activeWorkspace()` is truthy while the projection stays empty, and
  // `DesktopLayout` renders neither the tiling area nor its no-workspace
  // fallback (that one needs no active workspace) — so the user got a blank
  // centre panel with no spinner, no error and no toast, reproducible across
  // reloads.
  //
  // This reports the FAILURE rather than forcing the gate. Clearing a shared
  // "loading" flag was the earlier shape, and it painted the placeholder tree as
  // real; the projection still fills in if it does eventually land, and
  // `workspaceReady` picks it up on its own.
  const watchdogKey = createMemo(() => bootstrapWatchdogKey({
    workspacesLoaded: workspaceStore.state.loaded,
    sectionsLoaded: sectionStore.state.loaded,
    workspaceCount: selectableWorkspaceCount(),
    workspaceError: workspaceStore.state.error,
    activeWorkspaceId: workspace.activeWorkspaceId(),
    workspaceReady: workspaceReady(),
    centerReady: centerReady(),
    startingWorkspace: workspaceCreation.startingWorkspace(),
  }))

  createEffect(() => {
    const key = watchdogKey()
    if (key === null)
      return
    setBootstrapTimedOut(false)
    const timer = setTimeout(() => {
      log.warn('The layout bootstrap did not deliver the workspace', {
        workspaceId: key || null,
      })
      setBootstrapTimedOut(true)
    }, workspaceBootstrapTimeoutMs())
    onCleanup(() => clearTimeout(timer))
  })

  const unavailableWorkspaceLayouts = createMemo<ReadonlySet<string>>(() => {
    const layouts = confirmedLayoutState()?.workspaces
    return new Set([...workspaceIds()].filter(id => !layouts?.[id]))
  }, new Set<string>(), { equals: sameKeys })
  useMetadataSweep(layoutState, tabMetadata, {
    isBootstrapped,
    workspaceLayoutUnavailable: id => unavailableWorkspaceLayouts().has(id),
    onRetire: (retired, ended) => {
      forgetRetiredAgents({
        agentInputQueueStore,
        agentActivityStore,
        chatStore,
        controlStore,
        releaseAgentComposerActionState: agentComposerActionStates.releaseAgent,
      }, retired, ended)
      // The Worker clears the status of a tab that ends, and this drops it even
      // when the stream missed that event. A subagent keeps its status while its
      // tab is closed, as it does on the Worker.
      tabStatuses.dropTabs(ended)
      // A Browser tab's live state belongs to its tab too; a closed tab's page
      // title and frame metadata must not outlive it.
      browserStore.dropTabs(retired)
      // So does a comment that the user did not save in the tab, and the side chat above the composer of an agent.
      draftComments.unsavedComments.dropTabs(retired)
      sideChats.dropTabs(retired)
      computerStore.dropTabs(retired)
      // The same "was live, now is not" edge answers "a tab closed", and the
      // store re-asks its own question from it: has the LAST tab of some
      // directory gone, which is one of the two things that ends a quake
      // terminal. The worker already closed the shell on its own side
      // (closeQuakeTerminalIfUnused), so this only releases what the browser
      // holds.
      quakeStore.retireStaleKeys()
    },
  })
  // The tile owners, not a third walk of their trees: both stores memoize
  // "which tiles does this workspace have" per tick, and the sweep asks the
  // same question. Wrapped rather than passed unbound so the call site does not
  // depend on the stores being `this`-free.
  useSelectionSweep(
    () => projection(),
    selection,
    {
      tileOrderFor: wsId => layoutStore.tileOrderFor(wsId),
      getAllTileIdsFor: wsId => floatingWindowStore.getAllTileIdsFor(wsId),
    },
    isBootstrapped,
  )
  useWorkspaceDraftSweep({
    drafts,
    closedTabs,
    sideChats,
    titles: workspaceTitles,
    sectionStore,
    layoutState,
    projection,
    layoutStore,
    floatingWindowStore,
    isBootstrapped,
  })
  useLayoutFocusSweep(() => projection(), layoutStore, isBootstrapped)

  // Save tab and tile selection to IndexedDB for the next page load or restart.
  // Persistence requires canonical bootstrap, a projected layout tree, and
  // settled restoration so saved keys cannot be overwritten prematurely.
  useTabPersistence({
    selection,
    layoutStore,
    floatingWindowStore,
    getActiveWorkspaceId: () => workspace.activeWorkspaceId(),
    hasWorkspace,
    hasProjectedTree,
    isBootstrapped,
    isSettled: tabSelectionRestorer.isSettled,
  })

  const focusTile = (tileId: string, workspaceId?: string) => {
    focusTileShared(layoutStore, floatingWindowStore, tileId, workspaceId)
  }

  // --- Floating window tab movement operations ---
  const { handleDetachTab, handleAttachTab, handleToggleFloatingTab, handleActivateFloatingWindow }
    = useFloatingWindowOps({
      layoutStore,
      floatingWindowStore,
      view: tabView,
      selection,
      drafts,
    })

  const { move: handleCrossWorkspaceMove, canMove: canTransferTab } = useCrossWorkspaceMove({
    getActiveWorkspaceId: () => workspace.activeWorkspaceId(),
    view: tabView,
    selection,
    layoutStore,
    floatingWindowStore,
    focusTile,
    canWriteWorkspace: isWorkspaceMutatableById,
    announceDetachedLinks: (count) => {
      setTabLocationStatus(count === 0
        ? 'Tab moved.'
        : count === 1
          ? 'Moving the tab detached 1 parent link.'
          : `Moving the tab detached ${count} parent links.`)
    },
  })

  const { moveCheckout } = useCheckoutTabMove({
    creation: workspaceCreation,
    sectionStore,
    view: tabView,
    selection,
    tree: id => getWorkspaceTabOrder(id).tree(),
    layoutStore,
    focusTile,
    selectWorkspace: handleSelectWorkspace,
  })

  // Active agent to-dos for the right sidebar section. "Active" is
  // derived from the active tab — if the user is looking at an AGENT
  // tab, that's the active agent. Todos are owned by the root agent, so a
  // child (subagent) tab resolves up to its root (mirrors background tasks).
  const activeTodos = createMemo(() => {
    const tab = activeTab()
    if (tab?.type !== TabType.AGENT)
      return []
    const rootId = rootAgentIdFor((id: string) => tabView.getAgentTab(id), tab.id)
    return chatStore.todos.get(rootId)
  })

  // Background-task registry for the active agent. Keyed by the ROOT owner
  // agent id, so a child (subagent) tab resolves up to its root and the
  // section stays populated while a child is active. Visible whenever the
  // root has ANY rows (past rows keep the section alive).
  const activeRootAgentId = createMemo(() => {
    const tab = activeTab()
    if (tab?.type !== TabType.AGENT)
      return null
    return rootAgentIdFor((id: string) => tabView.getAgentTab(id), tab.id)
  })
  const activeBackgroundTasks = createMemo(() => {
    const active = activeTab()
    const rootId = activeRootAgentId()
    const native = rootId
      ? chatStore.backgroundTasks.get(rootId)
      : []
    if (!active)
      return native
    const children = childTabBackgroundTasks(active.id, tabView.forWorkspace(active.workspaceId), id => agentActivityStore.publishedState(id))
    return [
      ...native,
      ...children,
    ]
  })
  // Whether the worker could not answer for this root's registry. Keeps a
  // FAILURE distinguishable from an empty registry: the section is hidden when
  // empty, so without this a worker that cannot read the table takes the whole
  // section off screen with nothing to say why -- which is what a database
  // missing a column did.
  const activeBackgroundTasksFailed = createMemo(() =>
    activeRootAgentId()
      ? chatStore.backgroundTasks.loadFailed(activeRootAgentId()!)
      : false,
  )
  // Both goal surfaces use this handler. Set opens the editor with the current objective.
  // The other actions call the provider directly. Clear removes the objective without a confirmation.
  const runGoalAction = (agentId: string, action: GoalAction) => {
    if (action === 'set') {
      setGoalDialog.open({ agentId, initialObjective: chatStore.goal.get(agentId)?.objective ?? '' })
      return
    }
    void agentOps.handleGoalAction(agentId, action)
  }
  // The active root's session goal: the goal itself, the counters that ride the
  // ephemeral session-info channel beside it, and what the running process can
  // do with it. Read from the ROOT for the reason the registry is -- a child tab
  // shows its root's goal, because a subagent has none of its own.
  //
  // One surface replaces three memos and a loose handler. A consumer cannot
  // combine one agent's goal with another agent's actions or progress.
  //
  // Show the card when the worker reports a goal or supports setting one.
  const activeGoalSurface = createMemo<GoalSurface | undefined>(() => {
    const rootId = activeRootAgentId()
    if (!rootId)
      return undefined
    return goalSurfaceOf(rootId, tabView.getAgentTab(rootId), {
      current: chatStore.goal.get(rootId),
      progress: chatStore.goal.progress(rootId),
      actions: chatStore.goal.supportedActions(rootId),
      // The sidebar acts on the ACTIVE root, so it resolves the agent at CLICK
      // time and defers to the shared rule below rather than restating it.
      // Resolving it here instead would bind the handler to whichever tab was
      // active when the surface was built.
      onAction: (action: GoalAction) => {
        const agentId = activeRootAgentId()
        if (agentId)
          runGoalAction(agentId, action)
      },
    })
  })
  // The active root identifies an agent tab for both goal surfaces.
  const showGoalsAndTodos = createMemo(() =>
    shouldShowGoalsAndTodosSection(activeTodos(), activeGoalSurface()),
  )
  const showBackgroundTasks = createMemo(() =>
    shouldShowBackgroundTasksSection(
      activeBackgroundTasks(),
      activeBackgroundTasksFailed(),
    ),
  )

  const isTabVisible = (tab: Tab): boolean => {
    const activeWsId = workspace.activeWorkspaceId()
    if (!activeWsId || tab.workspaceId !== activeWsId)
      return false
    if (tab.tileId)
      return isTabOnScreen(tab, activeWsId, visibleKeyForTile)
    return selection.activeKeyForWorkspace(activeWsId) === tabKey(tab)
  }

  const memoryQuestions = createMemoryQuestions(memoryStore, memoryNames)
  const memoryNotices = createMemoryNotices(memoryStore, memoryNames)
  /** Nobody can answer for a machine that is offline, and it sends its Automations again when it is back. */
  const reachableAutomations = createMemo(() => automationsStore.all().filter(({ workerId }) => isWorkerKnownOnline(workerSection.workers(), workerId)))
  const attentionClock = createSnoozeClock(() => [
    ...liveWorkspaces().flatMap(({ id }) => tabView.forWorkspace(id).flatMap(tab => tab.attentionSnoozedUntilMs === undefined
      ? []
      : [Number(tab.attentionSnoozedUntilMs)])),
    ...memoryQuestions().map(questionSnoozedUntil),
    ...memoryNotices().map(notice => notice.snoozedUntil),
    ...reachableAutomations().flatMap(({ automation }) => automationDeadlines(automation)),
  ])
  const attentionItems = createMemo(() => buildAttentionQueue({
    workspaces: allWorkspaces(),
    titleOf: workspaceTitles.titleOf,
    isWorkspaceArchived,
    getTabsForWorkspace: wsId => tabView.forWorkspace(wsId),
    getControlRequests: agentId => controlStore.getRequests(agentId),
    memoryQuestions: memoryQuestions(),
    memoryNotices: memoryNotices(),
    automations: reachableAutomations(),
    repoGitStore,
    workerInfoFn: workerSection.workerInfoFn,
    isTabVisible,
    getPendingAckSeq: tab => tab.workerId
      ? tabAttentionAck.pendingAckSeq(tab.workerId, tab.type, tab.id)
      : 0,
    isDelegatedFailOpen: delegatedFailOpen.isFailOpen,
    now: attentionClock(),
  }))

  const attentionActions: AttentionQueueActions = {
    permissionPresets: ({ agentId }) => permissionPresetController(
      agentTabToInfo(tabView.getAgentTab(agentId)),
      change => agentOps.handleAgentSettingChange(agentId, change),
    ),
    answer: (request, option) => agentOps.handleControlAnswer(
      request,
      { kind: 'decision', decision: permissionDecision(option.optionId) },
      { scrollActiveChat: false },
    ),
    answerQuestion: (question, answer) => answerQuestion(memoryStore, question, answer),
    review: item => new Promise((resolve) => {
      if (item.kind === 'memory') {
        openQuestion({ requestId: item.question.view.requestId, onClosed: resolve })
        return
      }
      if (item.kind === 'memory-notice') {
        openNoticeReview({ noticeId: item.notice.noticeId, onClosed: resolve })
        return
      }
      if (item.kind === 'automation') {
        openAutomationDialog({ kind: 'review', known: item.known, onClosed: resolve })
        return
      }
      const { request } = item
      if (!request) {
        resolve()
        return
      }
      const instance = requestInstanceId(request)
      promptReviewDialog.open({
        item,
        request,
        waiting: () => controlStore.getRequests(request.agentId).find(other => requestInstanceId(other) === instance),
        actions: attentionActions,
        openChat: () => showPrompt(item),
        onClosed: resolve,
      })
    }),
    async snooze(item, until) {
      if (item.kind === 'memory') {
        await memoryStore.snooze(item.question.view.requestId, until)
        return
      }
      if (item.kind === 'memory-notice') {
        await snoozeMemoryNotice(memoryStore, item.notice.view, until)
        return
      }
      if (item.kind === 'automation') {
        await snoozeEntry(item.known, item.entry, until)
        return
      }
      const { workerId, type, id, attentionSeq = 0n } = tabView.get(item.key) ?? item.tab
      if (!workerId)
        throw new Error('The Worker of this tab is not known.')
      const { state } = await workerPrivate.snoozeTabAttention(workerId, {
        tab: { tabType: type, tabId: id },
        throughSeq: attentionSeq,
        snoozedUntilMs: BigInt(until.getTime()),
      })
      if (state)
        tabMetadata.applyTabAttentionState(workerId, state)
    },
  }

  const reviewDebtOfWorkspaces = createMemo(() => reviewDebt({
    workspaces: liveWorkspaces(),
    tabsOf: id => tabView.forWorkspace(id),
    unreviewedLines: reviewMarks.reviewableLinesOf,
  }))

  useVisibleFocusedAttentionAutoAck({
    attentionAck: tabAttentionAck,
    activeWorkspaceTabs: () => {
      const activeWsId = workspace.activeWorkspaceId()
      return activeWsId
        ? tabView.forWorkspace(activeWsId)
        : []
    },
    isTabVisible,
    isWorkspaceArchived,
    canWriteTab: tab => Boolean(auth.user()) && isWorkspaceMutatableById(tab.workspaceId),
    shouldAutoAck: tab => !isTabAttentionSuppressed(tabView.attentionPolicyFor(tab)) && !(navHistoryRef?.isAutoAckDeferred(tab) ?? false),
  })

  const hasBlockingPrompt = (tab: Tab): boolean =>
    tab.type === TabType.AGENT && controlStore.getRequests(tab.id).some(request => !request.nonBlocking)

  /**
   * Show the prompt of a tab with the focus on the prompt. In the empty composer, the key that brought the user here can
   * approve it. Somebody can answer it before that.
   */
  function showPrompt(item: TabAttentionItem) {
    handleSelectAttentionItem(item, { focusPrompt: hasBlockingPrompt(tabView.get(item.key) ?? item.tab) })
  }

  function handleSelectAttentionItem(item: AttentionItem, options?: TabSelectOptions) {
    if (item.kind === 'memory') {
      openQuestion({ requestId: item.question.view.requestId })
      return
    }
    if (item.kind === 'memory-notice') {
      openNoticeReview({ noticeId: item.notice.noticeId })
      return
    }
    if (item.kind === 'automation') {
      openAutomationEntry(item, () => void attentionActions.review(item))
      return
    }
    showAttentionTab(tabView.get(item.key) ?? item.tab, options)
  }

  /** Show a tab that needs attention, with its question. */
  function showAttentionTab(live: Tab, options?: TabSelectOptions) {
    revealTab(live, options)
    // A mobile selection closes the drawer so the user can reply immediately.
    if (!isMobileLayout())
      locateWorkspaceTab(live, 'content')
    if (live.type === TabType.AGENT) {
      const requests = controlStore.getRequests(live.id)
      const hasBlocking = requests.some(req => !req.nonBlocking)
      const hasQuestion = requests.some(req => req.nonBlocking)
      if (!hasBlocking && hasQuestion)
        controlStore.setQuestionsOpen(live.id, true)
    }
  }

  /** Open the run tab, preferring an agent with a question. A subagent can ask without a tab, so its tab opens first. */
  function openAutomationRun(tabIds: readonly string[], workspaceId: string) {
    const asks = (id: string) => controlStore.getRequests(id).length > 0
    const tabId = tabIds.find(asks) ?? tabIds[0]
    if (tabId === undefined)
      return
    const tab = tabView.getAgentTab(tabId) ?? tabView.getTerminalTab(tabId)
    if (tab) {
      showAttentionTab(tab, { focusPrompt: hasBlockingPrompt(tab) })
      return
    }
    // The registry of an agent has its subagents. Without a match, any agent of this workspace gives the right machine and tile.
    const roots = tabView.forWorkspace(workspaceId).filter(({ type }) => type === TabType.AGENT)
    const root = roots.find(({ id }) => chatStore.backgroundTasks.get(id).some(task => task.childAgentId === tabId)) ?? roots[0]
    void openSubagentTab(openSubagentDeps, { childAgentId: tabId, ...(root && { rootAgentId: root.id }) }).then((result) => {
      if (result === 'no-tile')
        showWarnToast('LeapMux could not open the tab of this question.')
    })
  }

  /** Resolve the 4-state Command Palette skill target and available switcher targets. */
  function resolvePaletteSkillTargets(): {
    initial: PaletteSkillTarget | undefined
    available: PaletteSkillTarget[]
  } {
    return resolvePaletteSkillTargetsWith({
      activeWorkspaceId: () => workspace.activeWorkspaceId(),
      isWorkspaceArchived,
      activeDraft: () => {
        const focusedTile = layoutStore.focusedTileId()
        return focusedTile ? drafts.selected(focusedTile) : undefined
      },
      activeTab,
      resolveSelectionDestination: (source) => {
        const dest = resolveMemorySelectionDestination?.(source)
        return dest && 'agentId' in dest && typeof dest.agentId === 'string'
          ? { agentId: dest.agentId }
          : undefined
      },
      getAgentTab: id => tabView.getAgentTab(id),
      workspaceTabs: wsId => tabView.forWorkspace(wsId),
      agentActivity: id => agentActivityStore.publishedState(id),
      isWorkerOnline: workerId => isWorkerKnownOnline(workerSection.workers(), workerId),
      workerName: workerNameOf,
      firstOnlineWorkerId: () => workerSection.workers().find(w => w.online)?.id,
      defaultProvider: id => agentOps.resolvePreferredProvider(id) ?? undefined,
      hasPendingControlRequests: id => controlStore.getRequests(id).length > 0,
      acceptsSideChat: sideChats.acceptsAgent,
      focusedCheckout: () => {
        const key = repoGitStore.focusedKey()
        if (!key)
          return undefined
        const { workerId, path } = repoKeyParts(key)
        return { workerId, workingDir: repoGitStore.get(key)?.toplevel || path }
      },
      getEditorRef,
    })
  }

  // Prefetch active palette skill target on tab or draft switch so opening `/` is instant.
  createEffect(() => {
    const { initial } = resolvePaletteSkillTargets()
    if (!initial || initial.workerOnline === false)
      return
    const ctx = skillTargetToCompletionContext(initial)
    if (peekCachedAgentCommands(ctx))
      return
    const abort = new AbortController()
    onCleanup(() => abort.abort())
    void loadAgentCommands(ctx, { signal: abort.signal }).catch(() => {})
  })

  function paletteTargetSettings(target: PaletteSkillTarget): AgentSettingsSnapshot | undefined {
    if (target.kind === 'new-draft')
      return undefined
    if (target.kind === 'draft-tab')
      return launcher.getDraftSettings(target.draftId)
    const { agentId } = target
    const info = agentTabToInfo(tabView.getAgentTab(agentId))
    // The Worker refuses each change of a subagent's settings.
    if (!info || info.parentAgentId)
      return undefined
    return {
      targetId: `agent:${agentId}`,
      provider: info.agentProvider,
      optionGroups: info.optionGroups,
      optionValues: optionValuesFromGroups(info.optionGroups),
      permissionPresets: permissionPresetsFromProto(info.permissionPresets),
      disabledReason: settingsLoading.isPending(agentId)
        ? 'Applying a settings change…'
        : isWorkerKnownOnline(workerSection.workers(), info.workerId) ? undefined : 'The Worker is offline.',
      applySetting: change => agentOps.handleAgentSettingChange(agentId, change),
      onFeedback: showInfoToast,
    }
  }

  function canFastPathRunPaletteSkill(skill: PaletteSkill, target: PaletteSkillTarget): boolean {
    return canFastPathRunPaletteSkillWith(skill, target, {
      getEditorRef,
      getAttachmentCount: agentId => getAttachments(agentId).length,
      hasPendingAttachmentReads,
      hasPendingControlRequests: agentId => controlStore.getRequests(agentId).length > 0,
    })
  }

  function handlePreparePaletteSkill(skill: PaletteSkill, target: PaletteSkillTarget) {
    preparePaletteSkillWith(skill, target, {
      getEditorRef,
      hasPendingControlRequests: agentId => controlStore.getRequests(agentId).length > 0,
      getAgentTab: id => tabView.getAgentTab(id),
      revealTab,
      prependToAgentEditor,
      prependDraftPrompt: (draftId, prefix) => launcher.prependDraftPrompt(draftId, prefix),
      openNewDraft: (draftTarget, initialPrompt) => {
        launcher.open('agent', {
          workerId: draftTarget.workerId,
          ...(draftTarget.workingDir ? { workingDir: draftTarget.workingDir } : {}),
          ...(draftTarget.provider !== undefined ? { provider: draftTarget.provider } : {}),
          ...(draftTarget.workspaceId ? { workspaceId: draftTarget.workspaceId } : {}),
          initialPrompt,
        })
      },
      showInfoToast,
    })
  }

  function handleRunPaletteSkill(skill: PaletteSkill, target: PaletteSkillTarget) {
    runPaletteSkillWith(skill, target, {
      getEditorRef,
      hasPendingControlRequests: agentId => controlStore.getRequests(agentId).length > 0,
      getAgentTab: id => tabView.getAgentTab(id),
      revealTab,
      openSideChat: (agentId) => {
        const tab = tabView.getAgentTab(agentId)
        if (tab?.workerId)
          openBtwSideChat(sideChats, { agentId, agentTitle: tabDisplayLabel(tab), workerId: tab.workerId, workingDir: tab.workingDir })
      },
      sendAgentInput,
      showInfoToast,
      showWarnToast,
    })
  }

  /** Show everything that the user can open. The sources read the focus, so it reads them before the dialog. */
  function openCommandPalette() {
    if (commandPaletteDialog.value())
      return
    const skillTargets = resolvePaletteSkillTargets()
    const cachedSkills = skillTargets.initial
      ? peekCachedAgentCommands(skillTargetToCompletionContext(skillTargets.initial))
      : undefined
    commandPaletteDialog.open({
      doubleTapShift: preferences.doubleTapShiftCommandPalette(),
      initialSkillTarget: skillTargets.initial,
      availableSkillTargets: skillTargets.available,
      initialSkills: cachedSkills?.commands,
      initialSkillOrigin: cachedSkills?.origin,
      getTargetSettings: paletteTargetSettings,
      canFastPathRunSkill: canFastPathRunPaletteSkill,
      onPrepareSkill: handlePreparePaletteSkill,
      onRunSkill: handleRunPaletteSkill,
      content: paletteContent({
        attentionItems: attentionItems(),
        workspaces: liveWorkspaces(),
        titleOf: workspaceTitles.titleOf,
        activeWorkspaceId: workspace.activeWorkspaceId() ?? null,
        tabsOf: id => tabView.forWorkspace(id),
        pinsOf: pins.forWorkspace,
        workerInfoFn: workerSection.workerInfoFn,
        repoGitStore,
        automationStateOf(id) {
          const automation = workspaceTitles.automationOf({ id })
          return automation && {
            text: automationState(automationsStore.find(automation.automationId)?.automation, isWorkerKnownOnline(workerSection.workers(), automation.workerId), new Date())?.text,
          }
        },
        memoryEntries: memoryStore.entries(),
        levelName: memoryNames.nameOf,
        historyEntries: (() => {
          const list = navHistoryRef?.resolvedHistoryEntries()
          return list ? [...list.back, ...list.forward] : []
        })(),
      }, {
        // The user can answer the prompt elsewhere while the palette is open.
        openPrompt: showPrompt,
        openHistoryEntry: (visitId) => { navHistoryRef?.jumpToVisit(visitId, 'palette') },
        openWorkspace(id) {
          const shown = selection.activeTabForWorkspace(id)
          if (shown && hasBlockingPrompt(shown))
            revealTab(shown, { focusPrompt: true })
          else
            handleSelectWorkspace(id)
        },
        openTab(tab) {
          const live = tabView.get(tabKey(tab)) ?? tab
          revealTab(live, { focusPrompt: hasBlockingPrompt(live) })
        },
        openMemory,
        openFile(path) {
          const checkout = repoGitStore.focusedKey()
          if (checkout)
            void tabOps.handleFileOpen(fileOfCheckout(checkout, path), 'branch', filesContext())
        },
        runCommand(id) {
          executeCommand(id, { source: 'palette' })
          // `Enter` ran the command, and a second one in the empty composer would approve the prompt of the
          // tab that shows now.
          const shown = activeTab()
          if (shown && hasBlockingPrompt(shown))
            requestPromptFocus(shown.id)
        },
      }),
    })
  }

  function handleDismissAttentionItem(item: AttentionItem) {
    if (item.kind !== 'tab')
      return
    const live = tabView.get(item.key) ?? item.tab
    const tabType = attentionTabKindFromProto(live.type)
    const seq = Number(live.attentionSeq ?? item.tab.attentionSeq ?? 0n)
    if (!live.workerId || !tabType || seq <= 0)
      return
    tabAttentionAck.ack({ workerId: live.workerId, tabType, tabId: live.id }, seq)
  }

  // Open a subagent tab from a Background tasks row. Built once here and shared
  // with the sidebar section + the ThinkingIndicator popover (via sidebarOpts).
  const onOpenBackgroundTask = (item: { childAgentId?: string, parentAgentId?: string, title?: string }, rootAgentId = activeRootAgentId()) => {
    if (!item.childAgentId)
      return
    void openSubagentTab(
      openSubagentDeps,
      {
        ...item,
        ...(rootAgentId
          ? { rootAgentId }
          : {}),
      },
    )
  }

  const onOpenChildTab = (tabId: string) => {
    const child = tabView.getAgentTab(tabId)
    if (child?.parentTabId !== undefined)
      revealTab(child)
  }

  // Workspace selection switches in place — there is no per-workspace URL.
  function handleSelectWorkspace(id: string) {
    endFocusRequest()
    workspaceRepositories.reveal(id)
    showWorkspace(id)
  }

  function showWorkspace(id: string) {
    if (id !== workspace.activeWorkspaceId())
      navHistoryRef?.captureDeparting()
    runTabSwitchTrace('workspace', id, () => {
      workspaceCreation.stopStarting()
      closeMobileOverlay()
      switchWorkspace(id)
    })
  }

  /**
   * Show one tab, for `leapmux control tab reveal`: the same two steps, in the
   * same order, as a click on the tab in the sidebar (see the tree's
   * `onTabClick` in WorkspaceSectionContent). The selection activates the tab
   * and focuses its tile first, which works for a workspace that is not on
   * screen yet, and the switch then brings that workspace into view. The list
   * of the workspaces must show it, so its group opens.
   */
  function revealTab(tab: Tab, options?: TabSelectOptions) {
    runTabSwitchTrace('reveal', tab.id, () => {
      if (isMobileLayout())
        closeMobileOverlay()
      tabOps.handleTabSelect(tab, options)
      workspaceRepositories.reveal(tab.workspaceId)
      // Not `handleSelectWorkspace`, which ends the focus request that the selection just made.
      if (tab.workspaceId !== workspace.activeWorkspaceId())
        showWorkspace(tab.workspaceId)
    })
  }

  useTabDeepLink({
    tabId: () => stringParam(searchParams.tab),
    ready: () => isWorkspaceRoute()
      && storageAligned()
      && userEvents.bootstrapped()
      && workspaceStore.state.loaded && !workspaceStore.state.loading
      && sectionStore.state.loaded && !sectionStore.state.loading,
    findTab: id => tabView.all().find(candidate => candidate.id === id),
    loadArchivedWorkspaceOfTab: archivedWorkspaces.loadWorkspaceOfTab,
    resolveTabId: async (id) => {
      try {
        const { tab } = await workspaceClient.locateTab({ tabId: id })
        return tab?.tab?.tabId || undefined
      }
      catch {
        return undefined
      }
    },
    revealTab: (tab) => {
      revealTab(tab)
    },
    clearTabParam: () => setSearchParams({ tab: undefined }, { replace: true }),
  })

  const [artifactLinkFailure, setArtifactLinkFailure] = createSignal(false)
  const [artifactLinkAttempt, setArtifactLinkAttempt] = createSignal(0)
  const originalViewers = createOriginalArtifactViewers(hubUserId, tabOps.closeArtifactViewerById)
  // Each accepted bootstrap starts list refreshes, including after reconnect.
  // Resolve links only once those lists and the workspace layout are current.
  const artifactLinksReady = createMemo(() => userEvents.bootstrapped()
    && workspaceStore.state.loaded && !workspaceStore.state.loading
    && sectionStore.state.loaded && !sectionStore.state.loading
    && workerSection.workersLoaded() && !workerSection.workersRefreshing())
  const dismissArtifactLink = () => {
    clearArtifactContinuation()
    setArtifactLinkFailure(false)
    if (isArtifactLinkHash(location.hash))
      navigate(location.pathname + location.search, { replace: true })
  }
  createEffect(() => {
    const userId = hubUserId()
    const scope = auth.workerTrustScope()
    const hash = location.hash
    artifactLinkAttempt()
    if (!userId || !artifactLinksReady())
      return
    const controller = new AbortController()
    onCleanup(() => controller.abort())

    const fromHash = isArtifactLinkHash(hash)
    const isCurrent = () => !controller.signal.aborted && !scope.signal.aborted
      && auth.workerTrustScope() === scope && hubUserId() === userId && location.hash === hash
      && artifactLinksReady()
    const ownsDestination = (link: AnyArtifactLink) => isCurrent() && workspaceStore.state.error === null
      && sectionStore.state.error === null && workerSection.registry.error() === null
      && allWorkspaces().some(item => item.id === link.workspaceId && item.createdBy === userId)
      && workerSection.workers().some(item => item.id === link.workerId && item.registeredBy === userId)
    const sourceTabFor = (link: AnyArtifactLink) => {
      if (link.sourceKind !== 'tab')
        return undefined
      const tab = isArtifactGroupLink(link)
        ? tabView.getArtifactGroupTab(link.sourceId)
        : tabView.getArtifactTab(link.sourceId)
      return tab?.workspaceId === link.workspaceId && tab.workerId === link.workerId
        ? tab
        : undefined
    }
    let authorizedSourceTabId: string | undefined
    const existingViewerFor = (link: AnyArtifactLink) =>
      (isArtifactGroupLink(link)
        ? tabOps.findArtifactGroupTab(link.groupId, link.workerId, link.workspaceId)
        : tabOps.findArtifactTab(link.artifactId, link.workerId, link.workspaceId, undefined, link.revisionId))
      ?? (link.sourceId === authorizedSourceTabId
        ? sourceTabFor(link)
        : undefined)
    const placementFor = (link: AnyArtifactLink) => {
      if (!ownsDestination(link))
        return undefined
      const existing = existingViewerFor(link)
      if (existing)
        return { existing }
      if (isWorkspaceArchived(link.workspaceId))
        return { archivedPreview: true as const }
      const tileId = layoutStore.focusedLeafIdFor(link.workspaceId) ?? layoutStore.firstLeafIdFor(link.workspaceId)
      return tileId
        ? { tileId }
        : undefined
    }
    const authorize = async (link: AnyArtifactLink) => {
      // The Hub does not send an archived workspace to the app. Without this load, the link
      // looks like one to a deleted workspace.
      if (untrack(() => isWorkspaceArchived(link.workspaceId)))
        await archivedWorkspaces.loadWorkspace(link.workspaceId)
      if (!untrack(() => ownsDestination(link)))
        return false
      // A tab-sourced link may reach an archived workspace before its private
      // metadata hydrates. Check that live family pin over the Worker channel
      // so we focus and switch the open tab instead of opening a duplicate modal.
      const source = untrack(() => !existingViewerFor(link) && isWorkspaceArchived(link.workspaceId)
        ? sourceTabFor(link)
        : undefined)
      if (source) {
        const reply = await workerPrivate.getTabPayload(link.workerId, { tabId: source.id }, { signal: controller.signal })
        if (!ownsDestination(link) || sourceTabFor(link)?.id !== source.id)
          return false
        const owner = { workerId: link.workerId, type: source.type }
        const pin = tabPayloadView(reply.payload, reply)
        if (isArtifactGroupLink(link)) {
          if (pin?.kind !== 'artifactGroup')
            return false
          tabMetadata.patchPayload(source.id, tabPayloadMetadata(pin), { source: owner })
          if (pin.address.ref?.groupId === link.groupId)
            authorizedSourceTabId = source.id
        }
        else {
          if (pin?.kind !== 'artifact' || pin.address.ref?.artifactId !== link.artifactId)
            return false
          tabMetadata.patchPayload(source.id, tabPayloadMetadata(pin), { source: owner })
          authorizedSourceTabId = source.id
        }
      }
      if (!placementFor(link))
        return false
      if (isArtifactGroupLink(link))
        await workerArtifact.getArtifactGroupTree(link.workerId, { address: artifactGroupLinkAddress(link), maxDepth: 1 }, { signal: controller.signal })
      else
        await workerArtifact.listArtifactRevisions(link.workerId, { address: artifactLinkAddress(link), limit: 1 }, { signal: controller.signal })
      return isCurrent()
    }
    const open = async (link: AnyArtifactLink) => {
      const destination = placementFor(link)
      if (!destination)
        return false
      const tile = 'tileId' in destination
        ? { tileId: destination.tileId }
        : {}
      if (isArtifactGroupLink(link)) {
        if ('existing' in destination && destination.existing) {
          revealTab(destination.existing)
          return true
        }
        handleSelectWorkspace(link.workspaceId)
        return tabOps.handleArtifactGroupOpen(artifactGroupLinkAddress(link), {
          workerId: link.workerId,
          workspaceId: link.workspaceId,
          ...tile,
        })
      }
      const address = artifactLinkAddress(link)
      if ('existing' in destination && destination.existing) {
        if (destination.existing.type === TabType.ARTIFACT && destination.existing.artifactAddress?.ref?.revisionId === link.revisionId) {
          revealTab(destination.existing)
          return true
        }
        handleSelectWorkspace(link.workspaceId)
        return tabOps.handleArtifactOpen(address, {
          workerId: link.workerId,
          workspaceId: link.workspaceId,
          targetTabId: destination.existing.id,
          activate: true,
        })
      }
      handleSelectWorkspace(link.workspaceId)
      return tabOps.handleArtifactOpen(address, {
        workerId: link.workerId,
        workspaceId: link.workspaceId,
        ...tile,
      })
    }

    void (async () => {
      try {
        let link: AnyArtifactLink | undefined
        if (fromHash) {
          clearArtifactContinuation()
          link = parseAnyArtifactLinkHash(hash)
          if (!link || !await authorize(link) || !await open(link))
            throw new Error('The artifact link is unavailable.')
        }
        else {
          link = await takeArtifactContinuation(hubOrigin(), authorize, open)
        }
        if (!isCurrent() || !link)
          return
        setArtifactLinkFailure(false)
        if (!isArtifactGroupLink(link) && link.sourceKind === 'tab' && !hasLiveTabRecord(link.sourceId))
          originalViewers.remember(link, userId)
        if (fromHash)
          navigate(location.pathname + location.search, { replace: true })
      }
      catch (error) {
        if (isCurrent()) {
          log.warn('Could not open the artifact link', error)
          setArtifactLinkFailure(true)
        }
      }
    })()
  })

  /**
   * Run a new-tab action on a branch's checkout.
   *
   * The tab is placed on the ACTIVE workspace's focused tile, so the branch's
   * own workspace becomes active first. The sidebar lists every workspace's
   * tree, so a branch row often belongs to a workspace the user is not looking
   * at, and without the switch the tab would land in the wrong one.
   *
   * `switchWorkspace` writes one signal, and `layoutStore.placementTileId()`
   * derives from it, so the placement inside `run` already resolves against the
   * new workspace -- there is nothing to await.
   */
  const atStartPoint = (at: WorkspaceStartAt, run: (target: NewTabTarget) => void) => {
    if (at.workspaceId && at.workspaceId !== workspace.activeWorkspaceId())
      handleSelectWorkspace(at.workspaceId)
    else if (isMobileLayout())
      closeMobileOverlay()
    run({ ...at })
  }

  /**
   * Location-scoped tab-creation actions shared by workspace rows (dialog
   * openers), checkout rows, and single-Worker folder rows (direct
   * provider/shell launch plus dialog openers).
   */
  const workspaceStartActions: WorkspaceStartActions = {
    onNewAgentAt: at => atStartPoint(at, openAgentDraft),
    onNewAgentWithProviderAt: (at, provider) => atStartPoint(at, target => void agentOps.handleOpenAgent(provider, target)),
    onNewTerminalAt: at => atStartPoint(at, openTerminalDraft),
    onNewTerminalWithShellAt: (at, shell) => atStartPoint(at, target => void termOps.handleOpenTerminalWithShell(shell, target)),
    onNewBrowserAt: at => atStartPoint(at, target => tabOps.requestBrowserOpen(target)),
    onNewComputerAt: at => atStartPoint(at, target => tabOps.requestComputerOpen(target)),
  }

  /**
   * Branch mutations for both surfaces that render a branch menu: the
   * sidebar's per-branch row and the composer's branch chip. Tab-creation
   * items on those menus come from `workspaceStartActions` above.
   */
  const branchActions: BranchRefActions = {
    onChangeBranch: openChangeBranchDialog,
    onDeleteBranch: (ref) => {
      const worktreeTabReview = tabOps.captureWorktreeTabReview(ref.tabs, undefined, !ref.isWorktree)
      openPinnedCheckoutDialog(deleteBranchDialog, pins, {
        checkoutPinId: ref.checkoutPinId,
        workerId: ref.workerId,
        gitToplevel: ref.gitToplevel,
        isWorktree: ref.isWorktree,
        tabs: ref.tabs,
        ...(worktreeTabReview !== undefined && { worktreeTabReview }),
      })
    },
  }

  // Handle workspace deletion cleanup. Selection fallback is owned solely by
  // `resolveActiveWorkspace` once the refreshed workspace and section lists
  // arrive, so local, bulk (`emptyArchive`), and remote deletions follow the
  // same archive-aware MRU fallback policy.
  const handleDeleteWorkspace = (deletedId: string) => {
    drafts.deleteWorkspace(deletedId)
    closedTabs.deleteWorkspace(deletedId)
    creation.retireWorkspace(deletedId)
    evictWorkspaceTreeCollapse(deletedId)
  }

  /** The repository of each tab and each pin of a workspace. */
  const repositoryKeysOf = (workspaceId: string): string[] => [
    ...tabView.forWorkspace(workspaceId).map(tab => repoGitView(tab, repoGitStore).repositoryKey ?? ''),
    ...pins.forWorkspace(workspaceId).map(pin => pin.repositoryKey ?? ''),
  ]

  // Promise-based confirmation callbacks for workspace operations
  const handleConfirmDeleteWorkspace = (workspaceId: string): Promise<WorkspaceDeletion | undefined> => {
    const scratch = reviewScratchFolders({
      workspaceId,
      ...(isWorkspaceArchived(workspaceId)
        ? { loadTabs: () => archivedWorkspaces.loadLayout(workspaceId) }
        : {}),
      tabs: tabView.all,
      isOnline: workerId => workerOnlineState(workerSection.workers(), workerId) === true,
      isHydrated: tabId => tabMetadata.get(tabId)?.hydrated === true,
    })
    return new Promise((resolve) => {
      confirmDeleteWsDialog.open({
        workspaceId,
        scratchFolders: scratch.folders,
        checking: scratch.checking,
        workerName: workerInfoStore.getName,
        memory: createWorkspaceMemory(memoryStore, memoryNames, workspaceId, () => repositoryKeysOf(workspaceId)),
        resolve,
      })
    })
  }

  const workspaceDeletion = createWorkspaceDeletion({
    sectionStore,
    loadSections,
    onRefreshWorkspaces: () => loadWorkspaces(),
    onDeleteWorkspace: handleDeleteWorkspace,
    isSyncConnected: userEvents.bootstrapped,
  })

  provideAutomationShell({
    openRun: openAutomationRun,
    openWorkspace: handleSelectWorkspace,
    listTabs: () => tabView.all(),
    spawnedByAgentId: id => tabMetadata.get(id)?.spawnedByAgentId,
    agentActivity: id => agentActivityStore.publishedStateIfKnown(id),
    toggleTabPin: tabOps.handleTogglePin,
    isFolderPinned: (workerId, dir) => isDirPinned(dir, pins.pinnedPathsForWorker(workerId)),
    resolveWorkerPins: workerId => pins.resolveWorkerPins(workerId),
    isWorkspacePinned: id => allWorkspaces().some(w => w.id === id && w.pinned),
    isWorkspaceArchived: id => archivedWorkspaceIds().has(id),
    renameWorkspace: id => locateWorkspaceRow(id, { rename: true }),
    async deleteAutomation(automation) {
      const { workspaceId } = automation
      const result = await new Promise<AutomationDeletionResult>((resolve) => {
        confirmDeleteAutomationDialog.open({
          automation,
          memory: createWorkspaceMemory(memoryStore, memoryNames, workspaceId, () => repositoryKeysOf(workspaceId)),
          resolve,
        })
      })
      if (result === 'offline')
        return await workspaceDeletion.performDelete(workspaceId, 'single')
      if (result === 'deleted')
        await workspaceDeletion.finishDelete([workspaceId])
      return result === 'deleted'
    },
  })

  const handleConfirmArchiveWorkspace = (workspaceId: string): Promise<boolean> =>
    new Promise((resolve) => {
      confirmArchiveWsDialog.open({ workspaceId, resolve })
    })

  const handleConfirmArchiveCheckout = (): Promise<boolean> =>
    new Promise((resolve) => {
      confirmArchiveCheckoutDialog.open({ resolve })
    })

  const handleConfirmEmptyArchive = (count: number): Promise<boolean> =>
    new Promise((resolve) => {
      confirmEmptyArchiveDialog.open({ count, resolve })
    })

  // Tile renderer (tab bars, tile content, editor panel)
  // One binding, shared by the tile renderer's quote/mention handlers and the
  // sidebar's file mention. All three used to hand-copy the same object literal.
  const mruEditorDeps = mruAgentEditorDeps({
    view: tabView,
    selection,
    layoutStore,
    floatingWindowStore,
    getWorkspaceId: () => workspace.activeWorkspaceId() ?? undefined,
  })

  const openChildArtifactTarget = (
    payload:
      | { kind: 'artifact', address: ArtifactAddress, title?: string | undefined, mode?: ArtifactViewMode | undefined }
      | { kind: 'artifactGroup', address: ArtifactGroupAddress, title?: string | undefined },
    at: { workerId: string, workspaceId: string, tileId: string },
  ) => {
    if (!at.workspaceId || !at.workerId || !at.tileId || !isWorkspaceMutatableById(at.workspaceId))
      return
    openChildArtifactDialog.open({
      ...payload,
      workspaceId: at.workspaceId,
      workerId: at.workerId,
      tileId: at.tileId,
      focusedTabId: activeTab()?.id,
    })
  }

  const chooseArtifactParent = (
    address: ArtifactAddress,
    at: { workerId: string, workspaceId: string, tileId: string },
    title?: string,
    mode?: ArtifactViewMode,
  ) => openChildArtifactTarget({ kind: 'artifact', address, title, mode }, at)

  const chooseArtifactGroupParent = (
    address: ArtifactGroupAddress,
    at: { workerId: string, workspaceId: string, tileId: string },
    title?: string,
  ) => openChildArtifactTarget({ kind: 'artifactGroup', address, title }, at)

  const filesDrawer = createDrawerFileOpen({
    isMobileLayout,
    overlay: mobileOverlay,
    closeAll: closeMobileOverlay,
    focusFile: () => {
      // The panel of a new tab mounts first, and a dialog that closes gives the focus back.
      requestAnimationFrame(() => {
        const tab = activeTab()
        if (tab?.type === TabType.FILE)
          document.getElementById(`panel-${tab.id}`)?.focus({ preventScroll: true })
      })
    },
  })

  const chooseFileParent = (path: string, at: { workerId: string, workingDir: string }, openSource?: FileOpenSource) => {
    const workspaceId = workspace.activeWorkspaceId()
    if (!workspaceId || !isWorkspaceMutatableById(workspaceId))
      return
    openChildFileDialog.open({
      path,
      openSource,
      workspaceId,
      workerId: at.workerId,
      workingDir: at.workingDir,
      focusedTabId: activeTab()?.id,
    })
  }

  /** Open a sidebar section where the user sees it: in the drawer of the phone, or in its sidebar. */
  function showSidebarSection(sectionType: SectionType, unavailableMessage: string, show?: () => void) {
    const section = sectionStore.state.sections.find(s => s.sectionType === sectionType)
    if (!section) {
      showWarnToast(unavailableMessage)
      return
    }
    const side = section.sidebar === Sidebar.LEFT
      ? 'left'
      : 'right'
    if (isMobileLayout()) {
      mobileOverlayState.openDrawer(side)
    }
    else {
      ;(side === 'left'
        ? expandLeftSidebarRef()
        : expandRightSidebarRef())?.()
    }
    batch(() => {
      expandSectionBySide.get(section.sidebar)?.(section.id)
      show?.()
    })
  }

  /** Open the Files section where the user sees it: in the drawer of the phone, or in its sidebar. Then run `show`. */
  function showFilesSection(show: () => void) {
    showSidebarSection(SectionType.FILES, 'Files section is not available', show)
  }

  /** Open the Workers section where the user sees it: in the drawer of the phone, or in its sidebar. */
  function showWorkersSection() {
    showSidebarSection(SectionType.WORKERS, 'Workers section is not available')
  }

  const [requestedBranchReview, setBranchReview] = createSignal<BranchReviewRequest>()
  /** The request comes with a change of the active tab, so only another selection ends it, and not that change. */
  const branchReview = createMemo(() => {
    const request = requestedBranchReview()
    return request && keepsFocusElsewhere(request.tabId)
      ? request
      : undefined
  })
  /** The tab that shows a checkout of a workspace: the active one when it is there, or the first root tab. */
  function reviewTabOf({ workspace: { id }, checkout }: WorkspaceReviewDebt): Tab | undefined {
    if (!liveWorkspaces().some(workspace => workspace.id === id))
      return undefined
    const active = selection.activeTabForWorkspace(id)
    return active && repoKeyFromTab(active) === checkout
      ? active
      : tabView.forWorkspace(id).find(tab => reviewedCheckouts([tab], isWorkspaceArchived).has(checkout))
  }
  const reviewDebtActions: ReviewDebtActions = {
    canOpen: review => reviewTabOf(review) !== undefined,
    open(review) {
      const tab = reviewTabOf(review)
      if (!tab)
        return
      // This closes each drawer of the phone, so the one of Files opens after it.
      revealTab(tab, { focusElsewhere: true })
      if (!isMobileLayout())
        locateWorkspaceTab(tab, 'content')
      // Files can show another folder than the one of the tab.
      pins.stopInspecting()
      if (tab.type === TabType.AGENT && tab.workingDir)
        tabMetadata.patch(tab.id, { inspectedRoot: tab.workingDir })
      showFilesSection(() => setBranchReview({ tabId: tab.id, checkout: review.checkout }))
    },
  }

  const localLinkActivator = createLocalLinkActivator({
    statFile: (workerId, req) => workerFile.statFile(workerId, req),
    openFile: (path, at, target, placement) => {
      if (isMobileLayout())
        mobileOverlayState.closeAll()
      if (placement === 'child')
        chooseFileParent(path, at)
      else
        void tabOps.handleFileOpen(path, undefined, at, target)
    },
    revealDirectory: ({ workerId, path, canonicalPath }) => {
      const flavor = flavorFromOs(workerInfoStore.getOs(workerId))
      const contains = (root: string) => relativeUnder(path, root, flavor) !== null
      if (filesContext().workerId !== workerId || !contains(filesContext().workingDir)) {
        const tab = allLiveTabs().find(t => t.workerId === workerId && (
          (t.workingDir && contains(t.workingDir)) || (t.type === TabType.AGENT && t.additionalDirs?.some(contains))
        ))
        if (!tab) {
          showWarnToast('Open a tab in this folder on the selected Worker first.')
          return
        }
        pins.stopInspecting()
        revealTab(tab, { focusElsewhere: true })
        if (tab.type === TabType.AGENT)
          tabMetadata.patch(tab.id, { inspectedRoot: tab.additionalDirs?.find(contains) ?? tab.workingDir ?? '' })
      }
      archivedPreviewDialog.close()
      showFilesSection(() => {
        setFileTreePath(path)
        setDirectoryReveal({
          path,
          ...(canonicalPath
            ? { canonicalPath }
            : {}),
          nonce: ++directoryRevealNonce,
        })
      })
    },
    showWarning: (message, cause) => {
      if (cause !== undefined)
        showWarnToastWithLoggedCause(message, cause)
      else
        showWarnToast(message)
    },
  })

  onCleanup(onStorageAccountChange(() => {
    setArtifactLinkFailure(false)
    originalViewers.clear()
    localLinkActivator.cancelPending()
    localLinkActivator.clearCanonicalRootCache()
    setDirectoryReveal(undefined)
    archivedPreviewDialog.close()
  }))

  createEffect(on(
    () => workspace.activeWorkspaceId(),
    (nextWsId) => {
      if (archivedPreviewDialog.value()?.workspaceId !== nextWsId)
        archivedPreviewDialog.close()
    },
    { defer: true },
  ))

  // Cancel any in-flight stat or pending reveal on workspace or active-tab change;
  // watch scalar identities (never `activeWorkspace()` or `activeTab()`, whose object
  // references rebuild on background metadata refreshes).
  createEffect(on(
    () => [
      workspace.activeWorkspaceId(),
      activeTabIdentity(),
    ] as const,
    () => {
      localLinkActivator.cancelPending()
      setDirectoryReveal(undefined)
    },
    { defer: true },
  ))

  const handleActivateLocalLink = (
    rawHref: string,
    source: Parameters<typeof localLinkActivator.activate>[1],
  ) => {
    void localLinkActivator.activate(rawHref, source)
  }

  activateMentionInShell = createShellMentionActivator({
    findLiveTab: tabId => allLiveTabs().find(t => t.id === tabId),
    revealTab,
    selectWorkspace: handleSelectWorkspace,
    revealWorkersSection: showWorkersSection,
    openMemory,
    openAutomation: (automationId) => {
      const found = automationsStore.find(automationId)
      if (found)
        openAutomationDialog({ kind: 'runs', automation: refOf(found) })
    },
    activeTabWorkerId: () => activeTab()?.workerId,
    activeWorkspaceId: () => workspace.activeWorkspaceId() ?? undefined,
    openArtifact: (address, target) => void tabOps.handleArtifactOpen(address, target),
    openArtifactGroup: (address, target) => void tabOps.handleArtifactGroupOpen(address, target),
    activateLocalLink: handleActivateLocalLink,
    workerHomeDir: workerId => workerInfoStore.getHomeDir(workerId),
    workerFlavor: workerId => flavorFromOs(workerInfoStore.getOs(workerId)),
  })

  const handleDirectoryRevealHandled = (nonce: number) => {
    setDirectoryReveal(prev => (prev?.nonce === nonce
      ? undefined
      : prev))
  }

  const [sidebarFocusRequest, setSidebarFocusRequest] = createSignal<TabItemOps['sidebarFocusRequest']>()
  onCleanup(auth.onAccountEnd(() => setSidebarFocusRequest(undefined)))
  function locateWorkspaceRow(
    workspaceId: string,
    opts: { tab?: Tab | null | undefined, focus?: 'sidebar' | 'content', rename?: boolean } = {},
  ) {
    const row = allWorkspaces().find(w => w.id === workspaceId)
    if (!row)
      return
    const section = isWorkspaceArchived(row.id)
      ? sectionStore.getArchivedSection()
      : sectionStore.getInProgressSection()
    if (!section)
      return

    const left = section.sidebar === Sidebar.LEFT
    if (isMobileLayout()) {
      mobileOverlayState.openDrawer(left ? 'left' : 'right')
    }
    else {
      (left
        ? expandLeftSidebarRef()
        : expandRightSidebarRef())?.()
    }

    const focus = opts.focus ?? 'sidebar'
    batch(() => {
      expandSectionBySide.get(section.sidebar)?.(section.id)
      const query = sectionFilterQuery(section.id)
      if (query && !filterWorkspaces([row], query, workspaceTitles.titleOf, workspaceRepositories.searchableNames).length)
        setSectionFilterQuery(section.id, '')
      if (opts.tab) {
        setWorkspacesExpanded([row.id], true)
        if (focus === 'sidebar' && opts.tab.tileId && tabKey(opts.tab) === activeTabIdentity())
          drafts.revealSelectedTab(opts.tab.tileId, tabKey(opts.tab))
      }
      setSidebarTabReveal(undefined)
      setSidebarFocusRequest({
        workspaceId: row.id,
        tabKey: opts.tab
          ? tabKey(opts.tab)
          : null,
        focus: focus === 'sidebar',
        ...(opts.rename ? { rename: true } : {}),
      })
    })
  }
  function locateWorkspaceTab(tab = activeTab(), focus: 'sidebar' | 'content' = 'sidebar') {
    const id = tab?.workspaceId ?? workspace.activeWorkspaceId()
    if (!id)
      return
    locateWorkspaceRow(id, { tab, focus })
  }

  const moveTabInSidebar = async (tab: Tab, parentId: string) => {
    if (!isWorkspaceMutatableById(tab.workspaceId))
      return false
    if ((await commitTabParent(tab, parentId)).kind !== 'committed')
      return false
    const parent = parentId
      ? tabView.forWorkspace(tab.workspaceId).find(tab => tab.id === parentId)
      : undefined
    selection.setActiveById(tab.type, tab.id)
    locateWorkspaceTab(tab)
    setTabLocationStatus(parent
      ? `${tabDisplayLabel(tab)} moved under ${tabDisplayLabel(parent)}.`
      : `${tabDisplayLabel(tab)} moved to the top level.`)
    return true
  }
  const startupBannerVisibleRef = createImperativeRef<(id: string) => boolean>()
  const workerLifecycle = createWorkerLifecycle({
    account: auth.workerTrustScope,
    workers: workerSection.workers,
    online: isWorkerAvailableForLaunch,
    verifyWorkerKey: reviewSidebarWorkerKey,
    sshHosts: workerSection.sshHosts,
    sshActions: workerSection.sshHostActions,
    local: createLocalWorkerController({ scope: auth.workerTrustScope }),
    localId: distributedLocalWorkerId,
    tabs: () => tabView.all(),
    browserSession: id => browserStore.connection(id) === 'open'
      ? browserStore.state(id)
      : undefined,
    computerSession: id => computerStore.connection(id) === 'open'
      ? computerStore.state(id)
      : undefined,
    layoutState,
    renderedTabs: () => projection()?.renderedTabs ?? [],
    tabLabel: tabDisplayLabel,
    workspaces: () => allWorkspaces().map(row => ({
      id: row.id,
      title: workspaceTitleText(workspaceTitles.titleOf(row)),
    })),
    workerName: workerInfoStore.getName,
    wake: wakeWorkerStreams,
  })
  onCleanup(auth.onAccountEnd(workerLifecycle.reset))
  onCleanup(workerLifecycle.reset)

  async function reviewSidebarWorkerKey(id: string, scope: WorkerTrustScope = auth.workerTrustScope()): Promise<void> {
    const { signal, storageAccount } = scope
    if (signal.aborted || !storageAccount)
      return
    try {
      const { pin } = await readWorkerKeyPin(id, { accountId: storageAccount, signal })
      signal.throwIfAborted()
      if (pin)
        await channelManager.openChannelForKeyReview(id, signal)
      else
        await channelManager.openChannelForFirstContactReview(id, signal)
      if (auth.workerTrustScope() === scope && !signal.aborted)
        privateStreams.reconnectNow(id)
    }
    catch (error) {
      if (!signal.aborted)
        log.debug('Worker key review did not complete', { workerId: id, error })
    }
  }

  // The section creates these callbacks before the workspace projection exists.
  function inspectLaunch(id: string, signal: AbortSignal) {
    return workerLifecycle.inspectLaunch(id, signal)
  }
  function reviewWorkerUpdate(id: string) {
    workerLifecycle.open(id, WorkerLifecycleAction.REFRESH_AND_RESTART)
  }

  const restart = createAgentRestart({
    account: auth.workerTrustScope,
    view: tabView,
    layoutState,
    renderedTabs: () => projection()?.renderedTabs ?? [],
    writable: isWorkspaceMutatableById,
    online: isWorkerAvailableForLaunch,
    owned: (id, userId) => workerSection.workers().some(worker => worker.id === id && worker.registeredBy === userId),
    blocked: (tab) => {
      const state = agentComposerActionStates.forAgent(tab.id)
      return tabOps.closingTabKeys().has(tabKey(tab)) || settingsLoading.pendingAxes(tab.id).size > 0
        || state.advanceInFlight() || state.pauseInFlight()
    },
    focused: () => activeTab()?.id,
    startupBannerVisible: id => startupBannerVisibleRef()?.(id) === true,
    reveal: revealTab,
    workerName: workerInfoStore.getName,
    workspaceName: id => workspaceTitle(id) || id,
    queues: agentInputQueueStore,
    recovery: createAgentInputRecoveryOperations({
      view: tabView,
      store: agentInputQueueStore,
      workerName: workerInfoStore.getName,
    }),
  })
  onCleanup(auth.onAccountEnd(restart.reset))
  onCleanup(restart.reset)
  const tileMoves = useTileMove({ view: tabView, selection, layoutStore, floatingWindowStore })
  const [failoverTarget, setFailoverTarget] = createSignal<AgentTab>()
  onCleanup(auth.onAccountEnd(() => setFailoverTarget(undefined)))
  function revealAgentReplacement(id: string, activeWorkspace: string) {
    if (workspace.activeWorkspaceId() !== activeWorkspace)
      return
    const replacement = tabView.get(tabKey({ type: TabType.AGENT, id }))
    if (replacement?.workspaceId === activeWorkspace)
      revealTab(replacement)
  }
  createEffect(on([() => activeTab()?.id, workspace.activeWorkspaceId], ([next, activeWorkspace], previous) => {
    const retired = previous?.[0]
    if (!retired || retired !== reconnectRetiredAgent || retired === next
      || !activeWorkspace || activeWorkspace !== previous?.[1]) {
      return
    }
    const abort = new AbortController()
    onCleanup(() => abort.abort())
    void layoutRuntime.locateReplacement(retired, abort.signal).then((id) => {
      if (id && !abort.signal.aborted) {
        replaceRetiredAgentInHistory(retired, id, activeWorkspace)
        revealAgentReplacement(id, activeWorkspace)
      }
    }).catch(() => {})
  }, { defer: true }))
  const sharedTabActions = {
    destinations: (tab) => {
      const ws = projection()?.workspaces.get(tab.workspaceId)
      if (!tab.tileId || !ws || !isWorkspaceMutatableById(tab.workspaceId))
        return []
      const activeTitle = (id: string) => {
        const selected = selection.activeTabForTile(id)
        const item = drafts.displayedItem(id, selected, tabView.forTile(id))
        return item?.kind === 'draft' ? 'New Tab' : selected && tabDisplayLabel(selected)
      }
      const title = workspaceTitle(tab.workspaceId)
      return tabDestinations(ws, tab.tileId, activeTitle).map(destination => ({
        ...destination,
        workspaceTitle: title,
        move: () => {
          if (!isWorkspaceMutatableById(tab.workspaceId) || tabOps.closingTabKeys().has(tabKey(tab)))
            return
          tileMoves.moveTabToTile(tab, destination.tileId)
        },
      }))
    },
    onFailover: (tab: AgentTab) => {
      if (isWorkspaceMutatableById(tab.workspaceId) && tab.workerId && isWorkerAvailableForLaunch(tab.workerId))
        setFailoverTarget(tab)
    },
    restartAction: restart.actionFor,
    onTogglePin: tabOps.handleTogglePin,
    roleMenu: tab => roleMenuOf(memoryStore, tab, roleId => void agentOps.handleAgentRoleChange(tab.id, roleId)),
    onNewWithSameSettings: (tab) => {
      if (!isWorkspaceMutatableById(tab.workspaceId) || tabOps.closingTabKeys().has(tabKey(tab)))
        return
      if (!tab.workerId || !isWorkerAvailableForLaunch(tab.workerId)) {
        showWarnToast('Connect to the source Worker before opening another tab.')
        return
      }
      const origin = {
        workspaceId: tab.workspaceId,
        workerId: tab.workerId,
        tileId: tab.tileId,
        parentTabId: tab.parentTabId,
        afterTabId: tab.id,
        retryKey: 'same-settings',
        onError: (error: unknown) => showWarnToast('Failed to open a tab with the same settings', error),
      }
      if (tab.type === TabType.AGENT) {
        if (settingsLoading.pendingAxes(tab.id).size > 0) {
          showWarnToast('Wait for the agent settings to finish updating.')
          return
        }
        const provider = tab.agentProvider
        void creation.openAgent({
          ...origin,
          request: {
            sessionSource: { case: 'settingsSourceAgentId', value: tab.id },
          },
          onCommitted: () => {
            if (provider)
              touchMruProvider(provider)
          },
        })
      }
      else {
        if (!tab.workingDir || !tab.shell) {
          showWarnToast('Wait for the terminal settings to load.')
          return
        }
        void creation.openTerminal({
          ...origin,
          request: {
            workingDir: tab.workingDir,
            shell: tab.shell,
            shellStartDir: tab.shellStartDir ?? '',
            cols: DEFAULT_TERMINAL_COLS,
            rows: DEFAULT_TERMINAL_ROWS,
          },
        })
      }
      if (isMobileLayout())
        closeMobileOverlay()
    },
    onLocateTab: tab => locateWorkspaceTab(tab),
    onChooseParent: tab => reparentDialog.open(tab),
    onDetach: tab => void moveTabInSidebar(tab, ''),
    onSetAttentionMode: (tab, mode) => {
      if (!isWorkspaceMutatableById(tab.workspaceId))
        return
      const currentMode = effectiveTabAttentionMode(tab)
      if (mode === currentMode)
        return
      if (mode === TabAttentionMode.NORMAL && (currentMode === TabAttentionMode.DELEGATED || currentMode === TabAttentionMode.MUTED)) {
        promoteTabToNormalWithAck(tab, tabAttentionAck, tabMetadata)
        return
      }
      emitSetTabAttentionMode(tab.type, tab.id, mode)
    },
    onOpenChild: tab => launcher.open('agent', {
      workspaceId: tab.workspaceId,
      ...tabLaunchLocation(tab),
      parentTabId: tab.id,
    }),
    onFork: tab => launcher.open('agent', {
      workspaceId: tab.workspaceId,
      ...tabLaunchLocation(tab),
      forkId: tab.id,
      parentTabId: activeTab()?.id ?? tab.id,
    }),
  } satisfies TabItemOps

  const activeWorkspaceTabs = () => {
    const wsId = workspace.activeWorkspaceId()
    return wsId
      ? tabView.forWorkspace(wsId)
      : []
  }

  const workerOnlineById = createMemo(() => {
    const map = new Map<string, boolean>()
    for (const w of workerSection.workers())
      map.set(w.id, w.online)
    return map
  })
  const isArtifactWorkerOnline = (workerId: string) => workerOnlineById().get(workerId) !== false

  const activeWorkspaceArtifactWorkers = createWorkspaceArtifactWorkers({
    tabs: activeWorkspaceTabs,
    fallbackWorkerId: () => {
      const current = getCurrentTabContext().workerId
      if (current && isArtifactWorkerOnline(current))
        return current
      return workerSection.workers().find(w => w.online)?.id
    },
    fallbackWorkingDir: () => getCurrentTabContext().workingDir,
    isWorkerOnline: isArtifactWorkerOnline,
    workerNameFn: wId => workerInfoStore.getName(wId) || undefined,
  })

  const activeWorkspaceOpenArtifacts = createOpenArtifactTabsIndex(
    activeWorkspaceTabs,
    () => {
      const wsId = workspace.activeWorkspaceId()
      const active = wsId
        ? selection.activeTabForWorkspace(wsId)
        : undefined
      return active
        ? tabKey(active)
        : null
    },
  )

  const showArtifacts = createWorkspaceArtifactsPresence({
    workspaceId: workspace.activeWorkspaceId,
    workers: activeWorkspaceArtifactWorkers,
    openArtifacts: activeWorkspaceOpenArtifacts,
  })

  /** Open a Browser tab's page in the system's browser, through a Desktop tunnel when its Worker is remote. */
  const openBrowserPageInSystemBrowser = (target: SystemBrowserTarget) => {
    void openInSystemBrowser(target, {
      isLocalWorker: workerId => isLocalWorker(workerSection.workers(), workerId, localSolo(), distributedLocalWorkerId()),
      tunnels: workerSection.tunnelStore,
      scope: auth.workerTrustScope,
    }).catch((err: unknown) => showWarnToast('Could not open the page in your browser.', err))
  }

  const browserTab = createBrowserTabIdentity()
  onCleanup(browserTab.dispose)

  const usageWorkers = createMemo<UsageWorkerTarget[]>(() =>
    workerSection.workers().map(w => ({
      id: w.id,
      name: workerInfoStore.getName(w.id) || w.id,
      online: w.online,
    })),
  )

  createEffect(() => {
    const ids = workerSection.workers().map(w => w.id)
    if (ids.length > 0)
      void usageStore.hydrateOfflineCache(ids)
  })

  // Desktop warm workspace LRU (capacity 3): keeps active + up to 2 recent
  // workspaces mounted in stable insertion order, evicting archived/deleted
  // workspaces immediately and resetting on account end or mobile layout.
  const warmWorkspacePool = createWarmWorkspacePool({ capacity: DEFAULT_WARM_WORKSPACE_CAPACITY })
  const [warmWorkspaceResetEpoch, setWarmWorkspaceResetEpoch] = createSignal(0)
  const resetWarmWorkspaces = () => {
    warmWorkspacePool.reset()
    setWarmWorkspaceResetEpoch(v => v + 1)
  }
  onCleanup(auth.onAccountEnd(resetWarmWorkspaces))
  onCleanup(onStorageAccountChange(resetWarmWorkspaces))
  const warmWorkspaceIds = createMemo<readonly string[]>(() => {
    warmWorkspaceResetEpoch()
    if (!auth.storageAccount()) {
      warmWorkspacePool.reset()
      return []
    }
    const activeId = workspace.activeWorkspaceId()
    if (isMobileLayout()) {
      warmWorkspacePool.reset()
      return activeId
        ? [activeId]
        : []
    }
    const liveNonArchivedIds = new Set<string>()
    for (const row of workspaceStore.state.workspaces) {
      if (!isWorkspaceArchived(row.id))
        liveNonArchivedIds.add(row.id)
    }
    // Keep the active workspace mounted even while viewing an archived workspace
    // or before workspaceStore finishes bootstrapping; non-active archived or
    // deleted workspaces are pruned immediately.
    if (activeId)
      liveNonArchivedIds.add(activeId)
    warmWorkspacePool.prune(liveNonArchivedIds)
    return warmWorkspacePool.visit(activeId)
  }, [], { equals: shallowEqualArrays })

  const [desktopDraftsOpen, setDesktopDraftsOpen] = createSignal(false)
  const draftsDrawerOpen = () => (isMobileLayout() ? mobileOverlay() === 'drafts' : desktopDraftsOpen())
  const openDraftsDrawer = () => {
    if (isMobileLayout()) {
      mobileOverlayState.openDrafts()
    }
    else {
      searchStore.closeDocked()
      setDesktopDraftsOpen(true)
    }
  }
  const toggleDraftsDrawer = () => {
    if (isMobileLayout()) {
      mobileOverlayState.toggleDrafts()
    }
    else {
      setDesktopDraftsOpen((open) => {
        if (!open)
          searchStore.closeDocked()
        return !open
      })
    }
  }
  const closeDraftsDrawer = () => {
    if (isMobileLayout())
      mobileOverlayState.closeDrafts()
    else
      setDesktopDraftsOpen(false)
  }
  createEffect(() => {
    if (searchStore.dockedOpen())
      setDesktopDraftsOpen(false)
  })

  let reviewJumpNonce = 0
  const [activeReviewJump, setActiveReviewJump] = createSignal<ReviewJump | undefined>(undefined)
  const consumeReviewJump = (nonce: number) => {
    if (activeReviewJump()?.nonce === nonce)
      setActiveReviewJump(undefined)
  }

  const pendingSearchJumps = createPendingSearchJumps({ onAccountEnd: auth.onAccountEnd })

  const tileRenderer = createTileRenderer({
    visibleAgentIds,
    storageAccount: auth.storageAccount,
    agentComposerActionStates,
    mruEditorDeps,
    stores: {
      view: tabView,
      metadata: tabMetadata,
      selection,
      chatStore,
      agentInputQueueStore,
      controlStore,
      layoutStore,
      agentSessionStore,
      agentActivityStore,
      repoGitStore,
      reviewMarks,
      draftComments,
      workerOnline,
    },
    taskScope,
    landmarkLabels,
    terminalPresence,
    ops: { agentOps, termOps },
    onDirectInput: takeOverIfDelegated,
    queueClientId: browserTab.tabId,
    workspace: {
      activeWorkspace,
      warmWorkspaceIds,
      attachUtilityPane: utilityPanes.attach,
      isWorkspaceArchived,
      isWorkspaceMutatable: isWorkspaceMutatableById,
    },
    tab: {
      handleTabSelect: tabOps.handleTabSelect,
      handleTabClose: tabOps.handleTabClose,
      closeTabTree: tabOps.closeTabTree,
      setIsTabEditing: tabOps.setIsTabEditing,
      isTabEditing: tabOps.isTabEditing,
      closingTabKeys: tabOps.closingTabKeys,
      restart,
      tabItemOps: sharedTabActions,
    },
    newTab: {
      newAgentLoadingProvider,
      newShellLoading,
      openAgentDraft,
      openTerminalDraft,
      launcher,
      openBrowser: target => tabOps.requestBrowserOpen(target),
      openSideChats: () => void tabOps.handleOpenSideChatsTab(),
      openComputer: target => tabOps.requestComputerOpen(target),
      onReopenClosedTab: () => { void closedTabReopen.reopenLast() },
      canReopenClosedTab: () => closedTabReopen.canReopen(),
      onlineWorkerIds: () => workerSection.workers().filter(w => w.online).map(w => w.id),
    },
    chrome: {
      isMobileLayout,
      mobileOverlay: mobileOverlayState,
      onOpenDraftsDrawer: openDraftsDrawer,
      draftsDrawerOpen,
    },
    reviewJump: {
      active: activeReviewJump,
      onConsumed: consumeReviewJump,
      onShowComment: comment => jumpToDraftComment(comment),
    },
    fileSearchWindow: pendingSearchJumps.fileSearchWindow,
    artifactSearchQuery: pendingSearchJumps.artifactSearchQuery,
    refs: { focusEditorRef, getScrollStateRef, forceScrollToBottomRef },
    floatingWindow: {
      store: floatingWindowStore,
      onDetachTab: handleDetachTab,
      onAttachTab: handleAttachTab,
    },
    settingsLoading,
    onOpenBackgroundTask,
    onGoalAction: runGoalAction,
    onOpenChatImage: tabOps.handleChatImageOpen,
    onOpenArtifact: tabOps.handleArtifactOpen,
    onOpenArtifactAsChild: chooseArtifactParent,
    onOpenArtifactGroup: (address, at, initialSelection) => { void tabOps.handleArtifactGroupOpen(address, at, initialSelection) },
    onOpenArtifactGroupAsChild: chooseArtifactGroupParent,
    onOpenBrowserTab: tabOps.handleBrowserOpen,
    originalViewerCloseFor: originalViewers.closeFor,
    onRevealArtifactOrigin: revealTab,
    onActivateLocalLink: handleActivateLocalLink,
    onOpenMobileSearch: () => searchStore.openMobile(),
    artifacts: {
      workers: activeWorkspaceArtifactWorkers,
      openArtifacts: activeWorkspaceOpenArtifacts,
    },
    branch: {
      actions: branchActions,
      startActions: workspaceStartActions,
      isWorkerKnownOnline: workerId => isWorkerKnownOnline(workerSection.workers(), workerId),
    },
    // Only runtimes with Desktop tunnels can open a Browser tab's page in the
    // system's browser: web and distributed mobile clients have no local tunnel
    // to reach a remote Worker's loopback ports.
    openInSystemBrowser: isTunnelAvailable()
      ? openBrowserPageInSystemBrowser
      : undefined,
    usageWorkers,
    navigationHistory: {
      getChatOrigin: agentId => navHistoryRef?.chatOriginBridge.getChatOrigin(agentId),
      setChatOrigin: (agentId, origin) => navHistoryRef?.chatOriginBridge.setChatOrigin(agentId, origin),
      onChatJumpCommitted: (agentId, before, after, cause) => navHistoryRef?.chatOriginBridge.onChatJumpCommitted(agentId, before, after, cause),
      jumpToChatOrigin: agentId => navHistoryRef?.chatOriginBridge.jumpToChatOrigin(agentId) ?? false,
      onSubLocationChange: (tab, subLocation, cause) => navHistoryRef?.recordSubLocationJump(tab, subLocation, cause),
      withArrivalSubLocation: (tab, subLocation, fn) => (navHistoryRef ? navHistoryRef.withArrivalSubLocation(tab, subLocation, fn) : fn()),
      withCause: (cause, fn) => (navHistoryRef ? navHistoryRef.withCause(cause, fn) : fn()),
      captureDeparting: () => navHistoryRef?.captureDeparting(),
      highlightedTileId: () => navHistoryRef?.highlightedTileId() ?? null,
      tabBarNavigation: buildNavigationControlsProps('mobile'),
    },
  })
  startupBannerVisibleRef.set(tileRenderer.startupBannerVisible)
  isFocusedChatOutlineOpenRef = tileRenderer.isFocusedChatOutlineOpen
  resolveMemorySelectionDestination = tileRenderer.resolveSelectionDestination

  const [overviewOpen, setOverviewOpen] = createSignal(false)
  const [overviewOpener, setOverviewOpener] = createSignal<HTMLElement>()
  const isNavigationBlocked = () => overviewOpen() || searchStore.mobileOpen()

  const navHistory = useNavigationHistory({
    stores: {
      tabView,
      drafts,
      layoutStore,
      floatingWindowStore,
      workspaceStore,
      workspaceTitle,
      archivedWorkspaces,
    },
    state: {
      browserTabId: browserTab.tabId,
      isBootstrapped,
      displayedItem,
      activeWorkspaceId: workspace.activeWorkspaceId,
      isTabVisible,
      isDraftVisible: (draft) => {
        const wsId = workspace.activeWorkspaceId()
        if (!wsId || draft.workspaceId !== wsId)
          return false
        const tileId = drafts.effectiveTileId(draft)
        if (!tileId)
          return false
        const item = drafts.displayedItem(tileId, selection.activeTabForTile(tileId), tabView.forTile(tileId))
        return item?.kind === 'draft' && item.draft.id === draft.id
      },
      hasBlockingPrompt,
      isDeepLinkPending: () => Boolean(stringParam(searchParams.tab)?.trim()),
      isNavigationBlocked,
    },
    actions: {
      revealTab,
      showWorkspace,
      focusTile,
      focusEditor,
      focusTerminal: focusTerminalInstance,
      setLocationStatus: text => setLocationStatus({ text }),
      locateReplacement: layoutRuntime.locateReplacement,
      onBeforeReveal: () => {
        searchStore.closeMobile()
        if (isMobileLayout())
          closeMobileOverlay()
      },
    },
    surfaces: {
      captureSubLocation: tileRenderer.captureSurfaceSubLocation,
      restoreSubLocation: tileRenderer.restoreSurfaceSubLocation,
    },
    lifecycle: {
      onAccountEnd: auth.onAccountEnd,
    },
  })
  navHistoryRef = navHistory

  const buildHistoryHostCallbacks = <E extends KeyboardEvent | MouseEvent>(source: 'mouse' | 'keyboard') => ({
    onBack: (ev: E) => { navHistory.goBack(source, ev) },
    onForward: (ev: E) => { navHistory.goForward(source, ev) },
    onClosePreferences: closePreferences,
    isPreferencesTopmost: isPreferencesTopmostDialog,
    isNavigationBlocked,
  })
  useHistoryMouseButtons(buildHistoryHostCallbacks<MouseEvent>('mouse'))
  useHistoryEscapeGuard(buildHistoryHostCallbacks<KeyboardEvent>('keyboard'))

  useChatAutoFocus(() => tileRenderer.focusedAgentId())

  /**
   * The quake key of the focused tab, for the panel and for the watch plan.
   *
   * Both need the SAME answer: the panel renders the entry for this key, so
   * "is a quake terminal on screen?" is exactly "does the focused key's entry
   * exist and is it open". Two derivations of that would let the FULL/NOTIFY
   * watch decision disagree with what the user is looking at, which is how a
   * visible shell stops receiving bytes.
   */
  const activeQuakeKeyId = createMemo(() => {
    const key = quakeKeyForTab(tileRenderer.focusedQuakeTab() ?? undefined)
    return key === undefined
      ? null
      : quakeKeyId(key)
  })
  activeQuakeKeyIdRef = activeQuakeKeyId

  function handleNextAttentionTab() {
    // The command goes to a tab, and a question about the memory has none.
    const items = attentionItems().filter(item => item.kind === 'tab')
    if (items.length === 0)
      return
    const focused = tileRenderer.resolveFocusedTab()
    const focusedKey = focused
      ? tabKey(focused)
      : null
    const currentIdx = focusedKey
      ? items.findIndex(item => item.key === focusedKey)
      : -1
    const next = currentIdx >= 0
      ? items[(currentIdx + 1) % items.length]!
      : items[0]!
    navHistory.withCause('attention-cycle', () => handleSelectAttentionItem(next))
  }

  // Moving to another layout while Overview is open is part of the same visit.
  const [overviewSelection, setOverviewSelection] = createStore<OverviewSelection>({
    scope: 'current',
    interval: 'last',
    openedAt: 0,
    lastVisit: 0,
  })
  function toggleOverview() {
    if (overviewOpen()) {
      setOverviewOpen(false)
      return
    }
    searchStore.closeDialog()
    searchStore.closeMobile()
    const expanded = launcher.expandedDraft()
    if (expanded)
      launcher.collapse(expanded.id)
    setOverviewOpener(document.activeElement instanceof HTMLElement ? document.activeElement : undefined)
    closeMobileOverlay()
    const openedAt = Date.now()
    setOverviewSelection({ scope: 'current', interval: 'last', openedAt, lastVisit: startOverviewVisit(openedAt) })
    setOverviewOpen(true)
  }
  createEffect(() => {
    if (launcher.expandedDraft() || searchStore.dialogOpen() || searchStore.mobileOpen())
      setOverviewOpen(false)
  })
  onCleanup(auth.onAccountEnd(() => {
    setOverviewOpen(false)
  }))

  const resolveArtifactTargetTileId = (wsId: string): string =>
    layoutStore.focusedTileId() ?? layoutStore.tileOrderFor(wsId)[0] ?? ''

  const searchController = createSearchController({
    activeTabId: () => activeTab()?.id,
    searchStore,
    pendingSearchJumps,
    isMobileLayout,
    activeWorkspaceId: () => workspace.activeWorkspaceId(),
    getLocalActiveWorkingDir,
    workers: () => workerSection.workers(),
    getWorkerName: id => workerInfoStore.getName(id),
    allTabs: () => tabView.all(),
    tabsForWorkspace: wsId => tabView.forWorkspace(wsId),
    loadArchivedWorkspaceOfTab: tabId => archivedWorkspaces.loadWorkspaceOfTab(tabId),
    locateTabOnHub: async (tabId) => {
      const { tab } = await workspaceClient.locateTab({ tabId })
      return tab?.tab?.tabId
    },
    revealTab,
    revealChatTarget: opts => tileRenderer.revealChatTarget(opts),
    openFile: (path, title, at, target) => {
      void tabOps.handleFileOpen(path, title, at, target)
    },
    resolveArtifactTargetTileId,
    openArtifactGroup: (address, opts) => {
      void tabOps.handleArtifactGroupOpen(address, opts)
    },
    openArtifact: (address, opts) => {
      void tabOps.handleArtifactOpen(address, opts)
    },
    openMemory,
    showWorkspace,
    allDraftComments: () => draftComments.allDrafts(),
    jumpToDraftComment,
    openDraftsDrawer,
    findAutomation: id => automationsStore.find(id),
    openAutomationRuns: ref => openAutomationDialog({ kind: 'runs', automation: ref }),
    editAutomation,
    closeOverview: () => setOverviewOpen(false),
    onAccountEnd: auth.onAccountEnd,
    navigationHistory: {
      captureDeparting: () => navHistory.captureDeparting(),
      withCause: (cause, fn) => navHistory.withCause(cause, fn),
      withArrivalSubLocation: (tab, subLocation, fn) => navHistory.withArrivalSubLocation(tab, subLocation, fn),
    },
  })

  /** Goes to the place of an anchor, in the version that it describes, and shows the draft comment or the side chat there. */
  function jumpToAnchor(workerId: string, anchored: FileAnchored, { kind, id }: Pick<ReviewJumpTarget, 'kind' | 'id'>) {
    const workspaceId = workspace.activeWorkspaceId() ?? ''
    const target = anchored.anchor?.target
    if (!workspaceId || !target)
      return
    const jumpTarget: ReviewJumpTarget = { kind, id, anchor: anchored.anchor }
    const nonce = ++reviewJumpNonce

    if (extractFileAnchor(anchored)) {
      const openCheckouts = tabView.forWorkspace(workspaceId)
        .filter(tab => tab.workerId === workerId)
        .map((tab) => {
          const dir = tabGitToplevelForKey(tab, repoGitStore) || tab.workingDir || ''
          if (!dir)
            return undefined
          const key = repoKey(workerId, dir)
          const git = repoGitStore.get(key)
          const branch = git?.branch || undefined
          return { dir, repoRoot: git?.repoRoot || undefined, branch }
        })
        .filter((c): c is NonNullable<typeof c> => c !== undefined)

      const resolved = resolveFileAnchorJump(anchored, openCheckouts)
      if (!resolved.ok) {
        showWarnToast(kind === 'comment' ? 'Cannot open comment' : 'Cannot open the file', { message: resolved.reason })
        return
      }
      const { workingDir, absoluteFilePath: absPath } = resolved
      navHistoryRef?.captureDeparting()
      setActiveReviewJump({ workerId, resolvedFilePath: absPath, target: jumpTarget, nonce })

      // An open file keeps its view, and the viewer changes it only when it does not show the version of the card.
      const isOpen = tabView.forWorkspace(workspaceId).some(tab =>
        tab.type === TabType.FILE && tab.workerId === workerId && tab.filePath === absPath)
      const written = writtenView(anchored.anchor) ?? 'working'
      void tabOps.handleFileOpen(absPath, undefined, {
        workerId,
        workingDir: workingDir || absPath,
        workspaceId,
        ...(isOpen
          ? {}
          // No tab stores the diff since the last review. The viewer opens it after the review loaded.
          : { forceModes: fileModesOf(written === 'reviewed-vs-working' ? 'merge-base-vs-working' : written, preferences.diffView()) }),
      })
      return
    }

    if (target.case === 'artifact') {
      navHistoryRef?.captureDeparting()
      if (kind === 'comment')
        setActiveReviewJump({ workerId, target: jumpTarget, nonce })
      const tileId = layoutStore.focusedTileId() ?? ''
      const address = libraryArtifactAddress(target.value.artifactId, target.value.artifactRevisionId)
      void tabOps.handleArtifactOpen(address, {
        workerId,
        workspaceId,
        tileId,
        title: target.value.artifactTitle,
      })
      return
    }

    if (target.case === 'terminal') {
      const { terminalId, workingDir } = target.value
      void jumpToTerminal({ workerId, terminalId, workingDir, kind }, {
        tabView,
        quakeStore,
        revealTab,
        isCurrent: () => nonce === reviewJumpNonce,
      })
      return
    }

    if (target.case === 'chatMessage') {
      const agentId = target.value.agentId
      const agentTab = tabView.getAgentTab(agentId)
      // The Side Chats tab also lists the chats of other workspaces.
      if (agentTab && kind === 'sideChat' && agentTab.workspaceId !== workspaceId) {
        revealTab(agentTab)
        void tileRenderer.jumpToAgentMessage(agentId, target.value.messageSeq, target.value.messageId, workerId)
        return
      }
      if (agentTab?.workspaceId !== workspaceId) {
        // A failover gives the tab to another agent, and the message stays with the earlier one.
        void jumpToAttemptMessage({ workerId, agentId, seq: target.value.messageSeq, messageId: target.value.messageId, kind }, {
          resolveTab: async id => agentTab ?? searchController.resolveTabForSearch(id),
          showAttemptMessage: searchController.showAttemptMessage,
          isCurrent: () => nonce === reviewJumpNonce,
        })
        return
      }
      const wasSameTab = activeTab()?.type === TabType.AGENT && activeTab()?.id === agentTab.id
      const messageSub = {
        kind: 'chat' as const,
        position: {
          kind: 'message' as const,
          seq: String(target.value.messageSeq),
          ...(target.value.messageId ? { messageId: target.value.messageId } : {}),
        },
      }
      let arrivalVisitId: string | undefined
      if (wasSameTab) {
        navHistoryRef?.captureDeparting()
        tabOps.handleTabSelect(agentTab)
      }
      else {
        if (navHistoryRef)
          navHistoryRef.withArrivalSubLocation(agentTab, messageSub, () => tabOps.handleTabSelect(agentTab))
        else
          tabOps.handleTabSelect(agentTab)
        arrivalVisitId = navHistoryRef?.currentVisitId()
      }
      if (kind === 'comment')
        setActiveReviewJump({ workerId, target: jumpTarget, nonce })
      void tileRenderer.jumpToAgentMessage(agentId, target.value.messageSeq, target.value.messageId, workerId, { recordHistory: false }).then((outcome) => {
        if (outcome === 'found') {
          if (wasSameTab)
            navHistoryRef?.recordSubLocationJump(agentTab, messageSub, 'visit', { skipDepartingCapture: true })
        }
        else {
          consumeReviewJump(nonce)
          if (!wasSameTab && arrivalVisitId && navHistoryRef?.currentVisitId() === arrivalVisitId)
            navHistoryRef.captureDeparting()
        }
      })
    }
  }

  function jumpToDraftComment({ workerId, comment }: WorkspaceDraftComment) {
    jumpToAnchor(workerId, comment, { kind: 'comment', id: comment.id })
  }

  useShortcuts({
    onToggleOverview: toggleOverview,
    view: tabView,
    selection,
    getActiveWorkspaceId: () => workspace.activeWorkspaceId(),
    layoutStore,
    tabOps,
    openAgentDraft,
    openTerminalDraft,
    openBrowserDraft,
    openComputerDraft,
    launcher,
    onReopenClosedTab: () => closedTabReopen.reopenLast(),
    onOpenUsageTab: () => tabOps.handleOpenUsageTab(),
    onOpenSideChatsTab: () => tabOps.handleOpenSideChatsTab(),
    startWorkspace: workspaceCreation.startWorkspace,
    hasActiveWorkspace: () => activeWorkspace() !== null,
    toggleFloatingTab: handleToggleFloatingTab,
    toggleLeftSidebar: () => {
      if (isMobileLayout()) {
        toggleMobileDrawer('left')
      }
      else {
        toggleLeftSidebarRef()?.()
      }
    },
    toggleRightSidebar: () => toggleRightSidebarRef()?.(),
    onNextAttentionTab: handleNextAttentionTab,
    onOpenCommandPalette: openCommandPalette,
    navigationHistory: navHistory,
    onOpenGlobalSearch: () => searchController.openGlobalSearch(),
    onFindInPane: () => tileRenderer.openFocusedPaneFind(),
    onSearchNextResult: () => searchController.stepNextResult(),
    onSearchPreviousResult: () => searchController.stepPreviousResult(),
    doubleTapShift: preferences.doubleTapShiftCommandPalette,
    onLocateActiveTab: () => locateWorkspaceTab(),
    activeTabType,
    resolveFocusedTab: tileRenderer.resolveFocusedTab,
    isActiveWorkspaceArchived,
    splitFocusedTile: tileRenderer.splitFocusedTile,
    advanceFocusedInputQueue: tileRenderer.advanceFocusedInputQueue,
    // Both resolve the terminal from the DOM, which is the same question the
    // `terminalFocused` guard on these bindings asks -- and the only one that
    // reaches a quake terminal, which has no tab for a tile-shaped lookup to
    // walk. `scrollFocusedTabPage` falls back to the focused tile's tab for a
    // chat transcript, which has no terminal of its own.
    scrollFocusedTabPage: tileRenderer.scrollFocusedTabPage,
    stepFocusedChat: tileRenderer.stepFocusedChat,
    toggleFocusedChatOutline: tileRenderer.toggleFocusedChatOutline,
    backFocusedChat: tileRenderer.backFocusedChat,
    writeToFocusedTerminal,
    getLocalActiveWorkingDir,
    customKeybindings: preferences.customKeybindings,
    preferredExternalAppId: preferences.preferredExternalAppId,
    setPreferredExternalAppId: preferences.setPreferredExternalAppId,
    quakePanel: {
      open: tab => void quakeStore.open(tab),
      close: key => quakeStore.close(key),
      toggle: tab => quakeStore.toggle(tab),
    },
  })

  const activeArtifactTarget = createMemo(() => {
    const wsId = workspace.activeWorkspaceId()
    const active = wsId
      ? selection.activeTabForWorkspace(wsId)
      : undefined
    if (!active?.workerId)
      return undefined
    if (active.type === TabType.ARTIFACT) {
      const artifactId = active.artifactAddress?.ref?.artifactId
      return artifactId
        ? { workerId: active.workerId, artifactId, kind: 'artifact' as const }
        : undefined
    }
    if (active.type === TabType.ARTIFACT_GROUP) {
      const groupId = active.artifactGroupAddress?.ref?.groupId
      return groupId
        ? { workerId: active.workerId, artifactId: groupId, kind: 'group' as const }
        : undefined
    }
    return undefined
  })

  const resolveSidebarArtifactTarget = (workerId: string, requireTile: boolean) => {
    const wsId = workspace.activeWorkspaceId()
    if (!wsId || !workerId)
      return undefined
    const tileId = resolveArtifactTargetTileId(wsId)
    if (requireTile && !tileId)
      return undefined
    if (isMobileLayout())
      closeMobileOverlay()
    return { workspaceId: wsId, workerId, tileId }
  }

  const sidebarArtifactPlacement = (workerId: string, title?: string) => {
    const target = resolveSidebarArtifactTarget(workerId, false)
    if (!target)
      return undefined
    return {
      workerId: target.workerId,
      workspaceId: target.workspaceId,
      ...(target.tileId
        ? { tileId: target.tileId }
        : {}),
      ...(title
        ? { title }
        : {}),
    }
  }

  const handleSidebarOpenArtifact = (workerId: string, address: ArtifactAddress, title?: string) => {
    const placement = sidebarArtifactPlacement(workerId, title)
    if (placement)
      void tabOps.handleArtifactOpen(address, placement)
  }

  const handleSidebarOpenArtifactAsChild = (workerId: string, address: ArtifactAddress, title?: string) => {
    const target = resolveSidebarArtifactTarget(workerId, true)
    if (target)
      chooseArtifactParent(address, target, title)
  }

  const handleSidebarOpenArtifactGroup = (workerId: string, address: ArtifactGroupAddress, title?: string) => {
    const placement = sidebarArtifactPlacement(workerId, title)
    if (placement)
      void tabOps.handleArtifactGroupOpen(address, placement)
  }

  const handleSidebarOpenArtifactGroupAsChild = (workerId: string, address: ArtifactGroupAddress, title?: string) => {
    const target = resolveSidebarArtifactTarget(workerId, true)
    if (target)
      chooseArtifactGroupParent(address, target, title)
  }

  const handleSidebarOpenArtifactsLibrary = (workerId: string, workingDir: string) => {
    const target = resolveSidebarArtifactTarget(workerId, true)
    if (!target)
      return
    void tabOps.handleOpenArtifactsLibrary(target.workerId, {
      workspaceId: target.workspaceId,
      tileId: target.tileId,
    }, workingDir)
  }

  const handleSidebarRevealArtifactOrigin = (
    workerId: string,
    agentId: string,
    messageSeq: bigint,
    messageId: string,
    signal?: AbortSignal,
  ): Promise<boolean> => {
    if (isMobileLayout())
      closeMobileOverlay()
    return tileRenderer.revealArtifactOrigin(workerId, agentId, messageSeq, messageId, signal)
  }

  // Sidebar element factories
  const selectEmptyAutomation = createAutomationSelection(
    workspaceTitles,
    id => workspace.activeWorkspaceId() === id && isWorkspaceMutatableById(id)
      && !tabView.forWorkspace(id).length && !drafts.hasLiveDraftsOnTile(layoutStore.focusedTileId() ?? ''),
    automation => openAutomationDialog({ kind: 'runs', automation }),
  )

  // Use getters for reactive values so that LeftSidebar/RightSidebar props
  // remain reactive when accessed through the intermediate opts object.
  const sidebarOpts = (): SidebarElementsOpts => ({
    get workspaces() { return allWorkspaces() },
    workspaceTitles,
    archive: archivedWorkspaces,
    get activeWorkspaceId() { return workspace.activeWorkspaceId() },
    sectionStore,
    view: tabView,
    get displayedTabKey() { return activeTabIdentity() || null },
    loadSections,
    onSelectWorkspace: (id) => {
      handleSelectWorkspace(id)
      selectEmptyAutomation(id)
    },
    onStartWorkspace: workspaceCreation.startWorkspace,
    onRefreshWorkspaces: () => loadWorkspaces(),
    onDeleteWorkspace: handleDeleteWorkspace,
    onPostArchiveWorkspace: (workspaceId) => {
      const archived = sectionStore.getArchivedSection()
      if (archived)
        expandSectionBySide.get(archived.sidebar)?.(archived.id)
      for (const tab of tabView.forWorkspace(workspaceId)) {
        // Online Workers authoritatively clear and repopulate controlStore via
        // WatchWorkerPrivateEvents (AgentControlsState). Only clear locally
        // when the hosting Worker's private stream is offline so a stale
        // ListSections reply cannot wipe a resumed permission request.
        if (tab.type === TabType.AGENT && (!tab.workerId || !workerOnline.isOnline(tab.workerId)))
          controlStore.clearAgent(tab.id)
      }
    },
    onPendingWorkspaceMove: recordPendingWorkspaceMove,
    isSyncConnected: userEvents.bootstrapped,
    onConfirmDelete: handleConfirmDeleteWorkspace,
    onConfirmArchive: handleConfirmArchiveWorkspace,
    onConfirmEmptyArchive: handleConfirmEmptyArchive,
    onConfirmArchiveCheckout: handleConfirmArchiveCheckout,
    moveCheckout,
    workspaceStartActions,
    getCurrentTabContext: filesContext,
    getFilesTerminalTarget: () => {
      const pin = inspectedPin()
      if (pin)
        return { workerId: pin.workerId, workingDir: pin.path, checkoutPinId: pin.pinId }
      const { workerId, workingDir } = getCurrentTabContext()
      return workerId && workingDir
        ? { workerId, workingDir }
        : undefined
    },
    get fileRoots() {
      return inspectedPin()
        ? undefined
        : fileRoots()
    },
    get inspectingDraft() { return !!inspectionDraft() },
    get fileTreePath() { return fileTreePath() },
    onFileSelect: setFileTreePath,
    onFileOpen: (path, source) => {
      const context = filesContext()
      void filesDrawer.open(() => tabOps.handleFileOpen(path, source, context))
    },
    onFileOpenAsChild: (path, openSource) => chooseFileParent(path, getCurrentTabContext(), openSource),
    get isActiveWorkspaceArchived() { return isActiveWorkspaceArchived() },
    get showGoalsAndTodos() { return showGoalsAndTodos() },
    get activeTodos() { return activeTodos() },
    get showBackgroundTasks() { return showBackgroundTasks() },
    get activeBackgroundTasks() { return activeBackgroundTasks() },
    get activeBackgroundTasksFailed() { return activeBackgroundTasksFailed() },
    get activeGoal() { return activeGoalSurface() },
    onOpenBackgroundTask: item => onOpenBackgroundTask(item),
    onOpenChildTab,
    get attentionItems() { return attentionItems() },
    attentionActions,
    reviewDebt: reviewDebtOfWorkspaces,
    workspaceRepositories,
    attentionSettled,
    onSelectAttentionItem: handleSelectAttentionItem,
    onDismissAttentionItem: handleDismissAttentionItem,
    termOps,
    gitStatusStore: repoGitStore,
    get turnEndTrigger() { return turnEndTrigger() },
    get activeTabReady() { return activeTabReady() || !!inspectedPin() || !!draftInspectionTarget() },
    get activeFilePath() {
      const active = activeTab()
      return active?.type === TabType.FILE
        ? active.filePath
        : undefined
    },
    get hasActiveFileTab() {
      const active = activeTab()
      return active?.type === TabType.FILE
    },
    get workers() { return workerSection.workers() },
    get sshHosts() { return workerSection.sshHosts() },
    get localSolo() { return localSolo() },
    get localWorkerId() { return distributedLocalWorkerId() },
    workerInfoFn: workerSection.workerInfoFn,
    workerNameFn: workerInfoStore.getName,
    isWorkerStreamOnline: workerOnline.isOnline,
    onAddTunnel: workerSection.openAddTunnel,
    workerLifecycle,
    onRestartHermesGateway: workerId => restart.requestGatewayRestart(workerId),
    onDeregisterWorker: workerSection.openWorkerSettings,
    onRenameWorker: workerSection.renameWorker,
    onEditWorkerAppearance: workerSection.openEditAppearance,
    onOpenVersionMismatch: workerSection.openVersionMismatchDetails,
    onOpenUsageTab: (mode?: UsageViewMode) => {
      if (isMobileLayout())
        closeMobileOverlay()
      void tabOps.handleOpenUsageTab(undefined, mode)
    },
    resolvePendingReason,
    pendingActions: {
      onUpdateWorker: workerSection.openWorkerRemediation,
      onRetryStream: (workerId: string) => {
        privateStreams.reconnectNow(workerId)
      },
      onVerifyWorkerKey: (workerId: string) => void reviewSidebarWorkerKey(workerId),
    },
    onRegisterWorker: workerSection.openRegisterWorker,
    workerReconnect,
    sshHostActions: workerSection.sshHostActions,
    onTabClick: (type: number, id: string) => {
      // Route through the same handler as the TabBar so the sidebar inherits
      // its scroll-state save, batching, background-chat trim, and post-
      // switch focus side effects. Sidebar tabs come straight from the
      // store, so a missing lookup means the tab raced a close — bail.
      const tab = tabView.get(tabKey({ type: type as TabType, id }))
      if (tab) {
        if (isMobileLayout())
          closeMobileOverlay()
        tabOps.handleTabSelect(tab)
      }
    },
    tabItemOps: {
      onClose: tabOps.handleTabClose,
      onCloseTabs: (tabs) => { void tabOps.closeTabTree(tabs) },
      onReopenClosedTab: (wsId) => { void closedTabReopen.reopenLast(wsId) },
      canReopenClosedTab: wsId => closedTabReopen.canReopen(wsId),
      ...sharedTabActions,
      onRevealSource: (tab) => {
        if (!isMobileLayout())
          locateWorkspaceTab(tab)
      },
      get sidebarFocusRequest() { return sidebarFocusRequest() },
      onSidebarRevealHandled: () => setSidebarFocusRequest(undefined),
      get sidebarTabReveal() { return sidebarTabReveal() },
      onSidebarTabRevealHandled: (revision) => {
        setSidebarTabReveal(prev => (prev?.revision === revision
          ? undefined
          : prev))
      },
      onRename: (tab, title) => renameTab({ view: tabView, metadata: tabMetadata }, tab, title),
      registerEditing: tabOps.setIsTabEditing,
      get mobileDrawerOpen() { return isMobileLayout() && (mobileOverlay() === 'left' || mobileOverlay() === 'right') },
      get closingKeys() { return tabOps.closingTabKeys() },
    },
    // Tiles and both sidebar copies share the workspace's tab order.
    getWorkspaceTabOrder,
    branchActions,
    reviewDebtActions,
    get branchReview() { return branchReview() },
    onBranchReviewHandled: request => setBranchReview(current => current === request
      ? undefined
      : current),
    get directoryReveal() { return directoryReveal() },
    onDirectoryRevealHandled: handleDirectoryRevealHandled,
    onExpandSectionRef: registerExpandSection,
    onActivateLocalLink: handleActivateLocalLink,
    get showArtifacts() { return showArtifacts() },
    get showUsage() { return preferences.showSidebarUsageStrip() },
    get artifactWorkers() { return activeWorkspaceArtifactWorkers() },
    get openArtifacts() { return activeWorkspaceOpenArtifacts() },
    get activeArtifactTarget() { return activeArtifactTarget() },
    get workspaceArchived() { return isActiveWorkspaceArchived() },
    onOpenArtifact: handleSidebarOpenArtifact,
    onOpenArtifactAsChild: handleSidebarOpenArtifactAsChild,
    onOpenArtifactGroup: handleSidebarOpenArtifactGroup,
    onOpenArtifactGroupAsChild: handleSidebarOpenArtifactGroupAsChild,
    onOpenArtifactsLibrary: handleSidebarOpenArtifactsLibrary,
    onRevealArtifactOrigin: handleSidebarRevealArtifactOrigin,
  })

  // Refresh when the active Git context changes, including when the tab finishes starting.
  // Deferred onto a post-paint frame so tab switches paint first.
  const gitStatusContextKey = createMemo(() => {
    const ctx = filesContext()
    return `${ctx.workerId}\0${ctx.gitToplevel}\0${ctx.workingDir}\0${activeTabReady()}`
  })
  createEffect(on(gitStatusContextKey, () => {
    onCleanup(scheduleDeferredFrame(refreshGitStatusForActiveTab))
  }))

  // The layer components close over the parent's scope so the outer JSX
  // stays flat — no nested `<Show>` ladders, no need to thread the dozens
  // of in-scope closures (handle*, tile/agent stores, layout store, etc.)
  // through props.
  //
  // The only decision left is desktop vs mobile. The "workspace not found"
  // case went away with the per-workspace URL, and there is deliberately no case
  // for a non-workspace route and no route outlet — see the note on the `(app)`
  // layout, which is where such a case would have to be reintroduced.

  // One declaration for both shell layers: the desktop and mobile mounts differ
  // only in WHERE the panel hangs, never in what it is given.
  const overviewWorking = createMemo(() => {
    if (!overviewOpen() && !tabView.all().some(t => t.type === TabType.OVERVIEW && isTabOnScreen(t, workspace.activeWorkspaceId() ?? null, visibleKeyForTile)))
      return []
    return tabView.all().filter(isAgentTab).filter(tab => isTabWorking(tab, id => isWorkerKnownOnline(workerSection.workers(), id))).map((tab) => {
      const metadata = tabMetadata.get(tab.id)
      const git = repoGitView(tab, repoGitStore)
      return {
        tab,
        workspaceTitle: workspaceTitle(tab.workspaceId) || tab.workspaceId,
        role: roleDisplayName(memoryStore.roles(), tab.roleId ?? ''),
        todoCurrent: metadata?.todoCurrent,
        todoCompleted: metadata?.todoCompleted ?? 0,
        todoTotal: metadata?.todoTotal ?? 0,
        background: metadata?.bgTaskActive ?? 0,
        branch: git.branchLabel,
        added: git.diffStats.added,
        deleted: git.diffStats.deleted,
      }
    })
  })
  const canAddViewer = () => centerReady() && !isActiveWorkspaceArchived() && workerSection.workers().some(w => w.online)
  const openSearchTab = async () => {
    if (await tabOps.openSearchTab(searchStore.snapshot())) {
      searchStore.closeDialog()
      searchStore.closeMobile()
      searchStore.closeDocked()
    }
  }
  const openOverviewTab = async () => {
    if (await tabOps.openOverviewTab({ ...overviewSelection }))
      setOverviewOpen(false)
  }
  const overviewProps = {
    workspaceTitle,
    get workspaceCount() { return liveWorkspaces().length },
    get workers() { return usageWorkers() },
    get working() { return overviewWorking() },
    attention: {
      get items() { return attentionItems() },
      actions: attentionActions,
      onSelect: (item: AttentionItem) => {
        navHistoryRef?.captureDeparting()
        setOverviewOpen(false)
        handleSelectAttentionItem(item)
      },
      onDismiss: handleDismissAttentionItem,
    },
    onJump: (tab: AgentTab) => {
      setOverviewOpen(false)
      revealTab(tab)
    },
    onInterrupt: (tab: AgentTab) => void agentOps.handleInterrupt(tab.id),
  }
  const OverviewOverlaySlot = () => (
    <OverviewOverlay
      open={overviewOpen()}
      selection={overviewSelection}
      opener={overviewOpener()}
      {...overviewProps}
      workspaceId={workspace.activeWorkspaceId()}
      onOpenTab={canAddViewer() ? openOverviewTab : undefined}
      onClose={() => setOverviewOpen(false)}
      onScopeChange={scope => setOverviewSelection('scope', scope)}
      onIntervalChange={interval => setOverviewSelection('interval', interval)}
    />
  )

  const LauncherFullViewSlot = () => (
    <LauncherFullViewOverlay
      launcher={launcher}
      view={tabView}
      repoGitStore={repoGitStore}
      activity={id => agentActivityStore.publishedStateIfKnown(id)}
    />
  )

  const QuakeTerminalPanelSlot = () => (
    <QuakeTerminalPanel
      quakeStore={quakeStore}
      workspaceArchived={isActiveWorkspaceArchived()}
      view={tabView}
      metadata={tabMetadata}
      activeQuakeKeyId={activeQuakeKeyId}
      onClose={key => quakeStore.close(key)}
      onInput={termOps.handleTerminalInput}
      onResize={termOps.handleTerminalResize}
      onContentReady={id => tabMetadata.patch(id, { contentReady: true })}
      tabEditing={() => tabOps.isTabEditing() || isMobileOverlayOpen()}
      isWorkerStreamOnline={workerOnline.isOnline}
      presenceActive={terminalPresence.active()}
      presenceEpoch={terminalPresence.epoch()}
    />
  )

  // Keep the invitation owned by the shell while its active workspace changes.
  const invitation = (
    <DevtoolsInvitation
      ready={shellChromeVisible() && centerReady() && isWorkspaceRoute()}
      workers={workerSection.workers()}
      isConnected={id => workerStreamStatus.isReady(id) && workerOnline.isOnline(id)}
    />
  )

  const DraftCommentsDrawerSlot = (slotProps: { open: boolean, mobile?: boolean }) => (
    <DraftCommentsDrawer
      open={slotProps.open}
      workspaceId={workspace.activeWorkspaceId() ?? ''}
      workspaceArchived={isActiveWorkspaceArchived()}
      mobile={slotProps.mobile}
      isAnchorMoved={entry => draftComments.isAnchorMoved(entry.comment.id)}
      onClose={closeDraftsDrawer}
      onJump={jumpToDraftComment}
    />
  )

  const MobileShellLayer = () => (
    <MobileLayout
      overlay={mobileOverlay()}
      onCloseSheet={closeMobileSheet}
      onSwipe={applyMobileSwipe}
      swipeDisabled={searchStore.mobileOpen()}
      leftSidebarElement={createLeftSidebarElement(sidebarOpts())}
      rightSidebarElement={createRightSidebarElement(sidebarOpts())}
      draftsDrawerElement={<DraftCommentsDrawerSlot open={mobileOverlay() === 'drafts'} mobile />}
      tabBarElement={tileRenderer.tabBarElement()}
      setupInvitation={invitation}
      // Only while an overlay is not depending on the bar: a drawer and the
      // tab sheet both close through its toggles, and the sheet carries text
      // fields of its own, so the keyboard being up is not sufficient there.
      tabBarHidden={softKeyboardUp() && mobileOverlay() === 'none'}
      tileContent={
        // The same gate the desktop center paints on, for the same reason:
        // `state.root` falls back to a locally-minted placeholder leaf while
        // the projection has no tree, and rendering tile content against it
        // hands its action handlers a node the hub has never heard of. A
        // ternary (not <Show>) so the expression keeps re-deriving on a
        // focusedTileId change — MobileLayout's insert runs this getter in a
        // tracking scope. `centerReady()` is a BOOLEAN memo on purpose: the
        // insert would otherwise track `activeWorkspace()` by object
        // identity, and a list refresh that swaps the active workspace's
        // row would remount every pane mid-use.
        centerReady()
          ? tileRenderer.renderTileContent(layoutStore.focusedTileId(), workspace.activeWorkspaceId() ?? '')
          : (
              <WorkspaceCenterFallback
                noWorkspace={centerNoWorkspace()}
                bootstrapTimedOut={bootstrapTimedOut()}
                layoutRetry={layoutRetry()}
                launcher={launcher}
                view={tabView}
                repoGitStore={repoGitStore}
                activity={id => agentActivityStore.publishedStateIfKnown(id)}
              />
            )
      }
      editorPanel={<tileRenderer.FocusedAgentEditorPanel containerHeight={0} />}
      launcherFullView={<LauncherFullViewSlot />}
      overviewOpen={overviewOpen()}
      overviewOverlay={<OverviewOverlaySlot />}
      quakePanel={<QuakeTerminalPanelSlot />}
    />
  )

  let floatingLayerElement: HTMLDivElement | undefined
  const DesktopShellLayer = () => (
    <div class={titlebarStyles.titlebarLayout}>
      <CustomTitlebar
        onToggleLeftSidebar={() => toggleLeftSidebarRef()?.()}
        onToggleRightSidebar={() => toggleRightSidebarRef()?.()}
        leftSidebarVisible={leftSidebarVisible()}
        rightSidebarVisible={rightSidebarVisible()}
        localWorkingDir={getLocalActiveWorkingDir}
        draftCount={draftComments.draftCount()}
        draftsDrawerOpen={draftsDrawerOpen()}
        onToggleDraftsDrawer={toggleDraftsDrawer}
        navigation={buildNavigationControlsProps('titlebar')}
      />
      {invitation}
      <div class={titlebarStyles.titlebarContent}>
        <DesktopLayout
          setToggleLeftSidebar={fn => toggleLeftSidebarRef.set(fn)}
          setToggleRightSidebar={fn => toggleRightSidebarRef.set(fn)}
          setExpandLeftSidebar={fn => expandLeftSidebarRef.set(fn)}
          setExpandRightSidebar={fn => expandRightSidebarRef.set(fn)}
          setLeftSidebarVisible={setLeftSidebarVisible}
          setRightSidebarVisible={setRightSidebarVisible}
          layoutStore={layoutStore}
          activeWorkspaceId={workspace.activeWorkspaceId()}
          warmWorkspaceIds={warmWorkspaceIds()}
          centerReady={centerReady()}
          centerNoWorkspace={centerNoWorkspace()}
          bootstrapTimedOut={bootstrapTimedOut()}
          layoutRetry={layoutRetry()}
          launcher={launcher}
          view={tabView}
          repoGitStore={repoGitStore}
          activity={id => agentActivityStore.publishedStateIfKnown(id)}
          getInProgressSectionId={() => sectionStore.getInProgressSection()?.id ?? null}
          setCenterPanelHeight={setCenterPanelHeight}
          renderTile={(tileId, workspaceId) => tileRenderer.renderTile(tileId, workspaceId)}
          onRatioChange={(splitId, ratios) => layoutStore.updateRatios(splitId, ratios)}
          onGridRatiosChange={(gridId, axis, ratios) => layoutStore.updateGridRatios(gridId, axis, ratios)}
          createLeftSidebar={displayOpts => createLeftSidebarElement(sidebarOpts(), displayOpts)}
          createRightSidebar={displayOpts => createRightSidebarElement(sidebarOpts(), displayOpts)}
          onFileDrop={tileRenderer.handleFileDrop}
          fileDropMode={tileRenderer.fileDropMode()}
          editorPanel={<tileRenderer.FocusedAgentEditorPanel containerHeight={centerPanelHeight()} />}
          launcherFullView={<LauncherFullViewSlot />}
          overviewOpen={overviewOpen()}
          overviewOverlay={<OverviewOverlaySlot />}
          quakePanel={<QuakeTerminalPanelSlot />}
          dockedSearchPanel={(
            <DockedSearchPanel
              store={searchStore}
              workers={searchController.workerOptions()}
              onOpenTab={canAddViewer() ? openSearchTab : undefined}
              onOpenHit={searchController.handleOpenHit}
            />
          )}
          floatingWindowLayer={(
            <FloatingWindowLayer
              ref={(element) => { floatingLayerElement = element }}
              floatingWindowStore={floatingWindowStore}
              view={tabView}
              selection={selection}
              drafts={drafts}
              renderTile={tileId => tileRenderer.renderTile(tileId, workspace.activeWorkspaceId() ?? '')}
              onRatioChange={(windowId, splitId, ratios) => floatingWindowStore.updateRatios(windowId, splitId, ratios)}
              onGridRatiosChange={(windowId, gridId, axis, ratios) => floatingWindowStore.updateGridRatios(windowId, gridId, axis, ratios)}
              onCloseWindow={tileRenderer.requestCloseFloatingWindow}
              onActivateWindow={handleActivateFloatingWindow}
              onFileDrop={tileRenderer.handleFileDrop}
              fileDropMode={tileRenderer.fileDropMode()}
            />
          )}
        />
      </div>
    </div>
  )

  const reparentTargetSummary = createMemo(() => {
    const state = layoutState()
    if (!state)
      return null
    const workspaceOf = tabWorkspaces(state)
    const eligibleRootCountByWorkspace = new Map<string, number>()
    for (const row of Object.values(state.tabs)) {
      if (row.parentTabId || !canParentTab(row))
        continue
      const ws = workspaceOf(row.tileId)
      if (!ws)
        continue
      eligibleRootCountByWorkspace.set(ws, (eligibleRootCountByWorkspace.get(ws) ?? 0) + 1)
    }
    return { state, workspaceOf, eligibleRootCountByWorkspace }
  })

  const WorkspaceShellLayer = () => (
    <GridPopoverHostProvider>
      <div class={styles.workspaceShell}>
        {/* Both layouts sit in the same drag-provider sandwich: the section
              and tab drag contexts are layout-independent, so the stack lives
              here once instead of being re-declared and re-fed inside each
              layout. */}
        <SectionDragProvider
          sections={() => sectionStore.state.sections}
          onMoveSection={handleMoveSection}
          onMoveSectionServer={handleMoveSectionServer}
        >
          <TabDragProvider
            getOrder={getWorkspaceTabOrder}
            archived={isWorkspaceArchived}
            announce={setTabLocationStatus}
            onReorder={(workspaceId, kind, key, anchor, after) => {
              const order = getWorkspaceTabOrder(workspaceId)
              const current = sectionStore.captureSectionAccount()
              const source = tabView.get(key)
              const target = tabView.get(anchor)
              const result = kind === 'location'
                ? order.locations?.move(key, anchor, after)
                : source && target && order.reorderPeers(key)?.includes(anchor)
                  ? submitTabOrder(workspaceId, source.id, target.id, after)
                  : undefined
              if (!result) {
                setTabLocationStatus('The rows changed. Try moving the row again.')
                return
              }
              setSidebarFocusRequest(kind === 'tab'
                ? { workspaceId, tabKey: key, focus: true }
                : { workspaceId, tabKey: null, placeKey: key, focus: true })
              void result.then((outcome) => {
                if (current() && outcome.kind === 'committed')
                  setTabLocationStatus(kind === 'location' ? 'Location moved.' : 'Tab moved.')
              })
            }}
            onCrossWorkspaceMove={handleCrossWorkspaceMove}
            canTransfer={(source, key, target) => target === undefined
              ? liveWorkspaces().some(ws => canTransferTab(ws.id, key, source))
              : canTransferTab(target, key, source)}
            hasReparentTarget={(workspaceId, key) => {
              const tab = tabView.get(key)
              const summary = reparentTargetSummary()
              if (!tab || !summary || !isWorkspaceMutatableById(workspaceId) || tab.workspaceId !== workspaceId)
                return false
              const row = summary.state.tabs[tab.id]
              if (!ordinaryTabRecord(row))
                return false
              if (tab.parentTabId)
                return true
              if (summary.workspaceOf(row.tileId) !== workspaceId)
                return false
              const rootCount = summary.eligibleRootCountByWorkspace.get(workspaceId) ?? 0
              return rootCount > (canParentTab(row) ? 1 : 0)
            }}
            createReparentEligibility={(workspaceId, key) => {
              const tab = tabView.get(key)
              const state = layoutState()
              if (!tab || !state || !isWorkspaceMutatableById(workspaceId) || tab.workspaceId !== workspaceId)
                return undefined
              const check = tabParentEligibility(state, tab.id)
              return (parentId: string) => (parentId === ''
                ? Boolean(tab.parentTabId)
                : check(parentId))
            }}
            onReparent={(workspaceId, key, parentId) => {
              const tab = tabView.get(key)
              if (tab?.workspaceId === workspaceId)
                void moveTabInSidebar(tab, parentId)
            }}
          >
            <div role="status" class={srOnly}><Show when={tabLocationStatus()} keyed>{entry => <span>{entry.text}</span>}</Show></div>
            <div class={styles.windowContent}>
              <div class={styles.workspaceShellContent} inert={preferencesCoverWorkspace()}>
                <ContextSelectionComposer.Provider value={tileRenderer.resolveSelectionDestination}>
                  <Show when={!isMobileLayout()} fallback={<MobileShellLayer />}>
                    <DesktopShellLayer />
                    <DraftCommentsDrawerSlot open={desktopDraftsOpen()} />
                  </Show>
                  <UtilityTabs panes={utilityPanes} view={tabView} metadata={tabMetadata} memory={memoryStore} repoGitStore={repoGitStore} search={searchController} overview={overviewProps} />
                  <SideChatFloatingLayer phone={isMobileLayout()} />
                </ContextSelectionComposer.Provider>
              </div>
              <PreferencesSlot />
            </div>
            <Show when={softKeyboardUp() && (!isMobileLayout() || mobileOverlay() === 'none')}>
              <TerminalKeyBar visible />
            </Show>
            <RecoveredDrafts drafts={drafts} />
          </TabDragProvider>
        </SectionDragProvider>
      </div>
    </GridPopoverHostProvider>
  )

  const commandTerminals = createCommandTerminals({
    tabs: tabView,
    account: hubUserId,
    workspace: workspace.activeWorkspaceId,
    focusedTile: layoutStore.focusedTileId,
    writable: isWorkspaceMutatableById,
    available: (id, userId) => isWorkerAvailableForLaunch(id)
      && workerSection.workers().some(worker => worker.id === id && worker.registeredBy === userId),
    openTerminal: creation.openTerminal,
    select: tab => tabOps.handleTabSelect(tab),
    closePreferences,
    failed: error => showWarnToast('Failed to open the setup terminal', error),
    // A phone has no floating windows. The terminal then opens in the tile of the page.
    floatingArea: () => {
      const area = isMobileLayout() ? undefined : floatingLayerElement?.getBoundingClientRect()
      return area && area.width > 0 && area.height > 0
        ? { left: area.left, top: area.top, width: area.width, height: area.height }
        : undefined
    },
    openWindow: (workspaceId, geometry) => workspace.activeWorkspaceId() === workspaceId
      ? floatingWindowStore.addWindow(geometry)
      : undefined,
    closeEmptyWindow: (tileId, workspaceId) => void removeEmptyFloatingWindow(layoutStore, floatingWindowStore, tabView, tileId, workspaceId),
    raise: (tab) => {
      const windowId = tab.tileId ? floatingWindowStore.getWindowForTile(tab.tileId) : undefined
      if (windowId)
        floatingWindowStore.bringToFront(windowId)
    },
    preferencesBesideWorkspace: () => !preferencesCoverWorkspace(),
    outputOffset: id => tabMetadata.get(id)?.lastOffset,
  })

  const shell = () => (
    <CheckoutPinsContext.Provider value={pins}>
      <AvailableProvidersContext.Provider value={providerStore}>
        <WorkerRegistryProvider registry={workerSection.registry}>
          <TunnelProvider store={workerSection.tunnelStore}>
            <TabTunnelProvider actions={tabTunnelActions}>
              <UntrustedLinkConfirmProvider value={untrustedLinkHandler}>
                <Show when={failoverTarget()} keyed>
                  {tab => (
                    <FailoverAgentDialog
                      tab={tab}
                      roleName={roleDisplayName(memoryStore.roles(), tab.roleId ?? '')}
                      roleChoices={memoryStore.roles().find(role => role.roleId === tab.roleId)?.role?.agents}
                      childCount={tabView.forWorkspace(tab.workspaceId).filter(child => child.parentTabId === tab.id).length}
                      pendingInputCount={countFailoverPendingInputs(agentInputQueueStore.get(tab.id)?.items)}
                      onClose={() => setFailoverTarget(undefined)}
                      onFailover={(request, signal) => agentOps.failoverAgent(tab.workerId!, request, { signal })}
                      onReplaced={(response) => {
                        if (response.undeliveredQueueItems > 0)
                          showWarnToast(`Undelivered inputs on the previous attempt: ${response.undeliveredQueueItems}`)
                        setFailoverTarget(undefined)
                      }}
                    />
                  )}
                </Show>
                <DesktopResetRecovery />
                {/*
          Workspace selection lives inside the shell. When there is no valid
          selection, `resolveActiveWorkspace` can adopt a saved or first loaded
          workspace. The center shows its own fallback when it has no workspace
          to render.

          BootSplash sits as an absolute overlay until `shellReady`, then fades
          out over the revealed chrome (exit crossfade). The shell mounts
          underneath (visibility:hidden) so list/layout work continues; it becomes
          visible the moment the fade starts.
        */}
                <ReviewMarksContext.Provider value={reviewMarks}>
                  <DraftCommentsContext.Provider value={draftComments}>
                    <SideChatsContext.Provider value={sideChats}>
                      <SideChatHostContext.Provider value={sideChatHost}>
                        <FloatingCommentOverlayContext.Provider value={FloatingCommentOverlay}>
                          <div class={styles.bootShellHost}>
                            <div
                              class={styles.bootShellContent}
                              data-ready={shellChromeVisible()
                                ? ''
                                : undefined}
                              aria-hidden={shellChromeVisible()
                                ? undefined
                                : true}
                            >
                              <AgentTabHoverProvider repoGitStore={repoGitStore} sessionInfo={agentSessionStore.getInfo}>
                                <AttemptTabOpener.Provider value={tabOps.openPreviousAttempt}><WorkspaceShellLayer /></AttemptTabOpener.Provider>
                              </AgentTabHoverProvider>
                            </div>

                            {/*
                Dialogs sit outside the visibility-hidden shell chrome so a CLI path
                prompt (or any other dialog) that opens during the boot hold stays
                visible and usable on top of the splash.
              */}
                            <Show when={artifactLinkFailure()}>
                              <Dialog title="Cannot open the artifact link" onClose={dismissArtifactLink}>
                                <section>
                                  <p>Check that the workspace and its Worker are available, then try again.</p>
                                </section>
                                <footer class={actionsFooter}>
                                  <button
                                    type="button"
                                    onClick={() => {
                                      setArtifactLinkFailure(false)
                                      if (workspaceStore.state.error !== null)
                                        void loadWorkspaces()
                                      if (sectionStore.state.error !== null)
                                        void loadSections()
                                      if (workerSection.registry.error() !== null)
                                        void workerSection.refetchWorkers()
                                      setArtifactLinkAttempt(attempt => attempt + 1)
                                    }}
                                  >
                                    Retry
                                  </button>
                                </footer>
                              </Dialog>
                            </Show>
                            <tileRenderer.RecoveryDialog />
                            <tileRenderer.StartupPromptDialog />
                            <GlobalSearchDialog
                              open={searchStore.dialogOpen()}
                              mode="dialog"
                              store={searchStore}
                              workers={searchController.workerOptions()}
                              onOpenTab={canAddViewer() ? openSearchTab : undefined}
                              onOpenHit={searchController.handleOpenHit}
                              onClose={() => searchStore.closeDialog()}
                            />
                            <GlobalSearchDialog
                              open={searchStore.mobileOpen()}
                              mode="mobile"
                              store={searchStore}
                              workers={searchController.workerOptions()}
                              onOpenTab={canAddViewer() ? openSearchTab : undefined}
                              onOpenHit={searchController.handleOpenHit}
                              onClose={() => searchStore.closeMobile()}
                            />
                            <Show when={searchController.previousAttempt()} keyed>
                              {target => (
                                <AttemptTabOpener.Provider value={tabOps.openPreviousAttempt}>
                                  <PreviousAttemptDialog
                                    agentId={target.agentId}
                                    workerId={target.workerId}
                                    agentTitle={target.agentTitle}
                                    workingDir={target.workingDir}
                                    targetSeq={target.targetSeq}
                                    targetMessageId={target.targetMessageId}
                                    targetPartId={target.targetPartId}
                                    targetPartField={target.targetPartField}
                                    highlightQuery={target.highlightQuery}
                                    onClose={() => searchController.clearPreviousAttempt()}
                                  />
                                </AttemptTabOpener.Provider>
                              )}
                            </Show>

                            <AppShellDialogs
                              isViewerWorkerOnline={id => workerOnline.isOnline(id) && isWorkerKnownOnline(workerSection.workers(), id)}
                              creation={creation}
                              dialogs={dialogs}
                              onChildFileOpened={filesDrawer.afterOpen}
                              // The dialog states a refusal in its own slot, in the provider's words, so this
                              // path lets the rejection through rather than reporting it here.
                              onSetGoal={(agentId, objective) => agentOps.updateGoal(agentId, 'set', objective)}
                              busyProbe={busyProbe}
                              onUncertainDeletion={recoverBranchDeletion}
                              onBranchChanged={(repo, newBranch) => handleBranchChanged(
                                { repoGitStore, pins },
                                repo,
                                newBranch,
                              )}
                              activeWorkspace={activeWorkspace}
                              isWorkspaceMutatable={isWorkspaceMutatableById}
                              getCurrentTabContext={getCurrentTabContext}
                              automationStart={getAutomationStart}
                              tabOps={tabOps}
                              layoutStore={layoutStore}
                              repoGitStore={repoGitStore}
                              tabView={tabView}
                              onMoveTabParent={moveTabInSidebar}
                              messageContext={tileRenderer.messageContext}
                              onRevealArtifactOrigin={handleSidebarRevealArtifactOrigin}
                              onActivateLocalLink={handleActivateLocalLink}
                              reviewJump={activeReviewJump()}
                              onReviewJumpConsumed={consumeReviewJump}
                              onSearchEverything={q => searchController.openGlobalSearch(q)}
                            />

                            <workerSection.Dialogs />
                            <Show when={workerApprovalCode()} keyed>
                              {code => (
                                <ApproveWorkerDialog
                                  code={code}
                                  workers={workerSection.listedWorkers()}
                                  onClose={() => setSearchParams({ registerWorker: undefined }, { replace: true })}
                                />
                              )}
                            </Show>
                            <WorkerLifecycleDialog controller={workerLifecycle} />

                            <Show when={bootSplashMounted()}>
                              <div
                                class={styles.bootSplashOverlay}
                                data-exiting={shellReady()
                                  ? ''
                                  : undefined}
                                aria-hidden={shellReady() || undefined}
                              >
                                <BootSplash />
                              </div>
                            </Show>
                          </div>
                        </FloatingCommentOverlayContext.Provider>
                      </SideChatHostContext.Provider>
                    </SideChatsContext.Provider>
                  </DraftCommentsContext.Provider>
                </ReviewMarksContext.Provider>
              </UntrustedLinkConfirmProvider>
            </TabTunnelProvider>
          </TunnelProvider>
        </WorkerRegistryProvider>
      </AvailableProvidersContext.Provider>
    </CheckoutPinsContext.Provider>
  )
  return <CommandTerminalContext.Provider value={commandTerminals}>{shell()}</CommandTerminalContext.Provider>
}
