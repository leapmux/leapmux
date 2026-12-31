// @vitest-environment jsdom
import type { SearchStreamHandle } from '~/api/workerSearch'
import type { ChatRow } from '~/components/chat/model/row'
import type { SearchStreamEvent } from '~/generated/proto/leapmux/v1/search_pb'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { bufferStreamHandle } from '~/api/streamBuffer'
import { applyChatSearchHighlights } from '~/components/chat/chatSearchHighlight'
import { searchableTextForRow } from '~/components/chat/results/rowText'
import { buildArtifactSearchQuery } from '~/components/shell/searchHitTargets'
import {
  ArtifactHitTargetSchema,
  AutomationHitTargetSchema,
  ReviewHitTargetSchema,
  SearchCorpusStatsSchema,
  SearchDomain,
  SearchHitsBatchSchema,
  SearchHitSchema,
  SearchHitStatsSchema,
  SearchSort,
  SearchStreamEndSchema,
  SearchStreamEventSchema,
  SearchTermCountSchema,
} from '~/generated/proto/leapmux/v1/search_pb'
import { registerCommand, resetCommands } from '~/lib/shortcuts/commands'
import { setContext } from '~/lib/shortcuts/context'
import { WORKSPACE_KEYBINDINGS } from '~/lib/shortcuts/defaults'
import { activateBindings, resolve, unbindAll } from '~/lib/shortcuts/keybindings'
import { createSearchStore } from '~/stores/search.store'
import { groupHitsByDomain, scoreBM25, sortHits } from './distributedRank'
import { buildFindMatcher, clearPaneHighlights, collectTextRangesInRoot } from './documentHighlights'
import { parseSearchQuery } from './queryParser'

function makeStream(events: SearchStreamEvent[]): SearchStreamHandle {
  let msgCb: ((e: SearchStreamEvent) => void) | null = null
  let endCb: (() => void) | null = null
  const buffered = bufferStreamHandle<SearchStreamEvent>({
    onMessage: (cb) => { msgCb = cb },
    onEnd: (cb) => { endCb = cb },
    onError: () => {},
  })
  queueMicrotask(() => {
    for (const ev of events) msgCb?.(ev)
    endCb?.()
  })
  return {
    onEvent: buffered.onEvent,
    onEnd: buffered.onEnd,
    onError: buffered.onError,
    cancel: () => {},
  }
}

afterEach(() => {
  unbindAll()
  resetCommands()
  clearPaneHighlights('test-sweep1')
})

