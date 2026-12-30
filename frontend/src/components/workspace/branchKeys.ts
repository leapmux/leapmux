/**
 * Composite-key plumbing for the workspace tab tree.
 *
 * The tree groups tabs by (repo, branch) where each axis allows inputs
 * that could otherwise collide under a naive `${a}:${b}` join:
 *
 *   - Branch names cannot contain control bytes, but the "no branch"
 *     bucket needs a key that can't collide with a real branch literally
 *     named "(no branch)".
 *   - A repository without a key from its Worker keys off the Worker and
 *     its root. The null-byte prefix distinguishes it from every key of a
 *     Worker, which cannot begin with a null byte.
 *   - The composite branch key joins (branchName, workerId, gitToplevel)
 *     so two clones of the same repo on the same branch stay separate.
 *
 * Encapsulating the bytes here keeps the rendering call sites
 * declarative — callers invoke `branchKey(...)` / `repoKeyForLocal(...)`
 * rather than concatenating control bytes inline.
 */

import type { RepoGitStore, RepoGitView, RepoKey } from '~/stores/repoGit'
import type { Tab } from '~/stores/tab.types'
import { basename } from '~/lib/paths'
import { repoGitView, repoKeyFromTab } from '~/stores/repoGit'

const KEY_SEP = '\x00'
const NO_BRANCH_NAME_SEGMENT = '\x02'
const LOCAL_PREFIX = '\x00local:'

/**
 * Branch-name-only key for in-repo collision counting (label
 * disambiguation). `null` maps to a sentinel that cannot collide with
 * any real branch name.
 */
export function branchNameSegment(branchName: string | null): string {
  return branchName === null
    ? NO_BRANCH_NAME_SEGMENT
    : branchName
}

/**
 * Key for a (branchName, workerId, gitToplevel) tuple. `branchName` may
 * be null to represent the "no branch" bucket.
 */
export function branchKey(branchName: string | null, workerId: string, gitToplevel: string): string {
  return `${branchNameSegment(branchName)}${KEY_SEP}${workerId}${KEY_SEP}${gitToplevel}`
}

/**
 * Repo toplevel for structural keys (branch buckets, delete-branch tab sets)
 * and for the sidebar's repository grouping. The ONE place that answers "which
 * repository is this tab in", so a caller cannot re-add the row fallback below.
 *
 * `repoGitView` already resolves the two sources correctly, and this trusts it:
 *
 *  - No store entry yet: the view returns the row's `gitToplevel`, so a tab
 *    stays grouped from the moment it is opened, before any probe lands.
 *  - An entry that resolved a repo: the view returns the store's toplevel,
 *    which wins over tab metadata that can lag on probe-path orphans and
 *    subdir agents.
 *  - An entry that says "not a git repository": the view returns undefined,
 *    and so does this. That answer came FROM the worker, so a stale row value
 *    must not override it -- doing so filed the tab under a repository that
 *    does not exist there, with no branch name, until the page reloaded.
 *
 * The row IS the fallback when no store key resolves at all, which happens for
 * a tab with no `workerId`. There is no entry to believe or disbelieve then,
 * and the row is the only thing anyone knows.
 */
export function tabGitToplevelForKey(
  tab: Pick<Tab, 'workerId' | 'gitToplevel' | 'workingDir'>,
  store: RepoGitStore,
  // Callers that already resolved the view pass it; the default resolves it,
  // so a one-off caller keeps the two-argument form. Resolving twice per call
  // was the sidebar's hottest redundant work -- each resolution may run the
  // canonical-repo-key scan for a toplevel-less tab.
  git: RepoGitView = repoGitView(tab, store),
): string {
  if (!git.key)
    return tab.gitToplevel ?? ''
  return git.toplevel ?? ''
}

/** The key of the checkout that holds a folder, or undefined outside a repository. */
export function checkoutKeyOfFolder(folder: { workerId: string, workingDir: string }, store: RepoGitStore): RepoKey | undefined {
  return repoKeyFromTab({ workerId: folder.workerId, gitToplevel: tabGitToplevelForKey(folder, store) })
}

/**
 * The branch group a tab belongs to.
 *
 * Every surface that answers "which tabs are on this branch" must use this one
 * function: the sidebar groups its tree by it, and the composer's branch chip
 * collects the tab list it hands to the delete-branch dialog by it. A second
 * membership test would let the dialog report a different set of affected tabs
 * than the tree shows.
 *
 * The parameter is a `Pick` of the real tab, not a structural shape with three
 * optional fields. Every field being optional made a `BranchGroup` -- which
 * carries `branchName`, not `gitBranch` -- a valid argument that silently
 * returned the "(no branch)" key, which is exactly the drift above.
 */
