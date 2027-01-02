import type { NumberedFileLine } from '~/components/chat/model/readFileResult'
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

/** The file changed between two requests of one read. The next read of the file can succeed. */
export class FileChangedError extends Error {
  override readonly name = 'FileChangedError'

  constructor() {
    super('The file changed while it was read')
  }
}

/**
 * How many page requests run at the same time.
 * A worker whose operator configured a small message size splits one preview into
 * hundreds of pages, and a serial loop pays a full round trip for each of them.
 * The window caps how much of the channel one preview takes from the rest of the
 * application.
 */
const PAGE_CONCURRENCY = 4

/** Split decoded file text into 1-based numbered lines, stripping trailing `\r` on CRLF lines and dropping a trailing empty line after a final `\n`. */
export function splitNumberedLines(text: string): NumberedFileLine[] {
  if (!text)
    return []
  const split = text.split('\n')
  if (split.length > 0 && split.at(-1) === '')
    split.pop()
  return split.map((line, i) => ({
    num: i + 1,
    text: line.endsWith('\r')
      ? line.slice(0, -1)
      : line,
  }))
}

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
      throw new FileChangedError()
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
        throw new FileChangedError()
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

export interface WorkerFileWindowLine {
  num: number
  text: string
}

export interface WorkerFileWindowResult {
  readonly lines: WorkerFileWindowLine[]
  readonly startByteOffset: number
  readonly endByteOffset: number
  readonly startLine: number
  readonly endLine: number
  readonly totalSize: bigint
  readonly modTime: string
}

function isUtf8ContinuationByte(byte: number): boolean {
  return (byte & 0xC0) === 0x80
}

/**
 * Read a line-aligned byte window centered around `aroundByteOffset` for a file
 * larger than the 1 MiB prefix preview limit, looping paged `ReadFile` calls
 * while enforcing `modTime`/`totalSize` consistency and computing true 1-based
 * `NumberedFileLine.num` values anchored at `targetLine`.
 */
