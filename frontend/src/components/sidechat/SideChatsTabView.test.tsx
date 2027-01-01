import type { SideChatWorker } from './sideChatHost'
import type { SideChatSummary } from '~/generated/proto/leapmux/v1/agent_pb'
import type { SideChatsHistoryHandle } from '~/stores/navigationHistory.types'
import type { SideChatRef } from '~/stores/tabMetadata.store'
import type { SideChatsFixture } from '~/test-support/sideChats'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerAgent } from '~/api/workerRpc'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { SEARCH_DEBOUNCE_MS } from '~/generated/contracts/search'
import { ListSideChatsResponseSchema, SideChatSummarySchema, SideChatTurnState } from '~/generated/proto/leapmux/v1/agent_pb'
import { AvailableProvidersContext } from '~/hooks/useAvailableProviders'
import { SideChatsContext } from '~/stores/sideChats.store'
import { deferred, flush, settle } from '~/test-support/async'
import { codeSource, deletedError, failQuestion, lostError, selectionSource, sideChatHost, sideChatProviders, sideChatsFixture, sideChatSnapshot } from '~/test-support/sideChats'
import { reportSideChatsChanged } from './sideChatCatalog'
import { SideChatHostContext } from './sideChatHost'
import { SideChatsTabView } from './SideChatsTabView'

const toast = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn() }))
vi.mock('~/components/common/Toast', () => toast)
const viewer = vi.hoisted(() => ({ width: 1000 }))
vi.mock('~/hooks/useViewerWidth', () => ({ useViewerWidth: () => () => viewer.width }))

const IMAC: SideChatWorker = { workerId: 'worker', name: 'imac', online: true }
const MINI: SideChatWorker = { workerId: 'worker-2', name: 'mini', online: true }
const NAS: SideChatWorker = { workerId: 'worker-3', name: 'nas', online: false }

let nextTab = 0

