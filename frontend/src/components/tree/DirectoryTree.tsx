import type { Accessor, Component, JSX } from 'solid-js'
import type { DirectoryListingData } from './directoryListings'
import type { DirectoryRevealRequest } from './directoryReveal'
import type { DirectoryTreeCacheJSON, PersistedTreeState, TreeNodeData } from './directoryTreeState'
import type { StorageAccount, SyncLocalKey } from '~/lib/browserStorage'
import type { FileSortOrder } from '~/lib/fileSort'
import type { PathFlavor } from '~/lib/paths'
import type { GitStatusIndex } from '~/stores/gitStatusIndex'
import type { DiffStats } from '~/stores/repoGit.store'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import File from 'lucide-solid/icons/file'
import FolderClosed from 'lucide-solid/icons/folder-closed'
import FolderOpen from 'lucide-solid/icons/folder-open'
import { batch, createComputed, createEffect, createMemo, createSignal, For, Match, on, onCleanup, onMount, Show, Switch, untrack, useContext } from 'solid-js'
import { createStore, produce, reconcile, unwrap } from 'solid-js/store'
import { workerFile } from '~/api/workerRpc'
import { createContextMenuAnchor } from '~/components/common/DropdownMenu'
import { FileActionsMenu } from '~/components/common/FileActionsMenu'
import { Icon } from '~/components/common/Icon'
import { StartupSpinner } from '~/components/common/StartupPanel'
import { scheduleDeferredFrame } from '~/lib/animationFrame'
import {
  localStorageGet,
  localStorageHas,
  localStorageRemove,
  localStorageSetIfChanged,
  onBeforeStorageFlush,
  onStorageAccountChange,
  onStorageChanged,
  PREFIX_DIRECTORY_TREE,
  PREFIX_DIRECTORY_TREE_EXPANDED,
  sessionStorageGet,
  sessionStorageSet,
  storageAccountId,
  storedKeyFor,
} from '~/lib/browserStorage'
import { createStableContext } from '~/lib/createStableContext'
import { DEFAULT_FILE_SORT_ORDER, makeFileComparator } from '~/lib/fileSort'
import { cancelIdle, requestIdle } from '~/lib/idleCallback'
import { formatMentionMarkdown, MENTION_DRAG_MIME } from '~/lib/mentions/mentionUri'
import { basename, detectFlavor, isFilesystemRoot } from '~/lib/paths'
import { prefersReducedMotion } from '~/lib/prefersReducedMotion'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { observeScrollbarWidth } from '~/lib/scrollbarWidth'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import { emptyState, warningText } from '~/styles/shared.css'
import { treeIndent } from '~/styles/tokens'
import { createDirectoryListings } from './directoryListings'
import { createDirectoryReveal, scrollRowIntoView } from './directoryReveal'
import * as styles from './DirectoryTree.css'
import {
  deserializeCache,
  deserializeExpandedPaths,
  formatTruncationNotice,
  isDescendantPath,
  samePath,
  sameTreeEntries,
  serializeCache,
  serializeExpandedPaths,
  TREE_SORT_FIELDS,
  visibleSortedChildren,
} from './directoryTreeState'
import { HighlightedFileText } from './FilesSearchInput'
import { getGitFileIconClass, RowLabelWithStats, ViewedBadge, ViewedIcon } from './gitStatusUtils'
import { CHILDREN_TRANSITION_MS } from './sharedTree.css'
import { menuTrigger, sidebarActionsSticky } from './sidebarActions.css'

/**
 * The longest a tree state waits for an idle period before its write runs
 * anyway, so a page that never goes idle still persists its tree.
 */
const PERSIST_IDLE_TIMEOUT_MS = 1000

/**
 * The longest a child group waits for the `transitionend` of its open or close
 * before it acts anyway.
 *
 * A transition starts at the next style recalculation, which can come a frame
 * or more after the class changes, so this allows more than the transition
 * itself. A transition that does not run fires no `transitionend` at all, for
 * example inside a `display: none` ancestor.
 */
const TRANSITION_FALLBACK_MS = CHILDREN_TRANSITION_MS + 100

/** The left padding of a row on a level. The root has the level 0. */
function indentAt(depth: number): string {
  return `calc(8px + ${depth} * ${treeIndent})`
}

export interface DirectoryTreeHandle {
  collapseAll: () => void
  refresh: () => void
  /**
   * Open the node at `path` itself.
   *
   * The reveal effect opens every ANCESTOR of the reveal target and stops
   * there: its `isDescendantPath` test is strict, so the target's own node
   * never expands. A caller that means "go to this directory and show what is
   * inside it" takes this second step.
   *
   * Call it AFTER the write that selects `path`. That write can re-root the
   * tree, a new root replaces the whole expansion state, and the reverse order
   * therefore loses the expansion.
   */
  expandPath: (path: string) => void
  /** Move keyboard focus to the first visible non-root row (or the root row if none). */
  focusFirstRow: () => void
}

export interface DirectoryTreeProps {
  workerId: string
  showFiles?: boolean
  selectedPath: string
  onSelect: (path: string) => void
  onFileOpen?: (path: string) => void
  onFileOpenAsChild?: ((path: string) => void) | undefined
  allowMention?: boolean | undefined
  onOpenTerminal?: (dirPath: string) => void
  /**
   * The tree's root row. REQUIRED, and an absolute path.
   *
   * There is deliberately no `'~'` default. A tilde resolves only on the
   * WORKER, so nothing here can reason about it: `basename('~')` is `'~'`,
   * `isAbsolute('~')` is false, and `relativeUnder(abs, '~')` is null -- which
   * silently changes what "Copy relative path" answers and what counts as a
   * descendant. A caller whose own root is not known yet renders nothing
   * instead of passing a placeholder.
   */
  rootPath: string
  /**
   * Where to walk the tree open when NOTHING is selected.
   *
   * The picker opens on the filesystem root so a user can reach anywhere, and
   * "New Workspace" started from a directory opens with no selection at all.
   * Without this the first thing that user sees is `/`, with their home
   * directory several clicks away. Ignored the moment `selectedPath` is
   * non-empty, so it never fights the user's own choice.
   *
   * EXPANSION ONLY. Selection is `selectedPath`, and nothing else reads this,
   * so a revealed node is open but never selected.
   */
  revealPath?: string
  homeDir?: string
  /**
   * Path flavor for the worker this tree is rendering. Defaults to a
   *  best-effort sniff from homeDir/rootPath.
   */
  flavor?: PathFlavor
  /** What each row shows about its Git state. */
  gitStatusStore: GitStatusIndex
  /** Whether the user viewed the file in the review of the branch. */
  isViewed?: ((path: string) => boolean) | undefined
  /**
   * When false, skip git change icons and diff-stat annotations on tree rows.
   * The directory picker passes false: the shared store is keyed to the
   * focused tab's repo, not the path being browsed.
   */
  showGitStatus?: boolean
  /**
   * When set, the tree is FILTERED: only nodes this predicate accepts render.
   * Built by the git-aware caller (see makeGitVisibilityPredicate), so the
   * untracked-subtree semantics stay out of the generic tree. Its presence is
   * also what "is this tree filtered?" means.
   */
  isVisible?: (path: string) => boolean
  /** Signal bumped on agent turn-end; drives directory tree refresh. */
  turnEndTrigger?: number
  /** When false, entries with hidden=true are filtered out. Defaults to true. */
  showHiddenFiles?: boolean
  /**
   * Display order for the rows within each directory. Defaults to
   * {@link DEFAULT_FILE_SORT_ORDER}. Applied at render time, so a change
   * reorders the cached listing without re-fetching it.
   */
  sortOrder?: FileSortOrder
  /**
   * When false, the initial root-children fetch is suppressed. Used to
   * defer a directory listing for a tab whose working dir isn't on disk
   * yet (e.g. a worktree-creating agent during its STARTING window —
   * fetching now would cache a partial listing that persists until the
   * user manually refreshes). Flipping back to true triggers the load
   * effect to run, which then fetches normally.
   */
  enabled?: boolean
  /** Ref callback for imperative actions (collapse all, etc.). */
  ref?: (handle: DirectoryTreeHandle) => void
  /** Imperative request to expand, focus, and visually cue a directory row. */
  directoryReveal?: DirectoryRevealRequest | undefined
  /** Called once a directory reveal request completes, cancels, or cannot match. */
  onDirectoryRevealHandled?: ((nonce: number) => void) | undefined
  /** Called when revealing a directory requires enabling hidden entries. */
  onRevealHiddenRequired?: (() => void) | undefined
  /** Called when revealing a directory requires clearing an active visibility filter. */
  onClearFilterRequired?: (() => void) | undefined
  /** Optional search query whose literal occurrences are highlighted in row labels. */
  highlightQuery?: string | undefined
  /**
   * Optional set of ancestor directory paths to keep expanded transiently while
   * filtering/searching, without overwriting persisted expansion state.
   */
  autoExpandPaths?: ReadonlySet<string> | undefined
}

// -------------------------------------------------------------------------
// Tree context — bundles stable, tree-wide values to avoid prop drilling
// -------------------------------------------------------------------------