export async function readWorkerFileWindow(options: {
  workerId: string
  path: string
  aroundByteOffset: number
  matchEndByteOffset?: number | undefined
  targetLine: number
  windowBytes?: number | undefined
  signal?: AbortSignal | undefined
}): Promise<WorkerFileWindowResult> {
  const {
    workerId,
    path,
    aroundByteOffset,
    targetLine,
    signal,
  } = options
  const rawWindowBytes = options.windowBytes ?? 256 * 1024
  if (!Number.isSafeInteger(rawWindowBytes) || rawWindowBytes <= 0)
    throw new Error('The file window limit is invalid')
  const windowBytes = rawWindowBytes
  const safeAround = Math.max(0, Math.floor(aroundByteOffset))
  const safeMatchEnd = Math.max(safeAround, Math.floor(options.matchEndByteOffset ?? safeAround))
  const half = Math.floor(windowBytes / 2)

  const initialStart = Math.max(0, safeAround - half)
  const requestedEnd = Math.max(safeMatchEnd + 1, initialStart + windowBytes)

  signal?.throwIfAborted()
  const firstPage = await workerFile.readFile(workerId, {
    path,
    offset: BigInt(initialStart),
    limit: BigInt(Math.min(PAGE_BYTES, requestedEnd - initialStart)),
  }, signal ? { signal } : undefined)
  signal?.throwIfAborted()

  if (firstPage.totalSize < 0n)
    throw new Error('The file has an invalid size')

  const totalSizeNum = Number(firstPage.totalSize)
  const clampedStart = Math.min(initialStart, totalSizeNum)
  const clampedEnd = Math.min(requestedEnd, totalSizeNum)
  const targetLen = Math.max(0, clampedEnd - clampedStart)

  const buf = new Uint8Array(targetLen)
  const firstCopyLen = Math.min(firstPage.content.length, targetLen)
  buf.set(firstPage.content.subarray(0, firstCopyLen), 0)
  let filled = firstCopyLen

  if (filled < targetLen) {
    const pageSize = Math.max(1, Math.min(PAGE_BYTES, firstCopyLen > 0 ? firstCopyLen : PAGE_BYTES))
    const ranges: Array<{ start: number, end: number }> = []
    for (let start = filled; start < targetLen; start += pageSize) {
      ranges.push({
        start,
        end: Math.min(start + pageSize, targetLen),
      })
    }
    const pages = new AbortController()
    const forwardAbort = () => {
      if (!pages.signal.aborted)
        pages.abort(signal?.reason)
    }
    signal?.addEventListener('abort', forwardAbort, { once: true })

    let nextIdx = 0
    let shortEofOffset = targetLen
    const readRange = async (range: { start: number, end: number }): Promise<void> => {
      let localOffset = range.start
      while (localOffset < range.end && localOffset < shortEofOffset) {
        signal?.throwIfAborted()
        const page = await workerFile.readFile(workerId, {
          path,
          offset: BigInt(clampedStart + localOffset),
          limit: BigInt(range.end - localOffset),
        }, { signal: pages.signal })
        signal?.throwIfAborted()
        if (page.totalSize !== firstPage.totalSize || (page.modTime && firstPage.modTime && page.modTime !== firstPage.modTime)) {
          throw new FileChangedError()
        }
        if (page.content.length === 0) {
          shortEofOffset = Math.min(shortEofOffset, localOffset)
          break
        }
        const toCopy = Math.min(page.content.length, range.end - localOffset)
        buf.set(page.content.subarray(0, toCopy), localOffset)
        localOffset += toCopy
      }
    }
    const worker = async (): Promise<void> => {
      while (nextIdx < ranges.length && !pages.signal.aborted) {
        const range = ranges[nextIdx++]
        if (!range)
          break
        await readRange(range)
      }
    }
    try {
      await Promise.all(Array.from({ length: Math.min(PAGE_CONCURRENCY, ranges.length) }, () => worker()))
      filled = Math.min(targetLen, shortEofOffset)
    }
    catch (err) {
      if (!pages.signal.aborted)
        pages.abort(err)
      throw err
    }
    finally {
      signal?.removeEventListener('abort', forwardAbort)
    }
  }

  const rawBytes = buf.subarray(0, filled)
  const rawEndOffset = clampedStart + rawBytes.length

  // Align leading edge to a valid UTF-8 codepoint boundary.
  let trimStart = 0
  if (clampedStart > 0) {
    while (trimStart < rawBytes.length && isUtf8ContinuationByte(rawBytes[trimStart]!)) {
      trimStart++
    }
  }

  // Align trailing edge so we never split a trailing multi-byte UTF-8 sequence.
  let trimEnd = rawBytes.length
  if (rawEndOffset < totalSizeNum && trimEnd > trimStart) {
    let leadIdx = trimEnd - 1
    while (leadIdx > trimStart && isUtf8ContinuationByte(rawBytes[leadIdx]!)) {
      leadIdx--
    }
    const leadByte = rawBytes[leadIdx]!
    let expectedLen = 1
    if ((leadByte & 0xE0) === 0xC0)
      expectedLen = 2
    else if ((leadByte & 0xF0) === 0xE0)
      expectedLen = 3
    else if ((leadByte & 0xF8) === 0xF0)
      expectedLen = 4
    if (leadIdx + expectedLen > trimEnd) {
      trimEnd = leadIdx
    }
  }

  // Trim leading partial line at the first '\n' ONLY when startOffset > 0 and firstNewline < aroundByteOffset.
  if (clampedStart + trimStart > 0) {
    let firstNl = -1
    for (let i = trimStart; i < trimEnd; i++) {
      if (rawBytes[i] === 0x0A) {
        firstNl = i
        break
      }
    }
    if (firstNl !== -1 && clampedStart + firstNl < safeAround) {
      trimStart = firstNl + 1
    }
  }

  // Trim trailing partial line at the last '\n' ONLY when endOffset < totalSize and lastNewline >= matchEndByteOffset.
  if (clampedStart + trimEnd < totalSizeNum) {
    let lastNl = -1
    for (let i = trimEnd - 1; i >= trimStart; i--) {
      if (rawBytes[i] === 0x0A) {
        lastNl = i
        break
      }
    }
    if (lastNl !== -1 && clampedStart + lastNl >= safeMatchEnd) {
      trimEnd = lastNl
    }
  }

  const finalStartOffset = clampedStart + trimStart
  const finalEndOffset = clampedStart + trimEnd
  const slice = rawBytes.subarray(trimStart, trimEnd)

  // Count newlines strictly before safeAround within the trimmed slice to anchor 1-based line numbers.
  const matchRelOffset = Math.max(0, Math.min(slice.length, safeAround - finalStartOffset))
  let newlinesBeforeMatch = 0
  for (let i = 0; i < matchRelOffset; i++) {
    if (slice[i] === 0x0A)
      newlinesBeforeMatch++
  }

  const startLine = Math.max(1, targetLine - newlinesBeforeMatch)
  const decoded = new TextDecoder().decode(slice)
  const rawLines = decoded.length === 0 ? [] : decoded.split('\n')
  if (rawLines.length > 0 && rawLines.at(-1) === '' && finalEndOffset === totalSizeNum && decoded.endsWith('\n')) {
    rawLines.pop()
  }

  const lines: WorkerFileWindowLine[] = rawLines.map((line, i) => ({
    num: startLine + i,
    text: line.endsWith('\r') ? line.slice(0, -1) : line,
  }))
  const endLine = lines.length > 0 ? lines[lines.length - 1]!.num : startLine

  return {
    lines,
    startByteOffset: finalStartOffset,
    endByteOffset: finalEndOffset,
    startLine,
    endLine,
    totalSize: firstPage.totalSize,
    modTime: firstPage.modTime,
  }
}
