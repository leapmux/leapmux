import { sha256 } from '@noble/hashes/sha2.js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerFile } from '~/api/workerRpc'
import { FILE_READ_LIMIT_BYTES } from '~/generated/contracts/file-read'
import { MAX_CHUNK_SIZE } from '~/generated/contracts/wire'
import { readWorkerFile, readWorkerFileHead, readWorkerFileWindow, statWorkerFile } from './readWorkerFile'

vi.mock('~/api/workerRpc', () => ({
  workerFile: {
    readFile: vi.fn(),
    statFile: vi.fn(),
  },
}))
const read = vi.mocked(workerFile.readFile)
const stat = vi.mocked(workerFile.statFile)

/** The page size the reader asks for, and the window it keeps in flight. */
const PAGE = FILE_READ_LIMIT_BYTES
const CONCURRENCY = 4
const MOD_TIME = '2026-09-11T00:00:00Z'

function response(content: Uint8Array, totalSize: bigint, modTime = MOD_TIME) {
  return {
    $typeName: 'leapmux.v1.ReadFileResponse' as const,
    path: '/file.bin',
    content,
    totalSize,
    modTime,
    previewSha256: new Uint8Array(),
  }
}

/** Bytes that state their own offset, so a page written to the wrong place shows. */
function fileBytes(length: number): Uint8Array {
  const bytes = new Uint8Array(length)
  for (let index = 0; index < length; index++)
    bytes[index] = index % 251
  return bytes
}

function readAll(bytes: Uint8Array, signal?: AbortSignal) {
  return readWorkerFile({
    workerId: 'worker',
    path: '/file.bin',
    maxBytes: bytes.length,
    // The option rejects an explicit undefined; omit when no signal was given.
    ...(signal === undefined
      ? {}
      : { signal }),
  })
}

beforeEach(() => {
  read.mockReset()
  stat.mockReset()
})

