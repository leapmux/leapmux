import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ArtifactGroupNodeSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { ArtifactKind, GetArtifactGroupArchiveResponseSchema, GetArtifactGroupTreeResponseSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ChannelError } from '~/lib/channelError'
import * as fileDownload from '~/lib/fileDownload'
import {
  artifactGroupAddress,
  ArtifactGroupChangedError,
  artifactGroupLeaves,
  downloadArtifactGroupArchive,
  groupContentLabel,
  groupCountsLabel,
  groupEntryName,
  isUnloadedFolder,
  losesDirectChildren,
  readArtifactGroupArchive,
  readArtifactGroupTree,
} from './artifactGroupData'

const address = artifactGroupAddress('g1', { case: 'library', value: true })
const aborted = () => new ChannelError('rpc', 'the group changed', { code: Code.Aborted })

type NodeInit = MessageInitShape<typeof ArtifactGroupNodeSchema>

function leaf(relativePath: string): NodeInit {
  return { relativePath, entry: { case: 'artifact', value: { latest: { revision: { ref: { artifactId: relativePath, revisionId: 'r1' } } } } } }
}

function folder(relativePath: string, itemCount: number, subgroupCount = 0, children: NodeInit[] = []): NodeInit {
  return { relativePath, entry: { case: 'group', value: { groupId: relativePath, itemCount, subgroupCount } }, children }
}

function treeReply(init: MessageInitShape<typeof GetArtifactGroupTreeResponseSchema>) {
  return create(GetArtifactGroupTreeResponseSchema, init)
}

