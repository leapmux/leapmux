import type { GitFileRef } from '~/generated/proto/leapmux/v1/git_pb'
import { sha1 } from '@noble/hashes/legacy.js'
import { sha256 } from '@noble/hashes/sha2.js'
import { bytesToHex } from '@noble/hashes/utils.js'
import { workerGit } from '~/api/workerRpc'
import { formatBytes } from '~/lib/formatBytes'

export interface SelectedGitBlob {
  workerId: string
  path: string
  ref: GitFileRef
  /** The base branch of `MERGE_BASE`. Empty means the default base. */
  baseRef?: string
  oid: string
  totalSize: bigint
}

export async function readSelectedGitBlob(options: {
  selection: SelectedGitBlob
  maxBytes: number
  signal: AbortSignal
  firstChunk?: Uint8Array
  onProgress?: (received: number, total: number) => void
}): Promise<Uint8Array<ArrayBuffer>> {
  const { selection, maxBytes, signal, firstChunk, onProgress } = options
  if (!/^(?:[a-f\d]{40}|[a-f\d]{64})$/u.test(selection.oid))
    throw new Error('Git did not return the selected object ID.')
  if (selection.totalSize < 0n || selection.totalSize > BigInt(maxBytes))
    throw new Error(`The selected Git file exceeds the ${formatBytes(maxBytes)} size limit.`)
  const total = Number(selection.totalSize)
  if (firstChunk !== undefined && firstChunk.length > total)
    throw new Error('Git returned an invalid range for the file.')
  signal.throwIfAborted()
  const bytes = new Uint8Array(total)
  if (firstChunk !== undefined)
    bytes.set(firstChunk)
  let offset = firstChunk?.length ?? 0
  // An independent read confirms the selected ID even for an empty object.
  let confirmEmpty = total === 0 && firstChunk === undefined
  while (confirmEmpty || offset < total) {
    confirmEmpty = false
    const limit = Math.max(1, total - offset)
    const reply = await workerGit.readGitFile(selection.workerId, {
      path: selection.path,
      ref: selection.ref,
      baseRef: selection.baseRef ?? '',
      offset: BigInt(offset),
      limit: BigInt(limit),
      expectedBlobOid: selection.oid,
    }, { signal })
    signal.throwIfAborted()
    if (!reply.exists || reply.blobOid !== selection.oid || reply.totalSize !== selection.totalSize)
      throw new Error('The selected Git file changed. Refresh it and try again.')
    if (reply.content.length > limit || reply.content.length > total - offset || (offset < total && reply.content.length === 0))
      throw new Error('Git returned an invalid range for the file.')
    bytes.set(reply.content, offset)
    offset += reply.content.length
    onProgress?.(offset, total)
    if (offset === total)
      break
  }
  const hash = selection.oid.length === 40
    ? sha1.create()
    : sha256.create()
  hash.update(new TextEncoder().encode(`blob ${total}\0`))
  hash.update(bytes)
  if (bytesToHex(hash.digest()) !== selection.oid)
    throw new Error('The Git file contents did not match the selected object ID.')
  return bytes
}
