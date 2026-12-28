import type { ReadFileRequest, ReadFileResponse } from '~/generated/proto/leapmux/v1/file_pb'
import { sha256 } from '@noble/hashes/sha2.js'
import { workerFile } from '~/api/workerRpc'
import { FILE_READ_LIMIT_BYTES } from '~/generated/contracts/file-read'

/**
 * The most bytes one page request asks for: the default size of one file read.
 *
 * A page may ask for more than the payload budget of a small channel. That is
 * safe for three reasons:
 *
 * - ReadFile caps its limit at the payload budget.
 * - Both ends of the channel accept the budget plus `innerEnvelopeHeadroomBytes`
 *   (contracts/wire.json), which carries the metadata of the response.
 * - `readRange` accepts a page that is shorter than it asked for, and asks
 *   again for the rest of its range.
 */
const PAGE_BYTES = FILE_READ_LIMIT_BYTES

/**
 * How many page requests run at the same time.
 * A worker whose operator configured a small message size splits one preview into
 * hundreds of pages, and a serial loop pays a full round trip for each of them.
 * The window caps how much of the channel one preview takes from the rest of the
 * application.
 */
const PAGE_CONCURRENCY = 4

/**
 * Send the first request of a file read, and check what the response to every such
 * request must satisfy: the file has a valid size, and the response holds no more
 * bytes than the file has. Rejects when `signal` is aborted before the request or
 * during it.
 */
async function requestFileStart(
  workerId: string,
  request: Pick<ReadFileRequest, 'path' | 'limit'> & Partial<Pick<ReadFileRequest, 'metaOnlyIfTruncated' | 'includePreviewDigest'>>,
  signal: AbortSignal | undefined,
): Promise<ReadFileResponse> {
  signal?.throwIfAborted()
  const response = await workerFile.readFile(workerId, request, signal
    ? { signal }
    : undefined)
  signal?.throwIfAborted()
  if (response.totalSize < 0n || BigInt(response.content.length) > response.totalSize)
    throw new Error('The file has an invalid size')
  return response
}

export interface WorkerFileStat {
  path: string
  totalSize: bigint
  modTime: string
}

/**
 * Read metadata for a regular file without transferring its bytes.
 * Rejects on directories, special files, missing paths, or invalid metadata.
 */
export async function statWorkerFile(options: {
  workerId: string
  path: string
  signal?: AbortSignal
}): Promise<WorkerFileStat> {
  const { workerId, path, signal } = options
  signal?.throwIfAborted()
  const response = await workerFile.statFile(workerId, {
    path,
    requireRegularFile: true,
  }, signal
    ? { signal }
    : undefined)
  signal?.throwIfAborted()
  const info = response.info
  if (!info || info.isDir || info.size < 0n)
    throw new Error('The file has an invalid size')
  return {
    path: info.path || path,
    totalSize: info.size,
    modTime: info.modTime,
  }
}

/**
 * Read the first `bytes` of a file, in one request. The response holds at most
 * `bytes` of content, and the `totalSize` of the whole file. The content can be
 * shorter than `bytes` for a file that is longer: ReadFile caps its limit at
 * the payload budget of the channel.
 */
export async function readWorkerFileHead(options: {
  workerId: string
  path: string
  bytes: number
  signal?: AbortSignal
}): Promise<ReadFileResponse> {
  const { workerId, path, bytes, signal } = options
  if (!Number.isSafeInteger(bytes) || bytes <= 0)
    throw new Error('The file read limit is invalid')
  const response = await requestFileStart(workerId, {
    path,
    limit: BigInt(bytes),
  }, signal)
  if (response.content.length > bytes)
    throw new Error('The worker returned more bytes than the read asked for')
  return response
}

