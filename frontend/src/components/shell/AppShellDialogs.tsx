import type { Component } from 'solid-js'
import type { ArchivedPreviewState } from './ArchivedPreviewDialog'
import type { BusyTabConfirmState } from './BusyTabCloseDialog'
import type { LastTabConfirmState } from './LastTabCloseDialog'
import type { LocalLinkActivationSource } from './localLinkActivation'
import type { SectionNamePayload } from './SectionNameDialog'
import type { TabBusyProbe } from './tabBusyProbe'
import type { TabContext } from './tabContext'
import type { TabCreationCoordinator } from './useTabCreation'
import type { useTabOperations, WorktreeTabReview } from './useTabOperations'
import type { useWorkspaceCreation } from './useWorkspaceCreation'
import type { MessageContextResolver } from '~/components/chat/messageContextResolver'
import type { WorkspaceStartPoint } from '~/components/workspace/workspaceStartPoint'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { DialogState, UpdatableDialogState } from '~/hooks/createDialogState'
import type { LinkConfirmState } from '~/hooks/createLinkConfirm'
import type { ChangeBranchMode } from '~/hooks/useGitModeState'
import type { KeyPinDecision, KeyPinExpectedSource } from '~/lib/keyPinStore'
import type { TabPlacement } from '~/stores/draftTabs.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { createSectionStore } from '~/stores/section.store'
import type { RepoRef } from '~/stores/tab.helpers'
import type { ArtifactViewMode, FileOpenSource, Tab } from '~/stores/tab.types'
import type { TabView } from '~/stores/tabView'
import { createSignal, Match, onCleanup, Show, Switch } from 'solid-js'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { KeyPinMismatchDialog } from '~/components/common/KeyPinMismatchDialog'
import { showWarnToast } from '~/components/common/Toast'
import { UntrustedLinkDialog } from '~/components/common/UntrustedLinkDialog'
import { SetGoalDialog } from '~/components/goal/SetGoalDialog'
import { tabGitToplevelForKey } from '~/components/workspace/branchKeys'
import { ChangeBranchDialog } from '~/components/workspace/ChangeBranchDialog'
import { DeleteBranchDialog } from '~/components/workspace/DeleteBranchDialog'
import { NewWorkspaceDialog } from '~/components/workspace/NewWorkspaceDialog'
import { getCRDTBridge } from '~/lib/crdt/bridge'
import { tabParentEligibility } from '~/lib/crdt/tabHierarchy'
import { ArchivedPreviewDialog } from './ArchivedPreviewDialog'
import { BusyTabCloseDialog } from './BusyTabCloseDialog'
import { OpenChildArtifactDialog, OpenChildFileDialog, SetTabParentDialog } from './ChildTabDialogs'
import { CloseTabTreeDialog } from './CloseTabTreeDialog'
import { LastTabCloseDialog } from './LastTabCloseDialog'
import { lastTabStatus } from './lastTabStatus'
import { RemoveStaleTabDialog } from './RemoveStaleTabDialog'
import { SectionNameDialog } from './SectionNameDialog'
import { newTabBlockedReason } from './useLauncher'
import { useSectionOperations } from './useSectionOperations'

export interface KeyPinConfirmState {
  workerId: string
  expectedPublicKeyHex: string
  actualPublicKeyHex: string
  expectedSource: KeyPinExpectedSource
  resolve: (decision: KeyPinDecision) => void
}

/**
 * Where a new agent or terminal starts.
 *
 * Both fields are optional and travel together in practice: an EMPTY target
 * means "follow the current tab context", which is what the tab bar's own
 * new-tab actions and the keyboard shortcuts want. The branch context menu
 * fills both in from the branch it acts on, so the dialog opens on that
 * checkout rather than on whatever tab happens to be focused.
 */
