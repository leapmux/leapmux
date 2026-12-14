import type { FileSortFields, FileSortKey } from '~/lib/fileSort'
import type { PathFlavor } from '~/lib/paths'
import { normalizeSeparators, pathEq, relativeUnder } from '~/lib/paths'

// The tree's own state: the row it caches, the schema it persists, and the
// pure predicates its rendering asks. None of this reads a store or a prop, so
// it is testable without mounting a component -- which is why it lives beside
// `DirectoryTree` rather than inside it.

export interface TreeNodeData {
  path: string
  displayName: string
  isDir: boolean
  hidden: boolean
  /**
   * Bytes, from the listing's stat. For a DIRECTORY this is the inode's own
   * size, which says nothing about its contents — nothing displays or sorts on
   * it (see `makeFileComparator` and `FileActionsMenu`'s `showSize`).
   */
  size: number
  /** RFC3339 UTC, from the listing's stat. */
  modTime: string
}

/** The fields the sort comparator reads off a tree node. */
export const TREE_SORT_FIELDS: FileSortFields<TreeNodeData> = {
  name: node => node.displayName,
  isDir: node => node.isDir,
  size: node => node.size,
  modTime: node => node.modTime || undefined,
}

// Content equality for the children cache; see setChildrenInStore.
export function sameTreeEntries(a: readonly TreeNodeData[], b: readonly TreeNodeData[]): boolean {
  if (a === b)
    return true
  if (a.length !== b.length)
    return false
  for (let i = 0; i < a.length; i++) {
    const x = a[i]
    const y = b[i]
    if (x === undefined || y === undefined)
      return false
    // size and modTime are part of the comparison because the tree SORTS and
    // DISPLAYS them: without them, a file whose contents changed but whose
    // name did not would keep its stale size in the three-dot menu and its
    // stale position under a size or modified sort. It does cost fast-path
    // hits that the pre-sort tree never lost -- see setChildrenInStore.
    if (x.path !== y.path || x.displayName !== y.displayName || x.isDir !== y.isDir
      || x.hidden !== y.hidden || x.size !== y.size || x.modTime !== y.modTime) {
      return false
    }
  }
  return true
}

// -------------------------------------------------------------------------
// Serialization helpers for IndexedDB (expandedPaths) and sessionStorage (cache)
// -------------------------------------------------------------------------

/**
 * Schema version for the session-cached directory listings.
 *
 * Bump this whenever the shape of `TreeNodeData` or the cache maps changes.
 * The next load discards the cached listings and re-fetches, while leaving
 * `expandedPaths` in IndexedDB intact.
 *
 * 1: entries carry `size` and `modTime`, so the sidebar can sort by them.
 */
export const DIRECTORY_TREE_STATE_VERSION = 1

export interface DirectoryTreeCacheJSON {
  v?: number
  childrenCache: Record<string, TreeNodeData[]>
  truncatedDirs?: Record<string, number>
}

/** The part of the tree's state that a payload stores and a restore returns. */
export interface PersistedTreeState {
  expandedPaths: Record<string, boolean>
  childrenCache: Record<string, TreeNodeData[]>
  truncatedDirs: Record<string, number>
}

/**
 * Serialize expanded directory paths for IndexedDB (`PREFIX_DIRECTORY_TREE_EXPANDED`).
 *
 * Excludes `rootPath` when provided because the chevron-less root row is always
 * open on restore, avoiding default-only IndexedDB rows on untouched trees.
 * Sorted so `localStorageSetIfChanged` can compare arrays by value.
 */
export function serializeExpandedPaths(expandedPaths: Record<string, boolean>, rootPath?: string): string[] {
  return Object.keys(expandedPaths)
    .filter(path => expandedPaths[path] === true && path.length > 0 && path !== rootPath)
    .sort()
}

/**
 * Restore expanded directory paths from IndexedDB, or null when missing/corrupt.
 *
 * An empty array restores `{}` (all subdirectories collapsed; `DirectoryTree`
 * keeps the chevron-less root path open when applying the restored map).
 */
export function deserializeExpandedPaths(raw: unknown): Record<string, boolean> | null {
  if (!Array.isArray(raw))
    return null
  const expanded: Record<string, boolean> = {}
  for (const item of raw) {
    if (typeof item === 'string' && item.length > 0)
      expanded[item] = true
  }
  return expanded
}

/**
 * The session-cached listings shape, as an OBJECT.
 *
 * Keeps only the listings of two kinds of directory:
 * - each expanded directory
 * - the reveal target, which a reveal lists without expanding it. A restore
 *   without that listing would fetch it again.
 *
 * Stored in `sessionStorage` so tab/workspace switches avoid re-fetching while
 * fresh tabs and Desktop restarts fetch current directory entries from the
 * Worker for the expanded paths restored from IndexedDB.
 */
