import type { PierreDiffLine, PierreDiffMetadata, PierreFileContents } from './pierreSurface'
import { DIFFS_TAG_NAME, FileDiff } from '@pierre/diffs'
import { createEffect, createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { structuredHunksToFileDiffMetadata } from '~/components/chat/diff/pierreDiffMetadata'
import { DEFAULT_THEME_ID } from '~/styles/themes'
import {
  holdWorkerReplies,
  recordWorkerRequests,
  resetWorkerStandIns,
  settleWorkerReplies,
} from '~/test-support/fakeWorker'
import { composedTextContent, queryAllComposed, queryComposed } from '~/test-support/shadowDomQueries'
import { _resetHighlightsWasmForTest } from './highlightsEngine'
import { createPierreDiffSurface, createPierreFileSurface } from './pierreSurface'
import { getPierreWorkerPool, resetPierreWorkerPoolForTests } from './pierreWorkerPool'
import { syntaxPairFor } from './syntaxThemes'
import { _resetSyntaxThemeForTests, setSyntaxTheme } from './syntaxThemeStore'

function createHost(): HTMLElement {
  const host = document.createElement(DIFFS_TAG_NAME)
  document.body.appendChild(host)
  return host
}

function makeFile(overrides: Partial<PierreFileContents> = {}): PierreFileContents {
  return {
    name: 'example.ts',
    contents: 'const greeting = "hello"\nconsole.log(greeting)\n',
    lang: 'typescript',
    cacheKey: 'file:example.ts:v1',
    ...overrides,
  }
}

function makeDiff(overrides: Partial<PierreDiffMetadata> = {}): PierreDiffMetadata {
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
    vi.restoreAllMocks()
    await setSyntaxTheme({
      pair: syntaxPairFor(DEFAULT_THEME_ID),
      variant: { id: 'default-light', polarity: 'light' },
    })
    _resetSyntaxThemeForTests()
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
    await setSyntaxTheme({
      pair: syntaxPairFor(DEFAULT_THEME_ID),
      variant: { id: 'default-dark', polarity: 'dark' },
    })
    expect(setThemeTypeSpy).toHaveBeenCalledWith('dark')
    expect(onPostRender).toHaveBeenCalledTimes(rendersBeforeFlip)

    dispose()
    expect(onPostRender).toHaveBeenCalledTimes(rendersBeforeFlip)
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
    await setSyntaxTheme({
      pair: syntaxPairFor('nord'),
      variant: { id: 'nord-light', polarity: 'light' },
    })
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

  it('reports a paint only after each line that must show is drawn', async () => {
    const host = createHost()
    const lines = Array.from({ length: 60 }, (_, index) => `const l${index + 1} = ${index + 1}\n`)
    const diff = structuredHunksToFileDiffMetadata({
      hunks: [{ oldStart: 60, oldLines: 1, newStart: 60, newLines: 1, lines: ['-const l60 = 60', '+const l60 = 0'] }],
      truncated: false,
      filePath: 'example.ts',
      originalFile: lines.join(''),
      resolvedLang: 'typescript',
    })
    const isDrawn = (line: number) => queryComposed(host, `[data-column-number="${line}"]`) !== null
    let revealLines: PierreDiffLine[] = []
    const [paints, setPaints] = createSignal(0)
    const drawnAtPaint: boolean[] = []
    let handle!: ReturnType<typeof createPierreDiffSurface>
    const dispose = createRoot((d) => {
      handle = createPierreDiffSurface({
        container: () => host,
        fileDiff: () => diff,
        options: () => ({ disableFileHeader: true, diffStyle: 'unified', hunkSeparators: 'line-info', expansionLineCount: 10 }),
        revealLines: () => revealLines,
        onPostRender: () => setPaints(count => count + 1),
      })
      createEffect(() => {
        if (paints() > 0)
          drawnAtPaint.push(isDrawn(5))
      })
      return d
    })
    await settleWorkerReplies()
    expect(isDrawn(5)).toBe(false)

    // Pierre renders outside an effect also, such as after a change of the theme.
    drawnAtPaint.length = 0
    revealLines = [{ side: 'additions', lineNumber: 5 }]
    handle.instance()!.onThemeChange()
    expect(isDrawn(5)).toBe(true)
    expect(isDrawn(40)).toBe(false)
    expect(drawnAtPaint).toEqual([true])
    dispose()
  })

  it('opens all collapsed gaps with one more render', () => {
    const host = createHost()
    const lines = Array.from({ length: 400 }, (_, index) => `const l${index + 1} = ${index + 1}`)
    const changed = [100, 200, 300]
    const diff = structuredHunksToFileDiffMetadata({
      hunks: changed.map(line => ({ oldStart: line, oldLines: 1, newStart: line, newLines: 1, lines: [`-${lines[line - 1]}`, `+const l${line} = 0`] })),
      truncated: false,
      filePath: 'example.ts',
      originalFile: `${lines.join('\n')}\n`,
      resolvedLang: 'typescript',
    })
    const shown = [50, 150, 250, 350]
    const renders = vi.spyOn(FileDiff.prototype, 'render')
    const [revealLines, setRevealLines] = createSignal<PierreDiffLine[]>(shown.slice(0, 3).map(lineNumber => ({ side: 'additions', lineNumber })))
    const isDrawn = (line: number) => queryComposed(host, `[data-column-number="${line}"]`) !== null
    const dispose = createRoot((d) => {
      createPierreDiffSurface({
        container: () => host,
        fileDiff: () => diff,
        options: () => ({ disableFileHeader: true, diffStyle: 'unified', hunkSeparators: 'line-info', expansionLineCount: 10 }),
        revealLines,
      })
      return d
    })
    expect(shown.map(isDrawn)).toEqual([true, true, true, false])
    expect(renders).toHaveBeenCalledTimes(2)

    // Lines that show already need no render, and a new one needs one.
    renders.mockClear()
    setRevealLines(lines => [...lines])
    expect(renders).not.toHaveBeenCalled()
    setRevealLines(lines => [...lines, { side: 'deletions', lineNumber: 350 }])
    expect(renders).toHaveBeenCalledOnce()
    expect(isDrawn(350)).toBe(true)
    renders.mockRestore()
    dispose()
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

  it('keeps latched highlight confirmation across repeated deferred owner renders after LRU eviction', async () => {
    const host = createHost()
    const [paused, setPaused] = createSignal(true)
    const file = makeFile({ cacheKey: 'file:repeated-hold-evict:v1' })

    const hold = holdWorkerReplies('lib/pierreDiffsWorker.ts')
    let handle!: ReturnType<typeof createPierreFileSurface>
    const dispose = createRoot((d) => {
      handle = createPierreFileSurface({
        container: () => host,
        file: () => file,
        options: () => ({ disableFileHeader: true, overflow: 'wrap' }),
        paused,
      })
      return d
    })

    await vi.waitFor(() => {
      expect(composedTextContent(host)).toContain('const greeting = "hello"')
    })
    await hold.release()
    await settleWorkerReplies()
    expect(host.getAttribute('data-pierre-highlighted')).toBeNull()

    const pool = getPierreWorkerPool()!
    expect(pool.evictFileFromCache(file.cacheKey!)).toBe(true)

    // A second deferred owner render while held (e.g., i18n/message refresh after
    // eviction) must not erase the already-latched confirmation key.
    handle.instance()!.onMessagesChange()

    setPaused(false)
    await vi.waitFor(() => {
      expect(host.getAttribute('data-pierre-highlighted')).toBe('true')
    })

    dispose()
  })

  it('cleans up instance, removes data-pierre-highlighted, and does not repaint stale target when target becomes undefined or on dispose', async () => {
    const host = createHost()
    const [paused, setPaused] = createSignal(false)
    const [file, setFile] = createSignal<PierreFileContents | undefined>(makeFile({ cacheKey: 'file:teardown:v1' }))
    let handle!: ReturnType<typeof createPierreFileSurface>
    const dispose = createRoot((d) => {
      handle = createPierreFileSurface({
        container: () => host,
        file,
        options: () => ({ disableFileHeader: true, overflow: 'wrap' }),
        paused,
      })
      return d
    })

    await settleWorkerReplies()
    await vi.waitFor(() => {
      expect(host.getAttribute('data-pierre-highlighted')).toBe('true')
    })

    const inst = handle.instance()!
    const cleanUpSpy = vi.spyOn(inst, 'cleanUp')

    setPaused(true)
    setFile(undefined)
    expect(cleanUpSpy).toHaveBeenCalledOnce()
    expect(handle.instance()).toBeUndefined()
    expect(host.getAttribute('data-pierre-highlighted')).toBeNull()

    // Lifting pause must not repaint the stale cleared target back into host.
    setPaused(false)
    await settleWorkerReplies()
    expect(handle.instance()).toBeUndefined()
    expect(host.getAttribute('data-pierre-highlighted')).toBeNull()

    // Re-mounting and disposing must also strip data-pierre-highlighted from host.
    setFile(makeFile({ cacheKey: 'file:teardown:v2' }))
    await settleWorkerReplies()
    await vi.waitFor(() => {
      expect(host.getAttribute('data-pierre-highlighted')).toBe('true')
    })
    dispose()
    expect(host.getAttribute('data-pierre-highlighted')).toBeNull()
  })

  it('does not track reactive signals read inside onPostRender', async () => {
    const host = createHost()
    const [meta, setMeta] = createSignal('initial')
    let handle!: ReturnType<typeof createPierreFileSurface>
    const dispose = createRoot((d) => {
      handle = createPierreFileSurface({
        container: () => host,
        file: () => makeFile({ cacheKey: 'file:untrack-postrender:v1' }),
        options: () => ({ disableFileHeader: true, overflow: 'wrap' }),
        onPostRender: () => {
          void meta()
        },
      })
      return d
    })

    await settleWorkerReplies()
    await vi.waitFor(() => {
      expect(host.getAttribute('data-pierre-highlighted')).toBe('true')
    })

    const renderSpy = vi.spyOn(handle.instance()!, 'render')
    setMeta('changed')
    await settleWorkerReplies()
    expect(renderSpy).not.toHaveBeenCalled()

    dispose()
  })

  it('dispatches a single render and worker highlight on same-polarity theme switch instead of rendering twice', async () => {
    const host = createHost()
    const file = makeFile({ cacheKey: 'file:single-theme-render:v1' })
    const onPostRender = vi.fn()
    let handle!: ReturnType<typeof createPierreFileSurface>
    const dispose = createRoot((d) => {
      handle = createPierreFileSurface({
        container: () => host,
        file: () => file,
        options: () => ({ disableFileHeader: true, overflow: 'wrap' }),
        onPostRender,
      })
      return d
    })

    await settleWorkerReplies()
    await vi.waitFor(() => {
      expect(host.getAttribute('data-pierre-highlighted')).toBe('true')
    })

    // Evict cached old-theme AST so any premature render before setRenderOptions
    // would also dispatch a cancelled worker highlight under the stale theme.
    getPierreWorkerPool()!.evictFileFromCache(file.cacheKey!)
    const renderSpy = vi.spyOn(handle.instance()!, 'render')
    const requests = recordWorkerRequests('lib/pierreDiffsWorker.ts')
    const hold = holdWorkerReplies('lib/pierreDiffsWorker.ts')

    await setSyntaxTheme({
      pair: syntaxPairFor('nord'),
      variant: { id: 'nord-light', polarity: 'light' },
    })
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()

    // While worker replies are held, no premature render or worker file request
    // runs under the old theme: only the single post-setRenderOptions render
    // runs once `pool.setRenderOptions` updates the pool theme.
    await vi.waitFor(() => {
      expect(requests.filter(req => req.type === 'set-render-options')).toHaveLength(1)
      expect(renderSpy).toHaveBeenCalledTimes(1)
    })
    expect(requests.filter(req => req.type === 'file')).toHaveLength(0)

    await hold.release()
    await settleWorkerReplies()
    await vi.waitFor(() => {
      expect(host.getAttribute('data-pierre-highlighted')).toBe('true')
    })
    expect(requests.filter(req => req.type === 'file')).toHaveLength(1)

    dispose()
  })

  it('confirms data-pierre-highlighted when the worker pool falls back to local highlighting', async () => {
    const host = createHost()
    const pool = getPierreWorkerPool()!
    vi.spyOn(pool, 'isWorkingPool').mockReturnValue(false)

    const dispose = createRoot((d) => {
      createPierreFileSurface({
        container: () => host,
        file: () => makeFile({ cacheKey: 'file:local-fallback:v1' }),
        options: () => ({ disableFileHeader: true, overflow: 'wrap' }),
      })
      return d
    })

    await settleWorkerReplies()
    await vi.waitFor(() => {
      expect(queryComposed(host, 'span[style*="--diffs-token-"]')).not.toBeNull()
      expect(host.getAttribute('data-pierre-highlighted')).toBe('true')
    })

    dispose()
  })

  it('scopes unsafeCSS so file surfaces omit diff tint overrides and diff surfaces omit elision styles', () => {
    const fileHost = createHost()
    const diffHost = createHost()
    let fileHandle: ReturnType<typeof createPierreFileSurface> | undefined
    let diffHandle: ReturnType<typeof createPierreDiffSurface> | undefined

    const dispose = createRoot((d) => {
      fileHandle = createPierreFileSurface({
        container: () => fileHost,
        file: () => makeFile({ cacheKey: 'file:scoped-css:v1' }),
        options: () => ({ disableFileHeader: true, overflow: 'wrap' }),
      })
      diffHandle = createPierreDiffSurface({
        container: () => diffHost,
        fileDiff: () => makeDiff({ cacheKey: 'diff:scoped-css:v1' }),
        options: () => ({ disableFileHeader: true, overflow: 'wrap' }),
      })
      return d
    })

    const fileCss = fileHandle!.instance()!.options.unsafeCSS ?? ''
    const diffCss = diffHandle!.instance()!.options.unsafeCSS ?? ''
    expect(fileCss).not.toContain('--lm-diffs-bg-deletion')
    expect(fileCss).not.toContain('--lm-diffs-bg-addition')
    expect(fileCss).not.toContain('[data-expand-all-button]')
    expect(fileCss).toContain('[data-elision-row]')
    expect(diffCss).toContain('--lm-diffs-bg-deletion')
    expect(diffCss).toContain('--lm-diffs-bg-addition')
    expect(diffCss).toContain('[data-expand-all-button]')
    expect(diffCss).not.toContain('[data-elision-row]')

    dispose()
  })

  it('clears scrollbar-gutter and clips wrapped code blocks on both file and diff surfaces', () => {
    const fileHost = createHost()
    const diffHost = createHost()
    let fileHandle: ReturnType<typeof createPierreFileSurface> | undefined
    let diffHandle: ReturnType<typeof createPierreDiffSurface> | undefined

    const dispose = createRoot((d) => {
      fileHandle = createPierreFileSurface({
        container: () => fileHost,
        file: () => makeFile({ cacheKey: 'file:wrap-gutter:v1' }),
        options: () => ({ disableFileHeader: true, overflow: 'wrap' }),
      })
      diffHandle = createPierreDiffSurface({
        container: () => diffHost,
        fileDiff: () => makeDiff({ cacheKey: 'diff:wrap-gutter:v1' }),
        options: () => ({ disableFileHeader: true, overflow: 'wrap' }),
      })
      return d
    })

    for (const css of [fileHandle!.instance()!.options.unsafeCSS ?? '', diffHandle!.instance()!.options.unsafeCSS ?? '']) {
      expect(css).toMatch(/\[data-code\]\s*\{[^}]*scrollbar-gutter:\s*auto;/)
      expect(css).toMatch(/\[data-overflow="wrap"\]\s+\[data-code\]\s*\{[^}]*overflow:\s*clip;/)
      expect(css).toMatch(/\[data-overflow="wrap"\]\s+\[data-code\]\s*\{[^}]*padding-bottom:\s*var\(--diffs-gap-block\);/)
    }

    dispose()
  })

  it('aligns inner expand-line and hunk-separator corner radii to --radius-small across unified, split, and multi-button layouts', () => {
    const fileHost = createHost()
    const diffHost = createHost()
    let fileHandle: ReturnType<typeof createPierreFileSurface> | undefined
    let diffHandle: ReturnType<typeof createPierreDiffSurface> | undefined

    const dispose = createRoot((d) => {
      fileHandle = createPierreFileSurface({
        container: () => fileHost,
        file: () => makeFile({ cacheKey: 'file:radii:v1' }),
        options: () => ({ disableFileHeader: true, overflow: 'wrap' }),
      })
      diffHandle = createPierreDiffSurface({
        container: () => diffHost,
        fileDiff: () => makeDiff({ cacheKey: 'diff:radii:v1' }),
        options: () => ({ disableFileHeader: true, overflow: 'wrap' }),
      })
      return d
    })

    const fileCss = fileHandle!.instance()!.options.unsafeCSS ?? ''
    const diffCss = diffHandle!.instance()!.options.unsafeCSS ?? ''

    for (const css of [fileCss, diffCss]) {
      expect(css).toMatch(/\[data-expand-line\]\s*\{[^}]*border-radius:\s*var\(--radius-small\);/)
      expect(css).not.toContain('--radius-medium')
    }

    // Unified and split content caps: split keeps only left radii on [data-separator-content].
    expect(diffCss).toMatch(/\[data-gutter\]\s+\[data-separator='line-info'\]\s+\[data-separator-content\]\s*\{[^}]*border-top-left-radius:\s*var\(--radius-small\);[^}]*border-bottom-left-radius:\s*var\(--radius-small\);/)
    expect(diffCss).toMatch(/\[data-unified\]\s+\[data-separator='line-info'\]\s+\[data-separator-wrapper\]\s+\[data-separator-content\]\s*\{[^}]*border-radius:\s*var\(--radius-small\);/)

    // Split right endcap covers both scroll ([data-gutter]) and wrap ([data-content]) modes.
    expect(diffCss).toContain('[data-additions] [data-gutter] [data-separator=\'line-info\'] [data-separator-wrapper]')
    expect(diffCss).toContain('[data-overflow=\'wrap\'] [data-additions] [data-content] [data-separator=\'line-info\'] [data-separator-wrapper]')

    // Multi-button corner seams: side-by-side default unsets [data-expand-down], and fine-pointer stacks split top/bottom.
    expect(diffCss).toMatch(/\[data-separator='line-info'\]\s+\[data-separator-wrapper\]\[data-separator-multi-button\]\s+\[data-expand-down\]\s*\{[^}]*border-top-left-radius:\s*unset;[^}]*border-bottom-left-radius:\s*unset;/)
    expect(diffCss).toMatch(/@media\s*\(pointer:\s*fine\)\s*\{[\s\S]*\[data-separator='line-info'\]\s+\[data-separator-wrapper\]\[data-separator-multi-button\]\s+\[data-expand-up\]\s*\{[^}]*border-top-left-radius:\s*var\(--radius-small\);[^}]*border-bottom-left-radius:\s*unset;/)
    expect(diffCss).toMatch(/@media\s*\(pointer:\s*fine\)\s*\{[\s\S]*\[data-separator='line-info'\]\s+\[data-separator-wrapper\]\[data-separator-multi-button\]\s+\[data-expand-down\]\s*\{[^}]*border-top-left-radius:\s*unset;[^}]*border-bottom-left-radius:\s*var\(--radius-small\);/)

    dispose()
  })
})
