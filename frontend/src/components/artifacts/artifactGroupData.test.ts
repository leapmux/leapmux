import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ArtifactGroupNodeSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { ArtifactKind, GetArtifactGroupArchiveResponseSchema, GetArtifactGroupTreeResponseSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ChannelError } from '~/lib/channelError'
import * as fileDownload from '~/lib/fileDownload'
import { deferred } from '~/test-support/async'
import {
  artifactGroupAddress,
  ArtifactGroupChangedError,
  artifactGroupLeaves,
  downloadArtifactGroupArchive,
  groupContentLabel,
  groupCountsLabel,
  groupEntryName,
  isUnloadedFolder,
  MAX_ARTIFACT_GROUP_ARCHIVE_BYTES,
  readArtifactGroupArchive,
  readArtifactGroupTree,
} from './artifactGroupData'
import { createGroupArchiveDownload } from './createGroupArchiveDownload'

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

  it('reports whether the reply truncated direct children', async () => {
    vi.spyOn(workerArtifact, 'getArtifactGroupTree').mockResolvedValueOnce(
      treeReply({ group: { groupId: 'g1' }, nodes: [leaf('a.md')], truncated: true, directChildrenTruncated: true }),
    )
    const tree = await readArtifactGroupTree('w1', address)
    expect(tree.truncated).toBe(true)
    expect(tree.directChildrenTruncated).toBe(true)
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
    ['zero total size', archiveReply([1], 0)],
    ['total size past cap', archiveReply([1], MAX_ARTIFACT_GROUP_ARCHIVE_BYTES + 1)],
  ])('refuses a first chunk with %s', async (_, first) => {
    vi.spyOn(workerArtifact, 'getArtifactGroupArchive').mockResolvedValueOnce(first)
    await expect(readArtifactGroupArchive('w1', address)).rejects.toThrow('Worker returned an invalid archive range')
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

describe('createGroupArchiveDownload', () => {
  it('aborts an in-flight download and clears error state when the target changes', async () => {
    const pending = deferred<ReturnType<typeof archiveReply>>()
    const read = vi.spyOn(workerArtifact, 'getArtifactGroupArchive')
      .mockReturnValueOnce(pending.promise)
      .mockRejectedValueOnce(new Error('offline'))
    const save = vi.spyOn(fileDownload, 'saveBytesFile').mockResolvedValue(undefined as never)
    const [workerId, setWorkerId] = createSignal<string | undefined>('w1')
    const [target, setTarget] = createSignal(address)

    let dispose!: () => void
    let action!: ReturnType<typeof createGroupArchiveDownload>
    createRoot((d) => {
      dispose = d
      action = createGroupArchiveDownload({ workerId, address: target })
    })
    try {
      const firstRun = action.download()
      expect(action.downloading()).toBe(true)
      const firstSignal = read.mock.calls[0]![2]?.signal
      expect(firstSignal?.aborted).toBe(false)

      setTarget(artifactGroupAddress('g2', { case: 'library', value: true }))
      await Promise.resolve()
      expect(firstSignal?.aborted).toBe(true)
      expect(action.downloading()).toBe(false)
      expect(action.error()).toBe('')

      pending.resolve(archiveReply([1, 2, 3]))
      await firstRun
      expect(save).not.toHaveBeenCalled()

      await action.download()
      expect(action.error()).toBe('The archive download failed. Try again.')

      setWorkerId('w2')
      await Promise.resolve()
      expect(action.error()).toBe('')
    }
    finally {
      dispose()
    }
  })
})