/** Read a file within the preview limit. Return metadata only when the file exceeds that limit. */
export async function readWorkerFile(options: {
  workerId: string
  path: string
  maxBytes: number
  verifyPreview?: boolean
  signal?: AbortSignal
}): Promise<ReadFileResponse> {
  const { workerId, path, maxBytes, verifyPreview, signal } = options
  if (!Number.isSafeInteger(maxBytes) || maxBytes <= 0)
    throw new Error('The file preview limit is invalid')
  const response = await requestFileStart(workerId, {
    path,
    limit: BigInt(maxBytes),
    metaOnlyIfTruncated: true,
    ...(verifyPreview
      ? { includePreviewDigest: true }
      : {}),
  }, signal)
  if (response.totalSize > BigInt(maxBytes)) {
    return {
      ...response,
      content: new Uint8Array(),
    }
  }
  const validateContent = (content: Uint8Array) => {
    if (verifyPreview && (response.previewSha256.length !== 32 || !sha256(content).every((byte, index) => byte === response.previewSha256[index])))
      throw new Error('The file changed while it was read')
  }
  if (BigInt(response.content.length) === response.totalSize) {
    validateContent(response.content)
    return response
  }

  const complete = new Uint8Array(Number(response.totalSize))
  complete.set(response.content)
  const ranges: Array<{ start: number, end: number }> = []
  for (let start = response.content.length; start < complete.length; start += PAGE_BYTES) {
    ranges.push({
      start,
      end: Math.min(start + PAGE_BYTES, complete.length),
    })
  }

  // The pages share one controller, so the first failure stops the requests that
  // still run. Without it they read on against a file that already changed, and
  // their responses arrive for a result that nobody waits for.
  const pages = new AbortController()
  const forwardAbort = () => {
    if (!pages.signal.aborted)
      pages.abort(signal?.reason)
  }
  signal?.addEventListener('abort', forwardAbort, { once: true })

  /**
   * Fill one range. The loop stays inside the range because a page can answer
   * fewer bytes than the request asked for. It must never answer more: the extra
   * bytes belong to the next range, which another worker fills at the same time.
   */
  const readRange = async (range: { start: number, end: number }): Promise<void> => {
    let offset = range.start
    while (offset < range.end) {
      signal?.throwIfAborted()
      const page = await workerFile.readFile(workerId, {
        path,
        offset: BigInt(offset),
        limit: BigInt(range.end - offset),
      }, { signal: pages.signal })
      signal?.throwIfAborted()
      if (page.totalSize !== response.totalSize || (page.modTime && response.modTime && page.modTime !== response.modTime))
        throw new Error('The file changed while it was read')
      if (page.content.length === 0 || offset + page.content.length > range.end)
        throw new Error('The file could not be read completely')
      complete.set(page.content, offset)
      offset += page.content.length
    }
  }

  let next = 0
  const readRemainingRanges = async (): Promise<void> => {
    while (next < ranges.length && !pages.signal.aborted) {
      const range = ranges[next++]
      if (range === undefined)
        throw new Error('The file could not be read completely')
      await readRange(range)
    }
  }

  try {
    await Promise.all(Array.from({
      length: Math.min(PAGE_CONCURRENCY, ranges.length),
    }, () => readRemainingRanges()))
  }
  catch (error) {
    if (!pages.signal.aborted)
      pages.abort(error)
    throw error
  }
  finally {
    signal?.removeEventListener('abort', forwardAbort)
  }
  // An abort must never RESOLVE. Each worker's loop condition tests the signal,
  // so a worker parked at that test when the abort lands returns rather than
  // throws; with every worker parked there at once, `Promise.all` resolves and
  // this function would answer with the half-filled buffer it assembled --
  // a successful read whose unread ranges are still NUL bytes. The serial loop
  // this replaced could not reach that state, because it tested the signal at
  // the top of every page.
  //
  // No test covers the window, and the reason is a property of the scheduler
  // rather than an omission: a worker re-enters `readRange` in a MICROTASK after
  // its page resolves, so an abort raised from a DOM event cannot land between
  // the two, and every worker is inside `await readFile`, which rejects. This
  // line makes the guarantee hold whatever the scheduling, which is cheaper than
  // proving that no future caller creates the window.
  signal?.throwIfAborted()
  validateContent(complete)
  return { ...response, content: complete }
}