export function serializeCache(state: PersistedTreeState, revealTarget: string, flavor: PathFlavor): DirectoryTreeCacheJSON {
  const { expandedPaths, childrenCache, truncatedDirs } = state
  const listedPaths = Object.keys(expandedPaths)
  if (revealTarget) {
    // `samePath`, not a key lookup: the cache spells a path as the worker
    // lists it, and a typed target can use another separator or case.
    const targetKey = Object.keys(childrenCache).find(path => samePath(path, revealTarget, flavor))
    if (targetKey !== undefined)
      listedPaths.push(targetKey)
  }
  const keptListings: Record<string, TreeNodeData[]> = {}
  const keptTruncation: Record<string, number> = {}
  for (const path of listedPaths) {
    const entries = childrenCache[path]
    if (entries !== undefined)
      keptListings[path] = entries
    const total = truncatedDirs[path]
    if (total !== undefined)
      keptTruncation[path] = total
  }
  return {
    v: DIRECTORY_TREE_STATE_VERSION,
    childrenCache: keptListings,
    truncatedDirs: keptTruncation,
  }
}

/** Restores the session-cached directory listings, or null when unusable. */
export function deserializeCache(
  json: DirectoryTreeCacheJSON | undefined,
): Pick<PersistedTreeState, 'childrenCache' | 'truncatedDirs'> | null {
  try {
    if (!json || typeof json !== 'object' || json.v !== DIRECTORY_TREE_STATE_VERSION)
      return null
    return {
      // Still filtered, for a payload that is the right VERSION but corrupt --
      // a hand edit, or a truncated write. The version answers "is this shape
      // current"; this answers "is this value well formed".
      childrenCache: wellFormedCachedChildren(json.childrenCache),
      truncatedDirs: json.truncatedDirs ?? {},
    }
  }
  catch {
    return null
  }
}

/** Drops any cached directory whose entries are not a well-formed array. */
export function wellFormedCachedChildren(cache: Record<string, TreeNodeData[]> | undefined): Record<string, TreeNodeData[]> {
  const usable: Record<string, TreeNodeData[]> = {}
  for (const [path, entries] of Object.entries(cache ?? {})) {
    if (!Array.isArray(entries))
      continue
    if (entries.every(e => typeof e?.path === 'string' && typeof e?.displayName === 'string'))
      usable[path] = entries
  }
  return usable
}

// -------------------------------------------------------------------------
// Visibility helpers
// -------------------------------------------------------------------------

// `relativeUnder` normalizes separators for `flavor`, so a win32 selection
// typed as `C:/Users/alice` matches worker listings spelled `C:\Users\alice`.
export function isDescendantPath(child: string, parent: string, flavor: PathFlavor): boolean {
  const rel = relativeUnder(child, parent, flavor)
  return rel !== null && rel !== ''
}

// Whether two paths address the same node, under the same normalization.
//
// `===` is wrong on win32 twice over: the worker's listing spells a name in
// its own case, and a typed path can use either separator. A node the tree
// already holds then looks like one it has never seen.
export function samePath(a: string, b: string, flavor: PathFlavor): boolean {
  return pathEq(normalizeSeparators(a, flavor), normalizeSeparators(b, flavor), flavor)
}

/**
 * The inline row shown under a directory the worker truncated.
 *
 * The worker sorts by name and cuts at its entry limit BEFORE stat-ing, so a
 * sort by anything else orders only the entries that survived that cut. The
 * notice states the window, so the user does not read a partial answer as a
 * complete one.
 */
export function formatTruncationNotice(shown: number, total: number, sortKey: FileSortKey): string {
  // The worker reports what the directory really held, so the notice gives the
  // size of what is hidden instead of only that something is. `total` is 0 for
  // a listing restored from a cache written before the worker sent it.
  const count = total > shown
    ? `${shown} of ${total} entries`
    : `${shown}+ entries`
  return sortKey === 'name'
    ? `${count}, listing truncated`
    : `${count}, truncated by name before sorting`
}

/** The rows one directory renders: hidden/git filters first, then the sort. */
export function visibleSortedChildren(
  all: readonly TreeNodeData[],
  showHidden: boolean,
  isVisible: ((path: string) => boolean) | undefined,
  comparator: (a: TreeNodeData, b: TreeNodeData) => number,
): TreeNodeData[] {
  const filtered = showHidden && !isVisible
    ? all
    : all.filter(c => (showHidden || !c.hidden) && (!isVisible || isVisible(c.path)))
  return filtered.toSorted(comparator)
}