describe('readWorkerFile', () => {
  it('rejects a preview limit that is not a positive safe integer', async () => {
    for (const maxBytes of [
      0,
      -1,
      1.5,
      Number.NaN,
      Number.POSITIVE_INFINITY,
    ]) {
      await expect(readWorkerFile({ workerId: 'worker', path: '/file.bin', maxBytes })).rejects.toThrow('preview limit is invalid')
    }
    expect(read).not.toHaveBeenCalled()
  })

  it('returns metadata only when the file exceeds the preview limit', async () => {
    read.mockResolvedValue(response(new Uint8Array(), 4096n))
    const result = await readWorkerFile({ workerId: 'worker', path: '/file.bin', maxBytes: 16 })
    expect(result.content).toEqual(new Uint8Array())
    expect(read).toHaveBeenCalledOnce()
  })

  it('returns the first response when it already holds the whole file', async () => {
    const bytes = fileBytes(64)
    read.mockResolvedValue(response(bytes, BigInt(bytes.length)))
    expect((await readAll(bytes)).content).toEqual(bytes)
    expect(read).toHaveBeenCalledOnce()
  })

  it('verifies paged preview bytes even when a replacement keeps size and time', async () => {
    const original = new TextEncoder().encode('<p>First report</p>')
    const replacement = new TextEncoder().encode('<p>Other report</p>')
    const size = BigInt(original.length)
    const first = {
      ...response(original.slice(0, 3), size),
      previewSha256: sha256(original),
    }
    const open = () => readWorkerFile({
      workerId: 'worker',
      path: '/file.bin',
      maxBytes: original.length,
      verifyPreview: true,
    })
    read.mockResolvedValueOnce(first).mockResolvedValueOnce(response(original.slice(3), size))
    expect(Array.from((await open()).content)).toEqual(Array.from(original))
    expect(read.mock.calls[0]?.[1]).toMatchObject({ includePreviewDigest: true })

    expect(read.mock.calls[1]?.[1]).toEqual({
      path: '/file.bin',
      offset: 3n,
      limit: size - 3n,
    })

    read.mockResolvedValueOnce(first).mockResolvedValueOnce(response(replacement.slice(3), size))
    await expect(open()).rejects.toThrow('file changed while it was read')
  })

  it('cancels sibling pages when the Worker refuses a verified continuation', async () => {
    const bytes = fileBytes(PAGE * 2)
    read.mockResolvedValueOnce({
      ...response(bytes.slice(0, 1), BigInt(bytes.length)),
      previewSha256: sha256(bytes),
    })
      .mockRejectedValueOnce(new Error('Expected a regular file'))
      .mockImplementationOnce((_worker, _request, options) => new Promise((_resolve, reject) => {
        options?.signal?.addEventListener('abort', () => reject(options.signal?.reason), { once: true })
      }))
    await expect(readWorkerFile({
      workerId: 'worker',
      path: '/file.bin',
      maxBytes: bytes.length,
      verifyPreview: true,
    })).rejects.toThrow('Expected a regular file')
    expect(read).toHaveBeenCalledTimes(3)
    for (const [, request, options] of read.mock.calls.slice(1)) {
      expect(options?.signal?.aborted).toBe(true)
      expect(request.includePreviewDigest).toBeUndefined()
    }
  })

  it('reads the remaining pages in a bounded window and assembles them in order', async () => {
    const bytes = fileBytes(PAGE * 10)
    let inFlight = 0
    let peak = 0
    read.mockResolvedValueOnce(response(new Uint8Array(), BigInt(bytes.length)))
    read.mockImplementation(async (_worker, request) => {
      inFlight++
      peak = Math.max(peak, inFlight)
      await Promise.resolve()
      inFlight--
      const offset = Number(request.offset ?? 0n)
      return response(bytes.slice(offset, offset + Number(request.limit ?? 0n)), BigInt(bytes.length))
    })
    expect((await readAll(bytes)).content).toEqual(bytes)
    expect(peak).toBe(CONCURRENCY)
    expect(read).toHaveBeenCalledTimes(11)
    expect(read.mock.calls.slice(1).map(call => Number(call[1].offset)).sort((a, b) => a - b))
      .toEqual(Array.from({ length: 10 }, (_, index) => index * PAGE))
  })

  // The worker id routes every read and stays out of each request body.
  it('sends each read to the worker with only the file fields', async () => {
    const bytes = fileBytes(PAGE + 10)
    read
      .mockResolvedValueOnce(response(bytes.subarray(0, 10), BigInt(bytes.length)))
      .mockResolvedValueOnce(response(bytes.subarray(10), BigInt(bytes.length)))

    await expect(readAll(bytes)).resolves.toMatchObject({ content: bytes })

    expect(read.mock.calls[0]?.[0]).toBe('worker')
    expect(read.mock.calls[0]?.[1]).toEqual({
      path: '/file.bin',
      limit: BigInt(bytes.length),
      metaOnlyIfTruncated: true,
    })
    expect(read.mock.calls[1]?.[0]).toBe('worker')
    expect(read.mock.calls[1]?.[1]).toEqual({
      path: '/file.bin',
      offset: 10n,
      limit: BigInt(PAGE),
    })
  })

  // A page may ask for more than the payload budget of a small channel, and the
  // worker then caps it at that budget. The smallest budget that a worker
  // accepts is one chunk.
  it('fills a range that a short page leaves incomplete', async () => {
    const budget = MAX_CHUNK_SIZE
    const bytes = fileBytes(PAGE + 16)
    read.mockResolvedValueOnce(response(new Uint8Array(), BigInt(bytes.length)))
    read.mockImplementation(async (_worker, request) => {
      const offset = Number(request.offset ?? 0n)
      const length = Math.min(Number(request.limit ?? 0n), budget)
      return response(bytes.slice(offset, offset + length), BigInt(bytes.length))
    })
    expect((await readAll(bytes)).content).toEqual(bytes)

    // Each request after a short page asks for the rest of its own range, and
    // never past its end.
    const firstRangeOffsets = Array.from({
      length: Math.ceil(PAGE / budget),
    }, (_, index) => index * budget)
    expect(read.mock.calls.slice(1)
      .map(call => ({
        offset: Number(call[1].offset),
        limit: Number(call[1].limit),
      }))
      .sort((a, b) => a.offset - b.offset))
      .toEqual([
        ...firstRangeOffsets.map(offset => ({ offset, limit: PAGE - offset })),
        { offset: PAGE, limit: 16 },
      ])
  })

  it('stops when a page reports a different size or modification time', async () => {
    for (const changed of [
      response(fileBytes(8), 999n),
      response(fileBytes(8), 128n, '2026-09-11T00:00:01Z'),
    ]) {
      read.mockReset()
      read.mockResolvedValueOnce(response(new Uint8Array(), 128n)).mockResolvedValue(changed)
      await expect(readAll(fileBytes(128))).rejects.toThrow('changed while it was read')
    }
  })

  it('stops when a page returns no bytes', async () => {
    read.mockResolvedValue(response(new Uint8Array(), 128n))
    await expect(readAll(fileBytes(128))).rejects.toThrow('could not be read completely')
  })

  it('stops when a page overruns its own range', async () => {
    const bytes = fileBytes(PAGE * 2)
    read.mockResolvedValueOnce(response(new Uint8Array(), BigInt(bytes.length)))
    read.mockImplementation(async () => response(bytes, BigInt(bytes.length)))
    await expect(readAll(bytes)).rejects.toThrow('could not be read completely')
  })

  it('stops the pages that still run when one of them fails', async () => {
    const bytes = fileBytes(PAGE * 10)
    const signals: Array<AbortSignal | undefined> = []
    read.mockResolvedValueOnce(response(new Uint8Array(), BigInt(bytes.length)))
    read.mockImplementation(async (_worker, request, opts) => {
      signals.push(opts?.signal)
      await Promise.resolve()
      const offset = Number(request.offset ?? 0n)
      if (offset === PAGE * 2)
        throw new Error('The channel closed')
      return response(bytes.slice(offset, offset + Number(request.limit ?? 0n)), BigInt(bytes.length))
    })
    await expect(readAll(bytes)).rejects.toThrow('The channel closed')
    // The window stops rather than reading every remaining page.
    expect(read.mock.calls.length).toBeLessThan(11)
    expect(signals.every(signal => signal?.aborted)).toBe(true)
  })

  it('throws before it reads when the caller already aborted', async () => {
    const controller = new AbortController()
    controller.abort()
    await expect(readAll(fileBytes(64), controller.signal)).rejects.toMatchObject({ name: 'AbortError' })
    expect(read).not.toHaveBeenCalled()
  })

  it('stops the pages when the caller aborts during the read', async () => {
    const bytes = fileBytes(PAGE * 10)
    const controller = new AbortController()
    read.mockResolvedValueOnce(response(new Uint8Array(), BigInt(bytes.length)))
    read.mockImplementation(async (_worker, request) => {
      controller.abort()
      await Promise.resolve()
      const offset = Number(request.offset ?? 0n)
      return response(bytes.slice(offset, offset + Number(request.limit ?? 0n)), BigInt(bytes.length))
    })
    await expect(readAll(bytes, controller.signal)).rejects.toMatchObject({ name: 'AbortError' })
    expect(read.mock.calls.length).toBeLessThan(11)
  })
})