describe('SideChatsTabView', () => {
  let f: SideChatsFixture
  let saved: Record<string, SideChatSummary[] | Error>
  let handle: SideChatsHistoryHandle | undefined
  const [workers, setWorkers] = createSignal<SideChatWorker[]>([])
  const [visible, setVisible] = createSignal(true)
  const [target, setTarget] = createSignal<(SideChatRef & { nonce: number }) | null>(null)
  const showSource = vi.fn()
  const consumed = vi.fn()
  /** Each selection that the view reported, and the chat that the history captured during the report. */
  let reported: { departing: string | undefined, next: string | undefined }[]
  const list = vi.spyOn(workerAgent, 'listSideChats')
  const remove = vi.spyOn(workerAgent, 'deleteSideChat')

  const chat = (id: string, question: string, at: number, init: Partial<SideChatSummary> = {}) => create(SideChatSummarySchema, {
    id,
    workspaceId: 'ws-1',
    source: codeSource,
    firstQuestion: question,
    lastAskedAtMs: BigInt(at),
    turnCount: 1,
    lastTurnState: SideChatTurnState.ANSWERED,
    ...init,
  })

  beforeEach(() => {
    f = sideChatsFixture()
    viewer.width = 1000
    setWorkers([IMAC, MINI, NAS])
    setTarget(null)
    setVisible(true)
    handle = undefined
    reported = []
    vi.clearAllMocks()
    saved = {
      'worker': [chat('a', 'Can this overflow?', 4000), chat('b', 'Is the test wrong?', 2000, { source: selectionSource })],
      'worker-2': [chat('c', 'Which handler?', 3000, { lastTurnState: SideChatTurnState.RUNNING }), chat('d', 'Does it fail?', 1000, { lastTurnState: SideChatTurnState.FAILED, workspaceId: 'ws-2' })],
    }
    list.mockImplementation(async (workerId, { query, workspaceId, limit, cursor }) => {
      const chats = saved[workerId]
      if (chats instanceof Error)
        throw chats
      const matching = (chats ?? []).filter(item => item.firstQuestion.includes(query ?? '') && (!workspaceId || item.workspaceId === workspaceId))
      const start = cursor ? Number(cursor) : 0
      const end = start + (limit ?? 50)
      return create(ListSideChatsResponseSchema, { chats: matching.slice(start, end), nextCursor: end < matching.length ? String(end) : '' })
    })
    remove.mockResolvedValue({} as never)
  })
  afterEach(() => {
    cleanup()
    f.dispose()
  })

  async function mount() {
    const host = sideChatHost({ showSource, workers })
    render(() => (
      <PreferencesProvider>
        <SideChatHostContext.Provider value={host}>
          <AvailableProvidersContext.Provider value={sideChatProviders(undefined)}>
            <SideChatsContext.Provider value={f.store}>
              <SideChatsTabView
                tabId={`tab-${++nextTab}`}
                workspaceId="ws-1"
                visible={visible()}
                target={target()}
                onTargetConsumed={consumed}
                onSelectionChange={next => reported.push({ departing: handle!.capture().chat?.chatId, next: next?.chatId })}
                onRegisterHistoryHandle={(next) => { handle = next }}
              />
            </SideChatsContext.Provider>
          </AvailableProvidersContext.Provider>
        </SideChatHostContext.Provider>
      </PreferencesProvider>
    ))
    await flush()
  }
  const rows = () => screen.queryAllByTestId('side-chats-row')
  const questions = () => rows().map(row => ['Can this overflow?', 'Is the test wrong?', 'Which handler?', 'Does it fail?'].find(text => row.textContent?.includes(text)))
  const row = (text: string) => rows().find(item => item.textContent?.includes(text))!
  const scope = (name: string) => fireEvent.click(screen.getByRole('radio', { name }))
  const answer = (id: string, source = codeSource) =>
    f.openWatches().find(watch => watch.chatId === id)!.handlers.onEvent(sideChatSnapshot(id, source, { id: `turn-${id}`, question: 'Can this overflow?', answer: 'No.' }))

  it('merges the Workers by the last question, lists the offline ones, and marks the states', async () => {
    await mount()
    expect(questions()).toEqual(['Can this overflow?', 'Which handler?', 'Is the test wrong?'])
    expect(row('Can this')).toHaveTextContent('src/backoff.go, lines 18-19')
    expect(row('Can this')).toHaveTextContent('imac')
    expect(row('Which handler?')).toHaveTextContent('Answering')
    expect(screen.getByTestId('side-chats-offline')).toHaveTextContent('Offline: nas')
    expect(list).not.toHaveBeenCalledWith('worker-3', expect.anything())
    scope('All')
    await flush()
    expect(questions()).toHaveLength(4)
    expect(within(row('Does it fail?')).getByText('Failed')).toHaveClass('badge', 'compact')
  })

  it('searches after a pause, and tells an empty result from an empty list', async () => {
    vi.useFakeTimers()
    try {
      await mount()
      await vi.advanceTimersByTimeAsync(0)
      const calls = list.mock.calls.length
      fireEvent.input(screen.getByTestId('side-chats-search'), { target: { value: 'handler' } })
      expect(list).toHaveBeenCalledTimes(calls)
      await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS)
      expect(questions()).toEqual(['Which handler?'])
      fireEvent.input(screen.getByTestId('side-chats-search'), { target: { value: 'nothing like it' } })
      await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS)
      expect(screen.getByTestId('side-chats-empty')).toHaveTextContent('No side chat matches.')
      saved = {}
      fireEvent.input(screen.getByTestId('side-chats-search'), { target: { value: '' } })
      await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS)
      expect(screen.getByTestId('side-chats-empty')).toHaveTextContent('No side chats yet. Select some text and choose Ask in Side Chat.')
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('asks no Worker again for a text or a scope that changes nothing', async () => {
    vi.useFakeTimers()
    try {
      await mount()
      await vi.advanceTimersByTimeAsync(0)
      const type = async (value: string, wait: number = SEARCH_DEBOUNCE_MS) => {
        fireEvent.input(screen.getByTestId('side-chats-search'), { target: { value } })
        await vi.advanceTimersByTimeAsync(wait)
      }
      await type('handler')
      list.mockClear()
      // A space at the end searches for the same text, and the row stays.
      await type('handler ')
      expect(questions()).toEqual(['Which handler?'])
      await type('handler x', SEARCH_DEBOUNCE_MS / 2)
      await type('handler')
      expect(questions()).toEqual(['Which handler?'])
      expect(list).not.toHaveBeenCalled()
      // The change of the scope already searches for the new text.
      await type('Does', SEARCH_DEBOUNCE_MS / 2)
      scope('All')
      await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS)
      expect(questions()).toEqual(['Does it fail?'])
      expect(list.mock.calls.map(([workerId, request]) => [workerId, request.query])).toEqual([['worker', 'Does'], ['worker-2', 'Does']])
    }
    finally {
      vi.useRealTimers()
    }
  })

  it.each<[string, (reply: ReturnType<typeof deferred<never>>) => void]>([
    ['fails', reply => reply.reject(new Error('The channel closed.'))],
    ['answers', reply => reply.resolve(create(ListSideChatsResponseSchema, { chats: saved['worker-2']! as SideChatSummary[] }) as never)],
  ])('shows a Worker that went away only as offline, also when its last load %s', async (_name, end) => {
    const reply = deferred<never>()
    const answerOf = list.getMockImplementation()!
    list.mockImplementation((workerId, request) => workerId === 'worker-2' ? reply.promise : answerOf(workerId, request))
    await mount()
    setWorkers([IMAC, { ...MINI, online: false }])
    end(reply)
    await flush()
    expect(screen.queryByTestId('side-chats-failure')).not.toBeInTheDocument()
    expect(screen.getByTestId('side-chats-offline')).toHaveTextContent('Offline: mini')
    expect(questions()).toEqual(['Can this overflow?', 'Is the test wrong?'])
    // It starts a new load when it comes back.
    list.mockImplementation(answerOf)
    list.mockClear()
    setWorkers([IMAC, MINI])
    await flush()
    expect(questions()).toContain('Which handler?')
    expect(list.mock.calls.map(([workerId]) => workerId)).toEqual(['worker-2'])
  })

  it('asks the other Workers nothing when the first one goes away', async () => {
    await mount()
    list.mockClear()
    setWorkers([IMAC, { ...MINI, online: false }, NAS])
    await flush()
    expect(list).not.toHaveBeenCalled()
  })

  it('shows a failed Worker beside the chats of the others, and loads it again', async () => {
    const chats = saved['worker-2']!
    saved['worker-2'] = new Error('The channel closed.')
    await mount()
    expect(questions()).toEqual(['Can this overflow?', 'Is the test wrong?'])
    const failure = screen.getByTestId('side-chats-failure')
    expect(failure).toHaveTextContent('Could not load the side chats of mini. The channel closed.')
    saved['worker-2'] = chats
    fireEvent.click(within(failure).getByRole('button', { name: 'Retry' }))
    await flush()
    expect(questions()).toContain('Which handler?')
    expect(screen.queryByTestId('side-chats-failure')).not.toBeInTheDocument()
  })

  it('loads more without a row above one that it already showed', async () => {
    setWorkers([IMAC, MINI])
    saved = {
      'worker': Array.from({ length: 60 }, (_, index) => chat(`w${index}`, `question ${index}`, 10_000 - index)),
      'worker-2': [chat('old', 'The oldest one', 1)],
    }
    await mount()
    expect(rows()).toHaveLength(50)
    expect(row('The oldest one')).toBeUndefined()
    fireEvent.click(screen.getByTestId('side-chats-load-more'))
    await flush()
    expect(rows()).toHaveLength(61)
    expect(rows().at(-1)).toHaveTextContent('The oldest one')
    expect(screen.queryByTestId('side-chats-load-more')).not.toBeInTheDocument()
  })

  it('moves between the rows with the keys, and has one Tab stop', async () => {
    await mount()
    rows()[0]!.focus()
    const press = (key: string) => fireEvent.keyDown(document.activeElement!, { key })
    press('ArrowDown')
    expect(rows()[1]).toHaveFocus()
    press('End')
    expect(rows()[2]).toHaveFocus()
    press('ArrowDown')
    expect(rows()[2]).toHaveFocus()
    press('Home')
    expect(rows()[0]).toHaveFocus()
    expect(rows().filter(item => item.tabIndex === 0)).toEqual([rows()[0]])
  })

  it('shows the selected chat with its source, and goes to the place of it', async () => {
    await mount()
    fireEvent.click(row('Can this'))
    expect(row('Can this')).toHaveAttribute('aria-current', 'true')
    answer('a')
    await waitFor(() => expect(screen.getByTestId('side-chat-answer')).toHaveTextContent('No.'))
    expect(within(screen.getByTestId('side-chats-detail')).getByText('Read-only')).toHaveClass('badge', 'compact')
    const show = screen.getByTestId('side-chats-show-source')
    expect(show).toHaveTextContent('Show in File')
    fireEvent.click(show)
    expect(showSource).toHaveBeenCalledExactlyOnceWith('a')
    fireEvent.click(row('Is the test'))
    answer('b', selectionSource)
    await flush()
    expect(screen.queryByTestId('side-chats-show-source')).not.toBeInTheDocument()
  })

  it('shows the answer to a first question whose reply was lost, without Retry', async () => {
    const id = f.store.open({ source: codeSource, placement: { kind: 'floating', anchor: undefined, dialog: undefined } })
    f.store.setQuestion(id, 'Lost reply?')
    f.store.ask(id)
    await failQuestion(f, lostError)
    saved.worker = [chat(id, 'Lost reply?', 5000, { lastTurnState: SideChatTurnState.RUNNING })]
    await mount()
    fireEvent.click(row('Lost reply?'))
    f.openWatches().find(watch => watch.chatId === id)!.handlers.onEvent(
      sideChatSnapshot(id, codeSource, { id: f.ask.mock.calls[0]![1].turnId, question: 'Lost reply?', answer: 'Here it is.' }),
    )
    await waitFor(() => expect(screen.getByTestId('side-chat-answer')).toHaveTextContent('Here it is.'))
    expect(screen.queryByTestId('side-chat-retry')).not.toBeInTheDocument()
    expect(f.ask).toHaveBeenCalledOnce()
  })

  it('asks before another chat replaces one with unsent text', async () => {
    await mount()
    fireEvent.click(row('Can this'))
    answer('a')
    f.store.setQuestion('a', 'Not sent')
    fireEvent.click(row('Which handler?'))
    fireEvent.click(screen.getByTestId('side-chat-keep-text'))
    expect(row('Can this')).toHaveAttribute('aria-current', 'true')
    expect(f.store.get('a')?.question).toBe('Not sent')
    fireEvent.click(row('Which handler?'))
    fireEvent.click(screen.getByTestId('side-chat-discard'))
    expect(row('Which handler?')).toHaveAttribute('aria-current', 'true')
    expect(f.store.get('a')).toBeUndefined()
  })

  it('reloads the Worker of a change, keeps the selection, and clears a deleted one', async () => {
    await mount()
    fireEvent.click(row('Can this'))
    answer('a')
    const calls = list.mock.calls.length
    saved.worker = [chat('e', 'A new question', 9000), ...saved.worker as SideChatSummary[]]
    reportSideChatsChanged('worker')
    await flush()
    expect(list.mock.calls.slice(calls).map(([workerId]) => workerId)).toEqual(['worker'])
    expect(rows()[0]).toHaveTextContent('A new question')
    expect(row('Can this')).toHaveAttribute('aria-current', 'true')
    f.openWatches().find(watch => watch.chatId === 'a')!.handlers.onEnd(deletedError)
    expect(screen.getByTestId('side-chats-detail')).toHaveTextContent('Select a side chat to read it.')
  })

  it('reloads for a change that the list can show, and once when it shows again', async () => {
    await mount()
    list.mockClear()
    reportSideChatsChanged('worker', 'ws-2')
    await flush()
    expect(list).not.toHaveBeenCalled()
    reportSideChatsChanged('worker', 'ws-1')
    await flush()
    expect(list).toHaveBeenCalledOnce()
    scope('All')
    await flush()
    list.mockClear()
    reportSideChatsChanged('worker', 'ws-2')
    await flush()
    expect(list).toHaveBeenCalledOnce()

    list.mockClear()
    setVisible(false)
    for (let change = 0; change < 3; change++)
      reportSideChatsChanged('worker', 'ws-1')
    await flush()
    expect(list).not.toHaveBeenCalled()
    setVisible(true)
    await flush()
    expect(list.mock.calls.map(([workerId]) => workerId)).toEqual(['worker'])
    setVisible(false)
    setVisible(true)
    await flush()
    expect(list).toHaveBeenCalledOnce()
  })

  it('keeps a deleted chat with unsent text until the user discards it', async () => {
    await mount()
    fireEvent.click(row('Can this'))
    answer('a')
    f.store.setQuestion('a', 'Not sent')
    f.openWatches().find(watch => watch.chatId === 'a')!.handlers.onEnd(deletedError)
    expect(screen.getByTestId('side-chat-deleted')).toHaveTextContent('This side chat was deleted.')
    fireEvent.click(screen.getByTestId('side-chats-discard-deleted'))
    expect(screen.queryByTestId('side-chat-deleted')).not.toBeInTheDocument()
    expect(f.store.get('a')).toBeUndefined()
  })

  it('deletes the selected chat after a confirmation, and keeps it after a failure', async () => {
    await mount()
    fireEvent.click(row('Can this'))
    answer('a')
    const confirm = async () => {
      // The button of a dangerous action needs two clicks.
      fireEvent.click(screen.getByTestId('side-chats-delete-confirm'))
      fireEvent.click(screen.getByTestId('side-chats-delete-confirm'))
      await flush()
    }
    fireEvent.click(screen.getByTestId('side-chats-delete'))
    expect(remove).not.toHaveBeenCalled()
    remove.mockRejectedValueOnce(new Error('offline'))
    await confirm()
    expect(toast.showWarnToast).toHaveBeenCalledWith('Could not delete the side chat.', expect.any(Error))
    expect(f.store.get('a')).toBeDefined()
    await confirm()
    expect(remove).toHaveBeenLastCalledWith('worker', { chatId: 'a' })
    expect(f.store.get('a')).toBeUndefined()
    expect(screen.getByTestId('side-chats-detail')).toHaveTextContent('Select a side chat to read it.')
    expect(row('Which handler?')).toHaveFocus()
  })

  it('puts the focus beside the row of a deleted chat, or into the search field of an empty list', async () => {
    setWorkers([IMAC])
    await mount()
    const deleteSelected = async (text: string, id: string) => {
      fireEvent.click(row(text))
      answer(id)
      fireEvent.click(screen.getByTestId('side-chats-delete'))
      fireEvent.click(screen.getByTestId('side-chats-delete-confirm'))
      saved.worker = (saved.worker as SideChatSummary[]).filter(item => item.id !== id)
      fireEvent.click(screen.getByTestId('side-chats-delete-confirm'))
      // The change of the Worker can arrive before its reply.
      reportSideChatsChanged('worker', 'ws-1')
      await flush()
    }
    await deleteSelected('Is the test', 'b')
    expect(row('Can this')).toHaveFocus()
    await deleteSelected('Can this', 'a')
    expect(rows()).toHaveLength(0)
    expect(screen.getByTestId('side-chats-search')).toHaveFocus()
  })

  it('keeps the turns readable without an agent, and says what the user needs', async () => {
    f.agents.mockReturnValue([])
    f.resolve.mockReturnValue(undefined)
    await mount()
    fireEvent.click(row('Can this'))
    answer('a')
    await waitFor(() => expect(screen.getByTestId('side-chat-answer')).toHaveTextContent('No.'))
    expect(screen.getByTestId('side-chat-ask-refusal')).toHaveTextContent('Open an agent on imac to ask a follow-up.')
  })

  it('says to unarchive the workspace instead of a field that nobody can send', async () => {
    f.setArchived(true)
    await mount()
    fireEvent.click(row('Can this'))
    answer('a')
    expect(screen.getByTestId('side-chat-ask-refusal')).toHaveTextContent('Unarchive this workspace to ask.')
    expect(screen.queryByTestId('side-chat-editor')).not.toBeInTheDocument()
  })

  it('gives the focus back to the question field after an answer, and not when a chat opens', async () => {
    await mount()
    row('Can this').focus()
    fireEvent.click(row('Can this'))
    answer('a')
    const field = () => screen.getByTestId('side-chat-editor').querySelector<HTMLElement>('.ProseMirror')
    await waitFor(() => expect(field()).toBeTruthy())
    await flush()
    expect(row('Can this')).toHaveFocus()
    f.store.setQuestion('a', 'And then?')
    fireEvent.click(screen.getByTestId('side-chat-ask'))
    expect(screen.getByTestId('side-chats-detail')).toHaveFocus()
    const { turnId } = f.ask.mock.calls[0]![1]
    const end = () => f.openWatches().find(watch => watch.chatId === 'a')!.handlers.onEvent(sideChatSnapshot('a', codeSource, { id: 'turn-a', answer: 'No.' }, { id: turnId, answer: 'Then it stops.' }))
    end()
    await waitFor(() => expect(field()).toHaveFocus())

    // The user went somewhere else meanwhile, and stays there.
    f.store.setQuestion('a', 'Why?')
    fireEvent.click(screen.getByTestId('side-chat-ask'))
    const search = screen.getByTestId('side-chats-search')
    search.focus()
    const last = f.ask.mock.calls[1]![1].turnId
    f.openWatches().find(watch => watch.chatId === 'a')!.handlers.onEvent(sideChatSnapshot('a', codeSource, { id: 'turn-a' }, { id: turnId }, { id: last, answer: 'Because.' }))
    // An editor that wants the focus takes it when it is ready.
    await waitFor(() => expect(field()).toHaveAttribute('contenteditable', 'true'))
    await settle()
    expect(search).toHaveFocus()
  })

  it('opens the chat of a target once, and gives the selected chat to the history', async () => {
    setTarget({ workerId: 'worker', chatId: 'a', nonce: 1 })
    await mount()
    expect(consumed).toHaveBeenCalledExactlyOnceWith(1)
    expect(handle!.capture()).toEqual({ kind: 'side-chats', chat: { workerId: 'worker', chatId: 'a' } })
    fireEvent.click(row('Which handler?'))
    handle!.restore({ kind: 'side-chats', chat: { workerId: 'worker', chatId: 'a' } })
    expect(row('Can this')).toHaveAttribute('aria-current', 'true')
    handle!.restore({ kind: 'side-chats' })
    expect(row('Can this')).not.toHaveAttribute('aria-current')
  })

  it('reports each selection before it changes, so that the history captures the earlier chat', async () => {
    await mount()
    fireEvent.click(row('Can this'))
    expect(reported).toEqual([{ departing: undefined, next: 'a' }])
    fireEvent.click(row('Which handler?'))
    expect(reported.slice(1)).toEqual([{ departing: 'a', next: 'c' }])
    fireEvent.click(row('Which handler?'))
    expect(reported).toHaveLength(2)
    setTarget({ workerId: 'worker', chatId: 'b', nonce: 1 })
    expect(reported.slice(2)).toEqual([{ departing: 'c', next: 'b' }])
  })

  it('does not report the target of a tab without a chat, which the user never saw empty', async () => {
    setTarget({ workerId: 'worker', chatId: 'a', nonce: 1 })
    await mount()
    expect(row('Can this')).toHaveAttribute('aria-current', 'true')
    expect(handle!.capture()).toEqual({ kind: 'side-chats', chat: { workerId: 'worker', chatId: 'a' } })
    expect(reported).toEqual([])
    setTarget({ workerId: 'worker-2', chatId: 'c', nonce: 2 })
    expect(reported).toEqual([{ departing: 'a', next: 'c' }])
  })

  it('does not report a selection that the history restores', async () => {
    await mount()
    fireEvent.click(row('Can this'))
    fireEvent.click(row('Which handler?'))
    answer('c')
    f.store.setQuestion('c', 'Not sent')
    reported = []
    const restore = () => handle!.restore({ kind: 'side-chats', chat: { workerId: 'worker', chatId: 'a' } })
    restore()
    expect(row('Which handler?')).toHaveAttribute('aria-current', 'true')
    fireEvent.click(screen.getByTestId('side-chat-discard'))
    expect(row('Can this')).toHaveAttribute('aria-current', 'true')
    fireEvent.click(row('Is the test'))
    reported = []
    restore()
    expect(row('Can this')).toHaveAttribute('aria-current', 'true')
    expect(reported).toEqual([])
  })

  it('reports a selection that replaces unsent text only after the user discards the text', async () => {
    await mount()
    fireEvent.click(row('Can this'))
    answer('a')
    f.store.setQuestion('a', 'Not sent')
    reported = []
    fireEvent.click(row('Which handler?'))
    fireEvent.click(screen.getByTestId('side-chat-keep-text'))
    expect(reported).toEqual([])
    fireEvent.click(row('Which handler?'))
    fireEvent.click(screen.getByTestId('side-chat-discard'))
    expect(reported).toEqual([{ departing: 'a', next: 'c' }])
  })

  it('gives the title of a narrow tab its own row, above the search and the scope', async () => {
    const classes = () => [screen.getByRole('heading', { name: 'Side Chats' }), screen.getByTestId('side-chats-search')].map(item => item.className)
    await mount()
    expect(classes()).toEqual([expect.not.stringContaining('titleNarrow'), expect.not.stringContaining('searchNarrow')])
    cleanup()
    viewer.width = 400
    await mount()
    expect(classes()).toEqual([expect.stringContaining('titleNarrow'), expect.stringContaining('searchNarrow')])
  })

  it('shows one pane at a time in a narrow tab, and keeps the list mounted', async () => {
    viewer.width = 400
    await mount()
    const listPane = screen.getByTestId('side-chats-list')
    const detail = screen.getByTestId('side-chats-detail')
    const hidden = detail.className.split(' ').find(name => name.includes('hiddenPane'))!
    expect(hidden).toBeTruthy()
    expect(listPane).not.toHaveClass(hidden)
    expect(screen.queryByRole('separator')).not.toBeInTheDocument()
    fireEvent.click(row('Can this'))
    expect(listPane).toHaveClass(hidden)
    expect(detail).not.toHaveClass(hidden)
    expect(screen.queryByTestId('side-chats-search')).not.toBeInTheDocument()
    fireEvent.click(screen.getByTestId('side-chats-back'))
    expect(screen.getByTestId('side-chats-list')).toBe(listPane)
    expect(listPane).not.toHaveClass(hidden)
    await flush()
    expect(row('Can this')).toHaveFocus()
  })
})