export function tabBranchKey(
  tab: Pick<Tab, 'workerId' | 'gitToplevel' | 'workingDir'>,
  store: RepoGitStore,
  git: RepoGitView = repoGitView(tab, store),
): string {
  return branchKey(git.branchLabel || null, tab.workerId ?? '', tabGitToplevelForKey(tab, store, git))
}

/** The key of a repository that has no key from its Worker: the Worker and the root. */
export function repoKeyForLocal(workerId: string, root: string): string {
  return `${LOCAL_PREFIX}${workerId}${KEY_SEP}${root}`
}

/** What starts the key that a Worker gives to a repository without a remote. */
const LOCAL_ID_PREFIX = 'local/'

/** Reports whether a key belongs to a repository without a remote. */
export function isLocalRepoKey(key: string): boolean {
  return key.startsWith(LOCAL_PREFIX) || key.startsWith(LOCAL_ID_PREFIX)
}

const SSH_ORIGIN_RE = /^git@([^:]+):(.+)$/
const PROTOCOL_PREFIX_RE = /^https?:\/\//
const TRAILING_DOT_GIT_RE = /\.git$/
const TRAILING_SLASH_RE = /\/$/

/**
 * An origin URL as a person reads it: `git@github.com:org/repo.git` becomes
 * `github.com/org/repo`.
 *
 * Display only. The Worker decides which clones are one repository.
 */
export function formatGitOriginUrl(url: string): string {
  if (!url)
    return ''
  let result = url
  // Convert SSH format: git@github.com:org/repo -> github.com/org/repo
  const sshMatch = result.match(SSH_ORIGIN_RE)
  if (sshMatch)
    result = `${sshMatch[1]}/${sshMatch[2]}`
  // Strip protocols
  result = result.replace(PROTOCOL_PREFIX_RE, '')
  // Strip trailing .git
  result = result.replace(TRAILING_DOT_GIT_RE, '')
  // Strip trailing slash
  result = result.replace(TRAILING_SLASH_RE, '')
  return result
}

export interface RepoIdentity {
  key: string
  label: string
}

/**
 * The grouping key and the display label of a repository.
 *
 * The key is the one that the Worker calculates, so an SSH clone and an HTTPS clone of one
 * repository share it, also on two machines. A repository without such a key groups by its Worker
 * and its root.
 *
 * NOT the same `repoKey` as `~/stores/repoGit`, which keys the git store by
 * `(workerId, gitToplevel)`.
 */
export function repoIdentity(repo: {
  workerId: string
  repositoryKey: string | undefined
  originUrl: string | undefined
  root: string
  /** The name of a repository without a remote. */
  name: string
}): RepoIdentity {
  const key = repo.repositoryKey || repoKeyForLocal(repo.workerId, repo.root)
  if (isLocalRepoKey(key))
    return { key, label: repo.name }
  // The key has no upper case on some hosts. Show the spelling of the URL when both are the same
  // repository. They differ in a fork, whose key is the repository that it comes from.
  const spelled = formatGitOriginUrl(repo.originUrl ?? '')
  return {
    key,
    label: spelled.toLowerCase() === key.toLowerCase()
      ? spelled
      : key,
  }
}

/**
 * The repository of a tab, or null for a tab outside of one, which its caller buckets as
 * ungrouped.
 *
 * It lives HERE, beside `branchKey`, because it is the repo half of the same composite-key rule:
 * the sidebar tree groups by it, and the section header menu lists the repos a section works on by
 * it. Two copies would let those two disagree about which checkouts are one repository.
 */
export function repoKeyAndLabel(
  tab: Pick<Tab, 'workerId' | 'gitToplevel' | 'workingDir'>,
  store: RepoGitStore,
  git: RepoGitView = repoGitView(tab, store),
): RepoIdentity | null {
  // Through the shared helper, so the group key and the branch bucket resolve
  // the toplevel the same way. A second copy of the chain here is what let a
  // stale row value override the worker's "not a git repository" answer. The
  // view resolved once at the top carries through.
  const toplevel = tabGitToplevelForKey(tab, store, git)
  if (!toplevel)
    return null
  const root = git.repoRoot || toplevel
  const rawName = basename(root) || root
  return repoIdentity({
    workerId: tab.workerId ?? '',
    repositoryKey: git.repositoryKey,
    originUrl: git.originUrl,
    root,
    name: rawName.replace(TRAILING_DOT_GIT_RE, '') || rawName,
  })
}

