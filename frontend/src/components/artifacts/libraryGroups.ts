import type { Accessor } from 'solid-js'
import type { ArtifactCatalogEntry, CatalogGroupEntry } from './artifactCatalog'
import type { ArtifactGroupTree } from './artifactGroupData'
import type { ArtifactGroupNode } from '~/generated/proto/leapmux/v1/artifact_pb'
import { Code } from '@connectrpc/connect'
import { createSignal, onCleanup, untrack } from 'solid-js'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { setWith, setWithout } from '~/lib/immutableCollections'
import { pluralize } from '~/lib/plural'
import { catalogEntryKey, preserveCatalogEntryIdentity } from './artifactCatalog'
import { artifactGroupAddress, groupEntryName, isArtifactGroupFolder, isArtifactGroupLeaf, readArtifactGroupTree } from './artifactGroupData'

/** One line of the library: an artifact or a group at its depth, or a note about the children of a group. */
export type LibraryRow
  = | { kind: 'entry', key: string, entry: ArtifactCatalogEntry, depth: number, parentKey: string | undefined }
    | { kind: 'note', key: string, note: 'loading' | 'failed' | 'incomplete' | 'empty', group: CatalogGroupEntry, depth: number }

interface GroupChildren {
  entries: ArtifactCatalogEntry[]
  /** The Worker could not list every direct child. */
  incomplete: boolean
}

interface GroupState {
  children?: GroupChildren | undefined
  loading: boolean
  failed: boolean
}

function childEntries(group: CatalogGroupEntry, nodes: readonly ArtifactGroupNode[], matching: boolean): ArtifactCatalogEntry[] {
  const { workerId, workerName } = group
  return nodes.flatMap((node): ArtifactCatalogEntry[] => {
    const name = groupEntryName(node.relativePath)
    if (isArtifactGroupLeaf(node))
      return [{ kind: 'artifact', workerId, workerName, name, summary: node.entry.value }]
    if (!isArtifactGroupFolder(node))
      return []
    return [
      {
        kind: 'group',
        workerId,
        workerName,
        name,
        group: node.entry.value,
        // Below a search result, the reply holds the matches of every level.
        matchingNodes: matching
          ? node.children
          : [],
        matchingNodesTruncated: false,
      },
    ]
  })
}

/**
 * The open groups of the Artifacts Library, and the children that they show.
 *
 * A group loads its direct children when it opens. A search or a kind filter gives the
 * matching part of the tree with the group, so such a group is open from the start and
 * sends no request. A group that matches only by its own text has no matching part. It
 * stays closed, and opens like any other group.
 */
