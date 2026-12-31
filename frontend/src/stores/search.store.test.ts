import type { SearchStreamHandle } from '~/api/workerSearch'
import type { SearchStreamEvent } from '~/generated/proto/leapmux/v1/search_pb'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { bufferStreamHandle } from '~/api/streamBuffer'
import {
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
import {
  deleteAccountData,
  hydrateStorageAccount,
  KEY_SEARCH_UI_PREFS,
  localStorageGet,
  setStorageAccount,
  storageAccountFor,
} from '~/lib/browserStorage'
import { createSearchStore } from './search.store'

const TEST_ACCOUNT = storageAccountFor('https://hub.example.test', 'u-search-test')

function makeMockStream(events: SearchStreamEvent[], onCancel?: () => void): SearchStreamHandle {
  let msgCb: ((e: SearchStreamEvent) => void) | null = null
  let endCb: (() => void) | null = null
  let cancelled = false
  const buffered = bufferStreamHandle<SearchStreamEvent>({
    onMessage: (cb) => { msgCb = cb },
    onEnd: (cb) => { endCb = cb },
    onError: () => {},
  })
  queueMicrotask(() => {
    if (cancelled)
      return
    for (const ev of events) {
      if (cancelled)
        return
      msgCb?.(ev)
    }
    if (!cancelled)
      endCb?.()
  })
  return {
    onEvent: buffered.onEvent,
    onEnd: buffered.onEnd,
    onError: buffered.onError,
    cancel: () => {
      cancelled = true
      onCancel?.()
    },
  }
}

describe('search.store', () => {
  beforeEach(async () => {
    await hydrateStorageAccount(TEST_ACCOUNT)
    setStorageAccount(TEST_ACCOUNT)
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('runs multi-Worker stats_only pre-pass on BEST sort and carries globalCorpusStats into page 1 and page 2', async () => {
    const recordedChatCalls: { workerId: string, statsOnly: boolean, cursor: string, globalDocCount: bigint }[] = []

    await createRoot(async (dispose) => {
      const store = createSearchStore({
        debounceMs: 0,
        getContext: () => ({
          activeWorkspaceId: 'ws-1',
          activeWorkingDir: '/repo',
          onlineWorkerIds: ['w1', 'w2'],
          offlineWorkerIds: [],
          workspaceRootsByWorker: new Map([['w1', ['/repo']]]),
          memoryLeaderWorkerId: 'w1',
        }),
        transport: {
          streamTranscripts: async (workerId, req) => {
            recordedChatCalls.push({
              workerId,
              statsOnly: Boolean(req.common?.statsOnly),
              cursor: req.common?.cursor ?? '',
              globalDocCount: req.common?.globalCorpusStats?.docCount ?? 0n,
            })
            if (req.common?.statsOnly) {
              return makeMockStream([
                create(SearchStreamEventSchema, {
                  event: {
                    case: 'end',
                    value: create(SearchStreamEndSchema, {
                      complete: true,
                      corpusStats: create(SearchCorpusStatsSchema, {
                        docCount: workerId === 'w1' ? 100n : 200n,
                        totalTokenLen: 3000n,
                        docFreqs: [create(SearchTermCountSchema, { term: 'retry', count: 5 })],
                      }),
                    }),
                  },
                }),
              ])
            }
            const pageTag = req.common?.cursor ? 'p2' : 'p1'
            return makeMockStream([
              create(SearchStreamEventSchema, {
                event: {
                  case: 'hits',
                  value: create(SearchHitsBatchSchema, {
                    hits: [
                      create(SearchHitSchema, {
                        domain: SearchDomain.CHAT,
                        hitId: `chat:${workerId}:${pageTag}`,
                        workerId,
                        title: `Hit ${workerId} ${pageTag}`,
                        timestampMs: 1_700_000_000_000n,
                        stats: create(SearchHitStatsSchema, {
                          matchTier: 1,
                          docTokenLen: 30,
                          termFreqs: [create(SearchTermCountSchema, { term: 'retry', count: 2 })],
                        }),
                      }),
                    ],
                  }),
                },
              }),
              create(SearchStreamEventSchema, {
                event: {
                  case: 'end',
                  value: create(SearchStreamEndSchema, {
                    complete: true,
                    hasMore: pageTag === 'p1',
                    nextCursor: pageTag === 'p1' ? `cur-${workerId}` : '',
                  }),
                },
              }),
            ])
          },
        },
      })

      store.setActiveDomain('chat')
      store.setSort(SearchSort.BEST)
      store.setRawQuery('retry', true)
      await vi.waitFor(() => expect(store.loading()).toBe(false))

      // Pre-pass (2 statsOnly calls) + page 1 (2 calls carrying merged docCount = 300).
      expect(recordedChatCalls.filter(c => c.statsOnly)).toHaveLength(2)
      const page1Calls = recordedChatCalls.filter(c => !c.statsOnly)
      expect(page1Calls).toHaveLength(2)
      expect(page1Calls.every(c => c.globalDocCount === 300n)).toBe(true)
      expect(store.hits().map(h => h.hitId).sort()).toEqual(['chat:w1:p1', 'chat:w2:p1'])
      expect(store.coverage().hasMore).toBe(true)

      await store.loadMore()
      const page2Calls = recordedChatCalls.filter(c => c.cursor !== '')
      expect(page2Calls).toHaveLength(2)
      expect(page2Calls.every(c => c.globalDocCount === 300n)).toBe(true)
      expect(store.hits()).toHaveLength(4)
      dispose()
    })
  })

  it('skips Workers without workspace roots on workspace-scoped SearchCode and routes Memory to leader Worker', async () => {
    const codeWorkers: string[] = []
    const codeRoots: Record<string, readonly string[]> = {}
    const memoryWorkers: string[] = []

    await createRoot(async (dispose) => {
      const store = createSearchStore({
        debounceMs: 0,
        getContext: () => ({
          activeWorkspaceId: 'ws-1',
          activeWorkingDir: '/repo-a',
          onlineWorkerIds: ['w1', 'w2'],
          offlineWorkerIds: [],
          workspaceRootsByWorker: new Map([['w1', ['/repo-a']]]),
          memoryLeaderWorkerId: 'w2',
        }),
        transport: {
          streamCode: async (wid, req) => {
            codeWorkers.push(wid)
            codeRoots[wid] = req.roots ?? []
            return makeMockStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })])
          },
          streamMemory: async (wid) => {
            memoryWorkers.push(wid)
            return makeMockStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })])
          },
        },
      })

      store.setScope('workspace')
      store.setActiveDomain('code')
      store.setRawQuery('token', true)
      await vi.waitFor(() => expect(store.loading()).toBe(false))
      expect(codeWorkers).toEqual(['w1'])
      expect(codeRoots.w1).toEqual(['/repo-a'])

      store.setActiveDomain('memory')
      await vi.waitFor(() => expect(store.loading()).toBe(false))
      expect(memoryWorkers).toEqual(['w2'])
      dispose()
    })
  })

  it('respects IME composition guard, never persists queries to browserStorage, and wipes state on account delete', async () => {
    let calls = 0
    await createRoot(async (dispose) => {
      const store = createSearchStore({
        debounceMs: 0,
        getContext: () => ({
          activeWorkspaceId: 'ws-1',
          activeWorkingDir: '/repo',
          onlineWorkerIds: ['w1'],
          offlineWorkerIds: [],
          workspaceRootsByWorker: new Map([['w1', ['/repo']]]),
        }),
        transport: {
          streamTranscripts: async () => {
            calls++
            return makeMockStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })])
          },
        },
      })

      store.setActiveDomain('chat')
      store.setComposing(true)
      store.setRawQuery('인증')
      await Promise.resolve()
      expect(calls).toBe(0)

      store.setComposing(false)
      await vi.waitFor(() => expect(calls).toBe(1))
      expect(store.recentQueries()).toEqual(['인증'])

      // Verify KEY_SEARCH_UI_PREFS stores ONLY non-sensitive UI prefs, never query text.
      store.setDockedWidth(480)
      const persisted = localStorageGet<Record<string, unknown>>(KEY_SEARCH_UI_PREFS)
      expect(persisted).toEqual({ dockedWidth: 480, scope: 'workspace', sort: SearchSort.BEST })
      expect(JSON.stringify(persisted)).not.toContain('인증')

      // Account data deletion wipes in-memory queries, hits, and recentQueries.
      await deleteAccountData(TEST_ACCOUNT)
      expect(store.rawQuery()).toBe('')
      expect(store.recentQueries()).toEqual([])
      expect(store.hits()).toEqual([])
      dispose()
    })
  })

  it('supports Next/Previous result stepping wrapping cleanly across hits', async () => {
    await createRoot(async (dispose) => {
      const store = createSearchStore({
        debounceMs: 0,
        getContext: () => ({
          activeWorkspaceId: '',
          activeWorkingDir: '',
          onlineWorkerIds: ['w1'],
          offlineWorkerIds: [],
          workspaceRootsByWorker: new Map(),
        }),
        transport: {
          streamTranscripts: async () => makeMockStream([
            create(SearchStreamEventSchema, {
              event: {
                case: 'hits',
                value: create(SearchHitsBatchSchema, {
                  hits: [
                    create(SearchHitSchema, { domain: SearchDomain.CHAT, hitId: 'h1', workerId: 'w1', title: 'First', timestampMs: 20n }),
                    create(SearchHitSchema, { domain: SearchDomain.CHAT, hitId: 'h2', workerId: 'w1', title: 'Second', timestampMs: 10n }),
                  ],
                }),
              },
            }),
            create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
          ]),
        },
      })

      store.setActiveDomain('chat')
      store.setSort(SearchSort.NEWEST)
      store.setRawQuery('hello', true)
      await vi.waitFor(() => expect(store.hits()).toHaveLength(2))

      expect(store.selectedHitId()).toBe('h1')
      expect(store.stepNextResult()?.hitId).toBe('h2')
      expect(store.stepNextResult()?.hitId).toBe('h1')
      expect(store.stepPreviousResult()?.hitId).toBe('h2')
      dispose()
    })
  })
})