describe('readWorkerFileHead', () => {
  it('reads the first bytes of a longer file in one request', async () => {
    const head = fileBytes(16)
    read.mockResolvedValue(response(head, 100n))

    const result = await readWorkerFileHead({ workerId: 'worker', path: '/file.bin', bytes: 16 })

    expect(result.content).toEqual(head)
    expect(result.totalSize).toBe(100n)
    expect(read).toHaveBeenCalledOnce()
    // No `metaOnlyIfTruncated`: the worker must send the head of a file above the limit.
    expect(read).toHaveBeenCalledWith('worker', { path: '/file.bin', limit: 16n }, undefined)
  })

  it('returns a whole file that is shorter than the head', async () => {
    const whole = fileBytes(5)
    read.mockResolvedValue(response(whole, 5n))

    const result = await readWorkerFileHead({ workerId: 'worker', path: '/file.bin', bytes: 16 })

    expect(result.content).toEqual(whole)
    expect(result.totalSize).toBe(5n)
  })

  it('accepts a head that the channel cut short', async () => {
    // ReadFile caps its limit at the payload budget of the channel.
    read.mockResolvedValue(response(fileBytes(8), 100n))

    const result = await readWorkerFileHead({ workerId: 'worker', path: '/file.bin', bytes: 16 })

    expect(result.content).toHaveLength(8)
  })

  it('rejects a limit that is not a positive safe integer, and sends no request', async () => {
    for (const bytes of [
      0,
      -1,
      1.5,
      Number.NaN,
      Number.POSITIVE_INFINITY,
    ]) {
      await expect(readWorkerFileHead({ workerId: 'worker', path: '/file.bin', bytes })).rejects.toThrow('read limit is invalid')
    }
    expect(read).not.toHaveBeenCalled()
  })

  it('rejects for a signal that is aborted at the call, and sends no request', async () => {
    const controller = new AbortController()
    controller.abort()

    await expect(readWorkerFileHead({
      workerId: 'worker',
      path: '/file.bin',
      bytes: 16,
      signal: controller.signal,
    })).rejects.toMatchObject({ name: 'AbortError' })

    expect(read).not.toHaveBeenCalled()
  })

  it('passes its signal to the request, and rejects when it aborts during the read', async () => {
    const controller = new AbortController()
    read.mockImplementation(async () => {
      controller.abort()
      return response(fileBytes(16), 100n)
    })

    await expect(readWorkerFileHead({
      workerId: 'worker',
      path: '/file.bin',
      bytes: 16,
      signal: controller.signal,
    })).rejects.toMatchObject({ name: 'AbortError' })

    expect(read).toHaveBeenCalledWith('worker', { path: '/file.bin', limit: 16n }, { signal: controller.signal })
  })

  it('rejects a response with an invalid size', async () => {
    read.mockResolvedValueOnce(response(fileBytes(16), 8n))
    await expect(readWorkerFileHead({ workerId: 'worker', path: '/file.bin', bytes: 16 })).rejects.toThrow('invalid size')

    read.mockResolvedValueOnce(response(fileBytes(4), -1n))
    await expect(readWorkerFileHead({ workerId: 'worker', path: '/file.bin', bytes: 16 })).rejects.toThrow('invalid size')
  })

  it('rejects a response that holds more bytes than it asked for', async () => {
    read.mockResolvedValue(response(fileBytes(32), 100n))

    await expect(readWorkerFileHead({ workerId: 'worker', path: '/file.bin', bytes: 16 })).rejects.toThrow('more bytes than')
  })

  it('rejects when the request fails', async () => {
    read.mockRejectedValue(new Error('the worker is unavailable'))

    await expect(readWorkerFileHead({ workerId: 'worker', path: '/file.bin', bytes: 16 })).rejects.toThrow('the worker is unavailable')
  })
})

