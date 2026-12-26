import type {
  ArtifactGroupAddress,
  ArtifactGroupNode,
  ArtifactGroupSource,
  ArtifactGroupSummary,
  ArtifactKindCount,
  ArtifactSummary,
  GetArtifactGroupArchiveResponse,
  GetArtifactGroupTreeResponse,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { workerArtifact } from '~/api/workerRpc'
import { ArtifactGroupAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ChannelError } from '~/lib/channelError'
import { saveBytesFile } from '~/lib/fileDownload'
import { formatBytes } from '~/lib/formatBytes'
import { pluralize } from '~/lib/plural'
import { artifactKindCountLabel } from './artifactKind'

/** The artifact that a group tab shows first, such as the image whose thumbnail the user clicked in a chat. */
export interface ArtifactGroupLeafSelection {
  artifactId: string
  revisionId: string
  /** The path below the root group. It leads to an artifact that the first tree reply left out. */
  relativePath?: string | undefined
}

/** A node that holds an artifact. */
export type ArtifactGroupLeafNode = ArtifactGroupNode & { entry: { case: 'artifact', value: ArtifactSummary } }
/** A node that holds a subgroup. */
export type ArtifactGroupFolderNode = ArtifactGroupNode & { entry: { case: 'group', value: ArtifactGroupSummary } }

export function isArtifactGroupLeaf(node: ArtifactGroupNode): node is ArtifactGroupLeafNode {
  return node.entry.case === 'artifact'
}

export function isArtifactGroupFolder(node: ArtifactGroupNode): node is ArtifactGroupFolderNode {
  return node.entry.case === 'group'
}

export function artifactGroupAddress(groupId: string, source: ArtifactGroupSource['reference']): ArtifactGroupAddress {
  return create(ArtifactGroupAddressSchema, {
    ref: { groupId },
    source: { reference: source },
  })
}

/** The last segment of a path in a group, which is the name that the user sees. */
export function groupEntryName(relativePath: string): string {
  return relativePath.slice(relativePath.lastIndexOf('/') + 1)
}

/** The size of a group, such as "8 items · 2 subgroups". */
export function groupCountsLabel(itemCount: number, subgroupCount: number): string {
  const items = pluralize(itemCount, 'item')
  return subgroupCount > 0
    ? `${items} · ${pluralize(subgroupCount, 'subgroup')}`
    : items
}

/** The content of a group, such as "6 Images · 1 Markdown · 2.4 MiB". */
export function groupContentLabel(kindCounts: readonly Pick<ArtifactKindCount, 'kind' | 'count'>[], totalSize: number | bigint): string {
  return [
    ...kindCounts.toSorted((a, b) => b.count - a.count).map(({ kind, count }) => artifactKindCountLabel(kind, count)),
    formatBytes(totalSize),
  ].join(' · ')
}

/** Every artifact below the nodes, in the order of the tree. */
export function artifactGroupLeaves(nodes: readonly ArtifactGroupNode[]): ArtifactGroupLeafNode[] {
  return nodes.flatMap(node => isArtifactGroupLeaf(node)
    ? [node]
    : artifactGroupLeaves(node.children))
}

/** Tell whether the reply left out the content of this subgroup, which a request of its own then loads. */
export function isUnloadedFolder(node: ArtifactGroupNode): node is ArtifactGroupFolderNode {
  return isArtifactGroupFolder(node) && node.children.length === 0
    && (node.entry.value.itemCount > 0 || node.entry.value.subgroupCount > 0)
}

/**
 * Tell whether the reply left out a direct child of its group.
 *
 * The Worker shortens a large tree to the size that one reply can hold. It then leaves
 * out deeper levels first, which are easy to load later. When it leaves out a direct
 * child, no request can bring that child back.
 */
export function losesDirectChildren(response: Pick<GetArtifactGroupTreeResponse, 'group' | 'nodes' | 'truncated'>): boolean {
  if (!response.truncated || response.group === undefined)
    return false
  let items = 0
  let subgroups = 0
  for (const node of response.nodes) {
    if (isArtifactGroupFolder(node)) {
      items += node.entry.value.itemCount
      subgroups += 1 + node.entry.value.subgroupCount
    }
    else {
      items++
    }
  }
  return items < response.group.itemCount || subgroups < response.group.subgroupCount
}

export interface ArtifactGroupTree {
  group: ArtifactGroupSummary
  nodes: ArtifactGroupNode[]
  truncated: boolean
}

export async function readArtifactGroupTree(
  workerId: string,
  address: ArtifactGroupAddress,
  opts: { maxDepth?: number, includeHidden?: boolean, signal?: AbortSignal | undefined } = {},
): Promise<ArtifactGroupTree> {
  const reply = await workerArtifact.getArtifactGroupTree(workerId, {
    address,
    maxDepth: opts.maxDepth ?? 0,
    includeHidden: opts.includeHidden ?? false,
  }, opts.signal
    ? { signal: opts.signal }
    : undefined)
  opts.signal?.throwIfAborted()
  if (reply.group === undefined || reply.group.groupId !== address.ref?.groupId)
    throw new Error('Worker returned an invalid artifact group')
  return {
    group: reply.group,
    nodes: reply.nodes,
    truncated: reply.truncated,
  }
}

/** A group changed twice while its archive was read. The message is for the user. */
export class ArtifactGroupChangedError extends Error {
  constructor() {
    super('Artifact group changed during download; try again.')
    this.name = 'ArtifactGroupChangedError'
  }
}

function isAborted(error: unknown): boolean {
  return error instanceof ChannelError && error.source === 'rpc' && error.code === Code.Aborted
}

/** Read one archive completely. Every chunk must belong to the archive of the first chunk. */
async function readArchive(workerId: string, address: ArtifactGroupAddress, signal: AbortSignal | undefined) {
  let first: GetArtifactGroupArchiveResponse | undefined
  let bytes = new Uint8Array(0)
  let offset = 0
  do {
    signal?.throwIfAborted()
    const reply = await workerArtifact.getArtifactGroupArchive(workerId, {
      address,
      offset: BigInt(offset),
      expectedArchiveEtag: first?.archiveEtag ?? '',
    }, signal
      ? { signal }
      : undefined)
    signal?.throwIfAborted()
    if (first === undefined) {
      first = reply
      bytes = new Uint8Array(Number(reply.totalSize))
    }
    if (!reply.archiveEtag || reply.archiveEtag !== first.archiveEtag || reply.totalSize !== first.totalSize
      || reply.chunk.length === 0 || reply.chunk.length > bytes.length - offset) {
      throw new Error('Worker returned an invalid archive range')
    }
    bytes.set(reply.chunk, offset)
    offset += reply.chunk.length
  } while (offset < bytes.length)
  return { bytes, fileName: first.fileName }
}

/** Read the ZIP file of a group. A change during the read starts it again once. */
export async function readArtifactGroupArchive(workerId: string, address: ArtifactGroupAddress, signal?: AbortSignal) {
  try {
    return await readArchive(workerId, address, signal)
  }
  catch (error) {
    if (!isAborted(error))
      throw error
  }
  try {
    return await readArchive(workerId, address, signal)
  }
  catch (error) {
    throw isAborted(error)
      ? new ArtifactGroupChangedError()
      : error
  }
}

/** Download the ZIP file of a group to the device of the user. */
export async function downloadArtifactGroupArchive(workerId: string, address: ArtifactGroupAddress, signal?: AbortSignal): Promise<void> {
  const archive = await readArtifactGroupArchive(workerId, address, signal)
  await saveBytesFile(archive.bytes, archive.fileName, 'application/zip', 'dialog')
}