interface TreeContextValue {
  workerId: string
  showFiles: boolean
  rootPath: string
  /**
   * The path the tree walks itself open toward: the user's selection when
   * there is one, else `revealPath`. ONE accessor, so no node restates the
   * precedence and the chain loader and the per-node cascade share one input.
   */
  revealTarget: () => string
  // The four below are live getters on the context object, so the property
  // always exists and an explicit undefined is the only "not set" the getters
  // can express.
  homeDir?: string | undefined
  flavor: () => PathFlavor
  scrollContainer?: HTMLDivElement
  gitStatusStore: () => GitStatusIndex
  isViewed: (path: string) => boolean
  showGitStatus: boolean
  showHiddenFiles: boolean
  /** Comparator for the current sort order, shared by every node. */
  comparator: () => (a: TreeNodeData, b: TreeNodeData) => number
  /** The inline notice for a directory the worker truncated, bound to the current sort. */
  truncationNotice: (path: string, shown: number) => string
  /**
   * Why a directory would not list, or undefined when it listed.
   *
   * The one surface for a per-node listing failure. The tree's own error slot
   * belongs to the FIRST load, when there is nothing on screen at all, so
   * without this a directory the caller cannot read simply refused to open
   * and said nothing.
   */
  unreadableReason: (path: string) => string | undefined
  isVisible: () => ((path: string) => boolean) | undefined
  highlightQuery: () => string | undefined
  refreshVersion: () => number
  onSelect: (path: string) => void
  onFileOpen?: ((path: string) => void) | undefined
  onFileOpenAsChild?: ((path: string) => void) | undefined
  allowMention?: boolean | undefined
  onOpenTerminal?: ((dirPath: string) => void) | undefined
  isNodeExpanded: (path: string) => boolean
  setNodeExpanded: (path: string, expanded: boolean) => void
  getChildren: (path: string) => TreeNodeData[] | undefined
  setChildren: (path: string, data: TreeNodeData[], truncated: boolean, totalEntries: number) => void
  /**
   * Fetch and cache one directory's children, unless a request that will
   * supply them is already in flight -- in which case await that one.
   *
   * The de-duplication is the point. The chain loader and the per-node cascade
   * both react to the same reveal target, so on a selection change they would
   * otherwise ask for the same directories at the same moment. Never rejects:
   * a listing that fails leaves the node collapsed, exactly as before.
   */
  ensureChildren: (path: string) => Promise<void>
  /**
   * Fetch one directory's children again, whatever is already in flight.
   *
   * The refresh path, and only that: a user who presses Refresh has said the
   * cached answer is stale, so awaiting a claim made before that would return
   * exactly the answer they rejected.
   */
  refetchChildren: (path: string) => Promise<void>
  isTruncated: (path: string) => boolean
  /**
   * The one row that holds a tab stop.
   *
   * A tree is ONE stop in the page's tab order, so every row carries
   * `tabindex="-1"` except this one. It follows the last focused row, and
   * falls back to the selection, then to the root, when that row goes away
   * with the directory that held it.
   */
  tabStopPath: () => string
  /** Move the tab stop, and the DOM focus, to one row. */
  focusRow: (path: string) => void
  /** Record the row the browser just focused, so the tab stop follows it. */
  noteRowFocus: (path: string) => void
  /** Register a row's element, or forget it with `undefined`. */
  registerRow: (path: string, el: HTMLElement | undefined) => void
  /** O(1) selector checking whether `path` has a pending reveal cue awaiting mount/settle. */
  isPendingRevealCuePath: (path: string) => boolean
  /** O(1) selector checking whether `path` is currently displaying the reveal visual cue. */
  isActiveRevealCuePath: (path: string) => boolean
  /** Consume the pending reveal cue for a mounted, settled row element. */
  consumeRevealCue: (path: string, el: HTMLElement) => void
}

/** One row of {@link visibleRows}: what the keyboard pattern needs, and no more. */
interface VisibleRow {
  path: string
  isDir: boolean
  /** The directory that renders this row, or undefined for the root row. */
  parent: string | undefined
}

const TreeContext = createStableContext<TreeContextValue>('tree/DirectoryTree')

function useTree(): TreeContextValue {
  const ctx = useContext(TreeContext)
  if (!ctx)
    throw new Error('useTree must be used within a TreeContext.Provider')
  return ctx
}

/**
 * Three-dot context menu for a tree node (file or directory).
 *
 * `size` and `modTime` come from the cached listing rather than a fresh
 * StatFile call, so the menu opens with no round trip and shows exactly the
 * values the current sort ordered the row by. The root row is the one
 * exception — it has no parent listing here, so it stats itself once.
 */
const TreeContextMenu: Component<{
  path: string
  isDir: boolean
  size?: number
  modTime?: string
  contextMenuFor?: Accessor<HTMLElement | undefined>
}> = (props) => {
  const tree = useTree()
  return (
    <FileActionsMenu
      {...(props.contextMenuFor !== undefined
        ? { contextMenuFor: props.contextMenuFor }
        : {})}
      workerId={tree.workerId}
      path={props.path}
      flavor={tree.flavor()}
      isDir={props.isDir}
      rootPath={tree.rootPath}
      {...(tree.homeDir !== undefined
        ? { homeDir: tree.homeDir }
        : {})}
      {...(props.size !== undefined
        ? { size: props.size }
        : {})}
      {...(props.modTime !== undefined
        ? { modTime: props.modTime }
        : {})}
      allowMention={tree.allowMention}
      onOpenAsChild={tree.onFileOpenAsChild}
      {...(tree.onOpenTerminal !== undefined
        ? { onOpenTerminal: tree.onOpenTerminal }
        : {})}
      triggerClass={menuTrigger}
      triggerTestId="tree-context-button"
      itemTestIdPrefix="tree"
    />
  )
}

interface GitIconInfo { class: string, testId: string | undefined }
const NO_GIT_ICON: GitIconInfo = { class: '', testId: undefined }

/**
 * Whether every child group above a row stopped opening and closing, so that
 * the row sits where it stays. A row at the top level has no group above it.
 */
const GroupsSettledContext = createStableContext<Accessor<boolean>>('tree/DirectoryTree#groupsSettled', () => true)

/** What a {@link TreeChildGroup} gives the row that owns it. */
interface TreeChildGroupHandle {
  /** Whether this group and every group above it stopped opening and closing. */
  settled: Accessor<boolean>
}

/**
 * Calls `done` once: when the transition of `el` itself ends, or after
 * {@link TRANSITION_FALLBACK_MS}, whichever comes first. Returns a function
 * that cancels both. A `transitionend` that bubbles up from a nested group or
 * a chevron does not count.
 */
function afterOwnTransition(el: HTMLElement, done: () => void): () => void {
  const wait = new AbortController()
  const finish = () => {
    if (wait.signal.aborted)
      return
    wait.abort()
    done()
  }
  const timer = setTimeout(finish, TRANSITION_FALLBACK_MS)
  wait.signal.addEventListener('abort', () => clearTimeout(timer))
  el.addEventListener('transitionend', (e) => {
    if (e.target === el)
      finish()
  }, { signal: wait.signal })
  return () => wait.abort()
}

/**
 * The children of one directory, and the whole life of their open and close.
 *
 * The group element stays mounted while the directory's listing is cached.
 * Its rows mount only while it is open or closing, so a closed subtree costs
 * no rows, no menus and no memos -- a git status change used to recompute the
 * decorations of every row the tree ever opened. The listing stays cached, so
 * a reopen fetches nothing.
 *
 * The rows mount with the open class, and unmount when the close transition
 * ends. Both derive from the class state in the same update that changes it,
 * before anything renders, so a close keeps the rows for its animation and
 * never mounts them again.
 *
 * A group that mounts open does not animate. A group that mounts closed and
 * then opens before the browser computes its style would take the open class
 * as its first style, and the browser starts no transition for an element
 * that had no style before the change. So the first open of such a group
 * reads its computed style before it applies the class.
 */
function TreeChildGroup(props: {
  open: boolean
  ref: (handle: TreeChildGroupHandle) => void
  children: JSX.Element
}): JSX.Element {
  const groupsAboveSettled = useContext(GroupsSettledContext)
  let el!: HTMLDivElement
  const mountedOpen = untrack(() => props.open)

  // False only from the mount of a closed group to its first open.
  const [styled, setStyled] = createSignal(mountedOpen)
  createEffect(() => {
    if (!props.open || styled())
      return
    // The read makes the browser compute the closed style, so the open class
    // that follows starts a transition from it.
    void getComputedStyle(el).visibility
    setStyled(true)
  })

  // The class state, and how many times it changed. Each change starts one
  // transition. A memo, so the class and the rows read one state.
  const motion = createMemo<{ open: boolean, changes: number }>((prev) => {
    const open = props.open && styled()
    return open === prev.open
      ? prev
      : { open, changes: prev.changes + 1 }
  }, { open: mountedOpen, changes: 0 })
  // How many of those changes finished their transition.
  const [finishedChanges, setFinishedChanges] = createSignal(0)
  const moving = () => finishedChanges() !== motion().changes
  createEffect(() => {
    const { changes } = motion()
    if (changes === untrack(finishedChanges))
      return
    const finish = () => setFinishedChanges(changes)
    // Under reduced motion the style has no transition, so the change is
    // already complete.
    if (prefersReducedMotion()) {
      finish()
      return
    }
    // A change that comes before this one finishes cancels this wait.
    onCleanup(afterOwnTransition(el, finish))
  })

  const settled = () => groupsAboveSettled() && !moving()
  onMount(() => props.ref({ settled }))

  return (
    <div ref={el} class={styles.childrenWrapper} classList={{ [styles.childrenWrapperExpanded]: motion().open }}>
      <div class={styles.childrenInner} role="group">
        <GroupsSettledContext.Provider value={settled}>
          <Show when={motion().open || moving()}>{props.children}</Show>
        </GroupsSettledContext.Provider>
      </div>
    </div>
  )
}

