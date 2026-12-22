import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { sha256 } from '@noble/hashes/sha2.js'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerFile, workerGit } from '~/api/workerRpc'
import { FILE_READ_LIMIT_BYTES } from '~/generated/contracts/file-read'
import { ReadFileResponseSchema, StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { GetGitFileMetadataResponseSchema, GitFileRef, ReadGitFileResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { deferred } from '~/test-support/async'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { composedTextContent } from '~/test-support/shadowDomQueries'
import { previewResp } from '~/test-support/workerRpcMocks'
import { FileViewer } from './FileViewer'
import '~/test-support/preloadPierreSurface'

vi.mock('~/api/workerRpc', () => ({
  workerFile: {
    readFile: vi.fn(),
    statFile: vi.fn(),
  },
  workerArtifact: {
    listArtifacts: vi.fn().mockResolvedValue({ artifacts: [] }),
  },
  workerGit: {
    readGitFile: vi.fn(),
    getGitFileMetadata: vi.fn(),
  },
}))

vi.mock('~/context/PreferencesContext', () => ({
  usePreferences: () => ({
    revealAfterDownload: () => false,
  }),
}))

vi.mock('./TextFileView', () => ({
  TextFileView: (props: { content: Uint8Array }) => <pre>{new TextDecoder().decode(props.content)}</pre>,
}))
vi.mock('./MarkdownFileView', () => ({
  MarkdownFileView: (props: { content: Uint8Array }) => <article>{new TextDecoder().decode(props.content)}</article>,
}))

const read = vi.mocked(workerFile.readFile)
const stat = vi.mocked(workerFile.statFile)
const git = vi.mocked(workerGit.readGitFile)
const metadata = vi.mocked(workerGit.getGitFileMetadata)
const tick = (ms = 2000) => vi.advanceTimersByTimeAsync(ms)
const encode = (s: string) => new TextEncoder().encode(s)
function reply(value: string, time = '2026-01-01T00:00:00Z', probe = false) {
  const bytes = encode(value)
  return create(ReadFileResponseSchema, {
    content: probe
      ? bytes.slice(0, 1)
      : bytes,
    previewSha256: sha256(bytes),
    totalSize: BigInt(bytes.length),
    modTime: time,
  })
}

describe('FileViewer refresh', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    stat.mockResolvedValue(create(StatFileResponseSchema, {
      info: { size: 1n },
    }))
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.clearAllMocks()
    read.mockReset()
    stat.mockReset()
    git.mockReset()
    metadata.mockReset()
  })

  it.each(['notes.txt', 'notes.md', 'README'])('refreshes equal metadata and keeps stable nodes for %s', async (filePath) => {
    let value = 'AAA'
    let time = '2026-01-01T00:00:00Z'
    let transferred = 0
    read.mockImplementation(async (_, request) => {
      const result = reply(value, time, request.limit === 1n)
      transferred += result.content.length
      return result
    })
    render(() => <FileViewer workerId="one" filePath={filePath} />)
    await tick(0)
    const first = screen.getByText('AAA')
    time = '2026-01-02T00:00:00Z'
    await tick(10000)
    expect(screen.getByText('AAA')).toBe(first)
    expect(read).toHaveBeenCalledTimes(6)
    expect(transferred).toBe(8)
    for (const next of ['BBB', 'CCC']) {
      value = next
      await tick()
      expect(screen.getByText(next)).toBeVisible()
    }
    expect(transferred).toBe(16)
    expect(read.mock.calls[1]?.[1]).toMatchObject({
      limit: 1n,
      previewPrefixBytes: BigInt(FILE_READ_LIMIT_BYTES),
      includePreviewDigest: true,
    })
  })

  it('keeps a truncated log visible while the replacement waits and retains its truncation warning', async () => {
    const initial = new Uint8Array(FILE_READ_LIMIT_BYTES).fill(65)
    const updated = new Uint8Array(FILE_READ_LIMIT_BYTES).fill(66)
    const total = FILE_READ_LIMIT_BYTES + 4096
    const replacement = deferred<ReturnType<typeof previewResp>>()
    read.mockResolvedValueOnce(previewResp(initial, total, initial))
      .mockResolvedValueOnce(previewResp(updated.subarray(0, 1), total, updated))
      .mockReturnValueOnce(replacement.promise)

    const { container } = render(() => <FileViewer workerId="one" filePath="/large.log" />)
    await tick(0)
    const body = container.querySelector('pre')
    expect(body?.textContent?.length).toBe(FILE_READ_LIMIT_BYTES)
    expect(body?.textContent?.slice(0, 3)).toBe('AAA')
    expect(screen.getByText(/Truncated at/)).toBeVisible()
    expect(screen.queryByTestId('file-viewer-loading')).toBeNull()

    await tick(6000)
    expect(read).toHaveBeenCalledTimes(3)
    expect(container.querySelector('pre')).toBe(body)
    expect(body?.textContent?.slice(0, 3)).toBe('AAA')
    expect(screen.getByText(/Truncated at/)).toBeVisible()
    expect(screen.queryByTestId('file-viewer-loading')).toBeNull()

    replacement.resolve(previewResp(updated, total, updated))
    await tick(0)
    expect(container.querySelector('pre')).toBe(body)
    expect(body?.textContent?.slice(0, 3)).toBe('BBB')
    expect(body?.textContent?.length).toBe(FILE_READ_LIMIT_BYTES)
    expect(screen.getByText(/Truncated at/)).toBeVisible()
    expect(screen.queryByTestId('file-viewer-loading')).toBeNull()
  })

  it('drops the previous account and cancels an obsolete read even at the same Worker and path', async () => {
    setStorageAccountForTests('file-owner')
    const held = deferred<ReturnType<typeof reply>>()
    read.mockResolvedValueOnce(reply('private')).mockReturnValueOnce(held.promise).mockResolvedValue(reply('current'))
    const view = render(() => <FileViewer workerId="worker" filePath="/account.txt" />)
    await tick()
    expect(screen.getByText('private')).toBeVisible()
    const signal = read.mock.calls[1]?.[2]?.signal
    setStorageAccountForTests('other-owner')
    expect(screen.queryByText('private')).toBeNull()
    expect(signal?.aborted).toBe(true)
    held.resolve(reply('private'))
    await tick(0)
    expect(screen.getByText('current')).toBeVisible()
    view.unmount()
  })

  it('suspends a hidden document and rereads a short prefix on return', async () => {
    const hidden = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
    try {
      read.mockResolvedValueOnce({
        ...reply('complete'),
        content: encode('com'),
      })
        .mockResolvedValueOnce(reply('complete', undefined, true))
        .mockResolvedValue(reply('complete'))
      render(() => <FileViewer workerId="worker" filePath="/notes" />)
      await tick(6000)
      expect(read).not.toHaveBeenCalled()
      hidden.mockReturnValue('visible')
      document.dispatchEvent(new Event('visibilitychange'))
      await tick(0)
      expect(screen.getByText('com')).toBeVisible()
      hidden.mockReturnValue('hidden')
      document.dispatchEvent(new Event('visibilitychange'))
      await tick(6000)
      expect(read).toHaveBeenCalledOnce()
      hidden.mockReturnValue('visible')
      document.dispatchEvent(new Event('visibilitychange'))
      await tick(0)
      expect(screen.getByText('complete')).toBeVisible()
      expect(read).toHaveBeenCalledTimes(3)
    }
    finally {
      hidden.mockRestore()
      document.dispatchEvent(new Event('visibilitychange'))
    }
  })

  it('retains a verified short prefix when a fuller read fails and retries without another reconnect', async () => {
    const [online, setOnline] = createSignal(true)
    const full = reply('complete')
    const probe = reply('complete', undefined, true)
    read.mockResolvedValueOnce({
      ...full,
      content: encode('com'),
    })
      .mockResolvedValueOnce(probe)
      .mockRejectedValueOnce(new ChannelError('transport', 'fuller read failed'))
      .mockResolvedValueOnce(probe)
      .mockResolvedValueOnce(full)
      .mockResolvedValue(probe)

    render(() => <FileViewer workerId="one" filePath="/notes" workerOnline={online()} />)
    await tick(0)
    const original = screen.getByText('com')

    setOnline(false)
    setOnline(true)
    await tick(0)
    expect(read).toHaveBeenCalledTimes(3)
    expect(screen.getByText('com')).toBe(original)
    expect(screen.queryByText(/fuller read failed/)).toBeNull()
    expect(screen.queryByTestId('file-viewer-loading')).toBeNull()

    await tick()
    expect(screen.getByText('complete')).toBeVisible()
    expect(read.mock.calls.map(([, { limit }]) => limit)).toEqual([
      BigInt(FILE_READ_LIMIT_BYTES),
      1n,
      BigInt(FILE_READ_LIMIT_BYTES),
      1n,
      BigInt(FILE_READ_LIMIT_BYTES),
    ])
    await tick()
    expect(read.mock.calls.at(-1)?.[1].limit).toBe(1n)
    expect(read).toHaveBeenCalledTimes(6)
  })

  it('uses two seconds between HTML comparison checks for both bases', async () => {
    const content = encode('<p>same</p>')
    git.mockImplementation(async (_, { limit }) => create(ReadGitFileResponseSchema, {
      exists: true,
      blobOid: 'a'.repeat(40),
      totalSize: BigInt(content.length),
      content: content.slice(0, Number(limit)),
    }))
    read.mockImplementation(async (_, { limit }) => reply('<p>same</p>', undefined, limit === 1n))

    const stamp = {
      exists: true,
      blobOid: 'a'.repeat(40),
      totalSize: BigInt(content.length),
    }
    metadata.mockResolvedValue(create(GetGitFileMetadataResponseSchema, { head: stamp, staged: stamp }))
    for (const base of ['head-vs-working', 'head-vs-staged'] as const) {
      git.mockClear()
      read.mockClear()
      const refCount = base === 'head-vs-staged'
        ? 2
        : 1
      const workingCount = base === 'head-vs-working'
        ? 1
        : 0
      const view = render(() => (
        <FileViewer workerId="one" filePath="/report.html" fileViewMode="unified-diff" fileDiffBase={base} />
      ))
      await tick(0)
      expect(git).toHaveBeenCalledTimes(refCount)
      expect(read).toHaveBeenCalledTimes(workingCount)
      await tick(1999)
      expect(git).toHaveBeenCalledTimes(refCount)
      expect(read).toHaveBeenCalledTimes(workingCount)
      await tick(1)
      expect(read).toHaveBeenCalledTimes(workingCount * 2)
      if (base === 'head-vs-staged') {
        expect(metadata).toHaveBeenCalledExactlyOnceWith('one', { path: '/report.html' }, expect.anything())
        expect(git).toHaveBeenCalledTimes(2)
      }
      else {
        expect(metadata).not.toHaveBeenCalled()
        expect(git).toHaveBeenCalledTimes(2)
        expect(git.mock.calls.at(-1)?.[1].limit).toBe(1n)
      }
      view.unmount()
    }
  })

  it.each(['head-vs-working', 'head-vs-staged'] as const)('removes a refused %s comparison before HEAD settles', async (base) => {
    const version = (text: string) => create(ReadGitFileResponseSchema, {
      exists: true,
      blobOid: text[0]!.repeat(40),
      totalSize: BigInt(text.length),
      content: encode(text),
    })
    const held = deferred<ReturnType<typeof version>>()
    const refusal = new ChannelError('rpc', 'Access revoked', { code: Code.PermissionDenied })
    git.mockImplementation(async (_, { ref }) => version(ref === GitFileRef.HEAD
      ? 'before'
      : 'after'))
    read.mockResolvedValue(reply('after'))
    const { container } = render(() => (
      <FileViewer workerId="one" filePath="/notes.txt" fileViewMode="unified-diff" fileDiffBase={base} />
    ))
    await tick(0)
    await settleWorkerReplies()
    expect(composedTextContent(container)).toContain('after')
    metadata.mockResolvedValue(create(GetGitFileMetadataResponseSchema, {
      head: {
        exists: true,
        blobOid: 'c'.repeat(40),
        totalSize: 6n,
      },
      staged: {
        exists: true,
        blobOid: 'd'.repeat(40),
        totalSize: 5n,
      },
    }))
    git.mockReturnValueOnce(held.promise).mockRejectedValueOnce(refusal)
    read.mockRejectedValueOnce(refusal)
    await tick()
    expect(composedTextContent(container)).toContain('Access revoked')
    expect(composedTextContent(container)).not.toContain('after')
    expect(git.mock.calls.findLast(([, request]) => request.ref === GitFileRef.HEAD)?.[2]?.signal?.aborted).toBe(true)
    held.resolve(version('before'))
    await tick(0)
    expect(composedTextContent(container)).toContain('Access revoked')
  })

  it.each(['head', 'staged', 'unified-diff'] as const)('extends short %s reads on reconnect without a new object ID', async (mode) => {
    const [online, connect] = createSignal(true)
    metadata.mockResolvedValue(create(GetGitFileMetadataResponseSchema, {
      head: {
        exists: true,
        blobOid: 'a'.repeat(40),
        totalSize: 12n,
      },
      staged: {
        exists: true,
        blobOid: 'b'.repeat(40),
        totalSize: 11n,
      },
    }))
    let capacity = 5
    git.mockImplementation(async (_, { ref, limit }) => {
      const head = ref === GitFileRef.HEAD
      const text = head ? 'same\nbefore\n' : 'same\nafter\n'
      return create(ReadGitFileResponseSchema, {
        exists: true,
        blobOid: (head ? 'a' : 'b').repeat(40),
        totalSize: BigInt(text.length),
        content: encode(text).slice(0, Math.min(capacity, Number(limit))),
      })
    })
    const { container } = render(() => (
      <FileViewer workerId="one" filePath="/notes.txt" fileViewMode={mode} fileDiffBase="head-vs-staged" workerOnline={online()} />
    ))
    await tick(0)
    await settleWorkerReplies()
    expect(screen.getByText(/Truncated at/)).toBeVisible()
    connect(false)
    capacity = 100
    connect(true)
    await tick(0)
    await settleWorkerReplies()
    expect(composedTextContent(container)).toContain(mode === 'head'
      ? 'before'
      : 'after')
    expect(screen.queryByText(/Truncated at/)).toBeNull()
    git.mockClear()
    await tick()
    expect(git.mock.calls.map(([, request]) => request.limit)).toEqual(mode === 'unified-diff'
      ? []
      : [1n])
    expect(metadata).toHaveBeenCalledTimes(mode === 'unified-diff'
      ? 2
      : 0)
  })

  it('keeps an inconclusive pair but clears it when one side disappears during a partial metadata failure', async () => {
    git.mockImplementation(async (_, { ref }) => {
      const text = ref === GitFileRef.HEAD
        ? 'before'
        : 'after'
      return create(ReadGitFileResponseSchema, {
        exists: true,
        content: encode(text),
        totalSize: BigInt(text.length),
        blobOid: text[0]!.repeat(40),
      })
    })
    metadata.mockResolvedValueOnce(create(GetGitFileMetadataResponseSchema, {
      staged: {
        exists: true,
        blobOid: 'a'.repeat(40),
        totalSize: 5n,
      },
    })).mockResolvedValueOnce(create(GetGitFileMetadataResponseSchema, { staged: {} }))
    const { container } = render(() => (
      <FileViewer workerId="one" filePath="/pair" fileViewMode="unified-diff" fileDiffBase="head-vs-staged" />
    ))
    await tick(0)
    await settleWorkerReplies()
    expect(composedTextContent(container)).toContain('after')
    await tick()
    expect(composedTextContent(container)).toContain('after')
    await tick()
    expect(composedTextContent(container)).not.toContain('after')
    expect(screen.getByText(/could not check HEAD/i)).toBeVisible()
    expect(git).toHaveBeenCalledTimes(2)
  })

  it('updates the Working metadata in the comparison menu without changing the diff', async () => {
    git.mockResolvedValue(create(ReadGitFileResponseSchema))
    let stamp = ''
    read.mockImplementation(async (_, { limit }) => reply('abc', stamp, limit === 1n))
    render(() => <FileViewer workerId="one" filePath="/notes.txt" fileViewMode="unified-diff" />)
    await tick(0)
    fireEvent.click(screen.getByTestId('file-actions-trigger'))
    const menu = screen.getByTestId('file-actions-info-button')
    expect(menu).toHaveTextContent('3 B')
    expect(menu).not.toHaveTextContent('Modified:')
    stamp = new Date(Date.now() - 3600000).toISOString()
    await tick()
    expect(menu).toHaveTextContent('Modified:')
  })

  it.each([
    'working',
    'head',
    'staged',
    'unified-diff',
  ] as const)('reports an offline Worker until the first %s read can start', async (mode) => {
    const [online, connect] = createSignal(false)
    git.mockResolvedValue(create(ReadGitFileResponseSchema))
    read.mockResolvedValue(reply('online'))
    render(() => <FileViewer workerId="one" filePath="/offline.txt" fileViewMode={mode} workerOnline={online()} />)
    await tick()
    expect(screen.getByRole('status')).toHaveTextContent('Worker is offline')
    expect(read).not.toHaveBeenCalled()
    expect(git).not.toHaveBeenCalled()
    connect(true)
    await tick(0)
    expect(screen.queryByText(/Worker is offline/)).toBeNull()
    if (mode === 'working')
      expect(screen.getByText('online')).toBeVisible()
    else
      expect(git).toHaveBeenCalledOnce()
  })

  it('clears a diff after confirmed Working loss even when its HEAD check fails', async () => {
    const head = encode('committed line\n')
    git.mockImplementation(async (_, { limit }) => create(ReadGitFileResponseSchema, {
      exists: true,
      blobOid: 'a'.repeat(40),
      totalSize: BigInt(head.length),
      content: head.slice(0, Number(limit)),
    }))
    read.mockImplementation(async (_, { limit }) => reply('working line\n', undefined, limit === 1n))

    const { container } = render(() => (
      <FileViewer workerId="one" filePath="/notes.txt" fileViewMode="unified-diff" fileDiffBase="head-vs-working" />
    ))
    await tick(0)
    await settleWorkerReplies()
    expect(composedTextContent(container)).toContain('working line')

    git.mockRejectedValueOnce(new ChannelError('transport', 'HEAD check failed'))
    read.mockRejectedValue(new ChannelError('rpc', 'Working copy is missing', { code: Code.NotFound }))
    await tick()
    expect(screen.getByText(/HEAD check failed/)).toBeVisible()
    expect(composedTextContent(container)).not.toContain('working line')

    await tick()
    await settleWorkerReplies()
    expect(composedTextContent(container)).toContain('committed line')
    expect(composedTextContent(container)).not.toContain('working line')
    expect(screen.queryByText(/HEAD check failed/)).toBeNull()
  })

  it('updates the file menu on metadata changes and preserves a true zero', async () => {
    const stamp = new Date(Date.now() - 3600000).toISOString()
    read.mockResolvedValueOnce(reply('')).mockResolvedValue(reply('', stamp))
    render(() => <FileViewer workerId="one" filePath="/empty.txt" />)
    await tick()
    fireEvent.click(screen.getByTestId('file-actions-trigger'))
    const menu = screen.getByTestId('file-actions-info-button')
    expect(menu).toHaveTextContent('0 B')
    expect(menu).toHaveTextContent('Modified:')
    expect(menu.textContent).toMatch(/1 hour|1h|an hour/iu)
  })

  it('rejects an inconsistent probed Git object and recovers missing and newly created refs', async () => {
    const missing = create(ReadGitFileResponseSchema)
    const version = (value: string) => create(ReadGitFileResponseSchema, {
      exists: true,
      blobOid: value.repeat(40),
      content: encode(value),
      totalSize: 1n,
    })
    git.mockReset().mockResolvedValueOnce(missing).mockResolvedValueOnce(version('a')).mockResolvedValueOnce(version('b')).mockResolvedValueOnce(version('c')).mockResolvedValue(missing)
    render(() => <FileViewer workerId="worker" filePath="/f.txt" fileViewMode="head" />)
    await tick(0)
    expect(screen.getByText(/does not exist at this ref/)).toBeVisible()
    await tick()
    expect(screen.getByText(/selected Git file changed/)).toBeVisible()
    expect(git.mock.calls[2]?.[1].expectedBlobOid).toBe('a'.repeat(40))
    await tick()
    expect(screen.getByText('c')).toBeVisible()
    await tick()
    expect(screen.getByText(/does not exist at this ref/)).toBeVisible()
    expect(read).not.toHaveBeenCalled()
  })

  it.each([-1, 0, 31, 33])('rejects invalid file totals or digest length %i', async (size) => {
    const invalid = reply('bad')
    if (size < 0)
      invalid.totalSize = -1n
    else
      invalid.previewSha256 = new Uint8Array(size)
    read.mockResolvedValue(invalid)
    render(() => <FileViewer workerId="one" filePath="/bad" />)
    await tick(0)
    expect(screen.getByText(/invalid file range|invalid preview digest/)).toBeVisible()
  })

  it.each([
    [
      'missing',
      create(StatFileResponseSchema),
    ],
    [
      'directory',
      create(StatFileResponseSchema, {
        info: { isDir: true },
      }),
    ],
    [
      'negative size',
      create(StatFileResponseSchema, {
        info: { size: -1n },
      }),
    ],
  ] as const)('rejects invalid metadata (%s) and recovers a zero-byte binary card', async (_, invalid) => {
    stat.mockResolvedValueOnce(invalid).mockResolvedValue(create(StatFileResponseSchema, {
      info: { size: 0n },
    }))
    render(() => <FileViewer workerId="one" filePath="/archive.zip" />)
    await tick(0)
    expect(screen.getByText('The Worker returned invalid file metadata.')).toBeVisible()
    expect(screen.queryByTestId('unsupported-file-view')).toBeNull()
    await tick()
    expect(screen.getByTestId('unsupported-meta')).toHaveTextContent('archive.zip · 0 B')
    expect(screen.queryByTestId('unsupported-show-anyway-button')).toBeNull()
    expect(read).not.toHaveBeenCalled()
    expect(stat).toHaveBeenCalledTimes(2)
    for (const [, request] of stat.mock.calls)
      expect(request).toEqual({ path: '/archive.zip', requireRegularFile: true })
  })

  it('retains zoom on recovery and resets it for a new file', async () => {
    const [path, change] = createSignal('/one.svg')
    read.mockImplementation(async (_, request) => reply('<svg/>', undefined, request.limit === 1n))
    render(() => <FileViewer workerId="one" filePath={path()} />)
    await tick(0)
    fireEvent.click(screen.getByRole('button', { name: 'Actual Size (100%)' }))
    fireEvent.click(screen.getByRole('button', { name: 'Zoom In' }))
    expect(screen.getByTestId('panzoom-label')).toHaveTextContent('125%')
    read.mockRejectedValueOnce(new ChannelError('rpc', 'missing', { code: Code.NotFound }))
    await tick()
    expect(screen.queryByTestId('panzoom-label')).toBeNull()
    await tick()
    expect(screen.getByTestId('panzoom-label')).toHaveTextContent('125%')
    change('/two.svg')
    await tick(0)
    expect(screen.getByTestId('panzoom-label')).not.toHaveTextContent('125%')
  })

  it('cancels a held check on hide and ignores late replies across path and Worker changes', async () => {
    const [visible, show] = createSignal(false)
    const [path, change] = createSignal('')
    const [worker, move] = createSignal('one')
    const [online, connect] = createSignal(true)
    const held = deferred<ReturnType<typeof reply>>()
    read.mockResolvedValueOnce(reply('AAA')).mockReturnValueOnce(held.promise).mockImplementation(async id => reply(id))
    const view = render(() => <FileViewer workerId={worker()} filePath={path()} visible={visible()} workerOnline={online()} />)
    await tick()
    change('/a.txt')
    await tick()
    expect(read).not.toHaveBeenCalled()
    show(true)
    await tick(0)
    expect(screen.getByText('AAA')).toBeVisible()
    await tick(8000)
    expect(read).toHaveBeenCalledTimes(2)
    expect(screen.queryByTestId('file-viewer-loading')).toBeNull()
    show(false)
    expect(read.mock.calls[1]?.[2]?.signal?.aborted).toBe(true)
    connect(false)
    show(true)
    await tick(4000)
    expect(read).toHaveBeenCalledTimes(2)
    connect(true)
    await tick(0)
    expect(read.mock.calls[2]?.[1].limit).toBe(1n)
    change('/b.txt')
    change('/a.txt')
    move('two')
    held.reject(new Error('obsolete'))
    await tick(0)
    expect(screen.getByText('two')).toBeVisible()
    view.unmount()
    const count = read.mock.calls.length
    await tick(6000)
    expect(read).toHaveBeenCalledTimes(count)
  })

  it('retries unavailable loads, clears refused bytes and retains them only on inconclusive checks', async () => {
    read.mockRejectedValueOnce(new Error('initial failure')).mockResolvedValue(reply('A'))
    render(() => <FileViewer workerId="one" filePath="/file.txt" />)
    await tick(0)
    expect(screen.getByText(/initial failure/)).toBeVisible()
    await tick()
    expect(screen.getByText('A')).toBeVisible()
    read.mockRejectedValueOnce(new ChannelError('transport', 'lost connection'))
    await tick()
    expect(screen.getByText('A')).toBeVisible()
    for (const code of [
      Code.NotFound,
      Code.PermissionDenied,
      Code.Aborted,
      Code.InvalidArgument,
    ]) {
      read.mockRejectedValueOnce(new ChannelError('rpc', 'refused', { code }))
      await tick()
      expect(screen.queryByText('A')).toBeNull()
      await tick()
      expect(stat.mock.calls.at(-1)?.[1]).toEqual({ path: '/file.txt', requireRegularFile: true })
      expect(screen.getByText('A')).toBeVisible()
    }
    read.mockResolvedValueOnce(reply('B')).mockRejectedValueOnce(new ChannelError('transport', 'lost replacement'))
    await tick()
    expect(screen.queryByText('A')).toBeNull()
    await tick()
    expect(screen.getByText('A')).toBeVisible()
  })

  it('keeps a nonzero hex window on replacement and clamps it on shrink', async () => {
    let value = 'A'.repeat(8192)
    read.mockImplementation(async (_, request) => reply(value, undefined, request.limit === 1n))
    render(() => <FileViewer workerId="one" filePath="/file.zip" />)
    await tick(0)
    fireEvent.click(screen.getByTestId('unsupported-show-anyway-button'))
    await tick(50)
    const root = screen.getByTestId('file-viewer-content')
    const pane = root.firstElementChild as HTMLElement
    // The DOM test runner has no layout. Model the browser's clamping on write.
    let scrollTop = 0
    Object.defineProperty(pane, 'scrollTop', {
      get: () => scrollTop,
      set: (top: number) => {
        const max = Math.max(0, Math.ceil(value.length / 16) * 20 - 400)
        scrollTop = Math.max(0, Math.min(top, max))
      },
    })
    pane.scrollTop = 2000
    fireEvent.scroll(pane)
    const row = () => root.querySelector('[data-hex-row]')?.textContent
    const offset = row()?.slice(0, 8)
    expect(Number.parseInt(offset ?? '', 16)).toBeGreaterThan(0)
    value = 'B'.repeat(8192)
    await tick(2100)
    expect(pane.scrollTop).toBe(2000)
    expect(row()?.slice(0, 8)).toBe(offset)
    expect(row()).toContain('BBBBBBBB')
    value = 'x'
    await tick(2100)
    expect(root.querySelectorAll('[data-hex-row]')).toHaveLength(1)
    expect(pane.scrollTop).toBe(0)
    expect(row()?.slice(0, 8)).toBe('00000000')
    expect(row()).toContain('│x ')
    value = 'C'.repeat(8192)
    await tick(2100)
    pane.scrollTop = 1600
    fireEvent.scroll(pane)
    expect(row()).toContain('CCCCCCCC')
    expect(row()?.slice(0, 8)).not.toBe('00000000')
  })

  it('rejects a missing digest and recovers from empty and binary content', async () => {
    read.mockResolvedValueOnce(create(ReadFileResponseSchema, {
      content: encode('bad'),
      totalSize: 3n,
    }))
      .mockResolvedValueOnce(reply(''))
      .mockImplementation(async (_, request) => reply('good', undefined, request.limit === 1n))
    render(() => <FileViewer workerId="one" filePath="/file" />)
    await tick(0)
    expect(screen.queryByText('bad')).toBeNull()
    await tick(4000)
    expect(screen.getByText('good')).toBeVisible()
    read.mockImplementation(async (_, request) => reply('\0x', undefined, request.limit === 1n))
    await tick()
    expect(screen.getByTestId('unsupported-file-view')).toBeVisible()
    fireEvent.click(screen.getByTestId('unsupported-show-anyway-button'))
    await tick(0)
    expect(screen.getByTestId('file-show-download-view-button')).toBeVisible()
    read.mockImplementation(async (_, request) => reply('back', undefined, request.limit === 1n))
    await tick()
    expect(screen.getByText('back')).toBeVisible()
  })
})