export function createLibraryGroups(options: {
  includeHidden: Accessor<boolean>
}) {
  const [opened, setOpened] = createSignal<ReadonlyMap<string, CatalogGroupEntry>>(new Map())
  /** The search results that the user closed. */
  const [closed, setClosed] = createSignal<ReadonlySet<string>>(new Set())
  const [states, setStates] = createSignal<ReadonlyMap<string, GroupState>>(new Map())
  const [announcement, setAnnouncement] = createSignal('')
  const requests = new Map<string, AbortController>()
  const matchingEntries = new WeakMap<CatalogGroupEntry, ArtifactCatalogEntry[]>()

  const showsMatches = (entry: CatalogGroupEntry) => entry.matchingNodes.length > 0
  const isExpanded = (entry: CatalogGroupEntry) => showsMatches(entry)
    ? !closed().has(catalogEntryKey(entry))
    : opened().has(catalogEntryKey(entry))
  const setState = (key: string, state: GroupState) => setStates(current => new Map(current).set(key, state))

  function dropGroup(key: string) {
    cancel(key)
    setOpened((current) => {
      if (!current.has(key))
        return current
      const next = new Map(current)
      next.delete(key)
      return next
    })
    setStates((current) => {
      if (!current.has(key))
        return current
      const next = new Map(current)
      next.delete(key)
      return next
    })
  }

  function isGone(error: unknown): boolean {
    return error instanceof ChannelError && error.source === 'rpc'
      && (error.code === Code.NotFound || error.code === Code.PermissionDenied)
  }

  function cancel(key: string) {
    requests.get(key)?.abort()
    requests.delete(key)
  }

  function reset() {
    for (const key of [...requests.keys()])
      cancel(key)
    setOpened(new Map())
    setClosed(new Set<string>())
    setStates(new Map())
    setAnnouncement('')
  }

  async function load(entry: CatalogGroupEntry, announce: boolean) {
    const key = catalogEntryKey(entry)
    cancel(key)
    const controller = new AbortController()
    requests.set(key, controller)
    const prior = untrack(states).get(key)?.children
    setState(key, { children: prior, loading: true, failed: false })
    let tree: ArtifactGroupTree
    try {
      tree = await readArtifactGroupTree(
        entry.workerId,
        artifactGroupAddress(entry.group.groupId, { case: 'library', value: true }),
        { maxDepth: 1, includeHidden: untrack(options.includeHidden), signal: controller.signal },
      )
    }
    catch (error) {
      if (!controller.signal.aborted) {
        requests.delete(key)
        if (isGone(error)) {
          dropGroup(key)
          return
        }
        setState(key, { children: prior, loading: false, failed: prior === undefined })
        if (announce)
          setAnnouncement(`Could not load ${entry.group.title}.`)
      }
      return
    }
    if (controller.signal.aborted)
      return
    requests.delete(key)
    if (!untrack(options.includeHidden) && tree.group.hidden) {
      dropGroup(key)
      return
    }
    const entries = preserveCatalogEntryIdentity(prior?.entries ?? [], childEntries(entry, tree.nodes, false))
    if (prior) {
      const present = new Set(entries.map(catalogEntryKey))
      for (const oldChild of prior.entries) {
        if (oldChild.kind === 'group') {
          const childKey = catalogEntryKey(oldChild)
          if (!present.has(childKey))
            dropGroup(childKey)
        }
      }
    }
    setState(key, {
      children: { entries, incomplete: tree.directChildrenTruncated },
      loading: false,
      failed: false,
    })
    if (announce)
      setAnnouncement(`${entry.group.title}: ${pluralize(entries.length, 'entry', 'entries')} loaded.`)
  }

  function toggle(entry: CatalogGroupEntry) {
    const key = catalogEntryKey(entry)
    if (showsMatches(entry)) {
      setClosed(current => current.has(key)
        ? setWithout(current, key)
        : setWith(current, key))
      return
    }
    const opens = !opened().has(key)
    setOpened((current) => {
      const next = new Map(current)
      if (opens)
        next.set(key, entry)
      else
        next.delete(key)
      return next
    })
    if (opens)
      void load(entry, true)
    else
      cancel(key)
  }

  function childrenOf(entry: CatalogGroupEntry): GroupChildren | undefined {
    if (!showsMatches(entry))
      return states().get(catalogEntryKey(entry))?.children
    let entries = matchingEntries.get(entry)
    if (entries === undefined) {
      entries = childEntries(entry, entry.matchingNodes, true)
      matchingEntries.set(entry, entries)
    }
    return { entries, incomplete: entry.matchingNodesTruncated }
  }

  /** The rows of the table, with the children of each open group below it. */
  function rows(entries: readonly ArtifactCatalogEntry[], previous: readonly LibraryRow[] = []): LibraryRow[] {
    const prior = new Map(previous.map(row => [row.key, row]))
    const list: LibraryRow[] = []
    // Reuse a row that did not change. The table keys its rows on the object, so a new
    // one would replace the DOM and drop the focus.
    const add = (row: LibraryRow) => {
      const old = prior.get(row.key)
      if (old?.kind === 'entry' && row.kind === 'entry' && old.entry === row.entry && old.depth === row.depth)
        list.push(old)
      else if (old?.kind === 'note' && row.kind === 'note' && old.group === row.group)
        list.push(old)
      else
        list.push(row)
    }
    const visit = (entry: ArtifactCatalogEntry, depth: number, parentKey: string | undefined) => {
      const key = catalogEntryKey(entry)
      add({ kind: 'entry', key, entry, depth, parentKey })
      if (entry.kind !== 'group' || !isExpanded(entry))
        return
      const state = states().get(key)
      const children = childrenOf(entry)
      const note = (kind: Extract<LibraryRow, { kind: 'note' }>['note']) =>
        add({ kind: 'note', key: `${key}\0${kind}`, note: kind, group: entry, depth: depth + 1 })
      if (children === undefined) {
        note(state?.failed
          ? 'failed'
          : 'loading')
        return
      }
      for (const child of children.entries)
        visit(child, depth + 1, key)
      if (children.incomplete)
        note('incomplete')
      else if (children.entries.length === 0)
        note('empty')
    }
    for (const entry of entries)
      visit(entry, 0, undefined)
    return list
  }

  /** Load the open groups again, prune absent roots, and drop stale cached states for collapsed groups. */
  function reload(workerId?: string, presentRootGroupIds?: ReadonlySet<string>) {
    const matchesWorker = (key: string) => !workerId || key.startsWith(`${workerId}\0`)
    if (presentRootGroupIds !== undefined) {
      for (const [key, entry] of [...untrack(opened).entries()]) {
        if (workerId && entry.workerId !== workerId)
          continue
        const rootId = entry.group.rootGroupId || entry.group.groupId
        if (!presentRootGroupIds.has(rootId))
          dropGroup(key)
      }
    }
    const activeOpened = untrack(opened)
    setStates((current) => {
      let changed = false
      const next = new Map(current)
      for (const key of current.keys()) {
        if (!activeOpened.has(key) && matchesWorker(key)) {
          next.delete(key)
          changed = true
        }
      }
      return changed
        ? next
        : current
    })
    for (const entry of activeOpened.values()) {
      if (!workerId || entry.workerId === workerId)
        void load(entry, false)
    }
  }

  onCleanup(onStorageAccountChange(reset))
  onCleanup(() => {
    for (const key of [...requests.keys()])
      cancel(key)
  })

  return {
    isExpanded,
    toggle,
    retry: (entry: CatalogGroupEntry) => void load(entry, true),
    reload,
    rows,
    reset,
    /** The text of the live region of the table. */
    announcement,
  }
}