describe('statWorkerFile', () => {
  function statResponse(overrides: { path?: string, size?: bigint, modTime?: string, isDir?: boolean } = {}) {
    return {
      $typeName: 'leapmux.v1.StatFileResponse' as const,
      canonicalPath: overrides.path ?? '/file.png',
      info: {
        $typeName: 'leapmux.v1.FileInfo' as const,
        name: 'file.png',
        path: overrides.path ?? '/file.png',
        isDir: overrides.isDir ?? false,
        size: overrides.size ?? 128n,
        modTime: overrides.modTime ?? MOD_TIME,
        permissions: '-rw-r--r--',
        hidden: false,
      },
    }
  }

  it('returns path, totalSize, and modTime for a regular file', async () => {
    stat.mockResolvedValueOnce(statResponse({ path: '/resolved/file.png', size: 256n, modTime: MOD_TIME }))

    const result = await statWorkerFile({ workerId: 'worker', path: '/file.png' })

    expect(result).toEqual({
      path: '/resolved/file.png',
      totalSize: 256n,
      modTime: MOD_TIME,
    })
    expect(stat).toHaveBeenCalledWith('worker', { path: '/file.png', requireRegularFile: true }, undefined)
  })

  it('falls back to the requested path when info.path is empty', async () => {
    stat.mockResolvedValueOnce(statResponse({ path: '' }))

    const result = await statWorkerFile({ workerId: 'worker', path: '/fallback.png' })

    expect(result.path).toBe('/fallback.png')
  })

  it('passes its signal and rejects when aborted before or during stat', async () => {
    const preAborted = new AbortController()
    preAborted.abort()
    await expect(statWorkerFile({ workerId: 'worker', path: '/file.png', signal: preAborted.signal })).rejects.toMatchObject({ name: 'AbortError' })
    expect(stat).not.toHaveBeenCalled()

    const during = new AbortController()
    stat.mockImplementationOnce(async () => {
      during.abort()
      return statResponse()
    })
    await expect(statWorkerFile({ workerId: 'worker', path: '/file.png', signal: during.signal })).rejects.toMatchObject({ name: 'AbortError' })
    expect(stat).toHaveBeenCalledWith('worker', { path: '/file.png', requireRegularFile: true }, { signal: during.signal })
  })

  it('rejects missing metadata, directories, and negative sizes, accepts empty files, and propagates errors', async () => {
    stat.mockResolvedValueOnce({ $typeName: 'leapmux.v1.StatFileResponse', canonicalPath: '' })
    await expect(statWorkerFile({ workerId: 'worker', path: '/file.png' })).rejects.toThrow('invalid size')

    stat.mockResolvedValueOnce(statResponse({ isDir: true }))
    await expect(statWorkerFile({ workerId: 'worker', path: '/dir' })).rejects.toThrow('invalid size')

    stat.mockResolvedValueOnce(statResponse({ size: -1n }))
    await expect(statWorkerFile({ workerId: 'worker', path: '/file.png' })).rejects.toThrow('invalid size')

    stat.mockResolvedValueOnce(statResponse({ size: 0n }))
    await expect(statWorkerFile({ workerId: 'worker', path: '/empty.png' })).resolves.toEqual({
      path: '/file.png',
      totalSize: 0n,
      modTime: MOD_TIME,
    })

    stat.mockRejectedValueOnce(new Error('worker offline'))
    await expect(statWorkerFile({ workerId: 'worker', path: '/file.png' })).rejects.toThrow('worker offline')
  })
})

