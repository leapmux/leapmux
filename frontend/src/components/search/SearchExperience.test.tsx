import type { SearchStreamHandle } from '~/api/workerSearch'
import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import type { SearchStreamEvent } from '~/generated/proto/leapmux/v1/search_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, waitFor } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { bufferStreamHandle } from '~/api/streamBuffer'
import { AgentProvider, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import {
  ArtifactAnchorSchema,
  ReviewCommentAnchorSchema,
} from '~/generated/proto/leapmux/v1/git_pb'
import {
  ChatHitTargetSchema,
  CodeHitTargetSchema,
  MemoryHitTargetSchema,
  ReviewHitTargetSchema,
  SearchDomain,
  SearchHitsBatchSchema,
  SearchHitSchema,
  SearchSourceLocatorSchema,
  SearchStreamEndSchema,
  SearchStreamEventSchema,
  SearchTextSegmentSchema,
} from '~/generated/proto/leapmux/v1/search_pb'
import { _resetHighlightsWasmForTest, _setHighlightsWasmAvailableForTest } from '~/lib/highlightsEngine'
import { createSearchStore } from '~/stores/search.store'
import { makeMessage, rawContent } from '~/test-support/messageFactory'
import { DockedSearchPanel } from './DockedSearchPanel'
import { GlobalSearchDialog } from './GlobalSearchDialog'
import { SearchExperience } from './SearchExperience'
import { domainBadgeLabel, formatLanguageBadge, formatMemoryLevelBadge } from './SearchResultRow'

const getAgentMessagesMock = vi.hoisted(() => vi.fn<(...args: unknown[]) => Promise<{ messages: AgentChatMessage[] }>>(async () => ({ messages: [] })))

vi.mock('~/api/workerRpc', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/workerRpc')>()
  return {
    ...actual,
    workerAgent: {
      ...actual.workerAgent,
      getAgentMessages: (...args: unknown[]) => getAgentMessagesMock(...args),
    },
  }
})

