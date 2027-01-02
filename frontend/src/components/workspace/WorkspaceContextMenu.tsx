import type { Component } from 'solid-js'
import type { RepoStartPoint } from './repoStartPoints'
import type { WorkspaceStartActions, WorkspaceStartAt } from './workspaceStartActions'
import type { CheckoutPlace, DirectoryPlace, MergeablePlace, ScratchPlace, TabTree } from './workspaceTabTree.model'
import type { AutomationRef } from '~/components/automation/automationShell'
import type { ContextMenuTargetProps } from '~/components/common/DropdownMenu'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { RepoGitStore } from '~/stores/repoGit'
import type { Tab } from '~/stores/tab.types'
import { createMemo, createSignal, Match, Show, Switch } from 'solid-js'
import { AutomationMenuItems } from '~/components/automation/AutomationMenuItems'
import { DisabledReasonMenuItem } from '~/components/common/DisabledReasonMenuItem'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { MenuInfoButton } from '~/components/common/MenuInfoRows'
import { rowContextMenuTrigger } from '~/components/common/moreHorizontalTrigger'
import { SubMenuTrigger } from '~/components/common/SubMenu'
import { repoGitView } from '~/stores/repoGit'
import { dangerMenuItem } from '~/styles/shared.css'
import { WORKER_OFFLINE_NEW_TAB_REASON } from './branchActions'
import { CheckoutBranchMenu, DirectoryMenu, usePlaceActions } from './placeMenus'
import { RepositoryMenuItems } from './RepositoryMenuItems'
import { RepositoryTargetMenu } from './RepositoryTargetMenu'
import { listRepoStartPoints } from './repoStartPoints'
import { workspaceInfoJson, workspaceInfoRows } from './workspaceMenuInfo'
import { menuItem } from './workspaceMenuItem'
import { mergedPlace } from './workspaceTabTree.model'
import { isWorkspaceTreeRowCollapsed, setWorkspaceTreeRowsCollapsed } from './workspaceTabTreeCollapse'

interface WorkspaceContextMenuProps extends ContextMenuTargetProps {
  workspaceId: string
  workspaceTitle: string
  /** The section the row sits in, for the info block. */
  sectionName: string
  isArchived: boolean
  /** This workspace's tabs. */
  getTabs: () => Tab[]
  /** Monotonic activation counter lookup for a tab, or undefined when untouched. */
  getTabMru: (tabId: string) => number | undefined
  repoGitStore: RepoGitStore
  workerInfoFn?: (id: string) => WorkerInfo | null
  isWorkerOnline?: (workerId: string) => boolean
  /** The places of the workspace, as its row shows them. */
  tree: TabTree
  /** The Automation that this workspace belongs to. Its menu starts no tab, because a tab of the user is no run. */
  automation?: AutomationRef | undefined
  /**
   * Whether a worker runs on THIS machine. See `~/lib/workerLocality`.
   *
   * REQUIRED, like the other two layers that carry it. An optional prop with a
   * `?? false` default made a forgotten hand-off silently drop "Reveal in file
   * manager" and "Open in ..." from the menu, with no type error and nothing on
   * screen to notice.
   */
  isLocalWorkerFn: (workerId: string) => boolean
  /** Open a new agent / terminal at one of this workspace's checkouts. */
  startActions?: WorkspaceStartActions
  onRename: () => void
  /** Why nobody can rename the workspace now, or undefined when the user can. */
  renameBlockedReason?: string | undefined
  isPinned: boolean
  onSetPinned: (pinned: boolean) => void
  onArchive: () => void
  onUnarchive: () => void
  onDelete: () => void
}

function checkoutOf(place: MergeablePlace): CheckoutPlace | undefined {
  return place.kind === 'checkout'
    ? place
    : undefined
}

function folderOf(place: MergeablePlace): DirectoryPlace | ScratchPlace | undefined {
  return place.kind === 'checkout'
    ? undefined
    : place
}

