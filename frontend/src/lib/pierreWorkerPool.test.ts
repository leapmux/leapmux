import { afterEach, describe, expect, it, vi } from 'vitest'
import { DEFAULT_THEME_ID } from '~/styles/themes'
import {
  holdWorkerReplies,
  recordWorkerRequests,
  resetWorkerStandIns,
  settleWorkerReplies,
} from '~/test-support/fakeWorker'
import { TEST_ACCOUNT, TEST_USER_ID } from '~/test-support/testAccount'
import {
  _resetHighlightsWasmForTest,
  _setHighlightsWasmAvailableForTest,
} from './highlightsEngine'
import { PIERRE_TOKENIZE_MAX_LINE_LENGTH } from './pierreConstants'
import {
  getPierreWorkerPool,
  resetPierreWorkerPoolForTests,
} from './pierreWorkerPool'
import { syntaxPairFor } from './syntaxThemes'
import { _resetSyntaxThemeForTests, setSyntaxTheme } from './syntaxThemeStore'

describe('pierreWorkerPool', () => {
  afterEach(async () => {
    resetWorkerStandIns()
    resetPierreWorkerPoolForTests()
    _resetHighlightsWasmForTest()
    vi.unstubAllGlobals()
    await setSyntaxTheme({
      pair: syntaxPairFor(DEFAULT_THEME_ID),
      variant: { id: 'default-light', polarity: 'light' },
    })
    _resetSyntaxThemeForTests()
    await settleWorkerReplies()
  })

  it('returns undefined before WASM is ready or when Worker is absent', () => {
    _setHighlightsWasmAvailableForTest(false)
    expect(getPierreWorkerPool()).toBeUndefined()

    _resetHighlightsWasmForTest({ skipSyncInit: true })
    expect(getPierreWorkerPool()).toBeUndefined()

    _resetHighlightsWasmForTest()
    vi.stubGlobal('Worker', undefined)
    expect(getPierreWorkerPool()).toBeUndefined()
  })

  it('creates a singleton pool configured for @pierre/highlights, @pierre/patches, word-alt, and worker-only offloading', () => {
    const pool = getPierreWorkerPool()
    expect(pool).toBeDefined()
    expect(getPierreWorkerPool()).toBe(pool)
    expect(pool!.getPreferredHighlighter()).toBe('highlights')
    expect(pool!.getDiffRenderOptions()).toMatchObject({
      preferredDiffLib: '@pierre/patches',
      lineDiffType: 'word-alt',
      tokenizeMaxLineLength: PIERRE_TOKENIZE_MAX_LINE_LENGTH,
    })
    expect(pool!.getFileRenderOptions()).toMatchObject({
      tokenizeMaxLineLength: PIERRE_TOKENIZE_MAX_LINE_LENGTH,
    })
    expect(pool!.getStats().configuredWorkers).toBe(1)
    // mainThreadMaxCharacters is omitted (-1), so even 0-char and 1-char files offload to the worker.
    expect(pool!.shouldHighlightOnMainThread({
      name: 'empty.ts',
      contents: '',
      lang: 'typescript',
    })).toBe(false)
    expect(pool!.shouldHighlightOnMainThread({
      name: 'a.ts',
      contents: 'x',
      lang: 'typescript',
    })).toBe(false)
  })

  it('replaces the pool, and its caches, when the data of the account is deleted', async () => {
    vi.resetModules()
    const storage = await import('./browserStorage')
    const { getPierreWorkerPool, resetPierreWorkerPoolForTests } = await import('./pierreWorkerPool')
    storage.setStorageAccountForTests(TEST_USER_ID)
    const pool = getPierreWorkerPool()!
    const terminate = vi.spyOn(pool, 'terminate')

    await storage.deleteAccountData(TEST_ACCOUNT)

    expect(terminate).toHaveBeenCalledOnce()
    expect(getPierreWorkerPool()).not.toBe(pool)
    resetPierreWorkerPoolForTests()
  })

  it('registers vendored Zed light themes and syncs theme changes without blocking setSyntaxTheme', async () => {
    const pool = getPierreWorkerPool()!
    await pool.initialize()
    await settleWorkerReplies()

    const hold = holdWorkerReplies('lib/pierreDiffsWorker.ts')
    const requests = recordWorkerRequests('lib/pierreDiffsWorker.ts')

    // setSyntaxTheme resolves immediately even while the Pierre worker replies are held.
    const nord = syntaxPairFor('nord')
    await setSyntaxTheme({
      pair: nord,
      variant: { id: 'nord-light', polarity: 'light' },
    })
    await settleWorkerReplies()

    expect(requests.some(req => req.type === 'set-render-options')).toBe(true)
    expect(hold.pending()).toBeGreaterThan(0)

    await hold.release()
    await settleWorkerReplies()

    expect(pool.getFileRenderOptions().theme).toEqual({
      light: nord.light,
      dark: nord.dark,
    })
  })

  it('ignores syntax theme updates before the pool exists and uses the latest theme on creation', async () => {
    const requests = recordWorkerRequests('lib/pierreDiffsWorker.ts')
    const tokyo = syntaxPairFor('tokyo-night')
    await setSyntaxTheme({
      pair: tokyo,
      variant: { id: 'tokyo-night-light', polarity: 'light' },
    })
    await settleWorkerReplies()
    expect(requests).toEqual([])

    const pool = getPierreWorkerPool()!
    expect(pool.getFileRenderOptions().theme).toEqual({
      light: tokyo.light,
      dark: tokyo.dark,
    })
  })

  it('terminates the pool and unsubscribes theme updates on resetPierreWorkerPoolForTests', async () => {
    const first = getPierreWorkerPool()!
    const requests = recordWorkerRequests('lib/pierreDiffsWorker.ts')
    await first.initialize()
    await settleWorkerReplies()

    resetPierreWorkerPoolForTests()
    const countAfterReset = requests.length

    await setSyntaxTheme({
      pair: syntaxPairFor('nord'),
      variant: { id: 'nord-light', polarity: 'light' },
    })
    await settleWorkerReplies()
    expect(requests).toHaveLength(countAfterReset)

    const second = getPierreWorkerPool()!
    expect(second).not.toBe(first)
  })
})