afterEach(() => {
  getAgentMessagesMock.mockReset()
  getAgentMessagesMock.mockResolvedValue({ messages: [] })
  _setHighlightsWasmAvailableForTest(null)
  _resetHighlightsWasmForTest()
})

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

    const warning = getByTestId('search-coverage-warning')
    expect(warning.textContent).toContain('offline Worker')
    expect(warning.classList.contains('badge')).toBe(true)
    expect(warning.classList.contains('compact')).toBe(true)
    expect(warning.getAttribute('data-variant')).toBe('warning')
    const rowBadge = queryAllByTestId('search-result-row')[0]!.querySelector('.badge.compact')
    expect(rowBadge).not.toBeNull()
    expect(rowBadge!.getAttribute('data-variant')).toBe('secondary')
    // FilterTabBar owns the single bottom hairline; no duplicate empty divider sibling follows it.
    const tabsWrap = getByTestId('global-search-domain-tabs').parentElement!
    expect(tabsWrap.nextElementSibling?.contains(getByTestId('search-results-list'))).toBe(true)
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

    const panel = getByTestId('docked-search-panel')
    expect(panel).toBeTruthy()
    const windowLocalBadge = panel.querySelector('.badge.compact[data-variant="secondary"]')
    expect(windowLocalBadge?.textContent).toBe('Window-local')
    const popOutButton = getByTestId('docked-search-pop-out')
    expect(popOutButton.getAttribute('aria-label')).toBe('Pop Out')
    fireEvent.click(popOutButton)
    expect(store.dockedOpen()).toBe(false)
    expect(store.dialogOpen()).toBe(true)
    expect(queryByTestId('docked-search-panel')).toBeNull()
  })

  it('formats language and memory-level badges with proper capitalization', () => {
    expect(formatLanguageBadge('go')).toBe('Go')
    expect(formatLanguageBadge('ts')).toBe('TypeScript')
    expect(formatLanguageBadge('typescript')).toBe('TypeScript')
    expect(formatLanguageBadge('tsx')).toBe('TSX')
    expect(formatLanguageBadge('json')).toBe('JSON')
    expect(formatLanguageBadge('cpp')).toBe('C++')
    expect(formatLanguageBadge('c++')).toBe('C++')
    expect(formatLanguageBadge('md')).toBe('Markdown')
    expect(formatLanguageBadge('sh')).toBe('Shell')
    expect(formatLanguageBadge('proto')).toBe('Protobuf')
    expect(formatLanguageBadge('zig')).toBe('Zig')
    expect(formatLanguageBadge('')).toBe('File')

    expect(formatMemoryLevelBadge('user')).toBe('User')
    expect(formatMemoryLevelBadge('repository')).toBe('Repository')
    expect(formatMemoryLevelBadge('repository:payments-api')).toBe('Repository')
    expect(formatMemoryLevelBadge('workspace')).toBe('Workspace')
    expect(formatMemoryLevelBadge('workspace:ws-1')).toBe('Workspace')
    expect(formatMemoryLevelBadge('role')).toBe('Role')
    expect(formatMemoryLevelBadge('role:reviewer')).toBe('Role')
    expect(formatMemoryLevelBadge('custom')).toBe('Custom')
    expect(formatMemoryLevelBadge('')).toBe('Memory')

    const codeHit = create(SearchHitSchema, {
      domain: SearchDomain.CODE,
      hitId: 'code:1',
      target: { case: 'code', value: create(CodeHitTargetSchema, { language: 'go' }) },
    })
    expect(domainBadgeLabel(codeHit)).toBe('Go')

    const memHit = create(SearchHitSchema, {
      domain: SearchDomain.MEMORY,
      hitId: 'mem:1',
      target: { case: 'memory', value: create(MemoryHitTargetSchema, { level: 'user' }) },
    })
    expect(domainBadgeLabel(memHit)).toBe('User')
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
                  create(SearchHitSchema, {
                    domain: SearchDomain.REVIEW,
                    hitId: 'review:c-term',
                    workerId: 'w1',
                    title: 'Terminal zsh',
                    timestampMs: 1_400n,
                    snippet: [create(SearchTextSegmentSchema, { text: 'predecessor needle output', matched: true })],
                    target: {
                      case: 'review',
                      value: create(ReviewHitTargetSchema, {
                        commentId: 'c-term',
                        workspaceId: 'ws-1',
                        anchor: create(ReviewCommentAnchorSchema, {
                          target: { case: 'terminal', value: { terminalId: 't-1', terminalTitle: 'zsh', workingDir: '/repo', lineCount: 2 } },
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
    const earlierBadge = getByTestId('search-preview-earlier-attempt')
    expect(earlierBadge.textContent).toContain('Earlier attempt')
    expect(earlierBadge.classList.contains('badge')).toBe(true)
    expect(earlierBadge.classList.contains('compact')).toBe(true)
    expect(earlierBadge.getAttribute('data-variant')).toBe('secondary')
    expect(getByTestId('search-preview-open').textContent).toBe('Open Earlier Attempt')

    const reviewRow = rows.find(r => r.getAttribute('data-hit-id') === 'review:c-art')!
    expect(reviewRow.textContent).toContain('Artifact review')
    expect(reviewRow.textContent).toContain('diagram.png')
    fireEvent.click(reviewRow)
    expect(getByTestId('search-preview-review-anchor').textContent).toContain('Architecture Plan')
    expect(getByTestId('search-preview-review-attachments').textContent).toContain('diagram.png')

    const terminalRow = rows.find(r => r.getAttribute('data-hit-id') === 'review:c-term')!
    expect(terminalRow.textContent).toContain('Terminal review')
    fireEvent.click(terminalRow)
    expect(getByTestId('search-preview-review-anchor').textContent).toContain('Terminal zsh · 2 lines')
  })

  it('supports ArrowUp/ArrowDown, $mod+Enter docking, Aa/ab/.* toggles, all 7 domain tabs, 2-option scope PillGroup, and Previous/Next stepping', async () => {
    const onOpenHit = vi.fn()
    const onDock = vi.fn()

    const chatHit = create(SearchHitSchema, {
      domain: SearchDomain.CHAT,
      hitId: 'chat:ag-1:10',
      workerId: 'w1',
      title: 'Backoff discussion',
      subtitle: '#10 · reply',
      timestampMs: 2_000_000n,
      snippet: [create(SearchTextSegmentSchema, { text: 'retryDelay', matched: true })],
      target: {
        case: 'chat',
        value: create(ChatHitTargetSchema, { agentId: 'ag-1', seq: 10n, messageId: 'm-10' }),
      },
    })
    const codeHit = create(SearchHitSchema, {
      domain: SearchDomain.CODE,
      hitId: 'code:w1:/repo/retry.go:42',
      workerId: 'w1',
      title: 'retry.go:42',
      subtitle: 'retry.go',
      timestampMs: 1_900_000n,
      locator: create(SearchSourceLocatorSchema, { line: 42 }),
      snippet: [
        create(SearchTextSegmentSchema, { text: 'if ', matched: false }),
        create(SearchTextSegmentSchema, { text: 'retryDelay', matched: true }),
        create(SearchTextSegmentSchema, { text: ' > 0 {', matched: false }),
      ],
      target: {
        case: 'code',
        value: create(CodeHitTargetSchema, {
          absPath: '/repo/retry.go',
          relPath: 'retry.go',
          language: 'go',
          contextBefore: ['func wait() {'],
          contextAfter: ['}'],
        }),
      },
    })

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
        streamTranscripts: async () => makeStream([
          create(SearchStreamEventSchema, { event: { case: 'hits', value: create(SearchHitsBatchSchema, { hits: [chatHit] }) } }),
          create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
        ]),
        streamCode: async () => makeStream([
          create(SearchStreamEventSchema, { event: { case: 'hits', value: create(SearchHitsBatchSchema, { hits: [codeHit] }) } }),
          create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
        ]),
        streamArtifacts: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamMemory: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamReviews: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamAutomations: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
      },
    })

    const { getByTestId, getByRole, getAllByRole, queryAllByTestId } = render(() => (
      <SearchExperience
        mode="dialog"
        store={store}
        workers={[{ id: 'w1', label: 'imac' }]}
        onOpenHit={onOpenHit}
        onDock={onDock}
      />
    ))

    // All 7 domain tabs exist with Warm Precision labels.
    const expectedTabs: Array<[string, string]> = [
      ['all', 'All'],
      ['chat', 'Chats'],
      ['code', 'Files'],
      ['artifact', 'Artifacts'],
      ['memory', 'Memory'],
      ['review', 'Reviews'],
      ['automation', 'Automations'],
    ]
    for (const [key, label] of expectedTabs) {
      expect(getByTestId(`global-search-tab-${key}`).textContent).toContain(label)
    }

    // 2-option scope PillGroup ("This workspace" / "Everywhere").
    const scopeGroup = getByRole('radiogroup', { name: 'Search scope' })
    const scopeRadios = Array.from(scopeGroup.querySelectorAll('[role="radio"]'))
    expect(scopeRadios.map(el => el.textContent?.trim())).toEqual(['This workspace', 'Everywhere'])
    fireEvent.click(scopeRadios[1]!)
    expect(store.scope()).toBe('everywhere')
    fireEvent.click(scopeRadios[0]!)
    expect(store.scope()).toBe('workspace')

    // Match toggles Aa / ab / .* via clicks and Alt+C / Alt+W / Alt+R.
    const caseBtn = getByTestId('global-search-case')
    const wordBtn = getByTestId('global-search-word')
    const regexBtn = getByTestId('global-search-regex')
    expect(caseBtn.getAttribute('aria-pressed')).toBe('false')
    fireEvent.click(caseBtn)
    expect(store.caseSensitive()).toBe(true)
    expect(caseBtn.getAttribute('aria-pressed')).toBe('true')
    fireEvent.click(wordBtn)
    expect(store.wholeWord()).toBe(true)
    fireEvent.click(regexBtn)
    expect(store.regexMode()).toBe(true)
    const dialogRoot = getByTestId('search-experience-dialog')
    fireEvent.keyDown(dialogRoot, { key: 'c', altKey: true })
    fireEvent.keyDown(dialogRoot, { key: 'w', altKey: true })
    fireEvent.keyDown(dialogRoot, { key: 'r', altKey: true })
    expect(store.caseSensitive()).toBe(false)
    expect(store.wholeWord()).toBe(false)
    expect(store.regexMode()).toBe(false)

    // Run search and verify ArrowDown / ArrowUp and preview Previous / Next stepping.
    fireEvent.input(getByTestId('global-search-input'), { target: { value: 'retryDelay' } })
    await waitFor(() => {
      expect(queryAllByTestId('search-result-row').length).toBeGreaterThanOrEqual(2)
    })

    const firstId = store.selectedHitId()
    fireEvent.keyDown(dialogRoot, { key: 'ArrowDown' })
    const secondId = store.selectedHitId()
    expect(secondId).not.toBe(firstId)

    fireEvent.keyDown(dialogRoot, { key: 'ArrowUp' })
    expect(store.selectedHitId()).toBe(firstId)

    fireEvent.click(getByTestId('search-preview-next'))
    expect(store.selectedHitId()).toBe(secondId)
    fireEvent.click(getByTestId('search-preview-prev'))
    expect(store.selectedHitId()).toBe(firstId)

    // $mod+Enter docks from dialog mode without opening the hit.
    fireEvent.keyDown(dialogRoot, { key: 'Enter', metaKey: true })
    fireEvent.keyDown(dialogRoot, { key: 'Enter', ctrlKey: true })
    expect(onDock).toHaveBeenCalledTimes(2)
    expect(onOpenHit).not.toHaveBeenCalled()

    // Clicking a domain tab filters the active domain.
    fireEvent.click(getByTestId('global-search-tab-code'))
    expect(store.activeDomain()).toBe('code')
    expect(getAllByRole('tab')).toHaveLength(7)

    // Docked mode Previous / Next buttons step and open each hit.
    store.setActiveDomain('all')
    store.openDocked()
    const dockedOpenHit = vi.fn()
    const docked = render(() => <DockedSearchPanel store={store} onOpenHit={dockedOpenHit} />)
    await waitFor(() => {
      expect(store.hits().length).toBeGreaterThanOrEqual(2)
    })
    fireEvent.click(docked.getByTestId('docked-search-next'))
    expect(dockedOpenHit).toHaveBeenCalledTimes(1)
    fireEvent.click(docked.getByTestId('docked-search-prev'))
    expect(dockedOpenHit).toHaveBeenCalledTimes(2)
  })

  it('syntax-highlights code previews with @pierre/highlights and falls back cleanly when WASM is unavailable', async () => {
    const codeHit = create(SearchHitSchema, {
      domain: SearchDomain.CODE,
      hitId: 'code:w1:/repo/retry.go:12',
      workerId: 'w1',
      title: 'retry.go:12',
      subtitle: 'retry.go',
      locator: create(SearchSourceLocatorSchema, { line: 12 }),
      snippet: [
        create(SearchTextSegmentSchema, { text: 'func ', matched: false }),
        create(SearchTextSegmentSchema, { text: 'retryDelay', matched: true }),
        create(SearchTextSegmentSchema, { text: '() int {', matched: false }),
      ],
      target: {
        case: 'code',
        value: create(CodeHitTargetSchema, {
          absPath: '/repo/retry.go',
          relPath: 'retry.go',
          language: 'go',
          contextBefore: ['package transport'],
          contextAfter: ['\treturn 42', '}'],
        }),
      },
    })

    const makeStore = () => createSearchStore({
      debounceMs: 0,
      getContext: () => ({
        activeWorkspaceId: 'ws-1',
        activeWorkingDir: '/repo',
        onlineWorkerIds: ['w1'],
        offlineWorkerIds: [],
        workspaceRootsByWorker: new Map([['w1', ['/repo']]]),
      }),
      transport: {
        streamTranscripts: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamCode: async () => makeStream([
          create(SearchStreamEventSchema, { event: { case: 'hits', value: create(SearchHitsBatchSchema, { hits: [codeHit] }) } }),
          create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
        ]),
        streamArtifacts: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamMemory: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamReviews: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamAutomations: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
      },
    })

    const store = makeStore()
    const view = render(() => <SearchExperience mode="dialog" store={store} onOpenHit={() => {}} />)
    fireEvent.input(view.getByTestId('global-search-input'), { target: { value: 'retryDelay' } })

    await waitFor(() => {
      const pre = view.getByTestId('search-preview-code')
      expect(pre.querySelectorAll('[data-syntax-token]').length).toBeGreaterThan(0)
      expect(pre.querySelector('mark')?.textContent).toBe('retryDelay')
    })

    // Fallback when WASM is unavailable renders plain text + mark without syntax token spans.
    view.unmount()
    _setHighlightsWasmAvailableForTest(false)
    const fallbackStore = makeStore()
    const fallbackView = render(() => <SearchExperience mode="dialog" store={fallbackStore} onOpenHit={() => {}} />)
    fireEvent.input(fallbackView.getByTestId('global-search-input'), { target: { value: 'retryDelay' } })

    await waitFor(() => {
      const pre = fallbackView.getByTestId('search-preview-code')
      expect(pre.textContent).toContain('package transport')
      expect(pre.querySelector('mark')?.textContent).toBe('retryDelay')
      expect(pre.querySelectorAll('[data-syntax-token]')).toHaveLength(0)
    })
  })

  it('fetches surrounding chat context for live and closed hits using Layer 1 extraction instead of raw JSON bytes', async () => {
    const rawClaudeAssistant = makeMessage({
      seq: 41n,
      agentProvider: AgentProvider.CLAUDE_CODE,
      source: MessageSource.AGENT,
      replyText: '',
      content: rawContent({
        type: 'assistant',
        message: {
          role: 'assistant',
          content: [{ type: 'text', text: 'Extracted Layer 1 reply text' }],
        },
      }),
    })
    getAgentMessagesMock.mockResolvedValue({ messages: [rawClaudeAssistant] })

    const makeChatStore = (isClosed: boolean) => createSearchStore({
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
                    hitId: `chat:ag-1:${isClosed ? 'closed' : 'live'}`,
                    workerId: 'w1',
                    title: 'Backoff thread',
                    subtitle: '#42 · reply',
                    isClosed,
                    snippet: [create(SearchTextSegmentSchema, { text: 'retryDelay', matched: true })],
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
        streamCode: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamArtifacts: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamMemory: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamReviews: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamAutomations: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
      },
    })

    // Live hit calls getAgentMessages with includeClosed: false and renders extracted text (not JSON).
    const liveStore = makeChatStore(false)
    const liveView = render(() => <SearchExperience mode="dialog" store={liveStore} onOpenHit={() => {}} />)
    fireEvent.input(liveView.getByTestId('global-search-input'), { target: { value: 'retryDelay' } })

    await waitFor(() => {
      expect(getAgentMessagesMock).toHaveBeenCalledWith(
        'w1',
        expect.objectContaining({ agentId: 'ag-1', includeClosed: false }),
        expect.anything(),
      )
      expect(liveView.getByTestId('search-preview-pane').textContent).toContain('Extracted Layer 1 reply text')
    })
    expect(liveView.getByTestId('search-preview-pane').textContent).not.toContain('"type":"assistant"')
    liveView.unmount()

    // Closed hit calls getAgentMessages with includeClosed: true and also renders extracted text.
    getAgentMessagesMock.mockClear()
    const closedStore = makeChatStore(true)
    const closedView = render(() => <SearchExperience mode="dialog" store={closedStore} onOpenHit={() => {}} />)
    fireEvent.input(closedView.getByTestId('global-search-input'), { target: { value: 'retryDelay' } })

    await waitFor(() => {
      expect(getAgentMessagesMock).toHaveBeenCalledWith(
        'w1',
        expect.objectContaining({ agentId: 'ag-1', includeClosed: true }),
        expect.anything(),
      )
      expect(closedView.getByTestId('search-preview-pane').textContent).toContain('Extracted Layer 1 reply text')
    })
    expect(closedView.getByTestId('search-preview-pane').textContent).not.toContain('"type":"assistant"')
  })

  it('passes includeClosed true when previewing an open failover predecessor hit', async () => {
    const predecessorMsg = makeMessage({
      seq: 3n,
      agentProvider: AgentProvider.CLAUDE_CODE,
      source: MessageSource.AGENT,
      replyText: 'Predecessor attempt transcript context',
    })
    getAgentMessagesMock.mockResolvedValue({ messages: [predecessorMsg] })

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
                    isClosed: false,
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
        streamReviews: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamAutomations: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
      },
    })

    const view = render(() => <SearchExperience mode="dialog" store={store} onOpenHit={() => {}} />)
    fireEvent.input(view.getByTestId('global-search-input'), { target: { value: 'predecessor needle' } })

    await waitFor(() => {
      expect(getAgentMessagesMock).toHaveBeenCalledWith(
        'w1',
        expect.objectContaining({ agentId: 'ag-old', includeClosed: true }),
        expect.anything(),
      )
      expect(view.getByTestId('search-preview-pane').textContent).toContain('Predecessor attempt transcript context')
    })
  })

  it('keeps GlobalSearchDialog open on non-openable closed chat hits and closes on Escape (SCAN-33, WRAPPERS-13)', async () => {
    const onOpenHit = vi.fn()
    const onClose = vi.fn()
    const closedChatHit = create(SearchHitSchema, {
      domain: SearchDomain.CHAT,
      hitId: 'chat:closed-1:9',
      workerId: 'w1',
      title: 'Archived thread',
      isClosed: true,
      snippet: [create(SearchTextSegmentSchema, { text: 'closedNeedle', matched: true })],
      target: {
        case: 'chat',
        value: create(ChatHitTargetSchema, { agentId: 'closed-1', seq: 9n, messageId: 'm-9' }),
      },
    })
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
          create(SearchStreamEventSchema, { event: { case: 'hits', value: create(SearchHitsBatchSchema, { hits: [closedChatHit] }) } }),
          create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
        ]),
        streamCode: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamArtifacts: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamMemory: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamReviews: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamAutomations: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
      },
    })

    const view = render(() => (
      <GlobalSearchDialog open store={store} onOpenHit={onOpenHit} onClose={onClose} />
    ))

    fireEvent.input(view.getByTestId('global-search-input'), { target: { value: 'closedNeedle' } })
    await waitFor(() => {
      expect(view.getByTestId('search-result-row')).toBeTruthy()
    })

    // Pressing Enter on a non-openable closed chat hit must NOT call onOpenHit or close the dialog.
    fireEvent.keyDown(view.getByTestId('search-experience-dialog'), { key: 'Enter' })
    expect(onOpenHit).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()

    // Pressing Escape inside SearchExperience invokes onClose cleanly.
    fireEvent.keyDown(view.getByTestId('search-experience-dialog'), { key: 'Escape' })
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('cleans up DockedSearchPanel resize listeners on pointercancel and unmount (TRAPS-10)', () => {
    const store = createSearchStore({ debounceMs: 0 })
    store.openDocked()
    const initialWidth = store.dockedWidth()
    const view = render(() => <DockedSearchPanel store={store} onOpenHit={() => {}} />)

    const handle = view.getByRole('separator', { name: 'Resize Search panel' })
    fireEvent.pointerDown(handle, { clientX: 500 })
    fireEvent.pointerMove(window, { clientX: 460 })
    const resizedWidth = store.dockedWidth()
    expect(resizedWidth).toBeGreaterThan(initialWidth)

    // pointercancel stops tracking further moves.
    fireEvent.pointerCancel(window)
    fireEvent.pointerMove(window, { clientX: 300 })
    expect(store.dockedWidth()).toBe(resizedWidth)

    // Unmounting mid-drag also removes window listeners cleanly.
    fireEvent.pointerDown(handle, { clientX: 500 })
    view.unmount()
    fireEvent.pointerMove(window, { clientX: 200 })
    expect(store.dockedWidth()).toBe(resizedWidth)
  })

  it('hides desktop keyboard hints in mobile mode and renders padded surrounding code context in preview', async () => {
    const codeHit = create(SearchHitSchema, {
      domain: SearchDomain.CODE,
      hitId: 'code:w1:/repo/retry.go:10',
      workerId: 'w1',
      title: 'retry.go:10',
      subtitle: 'retry.go',
      timestampMs: 2_000n,
      locator: create(SearchSourceLocatorSchema, { line: 10 }),
      snippet: [create(SearchTextSegmentSchema, { text: 'retryDelayHorizon := 42', matched: true })],
      target: {
        case: 'code',
        value: create(CodeHitTargetSchema, {
          absPath: '/repo/retry.go',
          relPath: 'retry.go',
          language: 'go',
          contextBefore: ['// line 8', '// line 9'],
          contextAfter: ['// line 11', '// line 12'],
        }),
      },
    })
    const makeTestStore = () => createSearchStore({
      debounceMs: 0,
      getContext: () => ({
        activeWorkspaceId: 'ws-1',
        activeWorkingDir: '/repo',
        onlineWorkerIds: ['w1'],
        offlineWorkerIds: [],
        workspaceRootsByWorker: new Map([['w1', ['/repo']]]),
      }),
      transport: {
        streamTranscripts: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamCode: async () => makeStream([
          create(SearchStreamEventSchema, { event: { case: 'hits', value: create(SearchHitsBatchSchema, { hits: [codeHit] }) } }),
          create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }),
        ]),
        streamArtifacts: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamMemory: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamReviews: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
        streamAutomations: async () => makeStream([create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } })]),
      },
    })

    // Desktop dialog shows keyboard hints and surrounding code context lines with padded line numbers.
    const desktopStore = makeTestStore()
    const desktop = render(() => <SearchExperience mode="dialog" store={desktopStore} onOpenHit={() => {}} />)
    fireEvent.input(desktop.getByTestId('global-search-input'), { target: { value: 'retryDelayHorizon' } })
    await waitFor(() => {
      expect(desktop.getByTestId('search-preview-pane').textContent).toContain('// line 8')
    })
    const previewText = desktop.getByTestId('search-preview-pane').textContent ?? ''
    expect(previewText).toContain(' 8  // line 8')
    expect(previewText).toContain(' 9  // line 9')
    expect(previewText).toContain('10  retryDelayHorizon := 42')
    expect(previewText).toContain('11  // line 11')
    expect(previewText).toContain('12  // line 12')
    expect(desktop.getByTestId('search-key-hints')).toBeTruthy()
    desktop.unmount()

    // Mobile mode hides the desktop keyboard hint row.
    const mobileStore = makeTestStore()
    const mobile = render(() => <SearchExperience mode="mobile" store={mobileStore} onOpenHit={() => {}} />)
    fireEvent.input(mobile.getByTestId('global-search-input'), { target: { value: 'retryDelayHorizon' } })
    await waitFor(() => {
      expect(mobile.getByTestId('search-result-row')).toBeTruthy()
    })
    expect(mobile.queryByTestId('search-key-hints')).toBeNull()
  })
})
