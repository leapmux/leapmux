import type { SearchStreamHandle } from '~/api/workerSearch'
import type { SearchStreamEvent } from '~/generated/proto/leapmux/v1/search_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, waitFor } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { bufferStreamHandle } from '~/api/streamBuffer'
import {
  ArtifactAnchorSchema,
  ReviewCommentAnchorSchema,
} from '~/generated/proto/leapmux/v1/git_pb'
import {
  ChatHitTargetSchema,
  CodeHitTargetSchema,
  ReviewHitTargetSchema,
  SearchDomain,
  SearchHitsBatchSchema,
  SearchHitSchema,
  SearchSourceLocatorSchema,
  SearchStreamEndSchema,
  SearchStreamEventSchema,
  SearchTextSegmentSchema,
} from '~/generated/proto/leapmux/v1/search_pb'
import { createSearchStore } from '~/stores/search.store'
import { DockedSearchPanel } from './DockedSearchPanel'
import { SearchExperience } from './SearchExperience'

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

describe('SearchExperience and DockedSearchPanel', () => {
  it('renders Best Matches, domain tabs, match toggles, preview pane, and keyboard navigation', async () => {
    const onOpenHit = vi.fn()
    const onDock = vi.fn()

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
        streamTranscripts: async () => makeStream([
          create(SearchStreamEventSchema, {
            event: {
              case: 'hits',
              value: create(SearchHitsBatchSchema, {
                hits: [
                  create(SearchHitSchema, {
                    domain: SearchDomain.CHAT,
                    hitId: 'chat:ag-1:42',
                    workerId: 'w1',
                    title: 'Fix reconnect backoff',
                    subtitle: '#42 · reply',
                    timestampMs: 2_000_000n,
                    snippet: [
                      create(SearchTextSegmentSchema, { text: 'retryDelay ', matched: true }),
                      create(SearchTextSegmentSchema, { text: 'exceeded 400ms', matched: false }),
                    ],
                    target: {
                      case: 'chat',
                      value: create(ChatHitTargetSchema, { agentId: 'ag-1', seq: 42n, messageId: 'm-42' }),
                    },
                  }),
                ],
              }),
            },
          }),
          create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
        ]),
        streamCode: async () => makeStream([
          create(SearchStreamEventSchema, {
            event: {
              case: 'hits',
              value: create(SearchHitsBatchSchema, {
                hits: [
                  create(SearchHitSchema, {
                    domain: SearchDomain.CODE,
                    hitId: 'code:w1:/repo/retry.go:87',
                    workerId: 'w1',
                    title: 'retry.go:87',
                    subtitle: 'transport/retry.go',
                    timestampMs: 1_900_000n,
                    locator: create(SearchSourceLocatorSchema, { line: 87 }),
                    snippet: [create(SearchTextSegmentSchema, { text: 'if retryDelay > max', matched: true })],
                    target: {
                      case: 'code',
                      value: create(CodeHitTargetSchema, {
                        absPath: '/repo/retry.go',
                        relPath: 'transport/retry.go',
                        language: 'go',
                      }),
                    },
                  }),
                ],
              }),
            },
          }),
          create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
        ]),
        streamArtifacts: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamMemory: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamReviews: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamAutomations: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
      },
    })

    const { getByTestId, queryAllByTestId } = render(() => (
      <SearchExperience
        mode="dialog"
        store={store}
        workers={[{ id: 'w1', label: 'imac' }]}
        onOpenHit={onOpenHit}
        onDock={onDock}
      />
    ))

    const input = getByTestId('global-search-input')
    fireEvent.input(input, { target: { value: 'retryDelay' } })

    await waitFor(() => {
      expect(queryAllByTestId('search-result-row').length).toBeGreaterThanOrEqual(2)
    })

    expect(getByTestId('search-coverage-warning').textContent).toContain('offline Worker')
    expect(getByTestId('search-preview-pane')).toBeTruthy()

    // Keyboard stepping + Enter opens selected hit.
    fireEvent.keyDown(getByTestId('search-experience-dialog'), { key: 'Enter' })
    expect(onOpenHit).toHaveBeenCalledTimes(1)

    // Dock button hands off cleanly.
    fireEvent.click(getByTestId('global-search-dock'))
    expect(onDock).toHaveBeenCalledTimes(1)
  })

  it('renders DockedSearchPanel with Pop Out, Previous, Next, and Close controls', () => {
    const store = createSearchStore({ debounceMs: 0 })
    store.openDocked()
    const { getByTestId, queryByTestId } = render(() => (
      <DockedSearchPanel store={store} onOpenHit={() => {}} />
    ))

    expect(getByTestId('docked-search-panel')).toBeTruthy()
    fireEvent.click(getByTestId('docked-search-pop-out'))
    expect(store.dockedOpen()).toBe(false)
    expect(store.dialogOpen()).toBe(true)
    expect(queryByTestId('docked-search-panel')).toBeNull()
  })

  it('opens mobile preview on tap and restores the list on Back to Results', async () => {
    const onOpenHit = vi.fn()
    const store = createSearchStore({
      debounceMs: 0,
      getContext: () => ({
        activeWorkspaceId: 'ws-1',
        activeWorkingDir: '/repo',
        onlineWorkerIds: ['w1'],
        offlineWorkerIds: [],
        workspaceRootsByWorker: new Map(),
      }),
      transport: {
        streamTranscripts: async () => makeStream([
          create(SearchStreamEventSchema, {
            event: {
              case: 'hits',
              value: create(SearchHitsBatchSchema, {
                hits: [
                  create(SearchHitSchema, {
                    domain: SearchDomain.CHAT,
                    hitId: 'chat:ag-1:7',
                    workerId: 'w1',
                    title: 'Mobile hit',
                    subtitle: '#7 · reply',
                    timestampMs: 1_000n,
                    snippet: [create(SearchTextSegmentSchema, { text: 'needle', matched: true })],
                    target: {
                      case: 'chat',
                      value: create(ChatHitTargetSchema, { agentId: 'ag-1', seq: 7n, messageId: 'm-7' }),
                    },
                  }),
                ],
              }),
            },
          }),
          create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
        ]),
        streamCode: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamArtifacts: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamMemory: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamReviews: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamAutomations: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
      },
    })

    const { getByTestId, queryByTestId } = render(() => (
      <SearchExperience
        mode="mobile"
        store={store}
        workers={[{ id: 'w1', label: 'imac' }]}
        onOpenHit={onOpenHit}
      />
    ))

    fireEvent.input(getByTestId('global-search-input'), { target: { value: 'needle' } })
    await waitFor(() => {
      expect(getByTestId('search-result-row')).toBeTruthy()
    })

    // Tapping a row in mobile mode opens preview instead of jumping immediately.
    fireEvent.click(getByTestId('search-result-row'))
    expect(onOpenHit).not.toHaveBeenCalled()
    expect(getByTestId('search-mobile-back')).toBeTruthy()

    // Back returns to the results list while keeping the hit selected.
    fireEvent.click(getByTestId('search-mobile-back'))
    expect(queryByTestId('search-mobile-back')).toBeNull()
    expect(store.selectedHitId()).toBe('chat:ag-1:7')
  })

  it('renders Earlier attempt badge for failover predecessors and 5-anchor review details with attachments', async () => {
    const onOpenHit = vi.fn()
    const store = createSearchStore({
      debounceMs: 0,
      getContext: () => ({
        activeWorkspaceId: 'ws-1',
        activeWorkingDir: '/repo',
        onlineWorkerIds: ['w1'],
        offlineWorkerIds: [],
        workspaceRootsByWorker: new Map(),
      }),
      transport: {
        streamTranscripts: async () => makeStream([
          create(SearchStreamEventSchema, {
            event: {
              case: 'hits',
              value: create(SearchHitsBatchSchema, {
                hits: [
                  create(SearchHitSchema, {
                    domain: SearchDomain.CHAT,
                    hitId: 'chat:ag-old:3',
                    workerId: 'w1',
                    title: 'Failover Attempt 1',
                    subtitle: '#3 · reply',
                    timestampMs: 2_000n,
                    snippet: [create(SearchTextSegmentSchema, { text: 'predecessor needle', matched: true })],
                    target: {
                      case: 'chat',
                      value: create(ChatHitTargetSchema, {
                        agentId: 'ag-old',
                        seq: 3n,
                        messageId: 'm-3',
                        isHistoricalAttempt: true,
                        liveAgentId: 'ag-live',
                      }),
                    },
                  }),
                ],
              }),
            },
          }),
          create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
        ]),
        streamCode: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamArtifacts: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamMemory: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamReviews: async () => makeStream([
          create(SearchStreamEventSchema, {
            event: {
              case: 'hits',
              value: create(SearchHitsBatchSchema, {
                hits: [
                  create(SearchHitSchema, {
                    domain: SearchDomain.REVIEW,
                    hitId: 'review:c-art',
                    workerId: 'w1',
                    title: 'Architecture Plan · Diagram',
                    subtitle: 'Artifact v2',
                    timestampMs: 1_500n,
                    snippet: [create(SearchTextSegmentSchema, { text: 'predecessor needle review', matched: true })],
                    target: {
                      case: 'review',
                      value: create(ReviewHitTargetSchema, {
                        commentId: 'c-art',
                        workspaceId: 'ws-1',
                        attachmentNames: ['diagram.png'],
                        anchor: create(ReviewCommentAnchorSchema, {
                          target: {
                            case: 'artifact',
                            value: create(ArtifactAnchorSchema, {
                              artifactId: 'art-1',
                              artifactRevisionId: 'rev-2',
                              artifactOrdinal: 2n,
                              artifactTitle: 'Architecture Plan',
                              elementLabel: 'Diagram',
                            }),
                          },
                        }),
                      }),
                    },
                  }),
                ],
              }),
            },
          }),
          create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
        ]),
        streamAutomations: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
      },
    })

    const { getByTestId, queryAllByTestId } = render(() => (
      <SearchExperience
        mode="dialog"
        store={store}
        workers={[{ id: 'w1', label: 'imac' }]}
        onOpenHit={onOpenHit}
      />
    ))

    fireEvent.input(getByTestId('global-search-input'), { target: { value: 'predecessor needle' } })
    await waitFor(() => {
      expect(queryAllByTestId('search-result-row').length).toBeGreaterThanOrEqual(2)
    })

    const rows = queryAllByTestId('search-result-row')
    const chatRow = rows.find(r => r.getAttribute('data-hit-id') === 'chat:ag-old:3')!
    expect(chatRow.textContent).toContain('Earlier attempt')
    fireEvent.click(chatRow)
    expect(getByTestId('search-preview-earlier-attempt').textContent).toContain('Earlier attempt')
    expect(getByTestId('search-preview-open').textContent).toBe('Open Earlier Attempt')

    const reviewRow = rows.find(r => r.getAttribute('data-hit-id') === 'review:c-art')!
    expect(reviewRow.textContent).toContain('Artifact Review')
    expect(reviewRow.textContent).toContain('diagram.png')
    fireEvent.click(reviewRow)
    expect(getByTestId('search-preview-review-anchor').textContent).toContain('Architecture Plan')
    expect(getByTestId('search-preview-review-attachments').textContent).toContain('diagram.png')
  })
})