export interface NewTabTarget {
  provider?: import('~/generated/proto/leapmux/v1/agent_pb').AgentProvider | undefined
  shell?: string | undefined
  shellStartDir?: string | undefined
  checkoutPinId?: string | undefined
  parentTabId?: string | undefined
  workspaceId?: string | undefined
  workerId?: string
  workingDir?: string
}

export interface ChangeBranchState extends RepoRef {
  checkoutPinId?: string | undefined
  workspaceId: string
  /**
   * Current branch label on the row that opened the dialog. Threaded so
   * the dialog can seed its path-info snapshot synchronously instead of
   * flashing an empty `currentBranch` until the probe lands. `null`
   * when the row groups tabs that have no current branch.
   */
  branchName: string | null
  /**
   * True iff `gitToplevel` resolves to a linked worktree (mirrors the
   * sidebar's BranchGroup.isWorktree). Threaded so the dialog can seed
   * `isWorktreeRoot` / `isRepoRoot` correctly before the inspect RPC
   * lands — without this, a worktree-opened dialog would briefly paint
   * a main-repo shape and any GitOptions memo branching on the seeded
   * fields (e.g. the suggested worktree-path computation) would compute
   * against the wrong values until the RPC corrects them.
   */
  isWorktree: boolean
  /**
   * Which of the three git modes the dialog opens on. The branch context menu
   * offers one item per mode, so the item the user picked decides the radio.
   */
  initialMode: ChangeBranchMode
}

export interface DeleteBranchState extends RepoRef {
  checkoutPinId?: string | undefined
  /**
   * True iff `gitToplevel` resolves to a linked worktree (mirrors the sidebar's
   * BranchGroup.isWorktree, exactly as `ChangeBranchState.isWorktree` does).
   * The dialog seeds its title, its submit label and its status rows from it,
   * so the first paint never calls a worktree a branch — a delete that removes
   * a whole directory must not announce itself as a branch delete.
   */
  isWorktree: boolean
  tabs: Tab[]
  worktreeTabReview?: WorktreeTabReview | undefined
}

export interface WorkspaceConfirmPayload {
  workspaceId: string
  resolve: (confirmed: boolean) => void
}

/**
 * Open-time payload for the "Empty archive" confirm.
 *
 * The COUNT, not a workspace id: this is one prompt for the whole set. The
 * per-workspace confirm is suppressed deliberately -- `confirmDeleteWs` is a
 * single-slot dialog state, so N concurrent opens would drop N-1 resolvers and
 * leave those awaits pending forever.
 */
export interface EmptyArchiveConfirmPayload {
  count: number
  resolve: (confirmed: boolean) => void
}

/** Open-time payload for the "Delete section" confirm. */
export interface SectionConfirmPayload {
  sectionId: string
  sectionName: string
}

// The Hub places the workspace at creation. Only the launcher sees the seed.
export interface NewWorkspacePayload {
  mode?: 'agent' | 'terminal'
  startPoint?: WorkspaceStartPoint
  targetSectionId?: string | null
}

export interface OpenChildFileState {
  path: string
  openSource?: FileOpenSource | undefined
  workspaceId: string
  workerId: string
  workingDir: string
  focusedTabId?: string | undefined
  initialPlacement?: TabPlacement | undefined
  exactWorker?: boolean | undefined
}

export interface OpenChildArtifactState {
  address: ArtifactAddress
  title?: string | undefined
  mode?: ArtifactViewMode | undefined
  workspaceId: string
  workerId: string
  tileId: string
  focusedTabId?: string | undefined
}

/**
 * All app-shell dialog handles, bundled at the AppShell boundary so adding
 * a new dialog touches three places (AppShell creation, this prop, the
 * dialog component) instead of threading a fresh show/set pair through
 * every layer.
 */
