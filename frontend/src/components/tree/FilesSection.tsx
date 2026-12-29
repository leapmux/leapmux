import type { Component } from 'solid-js'
import type { DirectoryRevealRequest } from './directoryReveal'
import type { DirectoryTreeHandle } from './DirectoryTree'
import type { GitFileStatusEntry } from '~/generated/proto/leapmux/v1/common_pb'
import type { SyncLocalKey } from '~/lib/browserStorage'
import type { FileSortFields, FileSortOrder } from '~/lib/fileSort'
import type { PathFlavor } from '~/lib/paths'
import type { RepoKey } from '~/stores/repoGit'
import type { createRepoGitStore, GitFilterTab } from '~/stores/repoGit.store'
import ChevronsDownUp from 'lucide-solid/icons/chevrons-down-up'
import Eye from 'lucide-solid/icons/eye'
import EyeOff from 'lucide-solid/icons/eye-off'
import FolderTree from 'lucide-solid/icons/folder-tree'
import List from 'lucide-solid/icons/list'
import LocateFixed from 'lucide-solid/icons/locate-fixed'
import { createEffect, createMemo, createSignal, createUniqueId, on, onCleanup, Show, untrack, useContext } from 'solid-js'
import { FilterTabBar } from '~/components/common/FilterTabBar'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { RefreshButton } from '~/components/common/RefreshButton'
import { SelectMenu } from '~/components/common/SelectMenu'
import { PREFIX_FILES_SHOW_HIDDEN, PREFIX_FILES_SORT_ORDER } from '~/lib/browserStorage'
import { createPersistedSignal, persistedBoolean } from '~/lib/createPersistedSignal'
import { DEFAULT_FILE_SORT_ORDER, makeFileComparator, parseFileSortOrder } from '~/lib/fileSort'
import { shortcutHint } from '~/lib/shortcuts/display'
import { isUntrackedDirEntry } from '~/stores/repoGit.store'
import { ReviewMarksContext } from '~/stores/reviewMarks.store'
import { warningText } from '~/styles/shared.css'
import { BaseBranchMenu } from './BaseBranchMenu'
import { DirectoryTree } from './DirectoryTree'
import * as styles from './FilesSection.css'
import { FilesSortMenu } from './FilesSortMenu'
import { FlatFileList } from './FlatFileList'
import { computeGitVisibility, makeGitVisibilityPredicate } from './gitVisibility'

export interface FilesSectionHandle {
  collapseAll: () => void
  refresh: () => void
  isFiltered: () => boolean
  flatListMode: () => boolean
  toggleFlatListMode: () => void
  showHiddenFiles: () => boolean
  toggleShowHiddenFiles: () => void
  sortOrder: () => FileSortOrder
  setSortOrder: (order: FileSortOrder) => void
}

/** Somebody asked for the review of a checkout. Each request is a new object. */
export interface BranchReviewRequest {
  /** The tab that shows the checkout. The request ends when the user selects another one. */
  readonly tabId: string
  readonly checkout: RepoKey
}

export interface FilesSectionProps {
  roots?: { paths: string[], choose: (path: string) => void } | undefined
  workerId: string
  workingDir: string
  homeDir: string
  /** Path flavor for the worker this section is rendering. */
  flavor: PathFlavor
  fileTreePath: string
  onFileSelect: (path: string) => void
  onFileOpen?: (path: string, openSource?: GitFilterTab) => void
  onFileOpenAsChild?: ((path: string, openSource?: GitFilterTab) => void) | undefined
  allowMention?: boolean | undefined
  onOpenTerminal?: (dirPath: string) => void
  gitStatusStore: ReturnType<typeof createRepoGitStore>
  /** Currently active file tab's path (for locate file). */
  activeFilePath?: string
  /** Whether the active tab is a file tab (for locate button enabled state). */
  hasActiveFileTab: boolean
  /** Signal bumped on agent turn-end; drives directory tree refresh. */
  turnEndTrigger?: number
  /**
   * When false, the directory tree's initial filesystem fetch is
   * suppressed. Forwarded to DirectoryTree — see its `enabled` prop.
   */
  enabled?: boolean
  /** Ref callback for imperative actions (collapse all). */
  ref?: (handle: FilesSectionHandle) => void
  /** A request to show the **Branch** tab and give its list the focus. */
  branchReview?: BranchReviewRequest | undefined
  onBranchReviewHandled?: ((request: BranchReviewRequest) => void) | undefined
  /** Imperative request to expand, focus, and visually cue a directory row. */
  directoryReveal?: DirectoryRevealRequest | undefined
  /** Called once DirectoryTree handles or cancels a directory reveal request. */
  onDirectoryRevealHandled?: ((nonce: number) => void) | undefined
}