describe('Cluster F deep-review regressions', () => {
  it('ignores stray unmatched closing parenthesis at top level (SCAN-16)', () => {
    const parsed = parseSearchQuery('foo) bar')
    expect(parsed.error).toBeUndefined()
    expect(parsed.positiveTerms).toEqual(['foo', 'bar'])
  })

  it('does not treat double-negated term as positive (SCAN-17)', () => {
    const parsed = parseSearchQuery('-(-foo)')
    expect(parsed.error).toBeUndefined()
    expect(parsed.positiveTerms).toEqual([])
    expect(parsed.hasPositive).toBe(false)
  })

  it('accepts valid Go RE2 inline flags like /(?i)foo/ (TRAPS-12)', () => {
    const parsed = parseSearchQuery('/(?i)foo/')
    expect(parsed.error).toBeUndefined()
    expect(parsed.expr).toEqual({ kind: 'regex', value: '(?i)foo' })
  })

  it('keeps n immutable across terms and boosts review/automation workspace matches (SCAN-28, ALTITUDE-10)', () => {
    const stats = create(SearchCorpusStatsSchema, {
      docCount: 10n,
      totalTokenLen: 500n,
      docFreqs: [
        create(SearchTermCountSchema, { term: 'overflow', count: 100 }),
        create(SearchTermCountSchema, { term: 'rare', count: 1 }),
      ],
    })
    const makeMultiTerm = (terms: [string, number][]) => create(SearchHitSchema, {
      domain: SearchDomain.CHAT,
      hitId: 'h',
      workerId: 'w1',
      stats: create(SearchHitStatsSchema, {
        docTokenLen: 50,
        termFreqs: terms.map(([term, count]) => create(SearchTermCountSchema, { term, count })),
      }),
    })
    const s1 = scoreBM25(makeMultiTerm([['overflow', 1], ['rare', 1]]), stats, 0, '')
    const s2 = scoreBM25(makeMultiTerm([['rare', 1], ['overflow', 1]]), stats, 0, '')
    expect(s1).toBeCloseTo(s2, 9)

    const revHit = create(SearchHitSchema, {
      domain: SearchDomain.REVIEW,
      hitId: 'rev-1',
      workerId: 'w1',
      stats: create(SearchHitStatsSchema, { docTokenLen: 10 }),
      target: { case: 'review', value: create(ReviewHitTargetSchema, { commentId: 'c1', workspaceId: 'ws-active' }) },
    })
    const autoHit = create(SearchHitSchema, {
      domain: SearchDomain.AUTOMATION,
      hitId: 'auto-1',
      workerId: 'w1',
      stats: create(SearchHitStatsSchema, { docTokenLen: 10 }),
      target: { case: 'automation', value: create(AutomationHitTargetSchema, { automationId: 'a1', workspaceId: 'ws-active' }) },
    })
    expect(scoreBM25(revHit, undefined, 0, 'ws-active')).toBeGreaterThan(scoreBM25(revHit, undefined, 0, 'ws-other'))
    expect(scoreBM25(autoHit, undefined, 0, 'ws-active')).toBeGreaterThan(scoreBM25(autoHit, undefined, 0, 'ws-other'))
  })

  it('does not duplicate bestMatches inside domain groups (SCAN-43)', () => {
    const mk = (domain: SearchDomain, id: string) => create(SearchHitSchema, { domain, hitId: id, workerId: 'w1' })
    const hits = [
      mk(SearchDomain.CHAT, 'c1'),
      mk(SearchDomain.CODE, 'f1'),
      mk(SearchDomain.CHAT, 'c2'),
      mk(SearchDomain.CHAT, 'c3'),
      mk(SearchDomain.CODE, 'f2'),
    ]
    const grouped = groupHitsByDomain(hits, 3)
    expect(grouped.bestMatches.map(h => h.hitId)).toEqual(['c1', 'f1', 'c2'])
    const groupIds = grouped.groups.flatMap(g => g.hits.map(h => h.hitId))
    expect(groupIds).toEqual(['c3', 'f2'])
    expect(sortHits([], SearchSort.BEST, undefined, 0, '')).toEqual([])
  })

  it('terminates cleanly on zero-width regex against astral surrogate pairs (TRAPS-11)', () => {
    const matcher = buildFindMatcher('(?=.)', { regex: true })
    expect(matcher).not.toBeNull()
    expect(matcher!('😀a')).toEqual([])
  })

  it('matches across adjacent inline span elements (SWEEP-2)', () => {
    const div = document.createElement('div')
    div.innerHTML = '<span>foo</span><span>Bar</span>'
    const matcher = buildFindMatcher('fooBar')!
    const ranges = collectTextRangesInRoot(div, matcher)
    expect(ranges).toHaveLength(1)
    expect(ranges[0]!.toString()).toBe('fooBar')
  })

  it('recognizes ranges inside Shadow DOM as active (SWEEP-1)', () => {
    const host = document.createElement('div')
    host.setAttribute('data-chat-scroll-container', 'true')
    const row = document.createElement('div')
    row.setAttribute('data-message-seq', '7')
    const diffHost = document.createElement('div')
    const shadow = diffHost.attachShadow({ mode: 'open' })
    const span = document.createElement('span')
    span.textContent = 'needle_in_shadow'
    shadow.appendChild(span)
    row.appendChild(diffHost)
    host.appendChild(row)
    document.body.appendChild(host)

    const origCSS = globalThis.CSS
    const origHighlight = globalThis.Highlight
    const registry = new Map<string, unknown>()
    ;(globalThis as unknown as { CSS: unknown }).CSS = { highlights: registry }
    ;(globalThis as unknown as { Highlight: unknown }).Highlight = class MockHighlight {
      ranges: unknown[]
      constructor(...ranges: unknown[]) {
        this.ranges = ranges
      }
    }
    try {
      const res = applyChatSearchHighlights('test-sweep1', host, {
        query: 'needle_in_shadow',
        activeSeq: 7n,
      })
      expect(res.totalRanges).toBe(1)
      expect(res.activeRanges).toBe(1)
      expect(res.usedFallback).toBe(false)
    }
    finally {
      ;(globalThis as unknown as { CSS: unknown }).CSS = origCSS
      ;(globalThis as unknown as { Highlight: unknown }).Highlight = origHighlight
      host.remove()
    }
  })

  it('enforces search.store invariants for modes, coverage, composition, and clear (SCAN-30..32, TRAPS-15, WRAPPERS-6, SCAN-25, DESIGN-10)', async () => {
    let seenCodeReq: unknown = null
    let seenChatReq: unknown = null
    await createRoot(async (dispose) => {
      const store = createSearchStore({
        debounceMs: 0,
        getContext: () => ({
          activeWorkspaceId: 'ws-1',
          activeWorkingDir: '/repo',
          onlineWorkerIds: ['w1'],
          offlineWorkerIds: ['w-offline'],
          workspaceRootsByWorker: new Map([['w1', ['/repo']]]),
        }),
        transport: {
          streamTranscripts: async (_wid, req) => {
            seenChatReq = req
            return makeStream([
              create(SearchStreamEventSchema, {
                event: {
                  case: 'hits',
                  value: create(SearchHitsBatchSchema, {
                    hits: [create(SearchHitSchema, { domain: SearchDomain.CHAT, hitId: 'c1', workerId: 'w1' })],
                  }),
                },
              }),
              // WRAPPERS-6: stream ends cleanly WITHOUT SearchStreamEnd event
            ])
          },
          streamCode: async (_wid, req) => {
            seenCodeReq = req
            return makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })])
          },
          streamArtifacts: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
          streamMemory: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
          streamReviews: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
          streamAutomations: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        },
      })

      // DESIGN-10: opening mobile closes dialog
      store.openDialog()
      store.openMobile()
      expect(store.dialogOpen()).toBe(false)
      expect(store.mobileOpen()).toBe(true)

      // SCAN-30: regexMode and literalMode are mutually exclusive
      store.toggleRegexMode()
      expect(store.regexMode()).toBe(true)
      store.toggleLiteralMode()
      expect(store.literalMode()).toBe(true)
      expect(store.regexMode()).toBe(false)
      store.toggleLiteralMode()

      // SCAN-32 & WRAPPERS-6 & SCAN-25: targeting online worker w1 ignores w-offline,
      // but missing SearchStreamEnd still marks complete=false; filters forward agent/ext/is:hidden.
      store.setSelectedWorkerId('w1')
      store.setRawQuery('needle agent:ag-7 ext:ts is:hidden', true)
      await new Promise(r => setTimeout(r, 20))
      expect(store.coverage().complete).toBe(false)
      expect((seenChatReq as { agentIds?: string[] })?.agentIds).toEqual(['ag-7'])
      expect((seenCodeReq as { glob?: string[], includeHidden?: boolean })?.glob).toEqual(['**/*.ts'])
      expect((seenCodeReq as { includeHidden?: boolean })?.includeHidden).toBe(true)

      // TRAPS-15: setComposing(false) clears stale hits when query was cleared during composition
      store.setComposing(true)
      store.setRawQuery('')
      store.setComposing(false)
      await new Promise(r => setTimeout(r, 20))
      expect(store.hits()).toEqual([])

      // SCAN-31: clearInMemoryState resets selectedWorkerId, activeDomain, and all toggles
      store.setActiveDomain('code')
      store.setSelectedWorkerId('w1')
      store.toggleCaseSensitive()
      store.toggleIncludeClosed()
      store.clearInMemoryState()
      expect(store.activeDomain()).toBe('all')
      expect(store.selectedWorkerId()).toBeNull()
      expect(store.caseSensitive()).toBe(false)
      expect(store.includeClosed()).toBe(false)

      dispose()
    })
  })

  it('extracts typed execute commands output and read path (HANDOFF-51)', () => {
    const execRow = {
      kind: 'tool',
      role: 'result',
      call: {
        id: 't1',
        name: 'Bash',
        title: 'Run tests',
        kind: 'execute',
        status: 'completed',
        request: { command: 'go test ./...' },
        result: { kind: 'execute', commands: [{ command: 'go test ./...', output: 'FAIL TestFoo', exitCode: 1 }] },
      },
    } as unknown as ChatRow
    const text = searchableTextForRow(execRow)
    expect(text).toContain('go test ./...')
    expect(text).toContain('FAIL TestFoo')

    const readRow = {
      kind: 'tool',
      role: 'result',
      call: {
        id: 't2',
        name: 'Read',
        kind: 'read',
        status: 'completed',
        request: { path: 'src/app.ts' },
        result: { kind: 'read', fallbackContent: 'export const magic = 42' },
      },
    } as unknown as ChatRow
    const readText = searchableTextForRow(readRow)
    expect(readText).toContain('src/app.ts')
    expect(readText).toContain('export const magic = 42')
  })

  it('preserves matchedInSource in artifact search query (SWEEP-3)', () => {
    const hit = create(SearchHitSchema, {
      domain: SearchDomain.ARTIFACT,
      hitId: 'art:1',
      workerId: 'w1',
      target: {
        case: 'artifact',
        value: create(ArtifactHitTargetSchema, {
          artifactId: 'a1',
          revisionId: 'r1',
          matchedInSource: true,
        }),
      },
    })
    const req = buildArtifactSearchQuery(hit, 'needle', 7)
    expect(req?.matchedInSource).toBe(true)
  })

  it('enforces shortcut precedence, F4 guards, and conditional preventDefault (SWEEP-4, REMOVALS-9, REMOVALS-10)', () => {
    // SWEEP-4: terminal.find beats app.toggleLauncherFullView on Ctrl+Shift+F when terminalFocused & non-mac
    setContext('platform', 'linux')
    setContext('terminalFocused', true)
    setContext('launcherExpandable', true)
    setContext('dialogOpen', false)
    setContext('browserFocused', false)
    const modShiftF = WORKSPACE_KEYBINDINGS.filter(b => b.key === '$mod+Shift+f')
    expect(resolve(modShiftF, '$mod+Shift+f')).toBe('terminal.find')

    // REMOVALS-10: F4 and Shift+F4 do not match when terminalFocused or browserFocused
    const f4 = WORKSPACE_KEYBINDINGS.filter(b => b.key === 'F4')
    expect(resolve(f4, 'F4')).toBeNull()
    setContext('terminalFocused', false)
    setContext('browserFocused', true)
    expect(resolve(f4, 'F4')).toBeNull()
    setContext('browserFocused', false)
    expect(resolve(f4, 'F4')).toBe('app.searchNextResult')

    // REMOVALS-9: returning false from a command handler leaves keydown default unprevented
    const handler = vi.fn(() => false)
    registerCommand({ id: 'app.findInPane', title: 'Find', handler })
    activateBindings([{ key: '$mod+f', command: 'app.findInPane' }], 'workspace')
    const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad|iPod/i.test(navigator.platform)
    const ev = new KeyboardEvent('keydown', { key: 'f', code: 'KeyF', ...(isMac ? { metaKey: true } : { ctrlKey: true }), cancelable: true })
    window.dispatchEvent(ev)
    expect(handler).toHaveBeenCalledTimes(1)
    expect(ev.defaultPrevented).toBe(false)
  })
})