export interface AppShellDialogStates {
  newWorkspace: DialogState<NewWorkspacePayload>
  confirmDeleteWs: DialogState<WorkspaceConfirmPayload>
  confirmArchiveWs: DialogState<WorkspaceConfirmPayload>
  confirmEmptyArchive: DialogState<EmptyArchiveConfirmPayload>
  sectionName: DialogState<SectionNamePayload>
  confirmDeleteSection: DialogState<SectionConfirmPayload>
  // The only updatable one: LastTabCloseDialog patches its own payload after
  // a status refresh. That capability is what keeps its <Show> non-keyed.
  lastTabConfirm: UpdatableDialogState<LastTabConfirmState>
  busyTabConfirm: DialogState<BusyTabConfirmState>
  keyPinConfirm: DialogState<KeyPinConfirmState>
  confirmLink: DialogState<LinkConfirmState>
  setGoal: DialogState<SetGoalState>
  changeBranch: DialogState<ChangeBranchState>
  deleteBranch: DialogState<DeleteBranchState>
  reparentTab?: DialogState<Tab> | undefined
  openChildFile?: DialogState<OpenChildFileState> | undefined
  openChildArtifact?: DialogState<OpenChildArtifactState> | undefined
  archivedPreview?: DialogState<ArchivedPreviewState> | undefined
}

/** What the session-goal editor acts on. */
export interface SetGoalState {
  agentId: string
  /** The objective to start from: the current one when replacing, empty when setting. */
  initialObjective: string
}

interface AppShellDialogsProps {
  creation: TabCreationCoordinator
  dialogs: AppShellDialogStates
  /** Commit an edited session goal. A refusal reaches the dialog's own slot as a throw. */
  onSetGoal: (agentId: string, objective: string) => Promise<void>
  onUncertainDeletion: (repo: RepoRef, operationId: string) => void
  /**
   * Called after a successful Change branch / non-worktree Delete
   * branch with the branch the working directory is now on. The
   * parent updates the repo-keyed git store with the new branch label and
   * refreshes diff stats for the affected repo.
   */
  onBranchChanged?: (repo: RepoRef, newBranch: string) => void
  activeWorkspace: () => { id: string } | null
  /**
   * Whether a NAMED workspace takes mutation. Per id, not per active workspace:
   * a dialog can act on a workspace the user is not looking at, and the guard
   * has to answer for the one the RPC is for.
   */
  isWorkspaceMutatable: (workspaceId: string) => boolean
  getCurrentTabContext: () => TabContext
  tabOps: ReturnType<typeof useTabOperations>
  /**
   * The busy scan, for the delete-branch dialog. That flow closes a whole branch
   * group and deletes its working directory, and it runs below `handleTabClose`
   * -- so it is the one close surface nothing else asks on the user's behalf.
   */
  busyProbe: Pick<TabBusyProbe, 'checkMany'>
  layoutStore: ReturnType<typeof createLayoutStore>
  sectionStore: ReturnType<typeof createSectionStore>
  workspaceCreation: Pick<ReturnType<typeof useWorkspaceCreation>, 'createWorkspace' | 'submitting' | 'uncertain' | 'error' | 'refresh' | 'cancel'>
  loadSections: () => Promise<void>
  repoGitStore: ReturnType<typeof createRepoGitStore>
  tabView?: TabView | undefined
  onMoveTabParent?: ((tab: Tab, parentId: string) => Promise<boolean>) | undefined
  messageContext?: ((workerId: string, agentId: string) => MessageContextResolver | undefined) | undefined
  onRevealArtifactOrigin?: ((workerId: string, agentId: string, messageSeq: bigint, messageId: string, signal?: AbortSignal) => boolean | Promise<boolean>) | undefined
  onActivateLocalLink?: ((rawHref: string, source: LocalLinkActivationSource) => void) | undefined
}

/** Identifies one mounted dialog even when a caller reuses its payload. */
function createDialogViewIdentity(current: () => unknown) {
  const identity = Symbol('dialog')
  const [alive, setAlive] = createSignal(true)
  onCleanup(() => setAlive(false))
  return () => alive()
    ? identity
    : current()
}