const TreeNode: Component<{
  node: TreeNodeData
  selectedPath: string
  depth: number
}> = (props) => {
  const tree = useTree()
  // The groups above this row, which move it while they open or close.
  const groupsSettled = useContext(GroupsSettledContext)
  const [loading, setLoading] = createSignal(false)
  let wrapperRef!: HTMLDivElement
  // `nodeRef` stays for the imperative scroll-into-view callers.
  let nodeRef!: HTMLDivElement
  // The same element as `nodeRef`, for the row menu's attach effect.
  const [nodeEl, setNodeEl] = createContextMenuAnchor()
  // This directory's own child group, once its listing is cached.
  let group: TreeChildGroupHandle | undefined

  const expanded = () => tree.isNodeExpanded(props.node.path)
  const isSelected = () => samePath(props.selectedPath, props.node.path, tree.flavor())
  const isRevealCued = () => tree.isActiveRevealCuePath(props.node.path)
  const allChildren = () => tree.getChildren(props.node.path) ?? []
  // A memo, not a plain closure: `<For>`, the truncation notice, the empty
  // state and the auto-expand effect all read it, and each read would
  // otherwise re-filter and re-sort the whole directory.
  //
  // `toSorted`, never `sort`: `all` is the live store array, and mutating it
  // outside setState desyncs the store from what `sameTreeEntries` compares
  // against. The sorted copy holds the SAME store objects, so `<For>` moves
  // the existing rows instead of disposing and rebuilding them.
  //
  // ACCEPTED CONSEQUENCE: under a `modified` or `size` order, a turn-end
  // refresh that changes one file's stat can move rows. Moving a connected node
  // runs its removing steps, and the removing steps of a showing popover hide
  // it — so a three-dot menu open on a row that moves closes under the pointer.
  // The default `name` order cannot trigger this, because a rename is already a
  // structural change.
  const children = createMemo(() => visibleSortedChildren(
    allChildren(),
    tree.showHiddenFiles,
    tree.isVisible(),
    tree.comparator(),
  ))
  const loaded = () => tree.getChildren(props.node.path) !== undefined
  // The registry outlives this row, so the row takes its entry with it.
  onCleanup(() => tree.registerRow(props.node.path, undefined))

  const doScroll = () => {
    const container = tree.scrollContainer
    if (!container || !wrapperRef)
      return
    const containerRect = container.getBoundingClientRect()
    const wrapperRect = wrapperRef.getBoundingClientRect()
    if (wrapperRect.bottom > containerRect.bottom) {
      // Scroll so the children are visible, but clamp so the node
      // row itself (the selected directory) stays visible at the top.
      const nodeRowHeight = nodeRef
        ? nodeRef.getBoundingClientRect().height
        : 0
      const overflow = wrapperRect.bottom - containerRect.bottom
      const maxScroll = wrapperRect.top - containerRect.top - nodeRowHeight
      container.scrollTop += Math.min(overflow, Math.max(0, maxScroll))
    }
  }

  // Set by an open that brings this directory's children into view. The scroll
  // waits until the child group stopped moving, so that `wrapperRef` has its
  // full height when `doScroll` measures it.
  const [scrollPending, setScrollPending] = createSignal(false)
  createEffect(() => {
    if (!scrollPending())
      return
    // A close before the open ended leaves no children to show.
    if (!expanded()) {
      setScrollPending(false)
      return
    }
    if (group !== undefined && !group.settled())
      return
    setScrollPending(false)
    requestAnimationFrame(doScroll)
  })
  const scrollIntoViewIfNeeded = () => setScrollPending(true)

  // Loads this node's children, and reports whether they arrived.
  //
  // The ANSWER is what stops a failure from spinning. A directory the caller
  // cannot read -- and a tree rooted at `/` puts several in front of every
  // user -- fails every time it is asked. Expanding it anyway leaves the
  // "expanded but the cache is missing" effect below permanently satisfied,
  // and that effect reads `loading()`, so each failure re-triggers it: one
  // ListDirectory per round trip, for as long as the tree is on screen.
  const doLoad = async (): Promise<boolean> => {
    if (loaded())
      return true
    if (loading())
      return false
    setLoading(true)
    try {
      // Through the tree, not straight to the RPC: the chain loader claims
      // every directory it is about to fetch, so a node revealed by the same
      // selection change AWAITS that one request instead of racing it with a
      // request of its own. Without that, revealing a path the tree already
      // has on screen costs one request per level again -- the exact cost the
      // chain exists to remove.
      await tree.ensureChildren(props.node.path)
      return loaded()
    }
    finally {
      setLoading(false)
    }
  }

  // Why this node's listing would not load, or undefined when it loaded.
  //
  // Read from the tree's store rather than held in a local signal: the reason
  // is also what the row RENDERS, and one statement of it means the "do not
  // ask again" mark and the message on screen cannot disagree. A refresh
  // clears it, which is the user's own "try again".
  const loadError = () => tree.unreadableReason(props.node.path)

  const toggle = async () => {
    if (!props.node.isDir) {
      tree.onSelect(props.node.path)
      tree.onFileOpen?.(props.node.path)
      return
    }
    const ok = await doLoad()
    // A directory that would not list does not expand: expanding it arms the
    // re-fetch effect against a request that fails every time. Collapsing is
    // always allowed, so this gates the OPEN direction alone.
    const willExpand = !expanded() && ok

    // Set expanded state before onSelect so that the scroll-on-select
    // effect sees the correct state and skips scrolling on collapse.
    tree.setNodeExpanded(props.node.path, willExpand)
    tree.onSelect(props.node.path)
    if (willExpand) {
      scrollIntoViewIfNeeded()
    }
  }

  // Auto-expand when the reveal target moves under this node. The target is
  // the user's selection when there is one and `revealPath` when there is not
  // -- see `DirectoryTreeProps.revealPath`.
  //
  // The tree-level chain effect normally caches every ancestor before these
  // nodes mount, so this takes the `loaded()` branch below and expands with no
  // round trip. It stays the fallback for a chain request that failed, and it
  // owns the deepest-node scroll, which the scroll-on-select effect further
  // down does not cover: that one returns early for a collapsed directory, and
  // the reveal target is never auto-expanded by its own node.
  createEffect(on(
    () => tree.revealTarget(),
    (target) => {
      if (!props.node.isDir)
        return
      const flavor = tree.flavor()
      if (!isDescendantPath(target, props.node.path, flavor))
        return

      if (!loaded()) {
        void doLoad().then((ok) => {
          // A listing that failed leaves the node collapsed. Expanding it
          // would arm the re-fetch effect below against a request that fails
          // every time -- see `doLoad`.
          if (!ok)
            return
          tree.setNodeExpanded(props.node.path, true)
          // Scroll into view for the deepest auto-expanded node.
          // Only scroll if this is the closest ancestor (children will handle deeper).
          const hasMatchingChild = children().some(
            c => c.isDir && (isDescendantPath(target, c.path, flavor) || samePath(target, c.path, flavor)),
          )
          if (!hasMatchingChild) {
            scrollIntoViewIfNeeded()
          }
        })
      }
      else if (!expanded()) {
        tree.setNodeExpanded(props.node.path, true)
      }
    },
  ))

  // Re-fetch when expanded but cache is missing (e.g. after IndexedDB
  // restore in a fresh tab or after a restart). Never after a failure: this effect reads `loading()`, so a
  // directory that cannot be read would re-arm it on every rejection.
  createEffect(() => {
    if (props.node.isDir && expanded() && !loaded() && !loading() && !loadError()) {
      void doLoad()
    }
  })

  // Silently re-fetch when refreshVersion bumps (keeps old data visible).
  createEffect(on(
    () => tree.refreshVersion(),
    (_, prev) => {
      if (prev === undefined)
        return
      if (!props.node.isDir || !expanded())
        return
      // Through the tree, not straight to the RPC, so the refresh carries the
      // worker guard: an answer that lands after the tree moved to another
      // worker must not write the previous worker's listing into it.
      //
      // `refetchChildren`, never `ensureChildren`: a pending claim's answer is
      // the one the user just called stale, so the de-duplicating form would
      // swallow the refresh entirely.
      void tree.refetchChildren(props.node.path)
    },
  ))

  // Scroll into view when this node becomes the selected one without the user
  // clicking it: Locate active file, a selection restored on tab switch, or a
  // path typed into the dialog picker's PathInput, whose onSubmit feeds the
  // same selectedPath.
  // Skip for directories that are collapsed — collapsing should not scroll.
  createEffect(() => {
    if (samePath(props.selectedPath, props.node.path, tree.flavor()) && nodeRef) {
      if (props.node.isDir && !expanded())
        return
      // A group above this row that still opens clips the rows it holds, and
      // clipped rows add no scrollable height. A scroll now would stop short
      // of the row, so it waits until those groups stopped moving.
      if (!groupsSettled())
        return
      const container = tree.scrollContainer
      if (!container)
        return
      requestAnimationFrame(() => scrollRowIntoView(container, nodeRef))
    }
  })

  // Consume a pending directory reveal once this row is mounted and every
  // ancestor child group above it has finished opening.
  createEffect(() => {
    if (!tree.isPendingRevealCuePath(props.node.path))
      return
    if (!groupsSettled() || !nodeRef?.isConnected)
      return
    tree.consumeRevealCue(props.node.path, nodeRef)
  })

  const indent = () => indentAt(props.depth)
  const gitIcon = createMemo<GitIconInfo>(() => {
    if (!tree.showGitStatus)
      return NO_GIT_ICON
    const store = tree.gitStatusStore()
    if (props.node.isDir) {
      return store.hasChanges(props.node.path)
        ? { class: styles.iconDirChanged, testId: undefined }
        : NO_GIT_ICON
    }
    const entry = store.getFileStatus(props.node.path)
    return entry
      ? getGitFileIconClass(entry)
      : NO_GIT_ICON
  })
  const diffStats = createMemo<DiffStats | null>(() => {
    if (!tree.showGitStatus)
      return null
    return tree.gitStatusStore().getNodeDiffStats(props.node.path, props.node.isDir)
  })
  const viewed = createMemo(() => !props.node.isDir && tree.isViewed(props.node.path))

  return (
    <div ref={wrapperRef}>
      <div
        ref={(el) => {
          nodeRef = el
          setNodeEl(el)
          tree.registerRow(props.node.path, el)
        }}
        class={styles.node}
        classList={{
          [styles.nodeSelected]: isSelected(),
          [styles.nodeRevealCue]: isRevealCued(),
        }}
        // The row's own statement of selection, so shared row-action rules
        // (~/components/tree/sidebarActions.css.ts) key on ONE marker for every
        // row type instead of each type's style class.
        data-active={isSelected()
          ? 'true'
          : 'false'}
        data-reveal-cue={isRevealCued()
          ? 'true'
          : undefined}
        style={{
          'padding-left': indent(),
        }}
        data-testid="tree-row"
        role="treeitem"
        // Omitted for a file. `aria-expanded` on a row that can never open
        // announces it as a directory that happens to be closed.
        aria-expanded={props.node.isDir
          ? expanded()
          : undefined}
        aria-selected={isSelected()}
        // The root row is level 1, so a depth-0 child is level 2.
        aria-level={props.depth + 2}
        tabIndex={tree.tabStopPath() === props.node.path
          ? 0
          : -1}
        draggable={true}
        onDragStart={(e) => {
          const uriPath = props.node.path.replace(/\\/g, '/')
          const md = formatMentionMarkdown(
            props.node.isDir ? 'dir' : 'file',
            uriPath,
            props.node.displayName,
            {
              ...(tree.workerId ? { worker: tree.workerId } : {}),
              ...(tree.rootPath ? { dir: tree.rootPath.replace(/\\/g, '/') } : {}),
            },
          )
          e.dataTransfer?.setData(MENTION_DRAG_MIME, md)
          e.dataTransfer?.setData('text/plain', md)
        }}
        onFocus={() => tree.noteRowFocus(props.node.path)}
        onClick={toggle}
      >
        <Show
          when={props.node.isDir}
          fallback={<span class={styles.chevronPlaceholder} />}
        >
          <Icon
            icon={ChevronRight}
            size="md"
            class={`${styles.chevron}${expanded()
              ? ` ${styles.chevronExpanded}`
              : ''}`}
          />
        </Show>
        <Show
          when={props.node.isDir}
          fallback={(
            <Show
              when={!viewed()}
              fallback={<ViewedIcon />}
            >
              <Icon icon={File} size="sm" class={gitIcon().class || styles.fileIcon} data-testid={gitIcon().testId} />
            </Show>
          )}
        >
          <Show
            when={expanded()}
            fallback={<Icon icon={FolderClosed} size="sm" class={gitIcon().class || styles.folderIcon} data-testid={gitIcon().testId} />}
          >
            <Icon icon={FolderOpen} size="sm" class={gitIcon().class || styles.folderIcon} data-testid={gitIcon().testId} />
          </Show>
        </Show>
        <RowLabelWithStats
          // The row's own text is not the name: the three-dot menu renders
          // inside the row, and its items stay mounted after the menu first
          // opens, so they become part of the row's textContent. Anything
          // matching on the name needs this hook.
          label={(
            <span data-testid="tree-row-name" class={props.node.hidden || viewed() ? styles.nodeNameMuted : styles.nodeName}>
              <HighlightedFileText text={props.node.displayName} query={tree.highlightQuery()} />
            </span>
          )}
          tooltipLabel={props.node.displayName}
          stats={viewed() ? undefined : diffStats()}
        />
        <Show when={viewed()}>
          <ViewedBadge />
        </Show>
        <div class={sidebarActionsSticky}>
          <TreeContextMenu
            contextMenuFor={nodeEl}
            path={props.node.path}
            isDir={props.node.isDir}
            size={props.node.size}
            modTime={props.node.modTime}
          />
        </div>
      </div>
      <Show when={loading()}>
        <div class={styles.loadingInline} style={{ 'padding-left': indentAt(props.depth + 1) }}>
          Loading…
        </div>
      </Show>
      {/*
        Beside the loading row, NOT inside the children block below: a listing
        that failed leaves the node collapsed, so a reason rendered among the
        children it does not have would never be seen. This is the one surface
        for a per-node failure -- the tree's own error slot belongs to the
        first load, when nothing is on screen at all.
      */}
      <Show when={!loading() && loadError()}>
        {reason => (
          <div
            class={`${styles.emptyInline} ${warningText}`}
            style={{ 'padding-left': indentAt(props.depth + 1) }}
            data-testid="tree-node-error"
          >
            {reason()}
          </div>
        )}
      </Show>
      <Show when={loaded()}>
        <TreeChildGroup
          open={expanded() && !loading()}
          ref={(handle) => {
            group = handle
          }}
        >
          <For each={children()}>
            {child => (
              <TreeNode
                node={child}
                selectedPath={props.selectedPath}
                depth={props.depth + 1}
              />
            )}
          </For>
          <Show when={children().length === 0}>
            <div class={styles.emptyInline} style={{ 'padding-left': indentAt(props.depth + 1) }}>
              Empty
            </div>
          </Show>
          <Show when={tree.isTruncated(props.node.path) && !tree.isVisible()}>
            <div class={styles.emptyInline} style={{ 'padding-left': indentAt(props.depth + 1) }}>
              {tree.truncationNotice(props.node.path, children().length)}
            </div>
          </Show>
        </TreeChildGroup>
      </Show>
    </div>
  )
}

