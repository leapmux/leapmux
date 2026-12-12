import { sha1 } from '@noble/hashes/legacy.js'
import { bytesToHex } from '@noble/hashes/utils.js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerGit } from '~/api/workerRpc'
import { FILE_READ_LIMIT_BYTES } from '~/generated/contracts/file-read'
import { GitFileRef } from '~/generated/proto/leapmux/v1/git_pb'
import { readSelectedGitBlob } from './readGitBlob'

vi.mock('~/api/workerRpc', () => ({
  workerGit: {
    readGitFile: vi.fn(),
  },
}))

const encoder = new TextEncoder()
const bytes = encoder.encode('abcdef')
const oid = bytesToHex(sha1(encoder.encode('blob 6\0abcdef')))
const selection = {
  workerId: 'worker',
  path: '/repo/test.html',
  ref: GitFileRef.HEAD,
  oid,
  totalSize: 6n,
}
const read = vi.mocked(workerGit.readGitFile)
const signal = () => new AbortController().signal

describe('readSelectedGitBlob', () => {
  beforeEach(() => {
    read.mockReset()
  })

  it('rejects a selection over the limit before reading', async () => {
    await expect(readSelectedGitBlob({
      selection: { ...selection, totalSize: 1025n },
      maxBytes: 1024,
      signal: signal(),
    })).rejects.toThrow('The selected Git file exceeds the 1.0 KiB size limit.')
    expect(read).not.toHaveBeenCalled()
  })

  it('pins the first independent request and verifies all bytes', async () => {
    read.mockImplementation(async (_, request) => {
      const offset = Number(request.offset)
      expect(request.expectedBlobOid).toBe(oid)
      return {
        $typeName: 'leapmux.v1.ReadGitFileResponse',
        path: selection.path,
        exists: true,
        blobOid: oid,
        totalSize: 6n,
        content: bytes.slice(offset, offset + 2),
      }
    })
    const downloaded = await readSelectedGitBlob({
      selection,
      maxBytes: 6,
      signal: signal(),
    })
    expect(Array.from(downloaded)).toEqual(Array.from(bytes))
    expect(read.mock.calls.map(call => call[1].offset)).toEqual([0n, 2n, 4n])
  })

  it('requests the entire selected file when it fits on the channel', async () => {
    const content = new Uint8Array(FILE_READ_LIMIT_BYTES + 1).fill(65)
    const totalSize = BigInt(content.length)
    const blobOid = bytesToHex(sha1.create().update(encoder.encode(`blob ${content.length}\0`)).update(content).digest())
    read.mockImplementation(async (_, request) => {
      const start = Number(request.offset)
      expect(request.expectedBlobOid).toBe(blobOid)
      return {
        $typeName: 'leapmux.v1.ReadGitFileResponse',
        path: selection.path,
        exists: true,
        blobOid,
        totalSize,
        content: content.slice(start, start + Number(request.limit)),
      }
    })
    const downloaded = await readSelectedGitBlob({
      selection: { ...selection, oid: blobOid, totalSize },
      maxBytes: content.length,
      signal: signal(),
    })
    expect(downloaded).toEqual(content)
    expect(read).toHaveBeenCalledOnce()
  })

  it('rejects even a complete response when the bytes do not match the object ID', async () => {
    read.mockResolvedValue({
      $typeName: 'leapmux.v1.ReadGitFileResponse',
      path: selection.path,
      exists: true,
      blobOid: oid,
      totalSize: 6n,
      content: encoder.encode('ABCDEF'),
    })
    await expect(readSelectedGitBlob({
      selection,
      maxBytes: 6,
      signal: signal(),
    })).rejects.toThrow('did not match')
  })
})
