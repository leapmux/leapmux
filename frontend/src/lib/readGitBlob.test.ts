import { sha1 } from '@noble/hashes/legacy.js'
import { bytesToHex } from '@noble/hashes/utils.js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerGit } from '~/api/workerRpc'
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