describe('readWorkerFileWindow', () => {
  it('reads a line-aligned UTF-8 window past 1 MiB with accurate 1-based line numbers', async () => {
    const enc = new TextEncoder()
    const line2 = 'second line with 한글\n'
    const line3 = 'target line with needle here\n'
    const line4 = 'trailing-partial'
    const windowBytes = 4096
    const half = Math.floor(windowBytes / 2)
    const line2Bytes = enc.encode(line2).length
    const leadBytes = half - line2Bytes - 17
    const line1 = `${'a'.repeat(leadBytes - 1)}\n`
    const fullWindow = enc.encode(line1 + line2 + line3 + line4)
    const expectedStart = 2_000_000
    const matchByte = expectedStart + half
    const totalSize = BigInt(expectedStart + fullWindow.length + 500)

    read.mockImplementation(async (_wid, req) => {
      const reqOff = Number(req.offset ?? 0n)
      if (reqOff >= expectedStart + fullWindow.length)
        return response(new Uint8Array(), totalSize)
      const rel = Math.max(0, reqOff - expectedStart)
      return response(fullWindow.subarray(rel), totalSize)
    })

    const win = await readWorkerFileWindow({
      workerId: 'worker',
      path: '/repo/huge.log',
      aroundByteOffset: matchByte,
      matchEndByteOffset: matchByte + 6,
      targetLine: 50_000,
      windowBytes,
    })

    // First and last partial lines are trimmed because startOffset > 0 and endOffset < totalSize.
    expect(win.lines).toEqual([
      { num: 49_999, text: 'second line with 한글' },
      { num: 50_000, text: 'target line with needle here' },
    ])
    expect(win.startLine).toBe(49_999)
    expect(win.endLine).toBe(50_000)
  })

  it('reads a 2 MiB file match at byte 1,500,000 with targetLine 45,400', async () => {
    const enc = new TextEncoder()
    const totalBytes = 2 * 1024 * 1024
    const windowBytes = 512
    const matchByte = 1_500_000
    const initialStart = matchByte - windowBytes / 2
    const chunkText = `${'x'.repeat(200)}\nline before\nneedle match line\nline after\n${'y'.repeat(200)}`
    const chunk = enc.encode(chunkText)
    // Position needle inside 'needle match line' right at matchByte (offset 256 inside chunk).
    const needleRel = chunkText.indexOf('needle')
    const baseOffset = matchByte - needleRel

    read.mockImplementation(async (_wid, req) => {
      const off = Number(req.offset ?? 0n)
      const lim = Number(req.limit ?? 0n)
      const slice = new Uint8Array(Math.min(lim, totalBytes - off)).fill(0x7A) // 'z'
      const copyStart = Math.max(off, baseOffset)
      const copyEnd = Math.min(off + slice.length, baseOffset + chunk.length)
      if (copyEnd > copyStart) {
        slice.set(chunk.subarray(copyStart - baseOffset, copyEnd - baseOffset), copyStart - off)
      }
      return response(slice, BigInt(totalBytes))
    })

    const win = await readWorkerFileWindow({
      workerId: 'worker',
      path: '/repo/two-mib.log',
      aroundByteOffset: matchByte,
      matchEndByteOffset: matchByte + 6,
      targetLine: 45_400,
      windowBytes,
    })

    expect(win.startByteOffset).toBeGreaterThan(initialStart)
    expect(win.lines).toEqual([
      { num: 45_399, text: 'line before' },
      { num: 45_400, text: 'needle match line' },
      { num: 45_401, text: 'line after' },
    ])
    expect(win.startLine).toBe(45_399)
    expect(win.endLine).toBe(45_401)
  })

  it('preserves a single long line exceeding windowBytes at num = targetLine', async () => {
    const enc = new TextEncoder()
    const total = enc.encode(`${'a'.repeat(500)}NEEDLE${'b'.repeat(500)}`)
    read.mockImplementation(async (_wid, req) => {
      const off = Number(req.offset ?? 0n)
      const lim = Number(req.limit ?? 0n)
      return response(total.subarray(off, off + lim), BigInt(total.length))
    })

    const win = await readWorkerFileWindow({
      workerId: 'worker',
      path: '/repo/minified.js',
      aroundByteOffset: 500,
      matchEndByteOffset: 506,
      targetLine: 17,
      windowBytes: 128,
    })

    expect(win.lines).toHaveLength(1)
    expect(win.lines[0]!.num).toBe(17)
    expect(win.lines[0]!.text).toContain('NEEDLE')
  })

  it('preserves complete Line 1 when the window starts at byte 0 with targetLine > 1', async () => {
    const enc = new TextEncoder()
    const file = enc.encode(`first line\nsecond line\nthird target line\nfourth line\n${'z'.repeat(1000)}`)
    const matchOff = new TextDecoder().decode(file).indexOf('target')
    read.mockImplementation(async (_wid, req) => {
      const off = Number(req.offset ?? 0n)
      const lim = Number(req.limit ?? 0n)
      return response(file.subarray(off, off + lim), BigInt(file.length))
    })

    const win = await readWorkerFileWindow({
      workerId: 'worker',
      path: '/repo/bof.txt',
      aroundByteOffset: matchOff,
      matchEndByteOffset: matchOff + 6,
      targetLine: 3,
      windowBytes: 128,
    })

    expect(win.startByteOffset).toBe(0)
    expect(win.startLine).toBe(1)
    expect(win.lines[0]).toEqual({ num: 1, text: 'first line' })
    expect(win.lines[2]).toEqual({ num: 3, text: 'third target line' })
  })

  it('preserves the final line when the window reaches totalSize with no trailing newline', async () => {
    const enc = new TextEncoder()
    const prefix = `${'p'.repeat(200)}\n`
    const body = 'penultimate line\nfinal line without newline'
    const file = enc.encode(prefix + body)
    const matchOff = prefix.length + 'penultimate line\n'.length + 6
    read.mockImplementation(async (_wid, req) => {
      const off = Number(req.offset ?? 0n)
      const lim = Number(req.limit ?? 0n)
      return response(file.subarray(off, off + lim), BigInt(file.length))
    })

    const win = await readWorkerFileWindow({
      workerId: 'worker',
      path: '/repo/eof.txt',
      aroundByteOffset: matchOff,
      matchEndByteOffset: matchOff + 4,
      targetLine: 3,
      windowBytes: 128,
    })

    expect(win.endByteOffset).toBe(file.length)
    expect(win.lines.at(-1)).toEqual({ num: 3, text: 'final line without newline' })
  })

  it('handles aroundByteOffset = 0 and aroundByteOffset >= totalSize cleanly', async () => {
    const enc = new TextEncoder()
    const file = enc.encode('alpha\nbeta\ngamma')
    read.mockImplementation(async (_wid, req) => {
      const off = Number(req.offset ?? 0n)
      const lim = Number(req.limit ?? 0n)
      return response(file.subarray(off, off + lim), BigInt(file.length))
    })

    const atZero = await readWorkerFileWindow({
      workerId: 'worker',
      path: '/repo/small.txt',
      aroundByteOffset: 0,
      targetLine: 1,
      windowBytes: 64,
    })
    expect(atZero.startByteOffset).toBe(0)
    expect(atZero.lines).toEqual([
      { num: 1, text: 'alpha' },
      { num: 2, text: 'beta' },
      { num: 3, text: 'gamma' },
    ])

    const pastEof = await readWorkerFileWindow({
      workerId: 'worker',
      path: '/repo/small.txt',
      aroundByteOffset: file.length + 50,
      targetLine: 99,
      windowBytes: 64,
    })
    expect(pastEof.lines).toEqual([])
    expect(pastEof.startByteOffset).toBe(file.length)
    expect(pastEof.endByteOffset).toBe(file.length)
  })

  it('rejects non-positive or non-integer windowBytes without issuing any RPC', async () => {
    for (const windowBytes of [0, -1, -4096, 1.5, Number.NaN, Number.POSITIVE_INFINITY]) {
      await expect(readWorkerFileWindow({
        workerId: 'worker',
        path: '/repo/file.txt',
        aroundByteOffset: 100,
        targetLine: 5,
        windowBytes,
      })).rejects.toThrow('file window limit is invalid')
    }
    expect(read).not.toHaveBeenCalled()
  })

  it('aborts cleanly before and during paged window reads', async () => {
    const preAborted = new AbortController()
    preAborted.abort()
    await expect(readWorkerFileWindow({
      workerId: 'worker',
      path: '/repo/file.txt',
      aroundByteOffset: 100,
      targetLine: 5,
      windowBytes: 128,
      signal: preAborted.signal,
    })).rejects.toMatchObject({ name: 'AbortError' })
    expect(read).not.toHaveBeenCalled()

    const midAbort = new AbortController()
    const file = new TextEncoder().encode('x'.repeat(1000))
    read.mockImplementationOnce(async () => {
      midAbort.abort()
      return response(file.subarray(0, 32), BigInt(file.length))
    })
    await expect(readWorkerFileWindow({
      workerId: 'worker',
      path: '/repo/file.txt',
      aroundByteOffset: 200,
      targetLine: 10,
      windowBytes: 256,
      signal: midAbort.signal,
    })).rejects.toMatchObject({ name: 'AbortError' })
    expect(read).toHaveBeenCalledOnce()
  })

  it('aligns multi-byte UTF-8 boundaries on both leading and trailing edges without replacement characters', async () => {
    const enc = new TextEncoder()
    // Each Korean char is 3 UTF-8 bytes; craft a file where initialStart and rawEndOffset
    // both land mid-codepoint on a single long line (no '\n') so UTF-8 trimming is exercised directly.
    const file = enc.encode('가나다라마바사아자차카타파하'.repeat(40))
    // Offset 100 -> initialStart = 100 - 31 = 69 (multiple of 3), so use aroundByteOffset = 101 -> initialStart = 70 (continuation byte 1 of a 3-byte char)
    // and rawEndOffset = 70 + 62 = 132 (Wait: 62 bytes => 70 + 62 = 132, use windowBytes = 61 => rawEndOffset = 70 + 61 = 131, mid-codepoint!).
    read.mockImplementation(async (_wid, req) => {
      const off = Number(req.offset ?? 0n)
      const lim = Number(req.limit ?? 0n)
      return response(file.subarray(off, off + lim), BigInt(file.length))
    })

    const win = await readWorkerFileWindow({
      workerId: 'worker',
      path: '/repo/korean.txt',
      aroundByteOffset: 100,
      matchEndByteOffset: 103,
      targetLine: 4,
      windowBytes: 61,
    })

    expect(win.lines).toHaveLength(1)
    expect(win.lines[0]!.text).not.toContain('\uFFFD')
    expect(win.startByteOffset % 3).toBe(0)
    expect(win.endByteOffset % 3).toBe(0)
  })

  it('loops paged ReadFile calls under a small payload budget and rejects modTime drift', async () => {
    const enc = new TextEncoder()
    const file = enc.encode(`${'a'.repeat(100)}\nline-10\ntarget-line-11\nline-12\n${'b'.repeat(200)}`)
    const matchOff = new TextDecoder().decode(file).indexOf('target-line-11')
    const budget = 32

    read.mockImplementation(async (_wid, req) => {
      const off = Number(req.offset ?? 0n)
      const lim = Math.min(Number(req.limit ?? 0n), budget)
      return response(file.subarray(off, off + lim), BigInt(file.length))
    })

    const win = await readWorkerFileWindow({
      workerId: 'worker',
      path: '/repo/paged.log',
      aroundByteOffset: matchOff,
      matchEndByteOffset: matchOff + 14,
      targetLine: 11,
      windowBytes: 128,
    })

    expect(read.mock.calls.length).toBeGreaterThanOrEqual(4)
    expect(win.lines).toEqual([
      { num: 10, text: 'line-10' },
      { num: 11, text: 'target-line-11' },
      { num: 12, text: 'line-12' },
    ])

    // Drift in modTime on page 2 rejects.
    read.mockReset()
    read
      .mockResolvedValueOnce(response(file.subarray(0, 32), BigInt(file.length), '2026-09-11T00:00:00Z'))
      .mockResolvedValueOnce(response(file.subarray(32, 64), BigInt(file.length), '2026-09-11T00:00:01Z'))

    await expect(readWorkerFileWindow({
      workerId: 'worker',
      path: '/repo/paged.log',
      aroundByteOffset: matchOff,
      targetLine: 11,
      windowBytes: 128,
    })).rejects.toThrow('file changed while it was read')
  })
})
