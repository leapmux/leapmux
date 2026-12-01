import type { FileContents, FileDiffMetadata } from '@pierre/diffs'
import { DIFFS_TAG_NAME } from '@pierre/diffs'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { DEFAULT_THEME_ID } from '~/styles/themes'
import {
  holdWorkerReplies,
  resetWorkerStandIns,
  settleWorkerReplies,
} from '~/test-support/fakeWorker'
import { composedTextContent, queryAllComposed, queryComposed } from '~/test-support/shadowDomQueries'
import { _resetHighlightsWasmForTest } from './highlightsEngine'
import { createPierreDiffSurface, createPierreFileSurface } from './pierreSurface'
import { getPierreWorkerPool, resetPierreWorkerPoolForTests } from './pierreWorkerPool'
import { syntaxPairFor } from './syntaxThemes'
import { _resetSyntaxCodePolarityForTests, setSyntaxTheme } from './syntaxThemeStore'

function createHost(): HTMLElement {
  const host = document.createElement(DIFFS_TAG_NAME)
  document.body.appendChild(host)
  return host
}

function makeFile(overrides: Partial<FileContents> = {}): FileContents {
  return {
    name: 'example.ts',
    contents: 'const greeting = "hello"\nconsole.log(greeting)\n',
    lang: 'typescript',
    cacheKey: 'file:example.ts:v1',
    ...overrides,
  }
}

function makeDiff(overrides: Pick<FileDiffMetadata, 'cacheKey'> | Record<string, never> = {}): FileDiffMetadata {
  return {
    name: 'example.ts',
    type: 'change',
    lang: 'typescript',
    cacheKey: 'diff:example.ts:v1',
    deletionLines: ['const x = 1\n', 'const y = 2\n'],
    additionLines: ['const x = 1\n', 'const y = 3\n'],
    deletionCharacterCount: 24,
    additionCharacterCount: 24,
    hunks: [
      {
        collapsedBefore: 0,
        additionStart: 1,
        additionCount: 2,
        additionLines: 2,
        additionLineIndex: 0,
        deletionStart: 1,
        deletionCount: 2,
        deletionLines: 2,
        deletionLineIndex: 0,
        hunkContent: [
          {
            type: 'context',
            lines: 1,
            additionLineIndex: 0,
            deletionLineIndex: 0,
          },
          {
            type: 'change',
            deletions: 1,
            deletionLineIndex: 1,
            additions: 1,
            additionLineIndex: 1,
          },
        ],
        hunkSpecs: '@@ -1,2 +1,2 @@',
        splitLineStart: 0,
        splitLineCount: 2,
        unifiedLineStart: 0,
        unifiedLineCount: 3,
        noEOFCRDeletions: false,
        noEOFCRAdditions: false,
      },
    ],
    splitLineCount: 2,
    unifiedLineCount: 3,
    isPartial: false,
    ...overrides,
  }
}