export interface FilesSectionHeaderActionsProps {
  /**
   * The mounted section's imperative handle, or undefined before its ref effect
   * runs. Every toolbar control that only reads or toggles section state goes
   * through this, rather than through a prop of its own.
   *
   * The handle rather than one prop per member: the two shapes used to mirror
   * each other member for member, so a new control cost three edits in three
   * files -- and each mirrored pair carried its own `?? DEFAULT`, a second copy
   * of a default that could drift from the one the toolbar renders.
   */
  handle: () => FilesSectionHandle | undefined
  /**
   * The three that are NOT on the handle: locate and refresh reach past the
   * section (to the file selection and the git-status store), and whether a
   * file tab is active is the shell's knowledge, not the section's.
   */
  onLocateFile: () => void
  onRefresh: () => void
  hasActiveFileTab: boolean
  /** True while a git file-status refresh is in flight for the active tab. */
  gitRefreshing?: () => boolean
}

/** How long a request for the review waits for the section to show, about one second. */
const SHOW_WITHIN_FRAMES = 60

const FILTER_TABS: { key: GitFilterTab, label: string }[] = [
  { key: 'all', label: 'All' },
  { key: 'branch', label: 'Branch' },
  { key: 'changed', label: 'Changed' },
  { key: 'staged', label: 'Staged' },
  { key: 'unstaged', label: 'Unstaged' },
]

/**
 * How the sort comparator reads a git status entry.
 *
 * The row displays the repo-relative path, so that is what a name sort orders
 * by. The worker leaves size and mod_time unset for an entry it could not stat
 * (a deleted file, a directory), and those sort last.
 */
const GIT_ENTRY_SORT_FIELDS: FileSortFields<GitFileStatusEntry> = {
  name: entry => entry.path,
  // `is_dir` covers a submodule, whose path carries no trailing slash; the
  // slash still covers git's collapsed untracked subtree. Both group with the
  // directories, which is the rule the tree follows.
  isDir: entry => entry.isDir || isUntrackedDirEntry(entry.path),
  size: entry => (entry.size === undefined
    ? undefined
    : Number(entry.size)),
  modTime: entry => entry.modTime,
}

/**
 * Toolbar buttons rendered in the section header.
 *
 * Every default lives HERE, once, because this is what renders. The handle is
 * undefined until the section mounts, so each read supplies the value the
 * toolbar should show in the meantime.
 */
export const FilesSectionHeaderActions: Component<FilesSectionHeaderActionsProps> = (props) => {
  const showingHidden = () => props.handle()?.showHiddenFiles() ?? true
  const flatListMode = () => props.handle()?.flatListMode() ?? false
  return (
    <>
      <Show when={props.handle()?.isFiltered() ?? false}>
        <IconButton
          icon={flatListMode()
            ? FolderTree
            : List}
          iconSize="sm"
          size="sm"
          title={flatListMode()
            ? 'Tree View'
            : 'Flat List'}
          state={flatListMode()
            ? IconButtonState.Active
            : IconButtonState.Enabled}
          onClick={() => props.handle()?.toggleFlatListMode()}
          data-testid="files-flat-list-toggle"
        />
      </Show>
      <Show when={props.hasActiveFileTab}>
        <IconButton
          icon={LocateFixed}
          iconSize="sm"
          size="sm"
          title="Locate Active File"
          onClick={() => props.onLocateFile()}
          data-testid="files-locate-file"
        />
      </Show>
      <IconButton
        icon={ChevronsDownUp}
        iconSize="sm"
        size="sm"
        title="Collapse All"
        onClick={() => props.handle()?.collapseAll()}
        data-testid="files-collapse-all"
      />
      <IconButton
        icon={showingHidden()
          ? Eye
          : EyeOff}
        iconSize="sm"
        size="sm"
        title={shortcutHint(showingHidden()
          ? 'Hide Hidden Files'
          : 'Show Hidden Files', 'app.toggleHiddenFiles')}
        state={showingHidden()
          ? IconButtonState.Enabled
          : IconButtonState.Active}
        onClick={() => props.handle()?.toggleShowHiddenFiles()}
        data-testid="files-show-hidden-toggle"
      />
      <FilesSortMenu
        sortOrder={() => props.handle()?.sortOrder() ?? DEFAULT_FILE_SORT_ORDER}
        onChange={order => props.handle()?.setSortOrder(order)}
      />
      <RefreshButton
        title={shortcutHint('Refresh', 'app.refreshDirectoryTree')}
        onClick={() => props.onRefresh()}
        loading={props.gitRefreshing?.() ?? false}
        data-testid="files-refresh"
      />
    </>
  )
}