export const AppShellDialogs: Component<AppShellDialogsProps> = (props) => {
  const sectionOps = useSectionOperations({
    // eslint-disable-next-line solid/reactivity -- the store is a stable object, and loadSections a stable callback
    sectionStore: props.sectionStore,
    loadSections: () => props.loadSections(),
  })

  return (
    <>
      {/* Every payload dialog below renders under a KEYED <Show>, and that is
          load-bearing rather than stylistic. A non-keyed <Show> hands the
          children function an accessor that throws "Stale read from <Show>"
          on any read after the condition goes falsy — which every `close`
          below does. Each of these dialogs reads its payload from inside a
          callback that fires next to that close, so the accessor form leaves
          them correct only by statement order. `keyed` hands over the payload
          itself, so there is nothing left to go stale. It also re-runs the
          children on a payload identity change, so a replacing `open()`
          re-points the dialog instead of freezing on the first payload.

          `lastTabConfirm` is the ONE exception and stays non-keyed: it is the
          only dialog whose payload is patched in place, and `keyed` would
          remount its native <dialog> on every refresh. The type system
          enforces that split — `update` lives on UpdatableDialogState, which
          only that dialog is declared with. */}
      <Show when={props.dialogs.newWorkspace.value()} keyed>
        {(payload) => {
          const close = () => {
            if (props.dialogs.newWorkspace.value() === payload)
              props.dialogs.newWorkspace.close()
          }
          return (
            <NewWorkspaceDialog
              startPoint={payload.startPoint ?? { kind: 'directory' }}
              mode={payload.mode ?? 'agent'}
              targetSectionId={payload.targetSectionId ?? null}
              sectionName={payload.targetSectionId
                ? props.sectionStore.state.sections.find(s => s.id === payload.targetSectionId)?.name ?? 'Selected section unavailable'
                : 'In progress'}
              submitting={props.workspaceCreation.submitting()}
              uncertain={props.workspaceCreation.uncertain()}
              error={props.workspaceCreation.error()}
              onRefresh={props.workspaceCreation.refresh}
              onCreate={input => props.workspaceCreation.createWorkspace(input).then((created) => {
                if (created)
                  close()
                return created
              })}
              onClose={() => {
                if (props.dialogs.newWorkspace.value() !== payload)
                  return
                props.workspaceCreation.cancel()
                close()
              }}
            />
          )
        }}
      </Show>

      <Show when={props.dialogs.confirmDeleteWs.value()} keyed>
        {state => (
          <ConfirmDialog
            title="Delete workspace"
            confirmLabel="Delete"
            danger
            onConfirm={() => {
              state.resolve(true)
              props.dialogs.confirmDeleteWs.close()
            }}
            onCancel={() => {
              state.resolve(false)
              props.dialogs.confirmDeleteWs.close()
            }}
          >
            <p>Close all tabs the workspace owns when deletion commits. Running work stops. Worktrees stay on disk.</p>
          </ConfirmDialog>
        )}
      </Show>

      <Show when={props.dialogs.confirmEmptyArchive.value()} keyed>
        {state => (
          <ConfirmDialog
            title="Empty archive"
            confirmLabel="Delete all"
            danger
            onConfirm={() => {
              state.resolve(true)
              props.dialogs.confirmEmptyArchive.close()
            }}
            onCancel={() => {
              state.resolve(false)
              props.dialogs.confirmEmptyArchive.close()
            }}
          >
            {/* The count, because this is the one prompt for the whole set --
                and the "not all at once" sentence, because there is no
                transaction: each workspace is its own RPC, so a failure part
                way through leaves the archive partly emptied. */}
            <p>
              {`Delete ${state.count} archived workspace${state.count === 1
                ? ''
                : 's'}? This cannot be undone, and a failure part way through leaves the rest in the archive.`}
            </p>
          </ConfirmDialog>
        )}
      </Show>

      <Show when={props.dialogs.confirmDeleteSection.value()} keyed>
        {state => (
          <ConfirmDialog
            title="Delete section"
            confirmLabel="Delete"
            danger
            onConfirm={() => {
              props.dialogs.confirmDeleteSection.close()
              // The toast lives HERE, not in the operation. The confirm is
              // already dismissed by the time the RPC settles, so this call
              // site owns the only surface left to report a failure on -- and
              // `useSectionOperations` keeps one policy for all three.
              sectionOps.deleteSection(state.sectionId)
                .catch(err => showWarnToast('Failed to delete section', err))
            }}
            onCancel={() => props.dialogs.confirmDeleteSection.close()}
          >
            {/* What the hub actually does inside the delete transaction, so the
                sentence cannot drift from the behaviour. */}
            <p>{`Delete "${state.sectionName}"? Its workspaces move to In progress.`}</p>
          </ConfirmDialog>
        )}
      </Show>

      <Show when={props.dialogs.sectionName.value()} keyed>
        {payload => (
          <SectionNameDialog
            payload={payload}
            onSubmit={name => payload.mode === 'create'
              ? sectionOps.createSection(name, payload.sidebar)
              : sectionOps.renameSection(payload.sectionId, name)}
            onClose={() => props.dialogs.sectionName.close()}
          />
        )}
      </Show>

      <Show when={props.dialogs.confirmArchiveWs.value()} keyed>
        {state => (
          <ConfirmDialog
            title="Archive workspace"
            confirmLabel="Archive"
            onConfirm={() => {
              state.resolve(true)
              props.dialogs.confirmArchiveWs.close()
            }}
            onCancel={() => {
              state.resolve(false)
              props.dialogs.confirmArchiveWs.close()
            }}
          >
            <p>Are you sure you want to archive this workspace? All active agents and terminals will be stopped.</p>
          </ConfirmDialog>
        )}
      </Show>

      {/* NOT keyed — see the block comment above. This is the only dialog
          that patches its payload in place, and keyed would remount it on
          every in-place refresh. */}
      <Show when={props.dialogs.lastTabConfirm.value()}>
        {confirm => (
          <LastTabCloseDialog
            state={confirm()}
            onDismiss={() => props.dialogs.lastTabConfirm.close()}
            onStatusRefreshed={refreshed => props.dialogs.lastTabConfirm.update(lastTabStatus(refreshed))}
          />
        )}
      </Show>

      <Show when={props.dialogs.setGoal.value()} keyed>
        {state => (
          <SetGoalDialog
            initialObjective={state.initialObjective}
            onSubmit={objective => props.onSetGoal(state.agentId, objective)}
            onClose={() => props.dialogs.setGoal.close()}
          />
        )}
      </Show>

      {/* Keyed: this payload is never patched in place, unlike lastTabConfirm.
          Raised only for a tab the worktree prompt does NOT cover, so one click
          never answers two dialogs. */}
      <Show when={props.dialogs.busyTabConfirm.value()} keyed>
        {state => (
          <BusyTabCloseDialog
            state={state}
            onDismiss={() => props.dialogs.busyTabConfirm.close()}
          />
        )}
      </Show>

      <Show when={props.dialogs.confirmLink.value()} keyed>
        {state => (
          <UntrustedLinkDialog
            request={state.request}
            onResolve={(approved) => {
              state.resolve(approved)
              props.dialogs.confirmLink.close()
            }}
          />
        )}
      </Show>

      <Show when={props.dialogs.keyPinConfirm.value()} keyed>
        {state => (
          <KeyPinMismatchDialog
            workerId={state.workerId}
            expectedPublicKeyHex={state.expectedPublicKeyHex}
            actualPublicKeyHex={state.actualPublicKeyHex}
            expectedSource={state.expectedSource}
            resolve={state.resolve}
          />
        )}
      </Show>

      <Show when={props.dialogs.changeBranch.value()} keyed>
        {(state) => {
          const viewIdentity = createDialogViewIdentity(props.dialogs.changeBranch.value)
          return (
            <ChangeBranchDialog
              checkoutPinId={state.checkoutPinId}
              workerId={state.workerId}
              gitToplevel={state.gitToplevel}
              branchName={state.branchName}
              isWorktree={state.isWorktree}
              initialMode={state.initialMode}
              onBranchChanged={newBranch => props.onBranchChanged?.(state, newBranch)}
              // Capture the branch row's workspace even when another workspace is active.
              blockedReason={() => newTabBlockedReason(state.workspaceId, props.isWorkspaceMutatable(state.workspaceId), props.layoutStore.hasProjectedTreeFor)}
              createAgent={input => props.creation.openAgent({
                ...input,
                workspaceId: state.workspaceId,
                retryKey: 'change-branch-agent',
                viewIdentity,
                onObserved: () => props.dialogs.changeBranch.close(),
              })}
              createTerminal={input => props.creation.openTerminal({
                ...input,
                workspaceId: state.workspaceId,
                retryKey: 'change-branch-terminal',
                viewIdentity,
                onObserved: () => props.dialogs.changeBranch.close(),
              })}
              onClose={() => {
                if (props.dialogs.changeBranch.value() === state)
                  props.dialogs.changeBranch.close()
              }}
            />
          )
        }}
      </Show>

      <Show when={props.dialogs.deleteBranch.value()} keyed>
        {(state) => {
          const refresh = (worktreeTabReview: WorktreeTabReview) => {
            if (props.dialogs.deleteBranch.value() === state)
              props.dialogs.deleteBranch.open({ ...state, worktreeTabReview })
          }
          return (
            <DeleteBranchDialog
              checkoutPinId={state.checkoutPinId}
              workerId={state.workerId}
              gitToplevel={state.gitToplevel}
              isWorktree={state.isWorktree}
              tabs={state.tabs}
              liveTab={tab => props.tabView
                ? props.tabView.getById(tab.type, tab.id)
                : tab}
              checkoutForTab={tab => tabGitToplevelForKey(tab, props.repoGitStore)}
              affectedTabs={state.worktreeTabReview?.tabs}
              onUncertainDeletion={operationId => props.onUncertainDeletion(state, operationId)}
              closeWorktreeTabsKeeping={() => props.tabOps.closeWorktreeTabsKeeping(state.workerId, state.gitToplevel, state.worktreeTabReview, refresh)}
              closeReviewedWorktree={options => props.tabOps.closeReviewedWorktree({ ...options, reviewed: state.worktreeTabReview, onRefresh: refresh })}
              checkActivity={props.busyProbe.checkMany}
              onBranchChanged={newBranch => props.onBranchChanged?.(state, newBranch)}
              onClose={() => {
                if (props.dialogs.deleteBranch.value() === state)
                  props.dialogs.deleteBranch.close()
              }}
            />
          )
        }}
      </Show>

      <Show when={props.dialogs.reparentTab?.value()} keyed>
        {tab => (
          <SetTabParentDialog
            tab={tab}
            tabs={() => {
              const state = getCRDTBridge()?.speculativeState()
              if (!state || !props.tabView)
                return []
              const canParent = tabParentEligibility(state, tab.id)
              return props.tabView.forWorkspace(tab.workspaceId).filter(candidate => canParent(candidate.id))
            }}
            onSet={parentId => props.onMoveTabParent?.(tab, parentId) ?? Promise.resolve(false)}
            onCancel={() => props.dialogs.reparentTab?.close()}
          />
        )}
      </Show>

      <Show when={props.dialogs.openChildFile?.value()} keyed>
        {(draft) => {
          const dialog = props.dialogs.openChildFile!
          const viewIdentity = createDialogViewIdentity(dialog.value)
          return (
            <OpenChildFileDialog
              path={draft.path}
              openSource={draft.openSource}
              workerId={draft.workerId}
              workingDir={draft.workingDir || props.tabView?.forWorkspace(draft.workspaceId).find(tab =>
                draft.path === '' && tab.id === draft.focusedTabId && tab.workerId === draft.workerId,
              )?.workingDir || ''}
              tabs={() => props.tabView?.forWorkspace(draft.workspaceId) ?? []}
              defaultParentId={draft.focusedTabId}
              initialPlacement={draft.initialPlacement}
              exactWorker={draft.exactWorker}
              unresolved={() => props.creation.hasUnresolvedFileOpen(viewIdentity())}
              onCancel={() => {
                if (dialog.value() === draft)
                  dialog.close()
              }}
              onRetry={observer => props.creation.retryFileOpen({
                ...observer,
                viewIdentity,
                onObserved: () => dialog.close(),
              })}
              onOpen={(path, mode, workerId, workingDir, observer) => {
                if (dialog.value() !== draft)
                  return Promise.resolve(false)
                const { parentTabId, ...observation } = observer
                return props.tabOps.handleFileOpen(path, mode, {
                  workerId,
                  workingDir,
                  workspaceId: draft.workspaceId,
                  parentTabId: parentTabId ?? '',
                }, undefined, {
                  ...observation,
                  viewIdentity,
                  onObserved: () => dialog.close(),
                })
              }}
            />
          )
        }}
      </Show>

      <Show when={props.dialogs.openChildArtifact?.value()} keyed>
        {(draft) => {
          const dialog = props.dialogs.openChildArtifact!
          const viewIdentity = createDialogViewIdentity(dialog.value)
          return (
            <OpenChildArtifactDialog
              title={draft.title}
              tabs={() => props.tabView?.forWorkspace(draft.workspaceId) ?? []}
              defaultParentId={draft.focusedTabId}
              unresolved={() => props.creation.hasUnresolvedArtifactOpen(viewIdentity())}
              onCancel={() => {
                if (dialog.value() === draft)
                  dialog.close()
              }}
              onRetry={observer => props.creation.retryArtifactOpen({
                ...observer,
                viewIdentity,
                onObserved: () => dialog.close(),
              })}
              onOpen={(parentTabId, observer) => {
                if (dialog.value() !== draft)
                  return Promise.resolve(false)
                return props.tabOps.handleArtifactOpen(draft.address, {
                  workerId: draft.workerId,
                  workspaceId: draft.workspaceId,
                  tileId: draft.tileId,
                  parentTabId,
                }, draft.mode, {
                  ...observer,
                  viewIdentity,
                  onObserved: () => dialog.close(),
                })
              }}
            />
          )
        }}
      </Show>

      <Show when={props.dialogs.archivedPreview?.value()} keyed>
        {(preview) => {
          const dialog = props.dialogs.archivedPreview!
          return (
            <ArchivedPreviewDialog
              preview={preview}
              onClose={() => {
                if (dialog.value() === preview)
                  dialog.close()
              }}
              repoGitStore={props.repoGitStore}
              messageContext={props.messageContext}
              onRevealOrigin={props.onRevealArtifactOrigin}
              onActivateLocalLink={props.onActivateLocalLink}
            />
          )
        }}
      </Show>

      <Switch>
        <Match when={(() => {
          const current = props.tabOps?.closeTree?.()
          return current?.kind === 'close'
            ? current
            : undefined
        })()}
        >
          {close => (
            <CloseTabTreeDialog
              review={close().review}
              lookupTab={props.tabView?.getById}
              onCancel={() => close().cancel()}
              onMove={close().move}
              onCloseTabs={selected => close().confirm(selected)}
              onPush={(row, push) => close().push(row, push)}
            />
          )}
        </Match>
        <Match when={(() => {
          const current = props.tabOps?.closeTree?.()
          return current?.kind === 'lost-worker-recovery'
            ? current
            : undefined
        })()}
        >
          {recovery => (
            <RemoveStaleTabDialog
              tabs={recovery().tabs}
              hints={recovery().hints}
              lookupTab={props.tabView?.getById}
              onCancel={() => recovery().cancel()}
              onRemove={() => recovery().confirm()}
            />
          )}
        </Match>
      </Switch>
    </>
  )
}
