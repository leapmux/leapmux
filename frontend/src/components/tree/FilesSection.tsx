import type { Component } from 'solid-js'
import type { DirectoryRevealRequest } from './directoryReveal'
import type { DirectoryTreeHandle } from './DirectoryTree'
import type { FlatFileListHandle } from './FlatFileList'
import type { FilterTab } from '~/components/common/FilterTabBar'
import type { PillOptions } from '~/components/common/pillOptions'
import type { GitFileStatusEntry } from '~/generated/proto/leapmux/v1/common_pb'
import type { SyncLocalKey } from '~/lib/browserStorage'
import type { FileSortFields, FileSortOrder } from '~/lib/fileSort'
import type { PathFlavor } from '~/lib/paths'
import type { PrimaryFilesTab, RepoKey, UncommittedSubFilter } from '~/stores/repoGit'
import type { createRepoGitStore, GitFilterTab } from '~/stores/repoGit.store'
import { create } from '@bufbuild/protobuf'
import ChevronsDownUp from 'lucide-solid/icons/chevrons-down-up'
import Eye from 'lucide-solid/icons/eye'
import EyeOff from 'lucide-solid/icons/eye-off'
import FolderTree from 'lucide-solid/icons/folder-tree'
import List from 'lucide-solid/icons/list'
import LocateFixed from 'lucide-solid/icons/locate-fixed'
import { createEffect, createMemo, createSignal, createUniqueId, on, onCleanup, Show, untrack, useContext } from 'solid-js'
import { workerFile } from '~/api/workerRpc'
import { FilterTabBar } from '~/components/common/FilterTabBar'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { RefreshButton } from '~/components/common/RefreshButton'
import { SelectMenu } from '~/components/common/SelectMenu'
import { Tooltip } from '~/components/common/Tooltip'
import { GitFileStatusCode, GitFileStatusEntrySchema } from '~/generated/proto/leapmux/v1/common_pb'
import { PREFIX_FILES_SHOW_HIDDEN, PREFIX_FILES_SORT_ORDER, PREFIX_FILES_VIEW_MODE } from '~/lib/browserStorage'
import { createPersistedSignal, persistedBoolean } from '~/lib/createPersistedSignal'
import { formatErrorMessage } from '~/lib/errors'
import { DEFAULT_FILE_SORT_ORDER, makeFileComparator, parseFileSortOrder } from '~/lib/fileSort'
import { join } from '~/lib/paths'
import { shortcutHint } from '~/lib/shortcuts/display'
import { compareReviewRisk, toFileOpenSource, toGitFilterTab } from '~/stores/repoGit'
import { isUntrackedDirEntry } from '~/stores/repoGit.store'
import { ReviewMarksContext } from '~/stores/reviewMarks.store'
import { warningText } from '~/styles/shared.css'
import { BaseBranchMenu } from './BaseBranchMenu'
import { DirectoryTree } from './DirectoryTree'
import { buildMatchingAncestorPaths, filterFiles } from './filesFilter'
import { FilesSearchInput } from './FilesSearchInput'
import * as styles from './FilesSection.css'
import { FilesSortMenu } from './FilesSortMenu'
import { FlatFileList } from './FlatFileList'
import { computeGitVisibility, makeGitVisibilityPredicate } from './gitVisibility'

export type FilesViewMode = 'tree' | 'flat'

export function parseFilesViewMode(raw: unknown): FilesViewMode {
  return raw === 'flat'
    ? 'flat'
    : 'tree'
}

export interface FilesSectionHandle {
  collapseAll: () => void
  refresh: () => void
  isFiltered: () => boolean
  viewMode: () => FilesViewMode
  setViewMode: (mode: FilesViewMode) => void
  allowReviewRisk: () => boolean
  effectiveSortOrder: () => FileSortOrder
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
/** Debounce delay before issuing a Worker-backed `GlobFiles` search on the All tab. */
const ALL_SEARCH_DEBOUNCE_MS = 180
const ALL_SEARCH_LIMIT = 200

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
  compareReviewRisk,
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
  const viewMode = () => props.handle()?.viewMode() ?? 'tree'
  const effectiveSortOrder = () => props.handle()?.effectiveSortOrder() ?? DEFAULT_FILE_SORT_ORDER
  const allowReviewRisk = () => props.handle()?.allowReviewRisk() ?? false