export const FilesSection: Component<FilesSectionProps> = (props) => {
  const [activeFilter, setActiveFilter] = createSignal<GitFilterTab>('all')
  // Ties each role=tab to the region it swaps, via aria-controls. Per MOUNT,
  // not a module constant: an id may name only one element, and the shared
  // FilterTabBar's other call site already generates its own for that reason.
  const filterPanelId = createUniqueId()
  // The files of a branch start as a list, because a tree cannot show the order of a review.
  const [branchListMode, setBranchListMode] = createSignal(true)
  const [statusListMode, setStatusListMode] = createSignal(false)
  const isBranchFilter = () => activeFilter() === 'branch'
  const flatListMode = () => isBranchFilter()
    ? branchListMode()
    : statusListMode()
  const setFlatListMode = (flat: boolean) => isBranchFilter()
    ? setBranchListMode(flat)
    : setStatusListMode(flat)
  /**
   * The tree's root row.
   *
   * `DirectoryTreeProps.rootPath` is REQUIRED and must be an absolute path --
   * a placeholder `'~'` resolves only on the worker, so nothing in the browser
   * can reason about it. A tab mounts from the CRDT before its working
   * directory arrives, so this falls back to the worker's home directory,
   * which the tab is about to root at anyway. Empty until one of the two
   * answers, and the tree renders nothing in that window.
   */
  const treeRoot = createMemo(() => props.workingDir || props.homeDir)

  // Both preferences are scoped to (workerId, workingDir), so the key changes
  // whenever the active tab does. createPersistedSignal owns the two rules that
  // go with that: re-read on a key change, and never write on mount.
  const showHiddenStorageKey = (): SyncLocalKey => `${PREFIX_FILES_SHOW_HIDDEN}${props.workerId}:${props.workingDir}`
  const [showHiddenFiles, setShowHiddenFiles] = createPersistedSignal(showHiddenStorageKey, persistedBoolean(true))
  const sortOrderStorageKey = (): SyncLocalKey => `${PREFIX_FILES_SORT_ORDER}${props.workerId}:${props.workingDir}`
  const [sortOrder, setSortOrder] = createPersistedSignal(sortOrderStorageKey, parseFileSortOrder)
  let treeHandle: DirectoryTreeHandle | undefined
  let panel: HTMLDivElement | undefined

  const isFiltered = () => activeFilter() !== 'all'

  // Expose imperative handle via ref callback.
  createEffect(() => {
    props.ref?.({
      collapseAll: () => treeHandle?.collapseAll(),
      refresh: () => treeHandle?.refresh(),
      isFiltered,
      flatListMode,
      toggleFlatListMode: () => setFlatListMode(!flatListMode()),
      showHiddenFiles,
      toggleShowHiddenFiles: () => setShowHiddenFiles(prev => !prev),
      // Accessors, never values: this handle is rebuilt whenever anything it
      // reads changes, and passing sortOrder() would make every sort change
      // rebuild it and re-run setFilesSectionHandle.
      sortOrder,
      setSortOrder: order => setSortOrder(order),
    })
  })

  const changedFiles = () => props.gitStatusStore.getChangedFiles(activeFilter())

  const comparator = createMemo(() => makeFileComparator(sortOrder(), GIT_ENTRY_SORT_FIELDS))
  // Sorted only where the ORDER is what the user sees. The git-visibility
  // predicate below reads the unsorted list on purpose: it derives a set of
  // paths, so a re-sort would hand it an equivalent input and still invalidate
  // every filtered row in the tree.
  //
  // `toSorted`, never `sort`: getChangedFiles('all') returns the store's OWN
  // array, so sorting in place would reorder the store itself behind the keyed
  // reconcile that writes it, and every other reader would see this view's
  // order.
  //
  // The store gives the files of a branch in the order of a review, which stays.
  const sortedChangedFiles = createMemo(() => isBranchFilter()
    ? changedFiles()
    : changedFiles().toSorted(comparator()))

  const review = useContext(ReviewMarksContext)
  const branchKey = () => isBranchFilter()
    ? props.gitStatusStore.focusedKey()
    : undefined
  const branch = () => {
    const key = branchKey()
    return key && props.gitStatusStore.branches.get(key)
  }
  /** How far the review is. Nobody can mark a file on a detached HEAD. */
  const branchProgress = createMemo(() => {
    const key = branchKey()
    return key && review && branch()?.branch
      ? review.summaryOf(key)
      : undefined
  })
  const viewedPaths = createMemo<ReadonlySet<string>>(() => {
    const key = branchKey()
    return new Set(key && review
      ? branch()?.files.filter(file => review.stateOf(key, file) === 'viewed').map(file => file.path)
      : [])
  })

  /** The same for a path of the tree, which is absolute. */
  const isViewed = (path: string) => {
    if (viewedPaths().size === 0)
      return false
    const entry = props.gitStatusStore.branchStatus.getFileStatus(path)
    return entry !== undefined && viewedPaths().has(entry.path)
  }

  /**
   * The predicate a filtered tree renders through, or undefined when no filter
   * is active. Built here rather than in DirectoryTree so git's
   * untracked-subtree rule lives with the git-aware section -- see
   * ./gitVisibility.
   */
  const isVisible = createMemo<((path: string) => boolean) | undefined>(() => {
    if (!isFiltered())
      return undefined
    const root = props.gitStatusStore.statusRoot() || props.workingDir
    return makeGitVisibilityPredicate(computeGitVisibility(changedFiles(), root, props.flavor), props.flavor)
  })

  const isGitRepo = () => Boolean(props.gitStatusStore.focusedState()?.toplevel)
  const gitErrorHint = () => props.gitStatusStore.focusedState()?.errorHint || undefined

  // Spread-ready `isVisible`, read ONCE: the memo answers undefined while the
  // section is unfiltered, and the spread keeps the prop absent then -- a
  // second `isVisible()` call beside the first could not be narrowed.
  const isVisibleProps = () => {
    const predicate = isVisible()
    return predicate !== undefined
      ? { isVisible: predicate }
      : {}
  }

  // The checkout can still load when the request comes, after a switch of the workspace.
  const readyBranchReview = createMemo(() => {
    const request = props.branchReview
    return request && props.gitStatusStore.focusedKey() === request.checkout
      ? request
      : undefined
  })
  createEffect(on(readyBranchReview, (request) => {
    if (!request)
      return
    setActiveFilter('branch')
    // The menu that asked gives the focus back to its button first. A sidebar that opens for the request
    // shows this section some frames later. A collapsed sidebar can keep a hidden copy of the section
    // beside the visible one, and the hidden one must not answer.
    let frame = 0
    const answer = (framesLeft: number) => {
      const shown = panel !== undefined && panel.getClientRects().length > 0
      if (!shown && framesLeft > 0) {
        frame = requestAnimationFrame(() => answer(framesLeft - 1))
        return
      }
      if (shown)
        panel.focus()
      props.onBranchReviewHandled?.(request)
    }
    frame = requestAnimationFrame(() => answer(SHOW_WITHIN_FRAMES))
    onCleanup(() => cancelAnimationFrame(frame))
  }))

  // Exit flat-list mode when a directory reveal arrives so DirectoryTree mounts
  // and handles the reveal. Hidden-file and git-filter visibility adjustments are
  // driven authoritatively by DirectoryTree via onRevealHiddenRequired and
  // onClearFilterRequired once enabled, avoiding premature preference mutations.
  createEffect(on(
    () => props.directoryReveal,
    (req) => {
      if (!req)
        return
      // The list of a branch keeps the order of a review, so the folder shows in **All** instead.
      if (untrack(() => isBranchFilter() && branchListMode()))
        setActiveFilter('all')
      else if (untrack(flatListMode))
        setFlatListMode(false)
    },
  ))

  return (
    // `data-working-dir` carries the tab's own dir, which is empty until the
    // tab hydrates -- unlike the tree below, which roots at the worker's home
    // directory in that window. E2E needs the distinction: several actions
    // (opening a terminal from the tab bar) read the active tab's dir
    // synchronously on click and take a one-shot degraded branch when it is
    // empty, so a spec must be able to wait for the real thing rather than for
    // a tree that is already on screen.
    <div class={styles.wrapper} data-working-dir={props.workingDir}>
      <Show when={props.roots}>
        {(roots) => {
          const rootOptions = createMemo(() => roots().paths.map((path, index) => ({
            value: path,
            label: index === 0
              ? `${path} · Primary`
              : path,
          })))
          return (
            <SelectMenu
              emptyLabel="No working folders"
              ariaLabel="Inspect working folder"
              data-testid="files-root"
              value={props.workingDir}
              options={rootOptions()}
              onChange={path => roots().choose(path)}
            />
          )
        }}
      </Show>
      <Show when={gitErrorHint()}>
        <div class={`${warningText} ${styles.gitErrorHint}`} data-testid="files-git-error-hint">
          {gitErrorHint()}
        </div>
      </Show>
      <Show when={isGitRepo()}>
        <div class={styles.filterBar}>
          <FilterTabBar
            tabs={FILTER_TABS}
            active={activeFilter()}
            onSelect={setActiveFilter}
            ariaLabel="Filter files"
            panelId={filterPanelId}
            testId="files-filter-tab-bar"
            tabTestId={key => `files-filter-${key}`}
          />
        </div>
      </Show>

      <div
        ref={panel}
        id={filterPanelId}
        role={isGitRepo()
          ? 'tabpanel'
          : undefined}
        tabIndex={isGitRepo()
          ? 0
          : undefined}
        class={styles.panel}
      >
        <Show when={branchKey()} keyed>
          {key => (
            <div class={styles.branchHeader} data-testid="files-branch-header">
              <BaseBranchMenu repoKey={key} changes={branch()} />
              <Show when={branch()?.error}>
                {reason => <div class={warningText} data-testid="files-branch-error">{reason()}</div>}
              </Show>
              <Show when={branch()?.truncated}>
                <div class={warningText}>The branch changes more files than this list can show.</div>
              </Show>
              <Show when={(branch()?.files.length ?? 0) > 0}>
                <div class={styles.branchProgress}>
                  <span>{flatListMode() ? 'Sorted by review risk' : ''}</span>
                  <Show when={branchProgress()}>
                    {progress => <span data-testid="files-branch-viewed">{`${progress().viewed} of ${progress().files} viewed`}</span>}
                  </Show>
                </div>
              </Show>
            </div>
          )}
        </Show>
        <Show
          when={isFiltered() && flatListMode()}
          fallback={(
            <div class={styles.treeContent}>
              <Show when={treeRoot()}>
                {root => (
                  <DirectoryTree
                    workerId={props.workerId}
                    showFiles
                    selectedPath={props.fileTreePath}
                    onSelect={props.onFileSelect}
                    onFileOpen={path => props.onFileOpen?.(path, activeFilter())}
                    onFileOpenAsChild={props.onFileOpenAsChild
                      ? path => props.onFileOpenAsChild?.(path, activeFilter())
                      : undefined}
                    allowMention={props.allowMention}
                    {...(props.onOpenTerminal !== undefined
                      ? { onOpenTerminal: props.onOpenTerminal }
                      : {})}
                    rootPath={root()}
                    homeDir={props.homeDir}
                    flavor={props.flavor}
                    gitStatusStore={isBranchFilter()
                      ? props.gitStatusStore.branchStatus
                      : props.gitStatusStore}
                    isViewed={isViewed}
                    {...isVisibleProps()}
                    showHiddenFiles={showHiddenFiles()}
                    sortOrder={sortOrder()}
                    {...(props.turnEndTrigger !== undefined
                      ? { turnEndTrigger: props.turnEndTrigger }
                      : {})}
                    {...(props.enabled !== undefined
                      ? { enabled: props.enabled }
                      : {})}
                    directoryReveal={props.directoryReveal}
                    onDirectoryRevealHandled={props.onDirectoryRevealHandled}
                    onRevealHiddenRequired={() => setShowHiddenFiles(true)}
                    onClearFilterRequired={() => setActiveFilter('all')}
                    ref={(h) => { treeHandle = h }}
                  />
                )}
              </Show>
            </div>
          )}
        >
          <Show
            when={sortedChangedFiles().length > 0}
            fallback={(
              <div class={styles.flatList} data-testid="files-flat-list">
                <Show when={!branch()?.error}>
                  <div class={styles.emptyList}>
                    {isBranchFilter() && !branch()
                      ? 'Loading changes…'
                      : 'No changes'}
                  </div>
                </Show>
              </div>
            )}
          >
            <FlatFileList
              entries={sortedChangedFiles()}
              // statusRoot(), not repoRoot: a status path is relative to the working-tree
              // root, which is the worktree -- not the parent repo -- on a worktree tab.
              root={props.gitStatusStore.statusRoot() || props.workingDir}
              flavor={props.flavor}
              workerId={props.workerId}
              homeDir={props.homeDir}
              activeFilePath={props.activeFilePath}
              isViewed={path => viewedPaths().has(path)}
              onOpen={path => props.onFileOpen?.(path, activeFilter())}
              onOpenAsChild={props.onFileOpenAsChild
                ? path => props.onFileOpenAsChild?.(path, activeFilter())
                : undefined}
              onOpenTerminal={props.onOpenTerminal}
              allowMention={props.allowMention}
            />
          </Show>
        </Show>
      </div>
    </div>
  )
}
