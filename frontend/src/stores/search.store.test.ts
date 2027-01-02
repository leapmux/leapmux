import type { SearchStreamHandle } from '~/api/workerSearch'
import type { SearchStreamEvent } from '~/generated/proto/leapmux/v1/search_pb'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { bufferStreamHandle } from '~/api/streamBuffer'
import { MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import {
  SearchCaseMode,
  SearchCorpusStatsSchema,
  SearchDomain,
  SearchHitsBatchSchema,
  SearchHitSchema,
  SearchHitStatsSchema,
  SearchQueryMode,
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

  it('copies filters and text to a Search tab that stays independent of its source', () => {
    createRoot((dispose) => {
      try {
        const quick = createSearchStore()
        quick.toggleCaseSensitive()
        quick.toggleIncludeArchived()
        quick.setSelectedWorkerId('w1')
        quick.setRawQuery('original')
        const tab = createSearchStore({ seed: quick.snapshot() })
        quick.clearInMemoryState()
        expect(tab.rawQuery()).toBe('original')
        expect(tab.includeArchived()).toBe(true)
        expect(tab.selectedWorkerId()).toBe('w1')
        expect(tab.caseSensitive()).toBe(true)
        tab.setRawQuery('next')
        expect(quick.rawQuery()).toBe('')
      }
      finally {
        dispose()
      }
    })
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

  it('keeps frozen per-domain corpusStats without double-counting across stats_only, page 1, and loadMore page 2', async () => {
    const w1Stats = create(SearchCorpusStatsSchema, {
      docCount: 100n,
      totalTokenLen: 5000n,
      docFreqs: [
        create(SearchTermCountSchema, { term: 'alpha', count: 1 }),
        create(SearchTermCountSchema, { term: 'beta', count: 90 }),
      ],
    })
    const w2Stats = create(SearchCorpusStatsSchema, {
      docCount: 120n,
      totalTokenLen: 6000n,
      docFreqs: [
        create(SearchTermCountSchema, { term: 'alpha', count: 100 }),
        create(SearchTermCountSchema, { term: 'beta', count: 5 }),
      ],
    })
    // True merged CHAT global stats: N=220, alpha=101, beta=95 => beta is rarer than alpha.
    // Re-accumulating W1's local stats on page 2 (when only W1 has hasMore) would skew beta's df
    // above alpha's and flip the ranking to [alpha, beta].
    const makeHit = (id: string, workerId: string, term: string) => create(SearchHitSchema, {
      domain: SearchDomain.CHAT,
      hitId: id,
      workerId,
      title: id,
      timestampMs: 1_700_000_000_000n,
      stats: create(SearchHitStatsSchema, {
        matchTier: 1,
        docTokenLen: 50,
        termFreqs: [create(SearchTermCountSchema, { term, count: 2 })],
      }),
    })

    await createRoot(async (dispose) => {
      const store = createSearchStore({
        debounceMs: 0,
        getContext: () => ({
          activeWorkspaceId: '',
          activeWorkingDir: '',
          onlineWorkerIds: ['w1', 'w2'],
          offlineWorkerIds: [],
          workspaceRootsByWorker: new Map(),
        }),
        transport: {
          streamTranscripts: async (workerId, req) => {
            const localStats = workerId === 'w1' ? w1Stats : w2Stats
            if (req.common?.statsOnly) {
              return makeMockStream([
                create(SearchStreamEventSchema, {
                  event: {
                    case: 'end',
                    value: create(SearchStreamEndSchema, { complete: true, corpusStats: localStats }),
                  },
                }),
              ])
            }
            const isPage2 = Boolean(req.common?.cursor)
            const batchHits = !isPage2
              ? (workerId === 'w1'
                  ? [makeHit('chat:alpha', 'w1', 'alpha')]
                  : [makeHit('chat:beta', 'w2', 'beta')])
              : [makeHit('chat:w1:p2', 'w1', 'alpha')]
            return makeMockStream([
              create(SearchStreamEventSchema, {
                event: {
                  case: 'hits',
                  value: create(SearchHitsBatchSchema, { hits: batchHits }),
                },
              }),
              create(SearchStreamEventSchema, {
                event: {
                  case: 'end',
                  value: create(SearchStreamEndSchema, {
                    complete: true,
                    hasMore: !isPage2 && workerId === 'w1',
                    nextCursor: !isPage2 && workerId === 'w1' ? 'cur-w1-p2' : '',
                    corpusStats: localStats,
                  }),
                },
              }),
            ])
          },
          streamArtifacts: async () => makeMockStream([
            create(SearchStreamEventSchema, {
              event: {
                case: 'end',
                value: create(SearchStreamEndSchema, {
                  complete: true,
                  // Unrelated domain where beta is extremely common; must NOT contaminate CHAT IDF.
                  corpusStats: create(SearchCorpusStatsSchema, {
                    docCount: 10_000n,
                    totalTokenLen: 500_000n,
                    docFreqs: [
                      create(SearchTermCountSchema, { term: 'alpha', count: 1 }),
                      create(SearchTermCountSchema, { term: 'beta', count: 9_500 }),
                    ],
                  }),
                }),
              },
            }),
          ]),
          streamCode: async () => makeMockStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
          streamMemory: async () => makeMockStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
          streamReviews: async () => makeMockStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
          streamAutomations: async () => makeMockStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        },
      })

      store.setActiveDomain('all')
      store.setSort(SearchSort.BEST)
      store.setRawQuery('alpha beta', true)
      await vi.waitFor(() => expect(store.loading()).toBe(false))

      expect(store.hits().map(h => h.hitId)).toEqual(['chat:beta', 'chat:alpha'])

      await store.loadMore()
      expect(store.hits().map(h => h.hitId)[0]).toBe('chat:beta')
      dispose()
    })
  })

  it('debounces rapid typing and cancels the prior in-flight stream via cancel()', async () => {
    vi.useFakeTimers()
    const cancelSpy = vi.fn()
    const queriesSent: string[] = []
    let releaseFirstStream: (() => void) | null = null

    await createRoot(async (dispose) => {
      const store = createSearchStore({
        debounceMs: 50,
        getContext: () => ({
          activeWorkspaceId: '',
          activeWorkingDir: '',
          onlineWorkerIds: ['w1'],
          offlineWorkerIds: [],
          workspaceRootsByWorker: new Map(),
        }),
        transport: {
          streamTranscripts: async (_wid, req) => {
            const q = req.common?.rawQuery ?? ''
            queriesSent.push(q)
            if (q === 'first') {
              let msgCb: ((e: SearchStreamEvent) => void) | null = null
              let endCb: (() => void) | null = null
              const buffered = bufferStreamHandle<SearchStreamEvent>({
                onMessage: (cb) => { msgCb = cb },
                onEnd: (cb) => { endCb = cb },
                onError: () => {},
              })
              releaseFirstStream = () => {
                msgCb?.(create(SearchStreamEventSchema, {
                  event: {
                    case: 'hits',
                    value: create(SearchHitsBatchSchema, {
                      hits: [create(SearchHitSchema, { domain: SearchDomain.CHAT, hitId: 'stale-first', workerId: 'w1', title: 'Stale' })],
                    }),
                  },
                }))
                endCb?.()
              }
              return {
                onEvent: buffered.onEvent,
                onEnd: buffered.onEnd,
                onError: buffered.onError,
                cancel: cancelSpy,
              }
            }
            return makeMockStream([
              create(SearchStreamEventSchema, {
                event: {
                  case: 'hits',
                  value: create(SearchHitsBatchSchema, {
                    hits: [create(SearchHitSchema, { domain: SearchDomain.CHAT, hitId: `hit:${q}`, workerId: 'w1', title: q })],
                  }),
                },
              }),
              create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
            ])
          },
        },
      })

      store.setActiveDomain('chat')
      // Rapid typing within debounce window sends only the final debounced value.
      store.setRawQuery('fi')
      vi.advanceTimersByTime(20)
      store.setRawQuery('fir')
      vi.advanceTimersByTime(20)
      store.setRawQuery('first')
      expect(queriesSent).toEqual([])

      await vi.advanceTimersByTimeAsync(50)
      expect(queriesSent).toEqual(['first'])
      expect(cancelSpy).not.toHaveBeenCalled()

      // Typing a new query while 'first' is still in-flight cancels the prior stream.
      store.setRawQuery('second')
      await vi.advanceTimersByTimeAsync(50)
      expect(cancelSpy).toHaveBeenCalledTimes(1)
      expect(queriesSent).toEqual(['first', 'second'])

      // Late delivery from the cancelled stream is ignored.
      releaseFirstStream?.()
      await Promise.resolve()
      expect(store.hits().map(h => h.hitId)).toEqual(['hit:second'])
      dispose()
    })
  })

  it('wipes in-memory query, recentQueries, and hits on account switch', async () => {
    const OTHER_ACCOUNT = storageAccountFor('https://hub.example.test', 'u-search-other')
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
                  hits: [create(SearchHitSchema, { domain: SearchDomain.CHAT, hitId: 'acct-hit', workerId: 'w1', title: 'Private' })],
                }),
              },
            }),
            create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
          ]),
        },
      })

      store.setActiveDomain('chat')
      store.setRawQuery('secret', true)
      await vi.waitFor(() => expect(store.hits()).toHaveLength(1))
      expect(store.recentQueries()).toEqual(['secret'])

      await hydrateStorageAccount(OTHER_ACCOUNT)
      setStorageAccount(OTHER_ACCOUNT)

      expect(store.rawQuery()).toBe('')
      expect(store.recentQueries()).toEqual([])
      expect(store.hits()).toEqual([])
      dispose()
    })
  })

  it('marks coverage incomplete and surfaces a warning when offline Workers exist', async () => {
    await createRoot(async (dispose) => {
      const store = createSearchStore({
        debounceMs: 0,
        getContext: () => ({
          activeWorkspaceId: '',
          activeWorkingDir: '',
          onlineWorkerIds: ['w1'],
          offlineWorkerIds: ['w2', 'w3'],
          workspaceRootsByWorker: new Map(),
        }),
        transport: {
          streamTranscripts: async () => makeMockStream([
            create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
          ]),
        },
      })

      store.setActiveDomain('chat')
      store.setRawQuery('retry', true)
      await vi.waitFor(() => expect(store.loading()).toBe(false))

      expect(store.coverage().complete).toBe(false)
      expect(store.coverage().warnings).toContain('2 offline Worker(s) not searched')
      dispose()
    })
  })

  it('forwards inline case, word, exact, sort, repo, and role filters via SearchQueryMode (ALTITUDE-9 / DESIGN-8)', async () => {
    await createRoot(async (dispose) => {
      let seenChatReq: unknown
      let seenCodeReq: unknown
      let seenMemReq: unknown
      const endStream = () => makeMockStream([
        create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
      ])
      const store = createSearchStore({
        debounceMs: 0,
        getContext: () => ({
          activeWorkspaceId: 'ws-1',
          activeWorkingDir: '/repo/default',
          onlineWorkerIds: ['w1'],
          offlineWorkerIds: [],
          workspaceRootsByWorker: new Map([['w1', ['/repo/default']]]),
        }),
        transport: {
          streamTranscripts: async (_w, req) => {
            seenChatReq = req
            return endStream()
          },
          streamCode: async (_w, req) => {
            seenCodeReq = req
            return endStream()
          },
          streamMemory: async (_w, req) => {
            seenMemReq = req
            return endStream()
          },
          streamArtifacts: async () => endStream(),
          streamReviews: async () => endStream(),
          streamAutomations: async () => endStream(),
        },
      })

      store.setRawQuery('case:sensitive word:true sort:newest role:user -role:system repo:/repo/custom needle', true)
      await vi.waitFor(() => expect(store.loading()).toBe(false))

      expect(seenChatReq).toMatchObject({
        common: expect.objectContaining({
          caseMode: SearchCaseMode.SENSITIVE,
          wholeWord: true,
          sort: SearchSort.NEWEST,
          queryMode: SearchQueryMode.QUERY,
          contextLines: 3,
        }),
        roles: [MessageSource.USER],
        excludeRoles: [MessageSource.LEAPMUX],
      })
      expect(seenCodeReq).toMatchObject({
        common: expect.objectContaining({
          contextLines: 3,
        }),
        roots: ['/repo/custom'],
      })
      expect(seenMemReq).toMatchObject({
        levels: ['repo:/repo/custom'],
      })
      dispose()
    })
  })

  it('tracks visual row 1 as slower higher-ranked domains stream in unless the user pins a selection', async () => {
    await createRoot(async (dispose) => {
      const endStream = () => makeMockStream([
        create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
      ])
      let releaseSlowChat: (() => void) | null = null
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
          streamMemory: async () => makeMockStream([
            create(SearchStreamEventSchema, {
              event: {
                case: 'hits',
                value: create(SearchHitsBatchSchema, {
                  hits: [
                    create(SearchHitSchema, {
                      domain: SearchDomain.MEMORY,
                      hitId: 'mem:fast-low',
                      workerId: 'w1',
                      title: 'Fast Memory Hit',
                      timestampMs: 1_000n,
                    }),
                  ],
                }),
              },
            }),
            create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
          ]),
          streamTranscripts: async () => {
            await new Promise<void>((resolve) => {
              releaseSlowChat = resolve
            })
            return makeMockStream([
              create(SearchStreamEventSchema, {
                event: {
                  case: 'hits',
                  value: create(SearchHitsBatchSchema, {
                    hits: [
                      create(SearchHitSchema, {
                        domain: SearchDomain.CHAT,
                        hitId: 'chat:slow-top',
                        workerId: 'w1',
                        title: 'Top Chat Hit',
                        timestampMs: 9_000n,
                      }),
                    ],
                  }),
                },
              }),
              create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
            ])
          },
          streamCode: async () => endStream(),
          streamArtifacts: async () => endStream(),
          streamReviews: async () => endStream(),
          streamAutomations: async () => endStream(),
        },
      })

      store.setSort(SearchSort.NEWEST)
      store.setRawQuery('retry', true)

      // Fast Memory hit arrives first and becomes temporary auto-selection.
      await vi.waitFor(() => expect(store.selectedHitId()).toBe('mem:fast-low'))

      // Slower higher-ranked Chat hit arrives: because the user did not pin selection,
      // selection advances to visual row 1 (chat:slow-top) instead of staying stuck on mem:fast-low.
      releaseSlowChat!()
      await vi.waitFor(() => expect(store.loading()).toBe(false))
      expect(store.selectedHitId()).toBe('chat:slow-top')
      expect(store.selectedHitIndex()).toBe(0)

      // Explicitly selecting another hit pins it; opening mobile from closed resets selection to row 1.
      store.selectHit('mem:fast-low')
      expect(store.selectedHitId()).toBe('mem:fast-low')
      store.openMobile()
      expect(store.selectedHitId()).toBe('chat:slow-top')
      dispose()
    })
  })
})