  const onViewModeKeyDown = (event: KeyboardEvent) => {
    if (event.key === 'ArrowLeft' || event.key === 'ArrowRight' || event.key === 'ArrowUp' || event.key === 'ArrowDown') {
      event.preventDefault()
      const next: FilesViewMode = viewMode() === 'tree'
        ? 'flat'
        : 'tree'
      props.handle()?.setViewMode(next)
      const container = event.currentTarget as HTMLElement | null
      const selector = next === 'tree'
        ? '[data-testid="files-view-mode-tree"]'
        : '[data-testid="files-view-mode-flat"]'
      container?.querySelector<HTMLButtonElement>(selector)?.focus()
    }
  }

  return (
    <>
      <Show when={props.handle()?.isFiltered() ?? false}>
        <div
          class={styles.segmentedToggle}
          role="radiogroup"
          aria-label="View Mode"
          data-testid="files-view-mode-toggle"
          onKeyDown={onViewModeKeyDown}
        >
          <Tooltip text="Tree View" ariaLabel>
            <button
              type="button"
              role="radio"
              aria-checked={viewMode() === 'tree'}
              tabIndex={viewMode() === 'tree' ? 0 : -1}
              class={styles.segmentedButton}
              classList={{ [styles.segmentedButtonActive]: viewMode() === 'tree' }}
              data-testid="files-view-mode-tree"
              onClick={() => props.handle()?.setViewMode('tree')}
            >
              <Icon icon={FolderTree} size="xs" />
            </button>
          </Tooltip>
          <Tooltip text="Flat List" ariaLabel>
            <button
              type="button"
              role="radio"
              aria-checked={viewMode() === 'flat'}
              tabIndex={viewMode() === 'flat' ? 0 : -1}
              class={styles.segmentedButton}
              classList={{ [styles.segmentedButtonActive]: viewMode() === 'flat' }}
              data-testid="files-view-mode-flat"
              onClick={() => props.handle()?.setViewMode('flat')}
            >
              <Icon icon={List} size="xs" />
            </button>
          </Tooltip>
        </div>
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
        sortOrder={effectiveSortOrder}
        allowReviewRisk={allowReviewRisk()}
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
  const [activeTab, setActiveTab] = createSignal<PrimaryFilesTab>('all')
  const [changesSubFilter, setChangesSubFilter] = createSignal<UncommittedSubFilter>('all')
  const [searchQuery, setSearchQuery] = createSignal('')
  // Ties each role=tab to the region it swaps, via aria-controls. Per MOUNT,
  // not a module constant: an id may name only one element, and the shared
  // FilterTabBar's other call site already generates its own for that reason.
  const filterPanelId = createUniqueId()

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

  // Preferences are scoped to (workerId, workingDir), so the key changes
  // whenever the active tab does. createPersistedSignal owns the two rules that
  // go with that: re-read on a key change, and never write on mount.
  const showHiddenStorageKey = (): SyncLocalKey => `${PREFIX_FILES_SHOW_HIDDEN}${props.workerId}:${props.workingDir}`
  const [showHiddenFiles, setShowHiddenFiles] = createPersistedSignal(showHiddenStorageKey, persistedBoolean(true))
  const sortOrderStorageKey = (): SyncLocalKey => `${PREFIX_FILES_SORT_ORDER}${props.workerId}:${props.workingDir}`
  const [sortOrder, setSortOrder] = createPersistedSignal(sortOrderStorageKey, parseFileSortOrder)
  const viewModeStorageKey = (): SyncLocalKey => `${PREFIX_FILES_VIEW_MODE}${props.workerId}:${props.workingDir}`
  const [viewMode, setViewMode] = createPersistedSignal(viewModeStorageKey, parseFilesViewMode)
  // Transient tree override when a directory reveal arrives in flat-list mode so the
  // user's persisted viewMode preference is never overwritten.
  const [revealTreeOverride, setRevealTreeOverride] = createSignal(false)
  const effectiveViewMode = (): FilesViewMode => (revealTreeOverride() ? 'tree' : viewMode())
  const updateViewMode = (mode: FilesViewMode) => {
    setRevealTreeOverride(false)
    setViewMode(mode)
  }

  let treeHandle: DirectoryTreeHandle | undefined
  let flatListHandle: FlatFileListHandle | undefined
  let panel: HTMLDivElement | undefined

  const isGitRepo = () => Boolean(props.gitStatusStore.focusedState()?.toplevel)
  const effectiveActiveTab = (): PrimaryFilesTab => (isGitRepo() ? activeTab() : 'all')
  const isBranchFilter = () => effectiveActiveTab() === 'branch'
  const isChangesFilter = () => effectiveActiveTab() === 'changes'
  const isFiltered = () => effectiveActiveTab() !== 'all'
  const allowReviewRisk = () => isBranchFilter()

  // Keep the user's persisted `'review-risk'` choice for Branch, while falling
  // back cleanly to name order on All and Changes so FilesSortMenu never shows
  // an unselected or invalid radio option.
  const effectiveSortOrder = createMemo<FileSortOrder>(() => {
    const order = sortOrder()
    if (order.key === 'review-risk' && !isBranchFilter())
      return DEFAULT_FILE_SORT_ORDER
    return order
  })

  // Uncommitted counts for live tab badges and the conditional Changes sub-filter.
  const allUncommittedFiles = createMemo(() => props.gitStatusStore.getChangedFiles('changed'))
  const stagedFiles = createMemo(() => props.gitStatusStore.getChangedFiles('staged'))
  const unstagedFiles = createMemo(() => props.gitStatusStore.getChangedFiles('unstaged'))
  const branchEntries = createMemo(() => props.gitStatusStore.getChangedFiles('branch'))

  const showChangesSubFilter = () => isChangesFilter() && stagedFiles().length > 0
  const effectiveChangesSubFilter = (): UncommittedSubFilter => (stagedFiles().length > 0
    ? changesSubFilter()
    : 'all')
  const effectiveGitFilter = (): GitFilterTab => toGitFilterTab(effectiveActiveTab(), effectiveChangesSubFilter())
  const openSource = (): GitFilterTab => toFileOpenSource(effectiveActiveTab(), effectiveChangesSubFilter())

  const filterTabs = createMemo<FilterTab<PrimaryFilesTab>[]>(() => [
    { key: 'all', label: 'All' },
    { key: 'branch', label: 'Branch', count: branchEntries().length },
    { key: 'changes', label: 'Changes', count: allUncommittedFiles().length },
  ])

  const subFilterOptions = createMemo<PillOptions<UncommittedSubFilter>>(() => [
    { key: 'all', label: `All ${allUncommittedFiles().length}` },
    { key: 'staged', label: `Staged ${stagedFiles().length}` },
    { key: 'unstaged', label: `Unstaged ${unstagedFiles().length}` },
  ] as const)

  const [allSearchNonce, setAllSearchNonce] = createSignal(0)
  const trimmedQuery = () => searchQuery().trim()
  const isAllSearchActive = () => effectiveActiveTab() === 'all' && trimmedQuery().length > 0

  // Expose imperative handle via ref callback.
  createEffect(() => {
    props.ref?.({
      collapseAll: () => treeHandle?.collapseAll(),
      refresh: () => {
        treeHandle?.refresh()
        if (isAllSearchActive())
          setAllSearchNonce(n => n + 1)
      },
      isFiltered,
      viewMode: effectiveViewMode,
      setViewMode: updateViewMode,
      allowReviewRisk,
      effectiveSortOrder,
      showHiddenFiles,
      toggleShowHiddenFiles: () => setShowHiddenFiles(prev => !prev),
      // Accessors, never values: this handle is rebuilt whenever anything it
      // reads changes, and passing sortOrder() would make every sort change
      // rebuild it and re-run setFilesSectionHandle.
      sortOrder,
      setSortOrder: order => setSortOrder(order),
    })
  })

  const changedFiles = () => props.gitStatusStore.getChangedFiles(effectiveGitFilter())
  const filteredChangedFiles = createMemo(() => filterFiles(changedFiles(), searchQuery()))

  const comparator = createMemo(() => makeFileComparator(effectiveSortOrder(), GIT_ENTRY_SORT_FIELDS))
  // Sorted only where the ORDER is what the user sees. The git-visibility
  // predicate below reads the unsorted filtered list on purpose: it derives a
  // set of paths, so a re-sort would hand it an equivalent input and still
  // invalidate every filtered row in the tree.
  //
  // `toSorted`, never `sort`: getChangedFiles('all') returns the store's OWN
  // array, so sorting in place would reorder the store itself behind the keyed
  // reconcile that writes it, and every other reader would see this view's
  // order.
  const sortedChangedFiles = createMemo(() => filteredChangedFiles().toSorted(comparator()))

  // Worker-backed filename search on the All tab (debounced, generation-guarded).
  const [allSearchPaths, setAllSearchPaths] = createSignal<string[]>([])
  const [allSearchTruncated, setAllSearchTruncated] = createSignal(false)
  const [allSearchLoading, setAllSearchLoading] = createSignal(false)
  const [allSearchError, setAllSearchError] = createSignal('')
  let allSearchGeneration = 0

  createEffect(() => {
    void allSearchNonce()
    const active = isAllSearchActive()
    const query = trimmedQuery()
    const workerId = props.workerId
    const root = treeRoot()
    const excludeHidden = !showHiddenFiles()

    const gen = ++allSearchGeneration
    if (!active || !workerId || !root) {
      setAllSearchPaths([])
      setAllSearchTruncated(false)
      setAllSearchLoading(false)
      setAllSearchError('')
      return
    }

    setAllSearchLoading(true)
    setAllSearchError('')
    const controller = new AbortController()
    const timer = setTimeout(() => {
      void workerFile.globFiles(
        workerId,
        {
          path: root,
          pattern: query,
          limit: ALL_SEARCH_LIMIT,
          ignoreCase: true,
          excludeHidden,
          literal: true,
        },
        { signal: controller.signal },
      )
        .then((resp) => {
          if (gen !== allSearchGeneration)
            return
          setAllSearchPaths(resp.paths ?? [])
          setAllSearchTruncated(Boolean(resp.truncated))
          setAllSearchLoading(false)
        })
        .catch((err: unknown) => {
          if (gen !== allSearchGeneration || controller.signal.aborted)
            return
          setAllSearchPaths([])
          setAllSearchTruncated(false)
          setAllSearchLoading(false)
          setAllSearchError(formatErrorMessage(err, 'Failed to search files.'))
        })
    }, ALL_SEARCH_DEBOUNCE_MS)

    onCleanup(() => {
      clearTimeout(timer)
      controller.abort()
    })
  })

  const allSearchEntries = createMemo<GitFileStatusEntry[]>(() => {
    const root = treeRoot()
    const paths = allSearchPaths()
    if (!root || paths.length === 0)
      return []
    return paths.map((relPath) => {
      const fullPath = join([root, relPath], props.flavor)
      const existing = props.gitStatusStore.getFileStatus(fullPath)
      if (existing) {
        return existing.path === relPath
          ? existing
          : create(GitFileStatusEntrySchema, { ...existing, path: relPath })
      }
      return create(GitFileStatusEntrySchema, {
        path: relPath,
        stagedStatus: GitFileStatusCode.UNSPECIFIED,
        unstagedStatus: GitFileStatusCode.UNSPECIFIED,
      })
    })
  })

  const searchPlaceholder = () => {
    if (isBranchFilter())
      return 'Filter branch files…'
    if (isChangesFilter())
      return 'Filter uncommitted files…'
    return 'Search files…'
  }

  const searchCountLabel = () => {
    if (!trimmedQuery())
      return undefined
    if (isAllSearchActive()) {
      if (allSearchError())
        return undefined
      const count = allSearchPaths().length
      return allSearchTruncated()
        ? `${count}+`
        : `${count}`
    }
    return `${filteredChangedFiles().length} / ${changedFiles().length}`
  }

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
    return makeGitVisibilityPredicate(computeGitVisibility(filteredChangedFiles(), root, props.flavor), props.flavor)
  })

  const autoExpandPaths = createMemo<ReadonlySet<string> | undefined>(() => {
    if (!isFiltered() || !trimmedQuery())
      return undefined
    const root = props.gitStatusStore.statusRoot() || props.workingDir
    return buildMatchingAncestorPaths(filteredChangedFiles().map(f => f.path), root, props.flavor)
  })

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
    setActiveTab('branch')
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

  // Clear active search and exit flat-list mode when a directory reveal arrives
  // so DirectoryTree mounts and handles the reveal. Hidden-file and git-filter
  // visibility adjustments are driven authoritatively by DirectoryTree via
  // onRevealHiddenRequired and onClearFilterRequired once enabled, avoiding
  // premature preference mutations.
  createEffect(on(
    () => props.directoryReveal,
    (req) => {
      if (!req)
        return
      if (untrack(searchQuery))
        setSearchQuery('')
      if (untrack(() => isFiltered() && effectiveViewMode() === 'flat'))
        setRevealTreeOverride(true)
    },
  ))

  const focusFirstResult = () => {
    if (isAllSearchActive() || (isFiltered() && effectiveViewMode() === 'flat'))
      flatListHandle?.focusFirstRow()
    else
      treeHandle?.focusFirstRow()
  }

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
            tabs={filterTabs()}
            active={effectiveActiveTab()}
            onSelect={(tab) => {
              setRevealTreeOverride(false)
              setActiveTab(tab)
            }}
            ariaLabel="Filter files"
            panelId={filterPanelId}
            testId="files-filter-tab-bar"
            tabTestId={key => `files-filter-${key}`}
          />
        </div>
      </Show>

      <FilesSearchInput
        value={searchQuery()}
        placeholder={searchPlaceholder()}
        countLabel={searchCountLabel()}
        loading={isAllSearchActive() && allSearchLoading()}
        onInput={setSearchQuery}
        onFocusFirstResult={focusFirstResult}
      />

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
        <Show when={showChangesSubFilter()}>
          <div class={styles.subFilterBar} data-testid="files-changes-subfilter">
            <PillGroup
              label="Filter uncommitted changes"
              options={subFilterOptions()}
              selectedKey={effectiveChangesSubFilter()}
              onSelect={setChangesSubFilter}
              small
              subtle
            />
          </div>
        </Show>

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
                  <span>{effectiveSortOrder().key === 'review-risk' && effectiveViewMode() === 'flat' ? 'Sorted by review risk' : ''}</span>
                  <Show when={branchProgress()}>
                    {progress => <span data-testid="files-branch-viewed">{`${progress().viewed} of ${progress().files} viewed`}</span>}
                  </Show>
                </div>
              </Show>
            </div>
          )}
        </Show>

        <Show
          when={isAllSearchActive()}
          fallback={(
            <Show
              when={isFiltered() && effectiveViewMode() === 'flat'}
              fallback={(
                <div class={styles.treeContent}>
                  <Show when={treeRoot()}>
                    {root => (
                      <DirectoryTree
                        workerId={props.workerId}
                        showFiles
                        selectedPath={props.fileTreePath}
                        onSelect={props.onFileSelect}
                        onFileOpen={path => props.onFileOpen?.(path, openSource())}
                        onFileOpenAsChild={props.onFileOpenAsChild
                          ? path => props.onFileOpenAsChild?.(path, openSource())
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
                        sortOrder={effectiveSortOrder()}
                        highlightQuery={isFiltered() ? trimmedQuery() : undefined}
                        autoExpandPaths={autoExpandPaths()}
                        {...(props.turnEndTrigger !== undefined
                          ? { turnEndTrigger: props.turnEndTrigger }
                          : {})}
                        {...(props.enabled !== undefined
                          ? { enabled: props.enabled }
                          : {})}
                        directoryReveal={props.directoryReveal}
                        onDirectoryRevealHandled={props.onDirectoryRevealHandled}
                        onRevealHiddenRequired={() => setShowHiddenFiles(true)}
                        onClearFilterRequired={() => setActiveTab('all')}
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
                        {trimmedQuery()
                          ? 'No matching files'
                          : isBranchFilter() && !branch()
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
                  highlightQuery={trimmedQuery()}
                  isViewed={path => viewedPaths().has(path)}
                  onOpen={path => props.onFileOpen?.(path, openSource())}
                  onOpenAsChild={props.onFileOpenAsChild
                    ? path => props.onFileOpenAsChild?.(path, openSource())
                    : undefined}
                  onOpenTerminal={props.onOpenTerminal}
                  allowMention={props.allowMention}
                  ref={(h) => { flatListHandle = h }}
                />
              </Show>
            </Show>
          )}
        >
          <Show
            when={!allSearchError()}
            fallback={(
              <div class={`${warningText} ${styles.searchNotice}`} data-testid="files-search-error">
                {allSearchError()}
              </div>
            )}
          >
            <Show
              when={allSearchEntries().length > 0}
              fallback={(
                <div class={styles.flatList} data-testid="files-flat-list">
                  <div class={styles.emptyList}>
                    {allSearchLoading()
                      ? 'Searching…'
                      : 'No matching files'}
                  </div>
                </div>
              )}
            >
              <FlatFileList
                entries={allSearchEntries()}
                root={treeRoot()}
                flavor={props.flavor}
                workerId={props.workerId}
                homeDir={props.homeDir}
                activeFilePath={props.activeFilePath}
                highlightQuery={trimmedQuery()}
                ariaLabel="Search results"
                isViewed={() => false}
                onOpen={path => props.onFileOpen?.(path, 'all')}
                onOpenAsChild={props.onFileOpenAsChild
                  ? path => props.onFileOpenAsChild?.(path, 'all')
                  : undefined}
                onOpenTerminal={props.onOpenTerminal}
                allowMention={props.allowMention}
                ref={(h) => { flatListHandle = h }}
              />
              <Show when={allSearchTruncated()}>
                <div class={styles.searchNotice} data-testid="files-search-truncated">
                  {`Showing first ${allSearchEntries().length} matches. Narrow your search to see more.`}
                </div>
              </Show>
            </Show>
          </Show>
        </Show>
      </div>
    </div>
  )
}
