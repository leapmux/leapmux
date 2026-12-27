import type { Accessor } from 'solid-js'
import type { ArtifactGroupFolderNode, ArtifactGroupLeafNode, ArtifactGroupTree } from './artifactGroupData'
import type { ArtifactGroupAddress, ArtifactGroupNode, ArtifactGroupSummary } from '~/generated/proto/leapmux/v1/artifact_pb'
import { Code } from '@connectrpc/connect'
import { batch, createEffect, createMemo, createSignal, on, onCleanup, untrack } from 'solid-js'
import { ChannelError } from '~/lib/channelError'
import { createConcurrencyLimit } from '~/lib/concurrencyLimit'
import {
  artifactGroupAddress,
  artifactGroupLeaves,
  isArtifactGroupFolder,
  isArtifactGroupLeaf,
  isUnloadedFolder,
  readArtifactGroupTree,
} from './artifactGroupData'
import { onArtifactHistoryChange } from './artifactHistory'

const MAX_CONCURRENT_LOADS = 4
const NO_FOLDERS: ReadonlySet<string> = new Set()

/** What the right side of a group tab shows. */
export type ArtifactGroupSelection
  // The path leads a refresh to the entry when the Worker shortens the tree.
  = | { kind: 'folder', groupId: string, relativePath: string }
    | { kind: 'leaf', artifactId: string, revisionId: string, relativePath: string }

const FOLDER_KEY_PREFIX = 'group:'
const LEAF_KEY_PREFIX = 'artifact:'

export const folderNodeKey = (groupId: string): string => `${FOLDER_KEY_PREFIX}${groupId}`
export const leafNodeKey = (artifactId: string): string => `${LEAF_KEY_PREFIX}${artifactId}`

export function artifactGroupNodeKey(node: ArtifactGroupNode): string {
  if (isArtifactGroupFolder(node))
    return folderNodeKey(node.entry.value.groupId)
  return isArtifactGroupLeaf(node)
    ? leafNodeKey(leafArtifactId(node))
    : ''
}

export function selectionNodeKey(selection: ArtifactGroupSelection): string {
  return selection.kind === 'folder'
    ? folderNodeKey(selection.groupId)
    : leafNodeKey(selection.artifactId)
}

export function parseArtifactGroupNodeKey(
  value: string,
): { kind: 'folder', groupId: string } | { kind: 'leaf', artifactId: string } | undefined {
  if (value.startsWith(FOLDER_KEY_PREFIX)) {
    const groupId = value.slice(FOLDER_KEY_PREFIX.length)
    return groupId ? { kind: 'folder', groupId } : undefined
  }
  if (value.startsWith(LEAF_KEY_PREFIX)) {
    const artifactId = value.slice(LEAF_KEY_PREFIX.length)
    return artifactId ? { kind: 'leaf', artifactId } : undefined
  }
  return undefined
}

export interface LoadedGroupTree {
  group: ArtifactGroupSummary
  nodes: readonly ArtifactGroupNode[]
  /** The groups whose reply could not hold every direct child. */
  incomplete: ReadonlySet<string>
}

function withFolderReply(nodes: readonly ArtifactGroupNode[], groupId: string, reply: ArtifactGroupTree): ArtifactGroupNode[] {
  return nodes.map((node) => {
    if (!isArtifactGroupFolder(node))
      return node
    if (node.entry.value.groupId === groupId)
      return { ...node, entry: { case: 'group', value: reply.group }, children: reply.nodes }
    const next = withFolderReply(node.children, groupId, reply)
    return next.some((child, index) => child !== node.children[index])
      ? { ...node, children: next }
      : node
  })
}

export function findFolder(nodes: readonly ArtifactGroupNode[], groupId: string): ArtifactGroupFolderNode | undefined {
  for (const node of nodes) {
    if (!isArtifactGroupFolder(node))
      continue
    const found = node.entry.value.groupId === groupId
      ? node
      : findFolder(node.children, groupId)
    if (found)
      return found
  }
  return undefined
}

export function leafArtifactId(node: ArtifactGroupLeafNode): string {
  return node.entry.value.latest?.revision?.ref?.artifactId ?? ''
}

export function findLeaf(nodes: readonly ArtifactGroupNode[], artifactId: string): ArtifactGroupLeafNode | undefined {
  return artifactGroupLeaves(nodes).find(leaf => leafArtifactId(leaf) === artifactId)
}

/** The folders from the top of the tree down to the entry at `relativePath`, without the entry itself. */
export function ancestorFolders(nodes: readonly ArtifactGroupNode[], relativePath: string): ArtifactGroupFolderNode[] {
  const folder = nodes.find((node): node is ArtifactGroupFolderNode =>
    isArtifactGroupFolder(node) && relativePath.startsWith(`${node.relativePath}/`))
  return folder
    ? [folder, ...ancestorFolders(folder.children, relativePath)]
    : []
}

function unloadedFolders(nodes: readonly ArtifactGroupNode[]): ArtifactGroupFolderNode[] {
  return nodes.flatMap((node) => {
    if (isUnloadedFolder(node))
      return [node]
    return isArtifactGroupFolder(node)
      ? unloadedFolders(node.children)
      : []
  })
}

function isNotFound(error: unknown): boolean {
  return error instanceof ChannelError && error.source === 'rpc' && error.code === Code.NotFound
}

/**
 * The tree of one group tab.
 *
 * One reply usually holds the whole tree. The Worker shortens a very large one, and then
 * this state loads each missing subgroup as soon as the view shows it. A live change reads
 * the tree again. The new tree replaces the old one only when it holds every subgroup that
 * the view shows, so the view never flickers and never loses its selection to a request
 * that failed.
 */