/**
 * Stable key for a checkout Place: keyed by `(workerId, gitToplevel)` and
 * deliberately omitting `branchName` so switching branches preserves row
 * identity and collapse state.
 */
export function checkoutPlaceKey(workerId: string, gitToplevel: string): string {
  return compositeKey('checkout', workerId, gitToplevel)
}

/** Stable key for a non-git directory Place: `(workerId, normalizedDir)`. */
export function directoryPlaceKey(workerId: string, normalizedDir: string): string {
  return compositeKey('dir', workerId, normalizedDir)
}

/**
 * Trailing-segment display name for a repository label
 * (`github.com/org/repo-a` -> `repo-a` at 1 segment, `org/repo-a` at 2,
 * `github.com/org/repo-a` at 3+).
 */
export function shortRepoLabel(repoLabel: string, trailingSegments = 1): string {
  const parts = repoLabel.split('/').filter(Boolean)
  if (parts.length <= 1)
    return repoLabel
  const keep = Math.max(1, trailingSegments)
  if (parts.length <= keep)
    return parts.join('/')
  return parts.slice(-keep).join('/')
}

/**
 * Count the path segments available for trailing-segment disambiguation on a
 * tildified directory path (matching {@link compactDirectoryLabel}).
 */
export function directorySegmentCount(tildified: string): number {
  if (!tildified)
    return 1
  const useBackslash = tildified.includes('\\') && !tildified.includes('/')
  const sep = useBackslash ? '\\' : '/'
  const parts = tildified.split(sep).filter(Boolean)
  const rest = parts[0] === '~'
    ? parts.slice(1)
    : parts
  return Math.max(1, rest.length)
}

/**
 * Assign each item the shortest trailing-segment label that distinguishes
 * every colliding `identity`.
 *
 * Starts at 1 segment for every item; while any formatted label is shared by
 * two or more distinct `identity` values whose items have not yet reached
 * `maxSegments`, increments the segment count for every item in that colliding
 * group and re-formats.
 */
export function disambiguateTrailingSegments<T>(
  items: readonly T[],
  opts: {
    identity: (item: T) => string
    format: (item: T, segments: number) => string
    maxSegments: (item: T) => number
  },
): Map<T, string> {
  const result = new Map<T, string>()
  if (items.length === 0)
    return result
  const segments = new Map<T, number>()
  const limits = new Map<T, number>()
  for (const item of items) {
    segments.set(item, 1)
    limits.set(item, Math.max(1, opts.maxSegments(item)))
    result.set(item, opts.format(item, 1))
  }
  for (;;) {
    const groups = new Map<string, { identities: Set<string>, members: T[] }>()
    for (const item of items) {
      const label = result.get(item)!
      let group = groups.get(label)
      if (!group) {
        group = {
          identities: new Set(),
          members: [],
        }
        groups.set(label, group)
      }
      group.identities.add(opts.identity(item))
      group.members.push(item)
    }
    let escalated = false
    for (const group of groups.values()) {
      if (group.identities.size <= 1)
        continue
      for (const item of group.members) {
        const current = segments.get(item)!
        const limit = limits.get(item)!
        if (current < limit) {
          const next = current + 1
          segments.set(item, next)
          result.set(item, opts.format(item, next))
          escalated = true
        }
      }
    }
    if (!escalated)
      break
  }
  return result
}

/**
 * Compact display label for a tildified directory path.
 *
 * Keeps short paths (`~`, `/`, `~/notes`, `/tmp/notes`, `C:\notes`) intact and
 * collapses deeper paths to their trailing `trailingSegments` under `~/…/` or
 * `…/` so the leaf folder name remains visible inside a narrow sidebar.
 */
export function compactDirectoryLabel(tildified: string, trailingSegments = 1): string {
  if (!tildified)
    return ''
  const useBackslash = tildified.includes('\\') && !tildified.includes('/')
  const sep = useBackslash ? '\\' : '/'
  const parts = tildified.split(sep).filter(Boolean)
  if (parts.length <= 2)
    return tildified
  const isTilde = parts[0] === '~'
  const rest = isTilde
    ? parts.slice(1)
    : parts
  const keep = Math.max(1, trailingSegments)
  if (rest.length <= keep)
    return tildified
  const tail = rest.slice(-keep).join(sep)
  return isTilde
    ? `~${sep}…${sep}${tail}`
    : `…${sep}${tail}`
}

/**
 * Join `parts` into one key with the separator this module owns.
 *
 * Exported so a caller that needs a composite of its own does not concatenate a
 * control byte inline, which is the rule this module's own doc states.
 */
export function compositeKey(...parts: string[]): string {
  return parts.join(KEY_SEP)
}