function archiveReply(chunk: number[], totalSize = 3, archiveEtag = 'etag-1') {
  return create(GetArtifactGroupArchiveResponseSchema, {
    chunk: new Uint8Array(chunk),
    totalSize: BigInt(totalSize),
    archiveEtag,
    fileName: 'checkout.zip',
  })
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe('the labels of a group', () => {
  it('states the counts, and leaves out subgroups when there are none', () => {
    expect(groupCountsLabel(8, 2)).toBe('8 items · 2 subgroups')
    expect(groupCountsLabel(1, 1)).toBe('1 item · 1 subgroup')
    expect(groupCountsLabel(0, 0)).toBe('0 items')
  })

  it('states the kinds from the most frequent one, then the size', () => {
    const kinds = [{ kind: ArtifactKind.CSV, count: 1 }, { kind: ArtifactKind.IMAGE, count: 6 }]
    expect(groupContentLabel(kinds, 2048)).toBe('6 Images · 1 CSV · 2.0 KiB')
    expect(kinds[0]!.kind).toBe(ArtifactKind.CSV)
    expect(groupContentLabel([], 0n)).toBe('0 B')
  })

  it('takes the last segment of a path as the name', () => {
    expect(groupEntryName('desktop/cart.png')).toBe('cart.png')
    expect(groupEntryName('cart.png')).toBe('cart.png')
    expect(groupEntryName('')).toBe('')
  })
})

describe('readArtifactGroupTree', () => {
  it('asks for the whole tree, or for the given depth', async () => {
    const read = vi.spyOn(workerArtifact, 'getArtifactGroupTree').mockResolvedValue(treeReply({ group: { groupId: 'g1' }, nodes: [leaf('a.md')] }))
    const tree = await readArtifactGroupTree('w1', address)
    expect(read).toHaveBeenLastCalledWith('w1', { address, maxDepth: 0, includeHidden: false }, undefined)
    expect(tree.nodes).toHaveLength(1)
    expect(tree.truncated).toBe(false)
    const { signal } = new AbortController()
    await readArtifactGroupTree('w1', address, { maxDepth: 1, includeHidden: true, signal })
    expect(read).toHaveBeenLastCalledWith('w1', { address, maxDepth: 1, includeHidden: true }, { signal })
  })

  it.each([
    ['another group', { groupId: 'g2' }],
    ['no group', undefined],
  ])('refuses a reply with %s', async (_, group) => {
    vi.spyOn(workerArtifact, 'getArtifactGroupTree').mockResolvedValue(treeReply(group
      ? { group }
      : {}))
    await expect(readArtifactGroupTree('w1', address)).rejects.toThrow('Worker returned an invalid artifact group')
  })

  it('stops when the caller goes away during the request', async () => {
    const controller = new AbortController()
    vi.spyOn(workerArtifact, 'getArtifactGroupTree').mockImplementation(async () => {
      controller.abort(new Error('closed'))
      return treeReply({ group: { groupId: 'g1' } })
    })
    await expect(readArtifactGroupTree('w1', address, { signal: controller.signal })).rejects.toThrow('closed')
  })
})

describe('the parts of a shortened tree', () => {
  it('finds a folder whose content is missing, but no folder that is empty', () => {
    const { nodes } = treeReply({ nodes: [folder('missing', 2), folder('nested', 0, 1), folder('empty', 0), folder('loaded', 1, 0, [leaf('loaded/a.md')]), leaf('b.md')] })
    expect(nodes.filter(isUnloadedFolder).map(node => node.relativePath)).toEqual(['missing', 'nested'])
    expect(artifactGroupLeaves(nodes).map(node => node.relativePath)).toEqual(['loaded/a.md', 'b.md'])
  })

  it.each([
    ['holds every direct child', { group: { itemCount: 3, subgroupCount: 2 }, nodes: [leaf('a.md'), folder('b', 2, 1)], truncated: true }, false],
    ['misses an artifact', { group: { itemCount: 4, subgroupCount: 2 }, nodes: [leaf('a.md'), folder('b', 2, 1)], truncated: true }, true],
    ['misses an empty subgroup', { group: { itemCount: 3, subgroupCount: 3 }, nodes: [leaf('a.md'), folder('b', 2, 1)], truncated: true }, true],
    ['is not shortened', { group: { itemCount: 9, subgroupCount: 9 }, nodes: [], truncated: false }, false],
    ['has no group', { nodes: [], truncated: true }, false],
  ])('tells whether a reply lost a direct child when it %s', (_, reply, expected) => {
    expect(losesDirectChildren(treeReply(reply))).toBe(expected)
  })
})

describe('readArtifactGroupArchive', () => {
  it('joins the chunks, and pins each later one to the first archive', async () => {
    const read = vi.spyOn(workerArtifact, 'getArtifactGroupArchive')
      .mockResolvedValueOnce(archiveReply([1, 2]))
      .mockResolvedValueOnce(archiveReply([3]))
    const archive = await readArtifactGroupArchive('w1', address)
    expect([...archive.bytes]).toEqual([1, 2, 3])
    expect(archive.fileName).toBe('checkout.zip')
    expect(read.mock.calls.map(([, request]) => [request.offset, request.expectedArchiveEtag])).toEqual([[0n, ''], [2n, 'etag-1']])
  })

  it('starts again once from the beginning when the group changes', async () => {
    const read = vi.spyOn(workerArtifact, 'getArtifactGroupArchive')
      .mockResolvedValueOnce(archiveReply([1, 2]))
      .mockRejectedValueOnce(aborted())
      .mockResolvedValueOnce(archiveReply([7, 8, 9], 3, 'etag-2'))
    expect([...(await readArtifactGroupArchive('w1', address)).bytes]).toEqual([7, 8, 9])
    expect(read.mock.calls.map(([, request]) => [request.offset, request.expectedArchiveEtag])).toEqual([[0n, ''], [2n, 'etag-1'], [0n, '']])
  })

  it('states the reason when the group changes a second time', async () => {
    const read = vi.spyOn(workerArtifact, 'getArtifactGroupArchive').mockRejectedValue(aborted())
    const failure = readArtifactGroupArchive('w1', address)
    await expect(failure).rejects.toBeInstanceOf(ArtifactGroupChangedError)
    await expect(failure).rejects.toThrow('Artifact group changed during download; try again.')
    expect(read).toHaveBeenCalledTimes(2)
  })

  it('does not repeat another failure', async () => {
    const read = vi.spyOn(workerArtifact, 'getArtifactGroupArchive').mockRejectedValue(new ChannelError('rpc', 'denied', { code: Code.PermissionDenied }))
    await expect(readArtifactGroupArchive('w1', address)).rejects.toThrow('denied')
    expect(read).toHaveBeenCalledTimes(1)
  })

  it.each([
    ['another archive', archiveReply([3], 3, 'etag-2')],
    ['another size', archiveReply([3], 4)],
    ['no progress', archiveReply([])],
    ['more bytes than the archive has', archiveReply([3, 4])],
  ])('refuses a later chunk with %s', async (_, second) => {
    vi.spyOn(workerArtifact, 'getArtifactGroupArchive').mockResolvedValueOnce(archiveReply([1, 2])).mockResolvedValueOnce(second)
    await expect(readArtifactGroupArchive('w1', address)).rejects.toThrow('Worker returned an invalid archive range')
  })
})

describe('downloadArtifactGroupArchive', () => {
  it('saves the file under the name that the Worker gives', async () => {
    vi.spyOn(workerArtifact, 'getArtifactGroupArchive').mockResolvedValue(archiveReply([1, 2, 3]))
    const save = vi.spyOn(fileDownload, 'saveBytesFile').mockResolvedValue(undefined as never)
    await downloadArtifactGroupArchive('w1', address)
    expect(save).toHaveBeenCalledExactlyOnceWith(new Uint8Array([1, 2, 3]), 'checkout.zip', 'application/zip', 'dialog')
  })

  it('saves nothing when the read fails', async () => {
    vi.spyOn(workerArtifact, 'getArtifactGroupArchive').mockRejectedValue(new Error('offline'))
    const save = vi.spyOn(fileDownload, 'saveBytesFile').mockResolvedValue(undefined as never)
    await expect(downloadArtifactGroupArchive('w1', address)).rejects.toThrow('offline')
    expect(save).not.toHaveBeenCalled()
  })
})