export function createArtifactGroupTreeState(options: {
  workerId: Accessor<string>
  address: Accessor<ArtifactGroupAddress>
  active: Accessor<boolean>
  /** Tells whether the view shows the content of this subgroup. The answer can be reactive. */
  shows: (folder: ArtifactGroupFolderNode) => boolean
}) {
  const [tree, setTree] = createSignal<LoadedGroupTree>()
  const [failure, setFailure] = createSignal<'unavailable' | 'failed'>()
  const [failedFolders, setFailedFolders] = createSignal(NO_FOLDERS)
  const limit = createConcurrencyLimit(MAX_CONCURRENT_LOADS)
  /** The subgroups whose request is on its way. */
  const reading = new Set<string>()
  let target = new AbortController()
  let refreshing: AbortController | undefined

  // Any change of the tab builds its props again, such as a new title. The memos let only
  // a real change through, because each one below throws the tree away or reads it again.
  const workerId = createMemo(options.workerId)
  const active = createMemo(options.active)
  const groupId = createMemo(() => options.address().ref?.groupId ?? '')

  /** Read the direct children of one subgroup. A subgroup that is gone answers undefined. */
  async function readFolder(folderId: string, signal: AbortSignal) {
    const source = untrack(options.address).source?.reference ?? { case: 'library', value: true }
    try {
      return await limit(() => readArtifactGroupTree(untrack(workerId), artifactGroupAddress(folderId, source), { maxDepth: 1, signal }), signal)
    }
    catch (error) {
      if (isNotFound(error))
        return undefined
      throw error
    }
  }

  function withFolder(loaded: LoadedGroupTree, folderId: string, reply: ArtifactGroupTree): LoadedGroupTree {
    return {
      ...loaded,
      nodes: withFolderReply(loaded.nodes, folderId, reply),
      incomplete: reply.directChildrenTruncated
        ? new Set([...loaded.incomplete, folderId])
        : loaded.incomplete,
    }
  }

  /** Load the missing subgroups that the view shows, level by level. */
  async function fill(start: LoadedGroupTree, signal: AbortSignal): Promise<LoadedGroupTree> {
    let loaded = start
    const visited = new Set<string>()
    for (;;) {
      const pending = untrack(() => unloadedFolders(loaded.nodes).filter(folder => !visited.has(folder.entry.value.groupId) && options.shows(folder)))
      if (pending.length === 0)
        return loaded
      const replies = await Promise.all(pending.map(async (folder) => {
        const folderId = folder.entry.value.groupId
        return { folderId, reply: await readFolder(folderId, signal) }
      }))
      for (const { folderId, reply } of replies) {
        visited.add(folderId)
        if (reply)
          loaded = withFolder(loaded, folderId, reply)
      }
    }
  }

  async function refresh() {
    refreshing?.abort()
    const controller = new AbortController()
    refreshing = controller
    const signal = AbortSignal.any([controller.signal, target.signal])
    try {
      const reply = await readArtifactGroupTree(untrack(workerId), untrack(options.address), { signal })
      const next = await fill({
        group: reply.group,
        nodes: reply.nodes,
        incomplete: reply.directChildrenTruncated
          ? new Set([reply.group.groupId])
          : NO_FOLDERS,
      }, signal)
      signal.throwIfAborted()
      batch(() => {
        setFailure(undefined)
        setFailedFolders(NO_FOLDERS)
        setTree(next)
      })
    }
    catch (error) {
      if (signal.aborted)
        return
      if (isNotFound(error)) {
        batch(() => {
          setTree(undefined)
          setFailure('unavailable')
        })
      }
      // A temporary failure leaves the last tree in place.
      else if (untrack(tree) === undefined) {
        setFailure('failed')
      }
    }
  }

  async function loadFolder(folderId: string) {
    const { signal } = target
    reading.add(folderId)
    let reply: ArtifactGroupTree | undefined
    try {
      reply = await readFolder(folderId, signal)
    }
    catch {
      // The view offers a retry, as for a subgroup that is gone.
    }
    if (signal.aborted)
      return
    reading.delete(folderId)
    const latest = untrack(tree)
    if (!latest)
      return
    // A refresh can load the same subgroup first. Its content is then newer than this reply.
    const folder = findFolder(latest.nodes, folderId)
    if (!folder || !isUnloadedFolder(folder))
      return
    if (reply)
      setTree(withFolder(latest, folderId, reply))
    else
      setFailedFolders(failed => new Set([...failed, folderId]))
  }

  createEffect(on([workerId, groupId], () => {
    target = new AbortController()
    reading.clear()
    batch(() => {
      setTree(undefined)
      setFailure(undefined)
      setFailedFolders(NO_FOLDERS)
    })
    const controller = target
    onCleanup(() => controller.abort())
  }))
  createEffect(on([workerId, groupId, active], ([id, , shown]) => {
    if (id && shown)
      void refresh()
  }))
  createEffect(() => {
    const loaded = tree()
    const failed = failedFolders()
    if (!loaded || !active())
      return
    for (const folder of unloadedFolders(loaded.nodes)) {
      const folderId = folder.entry.value.groupId
      if (options.shows(folder) && !failed.has(folderId) && !reading.has(folderId))
        void loadFolder(folderId)
    }
  })
  const rootGroupId = createMemo(() => tree()?.group.rootGroupId || groupId())
  createEffect(() => {
    if (!active() || !workerId())
      return
    // Every change below the root group reports the root, also for a subgroup tab.
    onCleanup(onArtifactHistoryChange(workerId(), { groupId: rootGroupId() }, () => void refresh()))
  })

  return { tree, failure, failedFolders, refresh }
}