describe('pierreSurface', () => {
  afterEach(async () => {
    document.body.innerHTML = ''
    resetWorkerStandIns()
    resetPierreWorkerPoolForTests()
    _resetHighlightsWasmForTest()
    _resetSyntaxCodePolarityForTests()
    vi.restoreAllMocks()
    await setSyntaxTheme(syntaxPairFor(DEFAULT_THEME_ID))
    await settleWorkerReplies()
  })

  it('mounts File into Shadow DOM, sets data-pierre-highlighted after worker reply, and handles polarity flip without full re-render', async () => {
    const host = createHost()
    const onPostRender = vi.fn()
    let handle!: ReturnType<typeof createPierreFileSurface>
    const dispose = createRoot((d) => {
      handle = createPierreFileSurface({
        container: () => host,
        file: () => makeFile(),
        options: () => ({ disableFileHeader: true, overflow: 'wrap' }),
        onPostRender,
      })
      return d
    })

    await settleWorkerReplies()
    await vi.waitFor(() => {
      expect(host.getAttribute('data-pierre-highlighted')).toBe('true')
    })

    expect(composedTextContent(host)).toContain('const greeting = "hello"')
    expect(queryComposed(host, 'pre[data-file]')).not.toBeNull()

    const rendersBeforeFlip = onPostRender.mock.calls.length
    const setThemeTypeSpy = vi.spyOn(handle.instance()!, 'setThemeType')
    await setSyntaxTheme(syntaxPairFor(DEFAULT_THEME_ID), 'dark')
    expect(setThemeTypeSpy).toHaveBeenCalledWith('dark')
    expect(onPostRender.mock.calls.length).toBe(rendersBeforeFlip)

    dispose()
    expect(onPostRender.mock.calls.length).toBe(rendersBeforeFlip)
    expect(onPostRender.mock.calls.some(([, , phase]) => phase === 'unmount')).toBe(false)
  })

  it('clears data-pierre-highlighted immediately on same-polarity theme switch and restores it after worker re-highlights', async () => {
    const host = createHost()
    const dispose = createRoot((d) => {
      createPierreFileSurface({
        container: () => host,
        file: () => makeFile(),
        options: () => ({ disableFileHeader: true, overflow: 'wrap' }),
      })
      return d
    })

    await settleWorkerReplies()
    await vi.waitFor(() => {
      expect(host.getAttribute('data-pierre-highlighted')).toBe('true')
    })

    const hold = holdWorkerReplies('lib/pierreDiffsWorker.ts')
    await setSyntaxTheme(syntaxPairFor('nord'))
    await Promise.resolve()

    expect(host.getAttribute('data-pierre-highlighted')).toBeNull()

    await hold.release()
    await settleWorkerReplies()
    await vi.waitFor(() => {
      expect(host.getAttribute('data-pierre-highlighted')).toBe('true')
    })

    dispose()
  })

  it('paints initial DOM while paused, defers post-paint updates while paused or selecting, and confirms highlight even after LRU eviction', async () => {
    const host = createHost()
    const [paused, setPaused] = createSignal(true)
    const [selecting, setSelecting] = createSignal(false)
    const initialFile = makeFile({ cacheKey: 'file:deferred-evict:v1' })
    const [file, setFile] = createSignal(initialFile)

    const hold = holdWorkerReplies('lib/pierreDiffsWorker.ts')
    const dispose = createRoot((d) => {
      createPierreFileSurface({
        container: () => host,
        file,
        options: () => ({ disableFileHeader: true, overflow: 'wrap' }),
        paused,
        selecting,
      })
      return d
    })

    // Initial mount paints even while paused (no blank deadlock).
    await vi.waitFor(() => {
      expect(composedTextContent(host)).toContain('const greeting = "hello"')
    })
    expect(host.getAttribute('data-pierre-highlighted')).toBeNull()

    // Release the worker reply while paused alone (selecting is false).
    await hold.release()
    await settleWorkerReplies()
    expect(host.getAttribute('data-pierre-highlighted')).toBeNull()

    // Hand off the hold from paused to selecting, then evict from LRUMap
    // BEFORE selection ends; pendingConfirmedHighlighted latched at
    // requestOwnerRender time still confirms the highlight upon flush.
    setSelecting(true)
    setPaused(false)
    expect(host.getAttribute('data-pierre-highlighted')).toBeNull()

    const pool = getPierreWorkerPool()!
    expect(pool.evictFileFromCache(initialFile.cacheKey!)).toBe(true)

    setSelecting(false)
    await vi.waitFor(() => {
      expect(host.getAttribute('data-pierre-highlighted')).toBe('true')
    })

    // A post-paint file update held by paused alone stays deferred until paused clears.
    setPaused(true)
    setFile(makeFile({
      contents: 'const updated = "after pause"\n',
      cacheKey: 'file:deferred-evict:v2',
    }))
    await settleWorkerReplies()
    expect(composedTextContent(host)).toContain('const greeting = "hello"')
    expect(composedTextContent(host)).not.toContain('const updated = "after pause"')

    setPaused(false)
    await settleWorkerReplies()
    await vi.waitFor(() => {
      expect(composedTextContent(host)).toContain('const updated = "after pause"')
      expect(host.getAttribute('data-pierre-highlighted')).toBe('true')
    })

    dispose()
  })

  it('preserves data-pierre-highlighted across option toggles after LRUMap eviction', async () => {
    const host = createHost()
    const [disableLineNumbers, setDisableLineNumbers] = createSignal(false)
    const file = makeFile({ cacheKey: 'file:option-toggle:v1' })

    const dispose = createRoot((d) => {
      createPierreFileSurface({
        container: () => host,
        file: () => file,
        options: () => ({
          disableFileHeader: true,
          overflow: 'wrap',
          disableLineNumbers: disableLineNumbers(),
        }),
      })
      return d
    })

    await settleWorkerReplies()
    await vi.waitFor(() => {
      expect(host.getAttribute('data-pierre-highlighted')).toBe('true')
    })

    const pool = getPierreWorkerPool()!
    expect(pool.evictFileFromCache(file.cacheKey!)).toBe(true)

    setDisableLineNumbers(true)
    await vi.waitFor(() => {
      expect(queryComposed(host, 'pre[data-file]')?.getAttribute('data-disable-line-numbers')).not.toBeNull()
    })
    expect(host.getAttribute('data-pierre-highlighted')).toBe('true')

    dispose()
  })

  it('mounts FileDiff, switches unified and split styles in place, and cleans up safely', async () => {
    const host = createHost()
    const [diffStyle, setDiffStyle] = createSignal<'unified' | 'split'>('unified')
    const onPostRender = vi.fn()
    let handle!: ReturnType<typeof createPierreDiffSurface>

    const dispose = createRoot((d) => {
      handle = createPierreDiffSurface({
        container: () => host,
        fileDiff: () => makeDiff(),
        options: () => ({
          disableFileHeader: true,
          diffStyle: diffStyle(),
          diffIndicators: 'bars',
          lineDiffType: 'word-alt',
          overflow: 'wrap',
        }),
        onPostRender,
      })
      return d
    })

    await settleWorkerReplies()
    await vi.waitFor(() => {
      expect(host.getAttribute('data-pierre-highlighted')).toBe('true')
    })

    expect(queryComposed(host, 'pre[data-diff]')).not.toBeNull()
    expect(composedTextContent(host)).toContain('const y = 3')
    expect(queryAllComposed(host, 'code[data-unified]')).toHaveLength(1)

    setDiffStyle('split')
    await vi.waitFor(() => {
      expect(queryAllComposed(host, 'code[data-deletions]')).toHaveLength(1)
      expect(queryAllComposed(host, 'code[data-additions]')).toHaveLength(1)
    })
    expect(host.getAttribute('data-pierre-highlighted')).toBe('true')

    const callsBeforeDispose = onPostRender.mock.calls.length
    expect(callsBeforeDispose).toBeGreaterThan(0)
    const cleanUpSpy = vi.spyOn(handle.instance()!, 'cleanUp')
    dispose()
    expect(cleanUpSpy).toHaveBeenCalledOnce()
    expect(onPostRender).toHaveBeenCalledTimes(callsBeforeDispose)
    expect(onPostRender.mock.calls.some(([, , phase]) => phase === 'unmount')).toBe(false)
  })

  it('ignores onPostRender unmount callbacks during container swaps and callbacks after disposal', async () => {
    const firstHost = createHost()
    const secondHost = createHost()
    const [container, setContainer] = createSignal(firstHost)
    const onPostRender = vi.fn()
    let handle!: ReturnType<typeof createPierreFileSurface>

    const dispose = createRoot((d) => {
      handle = createPierreFileSurface({
        container,
        file: () => makeFile({ cacheKey: 'file:unmount-guard:v1' }),
        options: () => ({ disableFileHeader: true, overflow: 'wrap' }),
        onPostRender,
      })
      return d
    })

    await settleWorkerReplies()
    await vi.waitFor(() => {
      expect(firstHost.getAttribute('data-pierre-highlighted')).toBe('true')
    })

    const firstInstance = handle.instance()!
    const cleanUpFirstSpy = vi.spyOn(firstInstance, 'cleanUp')
    const callsBeforeSwap = onPostRender.mock.calls.length
    const firstHostCallsBeforeSwap = onPostRender.mock.calls.filter(([el]) => el === firstHost).length
    expect(firstHostCallsBeforeSwap).toBeGreaterThan(0)
    expect(onPostRender.mock.calls.some(([, , phase]) => phase === 'unmount')).toBe(false)

    // Swapping containers calls cleanUp() on the previous instance while the
    // surface is still active (!disposed), so only the phase === 'unmount'
    // guard suppresses the unmount callback for firstHost.
    setContainer(secondHost)
    await settleWorkerReplies()
    await vi.waitFor(() => {
      expect(secondHost.getAttribute('data-pierre-highlighted')).toBe('true')
    })

    expect(cleanUpFirstSpy).toHaveBeenCalledOnce()
    expect(onPostRender.mock.calls.filter(([el]) => el === firstHost)).toHaveLength(firstHostCallsBeforeSwap)
    const swapCalls = onPostRender.mock.calls.slice(callsBeforeSwap)
    expect(swapCalls.length).toBeGreaterThan(0)
    expect(swapCalls.every(([el, , phase]) => el === secondHost && phase !== 'unmount')).toBe(true)
    expect(onPostRender.mock.calls.some(([, , phase]) => phase === 'unmount')).toBe(false)

    const secondInstance = handle.instance()!
    const cleanUpSecondSpy = vi.spyOn(secondInstance, 'cleanUp')
    const callsBeforeDispose = onPostRender.mock.calls.length

    dispose()
    expect(cleanUpSecondSpy).toHaveBeenCalledOnce()
    expect(onPostRender).toHaveBeenCalledTimes(callsBeforeDispose)
    expect(onPostRender.mock.calls.some(([, , phase]) => phase === 'unmount')).toBe(false)

    // Verify the disposed guard suppresses non-unmount callbacks after disposal.
    secondInstance.options.onPostRender?.(secondHost, secondInstance, 'update')
    expect(onPostRender).toHaveBeenCalledTimes(callsBeforeDispose)
  })
})