/**
 * Where the tree state in the store came from: the stored key, and the account
 * whose namespace holds it. A write of that state goes there, or nowhere.
 */
interface StateOrigin {
  cacheKey: string
  expandedKey: SyncLocalKey
  account: string | null
  accountEpoch: number
}

export const DirectoryTree: Component<DirectoryTreeProps> = (props) => {
  let treeRef!: HTMLDivElement
  // The root row element, for its right-click / long-press menu and reveal consumption.
  const [rootNodeEl, setRootNodeEl] = createSignal<HTMLElement | undefined>(undefined)

  // When the tree container shrinks (e.g. WorktreeOptions appearing below),
  // re-scroll the selected node into view if it was pushed out.
  onMount(() => {
    const observer = createRafResizeObserver(() => {
      if (!treeRef)
        return
      const selected = treeRef.querySelector(`.${styles.nodeSelected}`) as HTMLElement | null
      if (!selected)
        return
      scrollRowIntoView(treeRef, selected)
    })
    observer?.observe(treeRef)
    const disposeScrollbarWidth = observeScrollbarWidth(treeRef)
    onCleanup(() => {
      disposeScrollbarWidth()
      observer?.disconnect()
    })
  })

  // -------------------------------------------------------------------------
  // Centralized tree state: expanded paths + children cache
  // -------------------------------------------------------------------------
  const [state, setState] = createStore<PersistedTreeState & {
    /**
     * Why a directory would not list, by path.
     *
     * Deliberately NOT in the persisted payload. It describes the last
     * ATTEMPT, not the cached contents, and a reason restored from a previous
     * session would sit on a row that lists perfectly well now. It is also the
     * "do not ask again" mark: the re-fetch effect skips a path that has one,
     * so a directory the caller cannot read is asked about once per Refresh
     * rather than once per round trip.
     */
    unreadableDirs: Record<string, string>
  }>({
    expandedPaths: {},
    childrenCache: {},
    truncatedDirs: {},
    unreadableDirs: {},
  })

  const [refreshVersion, setRefreshVersion] = createSignal(0)
  const triggerRefresh = () => setRefreshVersion(v => v + 1)

  interface DirectoryTreeTarget {
    accountEpoch: number
    account: StorageAccount | null
    workerId: string
    rootPath: string
    homeDir: string | undefined
    flavor: PathFlavor | undefined
    showFiles: boolean
    selectedPath: string
    revealTarget: string
    enabled: boolean
  }

  let accountEpoch = 0
  const sameTarget = (a: DirectoryTreeTarget, b: DirectoryTreeTarget) =>
    a.accountEpoch === b.accountEpoch
    && a.account === b.account
    && a.workerId === b.workerId
    && a.rootPath === b.rootPath
    && a.homeDir === b.homeDir
    && a.flavor === b.flavor
    && a.showFiles === b.showFiles
    && a.selectedPath === b.selectedPath
    && a.revealTarget === b.revealTarget
    && a.enabled === b.enabled

  const readLiveTarget = (): DirectoryTreeTarget => ({
    accountEpoch,
    account: storageAccountId(),
    workerId: props.workerId,
    rootPath: props.rootPath,
    homeDir: props.homeDir,
    flavor: props.flavor,
    showFiles: props.showFiles ?? false,
    selectedPath: props.selectedPath,
    revealTarget: props.selectedPath || props.revealPath || '',
    enabled: props.enabled !== false,
  })

  // Defer target switches onto a post-paint frame so switching tabs paints
  // first while keeping account, storageKey, origin, cache restore, listings,
  // and the rendered root completely atomic. Initialized synchronously on mount
  // and snapped synchronously on account changes (including same-account newSession).
  const [committedTarget, setCommittedTarget] = createSignal<DirectoryTreeTarget>(readLiveTarget(), {
    equals: sameTarget,
  })
  let cancelTargetFrame: (() => void) | undefined
  const clearTargetFrame = () => {
    cancelTargetFrame?.()
    cancelTargetFrame = undefined
  }
  const commitTargetNow = (next: DirectoryTreeTarget) => {
    clearTargetFrame()
    setCommittedTarget(next)
  }
  onCleanup(clearTargetFrame)
  onCleanup(onStorageAccountChange(() => {
    accountEpoch++
    commitTargetNow(untrack(readLiveTarget))
  }))
  createComputed(on(
    () => [
      props.workerId,
      props.rootPath,
      props.homeDir,
      props.flavor,
      props.showFiles ?? false,
      props.selectedPath,
      props.revealPath || '',
      props.enabled !== false,
    ] as const,
    ([workerId, rootPath, homeDir, flavor, showFiles, selectedPath, revealPath, enabled]) => {
      const current = untrack(committedTarget)
      const currentAccount = storageAccountId()
      const next: DirectoryTreeTarget = {
        accountEpoch,
        account: currentAccount,
        workerId,
        rootPath,
        homeDir,
        flavor,
        showFiles,
        selectedPath,
        revealTarget: selectedPath || revealPath,
        enabled,
      }
      if (sameTarget(current, next)) {
        clearTargetFrame()
        return
      }
      // Same root/worker/account with no pending root switch: commit synchronously
      // so selection, reveal, showFiles, or enabled updates inside the current tree
      // need no extra frame.
      if (
        !cancelTargetFrame
        && current.accountEpoch === next.accountEpoch
        && current.account === currentAccount
        && current.workerId === workerId
        && current.rootPath === rootPath
      ) {
        commitTargetNow(next)
        return
      }
      clearTargetFrame()
      let fired = false
      const cancel = scheduleDeferredFrame(() => {
        fired = true
        cancelTargetFrame = undefined
        setCommittedTarget({
          ...next,
          accountEpoch,
          account: storageAccountId(),
        })
      })
      if (!fired)
        cancelTargetFrame = cancel
    },
    { defer: true },
  ))

  const committedAccountEpoch = createMemo(() => committedTarget().accountEpoch)
  const account = createMemo(() => committedTarget().account)
  const committedWorkerId = createMemo(() => committedTarget().workerId)
  const rootPath = createMemo(() => committedTarget().rootPath)
  const committedHomeDir = createMemo(() => committedTarget().homeDir)
  const committedFlavor = createMemo(() => committedTarget().flavor)
  const committedShowFiles = createMemo(() => committedTarget().showFiles)
  const committedSelectedPath = createMemo(() => committedTarget().selectedPath)
  const revealTarget = createMemo(() => committedTarget().revealTarget)
  const committedEnabled = createMemo(() => committedTarget().enabled)
  // Plain accessor (not a hoisted memo) so `revealScopeKey` subscribes to
  // `rootPath` before `revealTrigger` reads this predicate.
  const isTargetSwitchPending = () =>
    props.workerId !== committedWorkerId() || props.rootPath !== rootPath()

  // The workerId is part of both keys because two workers routinely share a
  // root path -- every POSIX worker roots the picker at `/`. Without it the
  // restore below hydrates worker A's expansion or listing for worker B, and
  // the load effect then skips its fetch because the cache is populated, so
  // the picker shows the wrong machine's directories with no way to tell.
  const treeKeySuffix = () => `${committedWorkerId()}:${rootPath()}:${committedShowFiles() ? 'files' : 'dirs'}`
  const storageKey = () => `${PREFIX_DIRECTORY_TREE}${treeKeySuffix()}`
  const expandedStorageKey = (): SyncLocalKey => `${PREFIX_DIRECTORY_TREE_EXPANDED}${treeKeySuffix()}`

  const workerFlavor = createMemo<PathFlavor>(() =>
    committedFlavor() ?? detectFlavor(committedHomeDir() || rootPath() || ''))

  // -------------------------------------------------------------------------
  // Persistence: at idle time, from the unwrapped state
  //
  // An effect that ran `JSON.stringify` over the store proxies read every
  // entry of every cached listing, subscribed to each one, and ran on every
  // write: about 84 ms per expand or collapse with 60 listings of 256 entries.
  // The same data unwrapped stringifies in 2.4 ms. So the effect below tracks
  // only signals that change when the persisted state does, and an idle
  // callback writes the state once for any number of changes.
  // -------------------------------------------------------------------------

  // A listing write bumps this. The persist effect tracks it in place of each
  // entry of each listing.
  const [listingsRevision, setListingsRevision] = createSignal(0)

  // Set by the restore effect, which runs before the persist effect, so it is
  // set before any write. The persist effect reads this and never
  // `storageKey()`: the key changes before the restore runs, and until then
  // the store holds the state of the previous key.
  let origin!: StateOrigin
  // The idle write that waits, and where its state came from.
  let pendingWrite: {
    origin: StateOrigin
    handle: number
    revealPath: string
    flavor: PathFlavor
  } | undefined

  const persistExpandedPaths = (to: StateOrigin, rootPath: string) => untrack(() => {
    if (!to.account || storageAccountId() !== to.account || accountEpoch !== to.accountEpoch)
      return
    // The chevron-less root row is always open on restore, so persist only
    // non-root expanded directories and delete the key when all subdirectories
    // are collapsed. Untouched trees write zero rows to sync IndexedDB.
    const expanded = serializeExpandedPaths(unwrap(state.expandedPaths), rootPath)
    if (expanded.length === 0) {
      if (localStorageHas(to.expandedKey))
        localStorageRemove(to.expandedKey)
      return
    }
    localStorageSetIfChanged(
      to.expandedKey,
      expanded,
      undefined,
      (existing, incoming) => Array.isArray(existing) && Array.isArray(incoming) && shallowEqualArrays(existing, incoming),
    )
  })

  // Untracked as a whole. The cleanup of the restore effect calls this, and a
  // cleanup runs inside whichever computation disposes its owner, so a read
  // here would subscribe that computation.
  const writeState = (to: StateOrigin, revealPath: string, flavor: PathFlavor) => untrack(() => {
    // The namespace moved to another account or session after the restore. A
    // write now would store the previous session's tree under the new one.
    if (!to.account || storageAccountId() !== to.account || accountEpoch !== to.accountEpoch)
      return
    // `unwrap` for the stringify speed that the comment above this section
    // measures. Only the ephemeral sessionStorage listing cache is written
    // here; durable expansion state persists directly on expand/collapse.
    const raw = unwrap(state)
    sessionStorageSet(to.cacheKey, serializeCache(raw, revealPath, flavor))
  })

  /** Write a waiting state now, where it came from. */
  const flushPendingWrite = () => {
    if (pendingWrite === undefined)
      return
    const { origin: to, handle, revealPath, flavor } = pendingWrite
    pendingWrite = undefined
    cancelIdle(handle)
    writeState(to, revealPath, flavor)
  }
  // A reload or a tab close runs no Solid cleanup, so flush the waiting
  // session cache ahead of the shared IndexedDB unload commit.
  onCleanup(onBeforeStorageFlush(flushPendingWrite))

  // Sync durable expansion state when a peer tab updates or clears this key.
  onCleanup(onStorageChanged((storedKeys) => {
    if (!origin?.account || storageAccountId() !== origin.account)
      return
    const expected = storedKeyFor(origin.expandedKey)
    if (expected === null || (storedKeys !== null && !storedKeys.has(expected)))
      return
    let restored: Record<string, boolean> | null = null
    try {
      restored = deserializeExpandedPaths(localStorageGet<unknown>(origin.expandedKey))
    }
    catch { /* ignore corrupt data */ }
    const currentRoot = untrack(rootPath)
    setState('expandedPaths', reconcile(
      restored
        ? { ...restored, [currentRoot]: true }
        : { [currentRoot]: true },
    ))
  }))

  // Restore the state of the current key and account.
  // `createComputed` runs before render effects and `createEffect`, so the
  // restored cache and `origin` are always in place before the JSX renders
  // and before `createDirectoryListings` checks whether the root is cached.
  // A sibling `createEffect` cannot guarantee that ordering because Solid's
  // swap-with-last observer cleanup reorders sibling effects across re-runs.
  createComputed(() => {
    const restoredOrigin: StateOrigin = {
      cacheKey: storageKey(),
      expandedKey: expandedStorageKey(),
      account: account(),
      accountEpoch: committedAccountEpoch(),
    }
    // The state restored here leaves the store when the key or the account
    // changes, or when the tree unmounts. Write its waiting change first,
    // where it came from.
    onCleanup(flushPendingWrite)
    origin = restoredOrigin
    let expandedPaths: Record<string, boolean> | null = null
    let childrenCache: Record<string, TreeNodeData[]> = {}
    let truncatedDirs: Record<string, number> = {}
    try {
      expandedPaths = deserializeExpandedPaths(localStorageGet<unknown>(restoredOrigin.expandedKey))
    }
    catch { /* ignore corrupt data or absent account */ }
    try {
      const storedCache = sessionStorageGet<DirectoryTreeCacheJSON>(restoredOrigin.cacheKey)
      const restoredCache = deserializeCache(storedCache)
      if (restoredCache) {
        childrenCache = restoredCache.childrenCache
        truncatedDirs = restoredCache.truncatedDirs
      }
    }
    catch { /* ignore corrupt data or absent account */ }
    const currentRoot = rootPath()
    batch(() => {
      setState('expandedPaths', reconcile(
        // The root row has no chevron and is always open, so keep it in
        // `expandedPaths` even if a restored payload omitted it.
        expandedPaths
          ? { ...expandedPaths, [currentRoot]: true }
          : { [currentRoot]: true },
      ))
      setState({
        childrenCache,
        truncatedDirs,
        unreadableDirs: {},
      })
    })
  })

  // Persist the session listing cache after a change of what the payload holds:
  // - A restore replaces the three maps, which the property reads track.
  // - An expand or a collapse adds or removes a key of `expandedPaths`, which
  //   `Object.keys` tracks.
  // - A listing write bumps `listingsRevision`.
  // - The reveal target and the flavor choose the one listing that the payload
  //   keeps beside those of the expanded directories.
  createEffect(() => {
    void Object.keys(state.expandedPaths)
    void state.childrenCache
    void state.truncatedDirs
    listingsRevision()
    const revealPath = revealTarget()
    const flavor = workerFlavor()
    // A key change can invalidate these inputs before the restore effect runs.
    // Keep the outgoing write's inputs until that effect flushes its own state.
    if (
      untrack(storageKey) !== origin.cacheKey
      || untrack(account) !== origin.account
      || untrack(committedAccountEpoch) !== origin.accountEpoch
    ) {
      return
    }
    // Cleanup must not evaluate caller getters: a selected-path getter can
    // reenter the computation that is disposing this tree. Capture inputs here.
    if (pendingWrite !== undefined) {
      pendingWrite.revealPath = revealPath
      pendingWrite.flavor = flavor
      return
    }
    pendingWrite = {
      origin,
      revealPath,
      flavor,
      handle: requestIdle(flushPendingWrite, { timeout: PERSIST_IDLE_TIMEOUT_MS }),
    }
  })

  const [collapsedAutoPaths, setCollapsedAutoPaths] = createSignal<ReadonlySet<string>>(new Set())
  createEffect(on(() => props.autoExpandPaths, () => {
    setCollapsedAutoPaths(new Set<string>())
  }))

  const isNodeExpanded = (path: string) =>
    !!state.expandedPaths[path]
    || (Boolean(props.autoExpandPaths?.has(path)) && !collapsedAutoPaths().has(path))

  const setNodeExpanded = (path: string, expanded: boolean) => {
    if (isNodeExpanded(path) === expanded)
      return
    const isAuto = Boolean(props.autoExpandPaths?.has(path))
    if (isAuto) {
      setCollapsedAutoPaths((prev) => {
        const next = new Set(prev)
        if (expanded)
          next.delete(path)
        else
          next.add(path)
        return next
      })
    }
    if (!!state.expandedPaths[path] !== expanded) {
      setState(produce((s) => {
        if (expanded) {
          s.expandedPaths[path] = true
        }
        else {
          delete s.expandedPaths[path]
        }
      }))
      persistExpandedPaths(origin, rootPath())
    }
  }

  // Expose imperative handle via ref callback.
  let cancelReveal: (() => void) | undefined
  let focusFirstRowImpl = () => {}
  createEffect(() => {
    props.ref?.({
      collapseAll: () => {
        cancelReveal?.()
        let changed = false
        const rp = rootPath()
        setState(produce((s) => {
          for (const key of Object.keys(s.expandedPaths)) {
            if (key !== rp) {
              delete s.expandedPaths[key]
              changed = true
            }
          }
        }))
        if (props.autoExpandPaths && props.autoExpandPaths.size > 0) {
          const next = new Set<string>()
          for (const key of props.autoExpandPaths) {
            if (key !== rp)
              next.add(key)
          }
          setCollapsedAutoPaths(next)
        }
        if (changed)
          persistExpandedPaths(origin, rootPath())
      },
      refresh: triggerRefresh,
      // An empty path names no node. Writing one would persist a key that
      // matches nothing and that no chevron can ever collapse again.
      expandPath: (path: string) => {
        if (path)
          setNodeExpanded(path, true)
      },
      focusFirstRow: () => focusFirstRowImpl(),
    })
  })

  const getChildren = (path: string): TreeNodeData[] | undefined => state.childrenCache[path]
  // PRESENCE means truncated, not truthiness: the stored value is a count, and
  // a worker that does not report one stores 0. Testing the number would make
  // the notice vanish for exactly that case.
  /** Why this directory would not list, or undefined when it listed. */
  const unreadableReason = (path: string): string | undefined => state.unreadableDirs[path]
  const setUnreadable = (path: string, reason: string | undefined) => {
    if (state.unreadableDirs[path] === reason)
      return
    setState('unreadableDirs', produce((u: Record<string, string>) => {
      if (reason === undefined)
        delete u[path]
      else
        u[path] = reason
    }))
  }

  const isTruncated = (path: string): boolean => state.truncatedDirs[path] !== undefined
  /** How many entries the worker saw before it cut; 0 when it did not say. */
  const truncatedTotal = (path: string): number => state.truncatedDirs[path] ?? 0
  // Every turn-end fans out into one listing request per expanded TreeNode.
  // Most subtrees haven't changed between turns, so skip the setState when
  // data and truncation match the cache — otherwise Solid would invalidate
  // children(), per-node gitIcon/diffStats, prefixIndex (walks every file ×
  // every ancestor), and downstream JSX for a subtree whose contents are
  // already on screen. Load-bearing; keep.
  const setChildrenInStore = (path: string, data: TreeNodeData[], truncated: boolean, totalEntries: number) => {
    const existing = state.childrenCache[path]
    // Compares the stored value INCLUDING its absence, so both "was it cut"
    // and "how much is missing" are covered: an unchanged listing whose total
    // moved (files added past the cut) still refreshes the notice.
    // A listing that arrived clears the reason: whatever stopped it before,
    // it does not stop it now.
    setUnreadable(path, undefined)
    const truncationUnchanged = state.truncatedDirs[path] === (truncated ? totalEntries : undefined)
    if (truncationUnchanged && existing && sameTreeEntries(existing, data))
      return
    batch(() => {
      // Keyed reconcile, NOT a wholesale array replace. `<For>` maps by object
      // REFERENCE, so handing it a fresh array of fresh objects disposes and
      // re-creates EVERY row in the directory when a single entry changed --
      // and the three-dot menu lives INSIDE the row, so an open menu (and the
      // trigger being clicked) is torn out of the DOM under the pointer. One
      // file written by an agent during a turn was enough to do that to every
      // sibling at turn end. Reconciling by `path` mutates the survivors in
      // place, so only genuinely added/removed entries move.
      setState('childrenCache', path, reconcile(data, { key: 'path' }))
      setState('truncatedDirs', produce((t: Record<string, number>) => {
        if (truncated)
          t[path] = totalEntries
        else
          delete t[path]
      }))
      setListingsRevision(v => v + 1)
    })
  }

  /**
   * Write a whole root-to-target chain in ONE reactive pass.
   *
   * Per listing it does exactly what `setChildrenInStore` does, by calling it:
   * the same unchanged-content fast path, the same keyed reconcile, the same
   * truncation bookkeeping. The difference is the single `batch`. Separate
   * calls would invalidate `children()`, every node's git decorations and the
   * whole `<For>` once per level, and the passes in between would render a
   * tree whose ancestors are loaded and whose descendants are not.
   */
  const setListingsInStore = (listings: readonly DirectoryListingData[]) => {
    batch(() => {
      for (const listing of listings)
        setChildrenInStore(listing.path, listing.entries, listing.truncated, listing.totalEntries)
    })
  }

  // Everything about WHEN to ask the worker, and for what, lives in the
  // loader. This component owns the store it writes into, and the rows.
  const listings = createDirectoryListings({
    workerId: committedWorkerId,
    rootPath,
    showFiles: committedShowFiles,
    flavor: () => workerFlavor(),
    enabled: committedEnabled,
    // The key of the cache the loader speaks for: the stored key, the account
    // whose namespace holds it, and the account session epoch. When it changes
    // the store is replaced wholesale, so every claim and the chain guard go
    // with it -- see `DirectoryListingsOptions.cacheKey`.
    cacheKey: () => JSON.stringify([
      committedAccountEpoch(),
      account(),
      storageKey(),
    ]),
    revealTarget,
    getChildren,
    setChildren: setChildrenInStore,
    setListings: setListingsInStore,
    setUnreadable,
  })
  const { ensureChildren, refetchChildren, loading, error } = listings

  const rootDisplayName = () => {
    const rp = rootPath()
    const flavor = workerFlavor()
    // A FILESYSTEM ROOT has no basename worth showing: `basename('/')` is ''
    // and `basename('C:\\')` is 'C:' -- the drive without the separator that
    // makes it a root, and not what a drive selector beside it reads. Label
    // the root with itself.
    //
    // `isFilesystemRoot`, not a comparison against `filesystemRoot`'s output:
    // a root arrives spelled several ways (`C:/` as well as `C:\`), and only
    // one of them equals that output.
    if (isFilesystemRoot(rp, flavor))
      return rp
    return basename(rp, flavor) || rp
  }

  // Root children derived from the centralized cache, filtered and sorted the
  // same way every other directory is -- see visibleSortedChildren.
  const showHidden = () => props.showHiddenFiles ?? true
  const sortOrder = () => props.sortOrder ?? DEFAULT_FILE_SORT_ORDER
  const comparator = createMemo(() => makeFileComparator(sortOrder(), TREE_SORT_FIELDS))
  // Bound to the current sort here, so the root row and every TreeNode assemble
  // the notice one way instead of two. The context then carries the derived
  // value alone, not the raw sort key the comparator was already built from.
  const truncationNotice = (path: string, shown: number) =>
    formatTruncationNotice(shown, truncatedTotal(path), sortOrder().key)
  const rootChildren = createMemo(() => {
    const all = getChildren(rootPath())
    if (!all)
      return undefined
    return visibleSortedChildren(all, showHidden(), props.isVisible, comparator())
  })

  // -------------------------------------------------------------------------
  // Keyboard navigation — the WAI-ARIA tree pattern
  // -------------------------------------------------------------------------

  /**
   * Every row the user can see, in the order the tree renders them.
   *
   * NOT the DOM order. A closed directory keeps its rows mounted while its
   * close animates, and hides them with `visibility: hidden`, so a walk of the
   * DOM would step into rows that are not on screen. This walk stops at a
   * directory the store calls closed, and it filters and sorts each level
   * exactly as the render does, so the two orders cannot drift.
   */
  const visibleRows = createMemo<VisibleRow[]>(() => {
    const rp = rootPath()
    const rows: VisibleRow[] = [
      { path: rp, isDir: true, parent: undefined },
    ]
    const walk = (parent: string) => {
      const all = getChildren(parent)
      if (!all)
        return
      // Read here rather than once above `walk`. This memo calls `walk` and
      // nothing else does, so each read tracks exactly as a hoisted one did,
      // and no inner function holds a value that a later run leaves stale.
      for (const child of visibleSortedChildren(all, showHidden(), props.isVisible, comparator())) {
        rows.push({ path: child.path, isDir: child.isDir, parent })
        if (child.isDir && isNodeExpanded(child.path))
          walk(child.path)
      }
    }
    // Unconditional, because the root row renders its children whatever the
    // store holds for it. It is open by definition.
    walk(rp)
    return rows
  })

  const rowEls = new Map<string, HTMLElement>()
  const registerRow = (path: string, el: HTMLElement | undefined) => {
    if (el)
      rowEls.set(path, el)
    else
      rowEls.delete(path)
  }

  const [focusedPath, setFocusedPath] = createSignal('')
  const tabStopPath = createMemo(() => {
    const flavor = workerFlavor()
    const rows = visibleRows()
    const matchVisible = (path: string) => (path
      ? rows.find(r => samePath(r.path, path, flavor))?.path
      : undefined)
    return matchVisible(focusedPath()) ?? matchVisible(committedSelectedPath()) ?? rootPath()
  })

  const focusRow = (path: string) => {
    setFocusedPath(path)
    // `isConnected` covers a row replaced between the walk and this call.
    // Focus on a detached element does nothing at all, and says nothing.
    const el = rowEls.get(path)
    if (el?.isConnected)
      el.focus()
  }

  focusFirstRowImpl = () => {
    const rows = untrack(visibleRows)
    const first = rows[1] ?? rows[0]
    if (first)
      focusRow(first.path)
  }

  // -------------------------------------------------------------------------
  // Directory reveal: expand, scroll into view, focus, and pulse visual cue
  // -------------------------------------------------------------------------
  const reveal = createDirectoryReveal({
    workerId: committedWorkerId,
    rootPath,
    flavor: workerFlavor,
    enabled: () => committedEnabled() && !isTargetSwitchPending(),
    request: () => props.directoryReveal,
    selectedPath: committedSelectedPath,
    showHidden,
    isVisible: () => props.isVisible,
    cueDurationMs: styles.REVEAL_CUE_DURATION_MS,
    getScrollContainer: () => treeRef,
    getChildren,
    unreadableReason,
    ensureChildren,
    isNodeExpanded,
    setNodeExpanded,
    onSelect: path => props.onSelect(path),
    setFocusedPath,
    onHandled: nonce => props.onDirectoryRevealHandled?.(nonce),
    onRevealHiddenRequired: () => props.onRevealHiddenRequired,
    onClearFilterRequired: () => props.onClearFilterRequired,
  })
  cancelReveal = reveal.cancel

  // The root row has no chevron and cannot close, so it reports open whatever
  // the store says about it.
  const rowIsOpen = (row: VisibleRow) => row.path === rootPath() || isNodeExpanded(row.path)

  const onTreeKeyDown = (e: KeyboardEvent) => {
    const rows = visibleRows()
    const index = rows.findIndex(r => r.path === tabStopPath())
    if (index < 0)
      return
    const row = rows[index]
    if (row === undefined)
      return
    switch (e.key) {
      case 'ArrowDown': {
        const next = rows[index + 1]
        if (next !== undefined) {
          e.preventDefault()
          focusRow(next.path)
        }
        break
      }
      case 'ArrowUp': {
        const prev = rows[index - 1]
        if (prev !== undefined) {
          e.preventDefault()
          focusRow(prev.path)
        }
        break
      }
      case 'ArrowRight': {
        if (!row.isDir)
          break
        e.preventDefault()
        if (!rowIsOpen(row)) {
          setNodeExpanded(row.path, true)
          break
        }
        // Open already, so the key means "go inside". The first child is the
        // next row by construction: the walk emits it immediately after.
        const first = rows[index + 1]
        if (first?.parent === row.path)
          focusRow(first.path)
        break
      }
      case 'ArrowLeft':
        e.preventDefault()
        if (row.isDir && rowIsOpen(row) && row.path !== rootPath()) {
          setNodeExpanded(row.path, false)
          break
        }
        if (row.parent)
          focusRow(row.parent)
        break
      case 'Home': {
        e.preventDefault()
        const first = rows[0]
        if (first !== undefined)
          focusRow(first.path)
        break
      }
      case 'End': {
        e.preventDefault()
        const last = rows[rows.length - 1]
        if (last !== undefined)
          focusRow(last.path)
        break
      }
      case 'Enter':
      case ' ': {
        e.preventDefault()
        // The row's OWN click handler, never a copy of it. A click selects and
        // toggles together, and the two input methods must not drift apart.
        const el = rowEls.get(row.path)
        if (el?.isConnected)
          el.click()
        break
      }
    }
  }

  // The root row's element, registered under the CURRENT root. `rootPath` can
  // change under a mounted tree, and a ref callback fires once per element.
  // The `static` prefix marks the snapshot as deliberate, for the lint rule and
  // for the reader: the cleanup must unregister the root this run REGISTERED,
  // not whichever root is current when it fires. Reading `rootPath()` in the
  // cleanup would delete the new root's entry and leave the old one behind.
  createEffect(() => {
    const el = rootNodeEl()
    const staticRoot = rootPath()
    if (!el || !el.isConnected)
      return
    registerRow(staticRoot, el)
    onCleanup(() => registerRow(staticRoot, undefined))
  })

  // Consume a root-level reveal cue only once the root element is mounted,
  // connected, enabled, and finished loading.
  createEffect(() => {
    const pending = reveal.pendingCue()
    if (!pending || pending.path !== rootPath())
      return
    if (error()) {
      reveal.settlePending(pending.nonce)
      return
    }
    if (loading() || !committedEnabled())
      return
    const el = rootNodeEl()
    if (!el || !el.isConnected)
      return
    reveal.consumeCue(rootPath(), el)
  })

  /**
   * The root row's own modification time, for its three-dot menu.
   *
   * Every other row reads its stat out of its parent's cached listing, but the
   * root has no parent in this tree, so it takes one StatFile of its own. That
   * is one call per root — not per row — and without it the root would be the
   * one directory whose menu showed nothing.
   */
  const [rootModTime, setRootModTime] = createSignal('')
  // Generation guard for the stat below. Two refreshes of the SAME root both
  // satisfy the worker/root match, so without it a slow first response can land
  // after a fast second one and pin the older time on the menu until the next
  // refresh. Same idiom as `loadVersion` on the root listing.
  let statVersion = 0
  createEffect(on(
    // `enabled` is a dependency, not just a guard: a worktree-creating agent
    // starts disabled and flips true once its directory exists, and the stat
    // has to run then rather than wait for a manual refresh.
    () => [
      committedWorkerId(),
      rootPath(),
      refreshVersion(),
      committedEnabled(),
    ] as const,
    ([workerId, root, , enabled], prev) => {
      // Blank the old value only when the ROW changes. A refresh re-stats the
      // same directory, so clearing there would make the menu's Modified row
      // blink out at every turn end.
      if (!prev || prev[0] !== workerId || prev[1] !== root)
        setRootModTime('')
      // Bumped BEFORE the early return, so a run that bails still invalidates
      // whatever the previous run left in flight.
      const version = ++statVersion
      if (!workerId || !enabled)
        return
      workerFile.statFile(workerId, { path: root })
        .then((resp) => {
          if (version === statVersion && workerId === committedWorkerId() && root === rootPath())
            setRootModTime(resp.info?.modTime ?? '')
        })
        .catch(() => { /* the menu simply omits the row */ })
    },
  ))

  // Auto-refresh tree when an agent turn ends.
  createEffect(on(
    () => props.turnEndTrigger,
    (_, prev) => {
      if (prev !== undefined) {
        triggerRefresh()
      }
    },
  ))

  // Re-fetch root silently when refreshVersion bumps (keeps old data visible).
  createEffect(on(
    () => refreshVersion(),
    (_, prev) => {
      if (prev === undefined)
        return
      // Refresh is "everything you know is stale", and that covers what the
      // tree knows about a directory it could NOT read. A node whose listing
      // failed stays collapsed, so nothing re-lists it and its reason would
      // otherwise sit on the row for the rest of the session. Clearing it also
      // lifts the "do not ask again" mark, so the next click on that row
      // retries rather than showing the old message again.
      // `produce`, not `setState('unreadableDirs', {})`: a store write MERGES
      // the object it is given, so an empty one changes nothing at all.
      setState('unreadableDirs', produce((u: Record<string, string>) => {
        for (const path of Object.keys(u))
          delete u[path]
      }))

      const workerId = committedWorkerId()
      const root = rootPath()
      if (!workerId)
        return
      // Same form as the per-node refresh above, and for the same two
      // reasons: the worker guard, and a refresh that must ask again rather
      // than await a claim it has just declared stale.
      void refetchChildren(root)
    },
  ))

  const isRootSelected = () => samePath(committedSelectedPath(), rootPath(), workerFlavor())
  const isRootRevealCued = () => reveal.isActiveCuePath(rootPath())

  const rootDiffStats = createMemo<DiffStats | null>(() => {
    if (props.showGitStatus === false)
      return null
    return props.gitStatusStore.getNodeDiffStats(rootPath(), true)
  })

  const treeContextValue: TreeContextValue = {
    get workerId() { return committedWorkerId() },
    get showFiles() { return committedShowFiles() },
    get rootPath() { return rootPath() },
    revealTarget,
    get homeDir() { return committedHomeDir() },
    flavor: workerFlavor,
    get scrollContainer() { return treeRef },
    get showHiddenFiles() { return showHidden() },
    comparator,
    truncationNotice,
    unreadableReason,
    gitStatusStore: () => props.gitStatusStore,
    isViewed: path => props.isViewed?.(path) ?? false,
    get showGitStatus() { return props.showGitStatus !== false },
    isVisible: () => props.isVisible,
    highlightQuery: () => props.highlightQuery,
    refreshVersion,
    onSelect: path => props.onSelect(path),
    get onFileOpen() { return props.onFileOpen },
    get onFileOpenAsChild() { return props.onFileOpenAsChild },
    get allowMention() { return props.allowMention },
    get onOpenTerminal() { return props.onOpenTerminal },
    isNodeExpanded,
    setNodeExpanded,
    getChildren,
    setChildren: setChildrenInStore,
    ensureChildren,
    refetchChildren,
    isTruncated,
    tabStopPath,
    focusRow,
    noteRowFocus: (path: string) => setFocusedPath(path),
    registerRow,
    isPendingRevealCuePath: reveal.isPendingCuePath,
    isActiveRevealCuePath: reveal.isActiveCuePath,
    consumeRevealCue: reveal.consumeCue,
  }

  return (
    <TreeContext.Provider value={treeContextValue}>
      <div class={styles.container}>
        <div class={styles.tree} ref={treeRef}>
          <Switch fallback={(
            // One key handler for the whole tree, because a tree is ONE tab
            // stop: the row that holds it is the row the keys act on, and it
            // is reachable from here without a listener on every row.
            <div
              class={styles.treeInner}
              role="tree"
              aria-label="Directory tree"
              onKeyDown={onTreeKeyDown}
            >
              {/* Root directory row */}
              <div
                ref={(el) => {
                  setRootNodeEl(el)
                  onCleanup(() => setRootNodeEl(prev => (prev === el
                    ? undefined
                    : prev)))
                }}
                class={styles.node}
                classList={{
                  [styles.nodeSelected]: isRootSelected(),
                  [styles.nodeRevealCue]: isRootRevealCued(),
                }}
                data-active={isRootSelected()
                  ? 'true'
                  : 'false'}
                data-reveal-cue={isRootRevealCued()
                  ? 'true'
                  : undefined}
                style={{ 'padding-left': indentAt(0) }}
                data-testid="tree-root-node"
                role="treeitem"
                // Always open: this row has no chevron, and it renders its
                // children whenever it has them.
                aria-expanded={true}
                aria-selected={isRootSelected()}
                aria-level={1}
                tabIndex={tabStopPath() === rootPath()
                  ? 0
                  : -1}
                onFocus={() => setFocusedPath(rootPath())}
                onClick={() => props.onSelect(rootPath())}
              >
                <Icon icon={FolderOpen} size="sm" class={styles.folderIcon} />
                <RowLabelWithStats
                  label={<span data-testid="tree-row-name" class={styles.nodeName}>{rootDisplayName()}</span>}
                  tooltipLabel={rootDisplayName()}
                  stats={rootDiffStats()}
                />
                <div class={sidebarActionsSticky}>
                  <TreeContextMenu
                    contextMenuFor={rootNodeEl}
                    path={rootPath()}
                    isDir
                    modTime={rootModTime()}
                  />
                </div>
              </div>
              <Show when={rootChildren() !== undefined}>
                <div class={`${styles.childrenWrapper} ${styles.childrenWrapperExpanded}`}>
                  <div class={styles.childrenInner} role="group">
                    <Show
                      when={rootChildren()!.length > 0}
                      fallback={<div class={emptyState}>{props.isVisible ? 'No changes' : 'Empty directory'}</div>}
                    >
                      <For each={rootChildren()}>
                        {node => (
                          <TreeNode
                            node={node}
                            selectedPath={committedSelectedPath()}
                            depth={0}
                          />
                        )}
                      </For>
                      <Show when={isTruncated(rootPath()) && !props.isVisible}>
                        <div class={styles.emptyInline} style={{ 'padding-left': indentAt(1) }}>
                          {truncationNotice(rootPath(), rootChildren()!.length)}
                        </div>
                      </Show>
                    </Show>
                  </div>
                </div>
              </Show>
            </div>
          )}
          >
            <Match when={error()}>
              <div class={styles.errorState}>{error()}</div>
            </Match>
            <Match when={!committedEnabled()}>
              <div class={styles.loadingState} data-testid="directory-tree-starting">
                <StartupSpinner label="Starting…" />
              </div>
            </Match>
            <Match when={loading()}>
              <div class={styles.loadingState}>Loading…</div>
            </Match>
          </Switch>
        </div>
      </div>
    </TreeContext.Provider>
  )
}