/**
 * One workspace row's menu, and the same menu on a right-click of the row.
 *
 * It composes rather than owning: the info projection is pure
 * (`workspaceMenuInfo`), the repository actions are
 * {@link RepositoryMenuItems}, the "which repository" shape is
 * {@link RepositoryTargetMenu}, and the menu of a place that shares the row is
 * the one of `./placeMenus`. What stays here is the menu's own shape:
 * which blocks appear, in what order, and which of them an ARCHIVED workspace
 * keeps.
 *
 * The repository comes FIRST and the actions hang off it. The previous shape
 * asked for the action first -- `New Agent in ▸`, `New Terminal in ▸`,
 * `Repository ▸` -- which scattered one repository's actions across three
 * submenus, and let an offline repository appear in one of them and not the
 * others.
 */
export const WorkspaceContextMenu: Component<WorkspaceContextMenuProps> = (props) => {
  const actions = usePlaceActions()
  const merged = () => mergedPlace(props.tree)
  // Deferred for the same reason `BranchContextMenu` defers its two worker
  // lists, with more force: one of these mounts per workspace ROW, and it
  // serves the right-click menu as well.
  const [menuOpen, setMenuOpen] = createSignal(false)

  /** Every repository this workspace has a checkout in. */
  const repos = createMemo((): RepoStartPoint[] => {
    if (!menuOpen())
      return []
    return listRepoStartPoints(props.getTabs(), props.repoGitStore, {
      getMru: props.getTabMru,
      ...(props.workerInfoFn !== undefined
        ? { workerInfoFn: props.workerInfoFn }
        : {}),
    })
  })

  /** The key of every group, for Collapse All Groups. A merged row has no group. */
  const placeKeys = createMemo((): string[] => (menuOpen() && !merged()
    ? props.tree.places.filter(p => p.nodes.length > 0).map(p => p.key)
    : []))
  const allGroupsCollapsed = () => placeKeys().length > 0 && placeKeys().every(k => isWorkspaceTreeRowCollapsed(props.workspaceId, k))
  const allGroupsExpanded = () => placeKeys().length > 0 && placeKeys().every(k => !isWorkspaceTreeRowCollapsed(props.workspaceId, k))

  const isLocal = (workerId: string) => props.isLocalWorkerFn(workerId)
  const isOnline = (workerId: string) => props.isWorkerOnline?.(workerId) ?? true

  const info = () => ({
    workspaceId: props.workspaceId,
    title: props.workspaceTitle,
    sectionName: props.sectionName,
    tabCount: props.getTabs().length,
    repos: repos(),
  })

  // The memo, not a `<Show>`: `DropdownMenu` renders children eagerly and a
  // `createMemo` runs its body at setup, so an ungated builder would walk every
  // tab of every workspace on every reactive tick.
  const infoRows = createMemo(() => (menuOpen()
    ? workspaceInfoRows(info())
    : []))

  const startAt = (repo: RepoStartPoint): WorkspaceStartAt => ({
    workspaceId: props.workspaceId,
    workerId: repo.startPoint.workerId,
    workingDir: repo.startPoint.gitToplevel,
  })

  /**
   * The no-target start: this workspace, and no checkout.
   *
   * An empty worker and directory mean "follow the current tab context", which
   * the handler resolves AFTER switching to this workspace -- so the dialog
   * opens against this workspace even though the row that asked was not the
   * active one.
   *
   * Rendered ONLY for a workspace with no repository at all. A workspace that
   * has one must never fall back to it: "follow the current tab context" would
   * start an agent on a machine the user never picked.
   */
  const startAtWorkspace = (): WorkspaceStartAt => ({
    workspaceId: props.workspaceId,
    workerId: '',
    workingDir: '',
  })

  /**
   * One repository's actions: the two tab-creation items, then the shared
   * repository block.
   *
   * The tab-creation items are DISABLED rather than hidden when the machine is
   * unreachable, and only they are: the repository block below either copies
   * text the browser already holds or acts on this machine, so an offline
   * worker leaves all of it usable.
   */
  const repoActions = (repo: RepoStartPoint) => {
    const at = () => startAt(repo)
    // Per repository, not per workspace: each one sits on its own Worker, and
    // the menu names the repository before the action, so it can say which one
    // is unreachable instead of one sentence about all of them.
    const reason = () => (isOnline(repo.startPoint.workerId)
      ? undefined
      : WORKER_OFFLINE_NEW_TAB_REASON)
    // The FLAT shape names the repository in the item, because nothing else on
    // screen does. Inside a submenu the trigger already carries that name, and
    // repeating it there would read as a second repository.
    const startLabel = (verb: string) =>
      (repos().length > 1
        ? `${verb}…`
        : `${verb} in ${repo.label}…`)
    // The test id only on the FLAT shape, which is the one repository the menu
    // renders without a submenu, so the id names exactly one item. Inside a
    // `<For>` it would be one id per repository, a selector nobody can predict;
    // there the submenu's own id is the way in. Without this the flat shape had
    // no stable selector at all and every lookup fell back to a localized label.
    //
    // A DIFFERENT id from the no-target pair below, which starts a tab with no
    // checkout at all. One id for both would make "this workspace has no
    // repository, so it offers the no-target start" untestable, and that is the
    // rule that keeps a repository-bearing workspace from starting an agent on
    // a machine the user never picked.
    const startItem = (label: string, testId: string, run: (at: WorkspaceStartAt) => void) => (
      <DisabledReasonMenuItem
        reason={reason()}
        {...(repos().length > 1
          ? {}
          : { 'data-testid': testId })}
        onClick={() => run(at())}
      >
        {label}
      </DisabledReasonMenuItem>
    )
    return (
      <>
        {/* Absent when archived. `isWorkspaceMutatable` says archival is the
            one thing that blocks mutation, and every other surface already
            obeys it: the tab bar drops its `+`, and the branch row hides its
            whole menu. A route that survives here would be the one way in
            that every other surface forbids. */}
        <Show when={!props.isArchived}>
          {startItem(startLabel('New Agent'), 'workspace-repo-new-agent', a => props.startActions?.onNewAgentAt(a))}
          {startItem(startLabel('New Terminal'), 'workspace-repo-new-terminal', a => props.startActions?.onNewTerminalAt(a))}
          {startItem(startLabel('New Browser'), 'workspace-repo-new-browser', a => props.startActions?.onNewBrowserAt(a))}
          <Show when={props.startActions?.onNewComputerAt}>
            {/* A Computer tab has no folder, so its item names no repository. */}
            {startItem('New Computer…', 'workspace-repo-new-computer', a => props.startActions?.onNewComputerAt?.(a))}
          </Show>
          <hr />
        </Show>
        <RepositoryMenuItems
          allowMention={!props.isArchived}
          checkout={() => ({
            workerId: repo.startPoint.workerId,
            gitToplevel: repo.startPoint.gitToplevel,
            originUrl: repoGitView(
              { workerId: repo.startPoint.workerId, gitToplevel: repo.startPoint.gitToplevel },
              props.repoGitStore,
            ).originUrl ?? '',
            isLocal: isLocal(repo.startPoint.workerId),
          })}
        />
      </>
    )
  }

  const renameItem = () => (
    <DisabledReasonMenuItem reason={props.renameBlockedReason} onClick={() => props.onRename()}>
      Rename
    </DisabledReasonMenuItem>
  )

  return (
    <DropdownMenu
      trigger={rowContextMenuTrigger({ 'data-testid': 'workspace-row-menu-trigger' })}
      {...(props.contextMenuFor !== undefined
        ? { contextMenuFor: props.contextMenuFor }
        : {})}
      onToggle={setMenuOpen}
      data-testid="workspace-context-menu"
    >
      <Show
        when={props.automation}
        fallback={(
          <>
            <MenuInfoButton
              rows={infoRows()}
              copyText={() => workspaceInfoJson(info())}
              toastMessage="Workspace info copied to clipboard"
              data-testid="workspace-info-button"
            />
            <Show when={infoRows().length > 0}>
              <hr />
            </Show>

            {/* A workspace with no checkout yet -- a freshly created one has no tabs
                -- is exactly the row that most needs a way in, so the two items
                still open with no target. */}
            <Show when={repos().length === 0 && !props.isArchived}>
              {menuItem('New Agent…', () => props.startActions?.onNewAgentAt(startAtWorkspace()), 'workspace-new-agent')}
              {menuItem('New Terminal…', () => props.startActions?.onNewTerminalAt(startAtWorkspace()), 'workspace-new-terminal')}
              {menuItem('New Browser…', () => props.startActions?.onNewBrowserAt(startAtWorkspace()), 'workspace-new-browser')}
              <Show when={props.startActions?.onNewComputerAt}>
                {menuItem('New Computer…', () => props.startActions?.onNewComputerAt?.(startAtWorkspace()), 'workspace-new-computer')}
              </Show>
            </Show>

            <RepositoryTargetMenu
              targets={repos}
              labelOf={repo => repo.label}
              header="Repositories"
              testIdPrefix="workspace-repository"
            >
              {repoActions}
            </RepositoryTargetMenu>

            <Show when={placeKeys().length > 0}>
              <hr />
              <button
                type="button"
                role="menuitem"
                data-testid="workspace-collapse-all-groups"
                disabled={allGroupsCollapsed()}
                onClick={() => setWorkspaceTreeRowsCollapsed(props.workspaceId, placeKeys(), true)}
              >
                Collapse All Groups
              </button>
              <button
                type="button"
                role="menuitem"
                data-testid="workspace-expand-all-groups"
                disabled={allGroupsExpanded()}
                onClick={() => setWorkspaceTreeRowsCollapsed(props.workspaceId, placeKeys(), false)}
              >
                Expand All Groups
              </button>
            </Show>

            {/* The whole menu of the place that shares this row. Each one loads its lists when it
                opens, so it mounts only with this menu. */}
            <Show when={menuOpen()
              ? merged()
              : undefined}
            >
              {place => (
                <Switch>
                  <Match when={checkoutOf(place())}>
                    {checkout => (
                      <Show when={!props.isArchived && actions.branchActions}>
                        {branchActions => (
                          <>
                            <hr />
                            <CheckoutBranchMenu
                              checkout={checkout()}
                              branchActions={branchActions()}
                              trigger={triggerProps => <SubMenuTrigger label="Checkout" data-testid="workspace-checkout-menu" triggerProps={triggerProps} />}
                            />
                          </>
                        )}
                      </Show>
                    )}
                  </Match>
                  <Match when={folderOf(place())}>
                    {folder => (
                      <>
                        <hr />
                        <DirectoryMenu
                          place={folder()}
                          trigger={triggerProps => <SubMenuTrigger label="Folder" data-testid="workspace-folder-menu" triggerProps={triggerProps} />}
                        />
                      </>
                    )}
                  </Match>
                </Switch>
              )}
            </Show>
          </>
        )}
      >
        {automation => <AutomationMenuItems automation={automation()} isOnline={isOnline(automation().workerId)} isArchived={props.isArchived} open={menuOpen()} />}
      </Show>

      <hr />

      {/* Renaming an archived workspace is a MUTATION, and the tab bar already
          routes the sibling operation through `canRenameTab(archived, tab)`.
          This row was the one surface ignoring the rule its own predicate
          states. */}
      <Show when={!props.isArchived}>
        {props.automation && renameItem()}
        {menuItem(
          props.isPinned
            ? 'Unpin Workspace'
            : 'Pin Workspace',
          () => props.onSetPinned(!props.isPinned),
          'workspace-set-pinned',
        )}
        {!props.automation && renameItem()}
        {menuItem('Archive', () => props.onArchive())}
      </Show>

      <Show when={props.isArchived}>
        {menuItem('Unarchive', () => props.onUnarchive())}
      </Show>

      <hr />
      <button type="button" role="menuitem" class={dangerMenuItem} onClick={() => props.onDelete()}>
        {props.automation ? 'Delete Automation…' : 'Delete'}
      </button>
    </DropdownMenu>
  )
}
