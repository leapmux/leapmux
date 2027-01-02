import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import type { SideChatsFixture, TestSideChatTurn } from '~/test-support/sideChats'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { Show } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { AgentProvider, AssembledMessageKind, MessageSource, SideChatTurnState } from '~/generated/proto/leapmux/v1/agent_pb'
import { SideChatsContext } from '~/stores/sideChats.store'
import { deferred, flush } from '~/test-support/async'
import { makeMessage, rawContent } from '~/test-support/messageFactory'
import { codeSource, sideChatDelta, sideChatsFixture, sideChatSnapshot, sideChatStep } from '~/test-support/sideChats'
import { countSideChatSteps, SideChatSteps } from './SideChatSteps'
import '~/components/chat/providers'

const TURN = 'turn'

function message(seq: bigint, content: unknown, fields: Partial<AgentChatMessage> = {}): AgentChatMessage {
  return makeMessage({ id: `step-${seq}`, seq, content: rawContent(content), ...fields })
}
const claudeText = (seq: bigint, text: string) => message(seq, { type: 'assistant', message: { content: [{ type: 'text', text }] } })
const claudeThought = (seq: bigint, thinking: string) => message(seq, { type: 'assistant', message: { content: [{ type: 'thinking', thinking }] } })
const claudeRead = (seq: bigint, id = 'read') => message(seq, { type: 'assistant', message: { content: [{ type: 'tool_use', id, name: 'Read', input: { file_path: '/repo/src/backoff.go' } }] } }, { spanId: id, spanType: 'Read' })
function claudeReadResult(seq: bigint, id = 'read') {
  return message(seq, {
    type: 'user',
    message: { content: [{ type: 'tool_result', tool_use_id: id, content: '1\tpackage retry' }] },
    tool_use_result: { type: 'text', file: { filePath: '/repo/src/backoff.go', content: 'package retry', numLines: 1, startLine: 1, totalLines: 1 } },
  }, { spanId: id, spanType: 'Read', source: MessageSource.USER })
}

describe('SideChatSteps', () => {
  let f: SideChatsFixture
  beforeEach(() => {
    f = sideChatsFixture()
    f.store.openSaved('worker', 'chat', { kind: 'code' })
  })
  afterEach(() => {
    cleanup()
    f.dispose()
    vi.useRealTimers()
  })

  const send = (event: Parameters<SideChatsFixture['watches'][number]['handlers']['onEvent']>[0]) => f.openWatches()[0]!.handlers.onEvent(event)
  const turn = (fields: Partial<TestSideChatTurn> = {}) => send(sideChatSnapshot('chat', codeSource, { id: TURN, workingDir: '/repo', ...fields }))
  const run = (...messages: AgentChatMessage[]) => {
    turn({ state: SideChatTurnState.RUNNING })
    for (const step of messages)
      send(sideChatStep(TURN, step))
  }
  const mount = () => render(() => (
    <PreferencesProvider>
      <SideChatsContext.Provider value={f.store}>
        <Show when={f.store.get('chat')?.chat?.turns[0]}>
          {current => <SideChatSteps chatId="chat" workerId="worker" turn={current()} />}
        </Show>
      </SideChatsContext.Provider>
    </PreferencesProvider>
  ))
  const toggle = () => screen.getByTestId('side-chat-steps-toggle')
  const activity = () => screen.getByTestId('side-chat-activity-text')
  const rows = () => within(screen.getByTestId('side-chat-step-list')).getAllByTestId('message-bubble')

  it('shows nothing without steps, and the number of them otherwise', () => {
    turn()
    mount()
    expect(screen.queryByTestId('side-chat-steps')).not.toBeInTheDocument()
    turn({ stepCount: 1 })
    expect(toggle()).toHaveTextContent(/^1 step$/)
    expect(toggle()).toHaveAttribute('aria-expanded', 'false')
    turn({ stepCount: 12 })
    expect(toggle()).toHaveTextContent(/^12 steps$/)
    expect(f.steps).not.toHaveBeenCalled()
  })

  it('loads the steps when it opens, once, and draws them without the actions of a message', async () => {
    turn({ stepCount: 3 })
    f.steps.mockResolvedValue({ messages: [claudeThought(1n, 'The limit is in the file.'), claudeText(2n, 'Let me check.'), claudeRead(3n), claudeReadResult(4n)], hasMore: false })
    mount()
    fireEvent.click(toggle())
    expect(toggle()).toHaveAttribute('aria-expanded', 'true')
    await waitFor(() => expect(rows()).toHaveLength(4))
    const list = screen.getByTestId('side-chat-step-list')
    await waitFor(() => expect(list).toHaveTextContent('Let me check.'))
    expect(list).toHaveTextContent('Thinking')
    expect(list).toHaveTextContent('src/backoff.go')
    // The code view draws the lines of a file in a shadow root.
    await waitFor(() => expect(rows()[3]!.querySelector('diffs-container')!.shadowRoot).toHaveTextContent('package retry'))
    for (const name of [/quote/i, /copy/i, /paste/i])
      expect(within(list).queryByRole('button', { name })).not.toBeInTheDocument()
    fireEvent.click(toggle())
    expect(screen.queryByTestId('side-chat-step-list')).not.toBeInTheDocument()
    fireEvent.click(toggle())
    expect(rows()).toHaveLength(4)
    expect(f.steps).toHaveBeenCalledOnce()
  })

  it('keeps the steps open in a card that the layout builds again', async () => {
    turn({ stepCount: 1 })
    f.steps.mockResolvedValue({ messages: [claudeText(1n, 'Let me check.')], hasMore: false })
    const view = mount()
    fireEvent.click(toggle())
    await waitFor(() => expect(rows()).toHaveLength(1))
    view.unmount()
    mount()
    expect(toggle()).toHaveAttribute('aria-expanded', 'true')
    await waitFor(() => expect(rows()).toHaveLength(1))
    expect(f.steps).toHaveBeenCalledOnce()
  })

  it('loads the steps once while a snapshot arrives and the row closes and opens', async () => {
    const load = deferred<{ messages: AgentChatMessage[], hasMore: boolean }>()
    f.steps.mockReturnValue(load.promise)
    turn({ stepCount: 1 })
    mount()
    fireEvent.click(toggle())
    turn({ stepCount: 1 })
    fireEvent.click(toggle())
    fireEvent.click(toggle())
    expect(f.steps).toHaveBeenCalledOnce()
    load.resolve({ messages: [claudeText(1n, 'Let me check.')], hasMore: false })
    await waitFor(() => expect(rows()).toHaveLength(1))
    turn({ stepCount: 1 })
    expect(rows()).toHaveLength(1)
    expect(f.steps).toHaveBeenCalledOnce()
  })

  it('offers Retry after a failed load', async () => {
    turn({ stepCount: 1 })
    f.steps.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce({ messages: [claudeText(1n, 'Let me check.')], hasMore: false })
    mount()
    fireEvent.click(toggle())
    fireEvent.click(await screen.findByTestId('side-chat-steps-retry'))
    await waitFor(() => expect(rows()).toHaveLength(1))
    expect(screen.queryByTestId('side-chat-steps-retry')).not.toBeInTheDocument()
  })

  it('says that later steps are missing', async () => {
    turn({ stepCount: 1, stepsTruncated: true })
    f.steps.mockResolvedValue({ messages: [claudeText(1n, 'Let me check.')], hasMore: false })
    mount()
    expect(screen.queryByText('Later steps were not saved.')).not.toBeInTheDocument()
    fireEvent.click(toggle())
    expect(screen.getByText('Later steps were not saved.')).toBeInTheDocument()
  })

  it('grows while the turn runs, and leaves the answer out after the end', async () => {
    run(claudeText(1n, 'Let me check.'))
    mount()
    expect(toggle()).toHaveTextContent('1 step')
    fireEvent.click(toggle())
    expect(rows()).toHaveLength(1)
    send(sideChatStep(TURN, claudeRead(2n)))
    send(sideChatStep(TURN, claudeReadResult(3n)))
    expect(toggle()).toHaveTextContent('2 steps')
    expect(rows()).toHaveLength(3)
    send(sideChatStep(TURN, claudeText(4n, 'The answer.')))
    expect(f.steps).not.toHaveBeenCalled()
    f.steps.mockResolvedValue({ messages: [claudeText(1n, 'Let me check.'), claudeRead(2n), claudeReadResult(3n)], hasMore: false })
    turn({ answer: 'The answer.', stepCount: 2 })
    await waitFor(() => expect(rows()).toHaveLength(3))
    expect(toggle()).toHaveTextContent('2 steps')
    expect(screen.queryByTestId('side-chat-activity')).not.toBeInTheDocument()
  })

  it('repeats the title of a tool call on its result when the chat hides the call', () => {
    const search = (seq: bigint, item: object) => message(seq, { item: { type: 'webSearch', id: 'w', ...item }, threadId: 'thread', turnId: 'turn' }, {
      agentProvider: AgentProvider.CODEX,
      spanId: 'w',
      spanType: 'webSearch',
      source: MessageSource.AGENT,
    })
    run(
      search(1n, { query: '', action: { type: 'other' } }),
      search(2n, { query: 'full jitter', action: { type: 'search', query: 'full jitter' } }),
    )
    mount()
    fireEvent.click(toggle())
    expect(rows()).toHaveLength(1)
    expect(rows()[0]).toHaveTextContent('full jitter')
  })

  it('shows the newer form of a step in its place', async () => {
    const read = (fields: object) => message(1n, { sessionUpdate: 'tool_call', toolCallId: 'a', title: 'Read', kind: 'read', status: 'in_progress', ...fields }, { agentProvider: AgentProvider.DEVIN, spanId: 'a', spanType: 'read' })
    run(read({}), claudeText(2n, 'Let me check.'))
    mount()
    fireEvent.click(toggle())
    expect(rows()).toHaveLength(2)
    expect(rows()[0]).not.toHaveTextContent('src/backoff.go')
    send(sideChatStep(TURN, { ...read({ title: 'src/backoff.go', locations: [{ path: '/repo/src/backoff.go' }] }), supplementalRevision: 1n }))
    await waitFor(() => expect(rows()[0]).toHaveTextContent('src/backoff.go'))
    expect(rows()).toHaveLength(2)
    expect(rows()[1]).toHaveTextContent('Let me check.')
  })

  it('leaves out messages that the chat hides', () => {
    run(message(1n, { type: 'assistant', message: { content: [{ type: 'thinking', thinking: '' }] } }), claudeText(2n, 'Let me check.'))
    mount()
    expect(toggle()).toHaveTextContent('1 step')
    fireEvent.click(toggle())
    expect(rows()).toHaveLength(1)
  })

  describe('the activity', () => {
    it.each<[string, AgentChatMessage, string]>([
      ['Claude Code', claudeRead(1n), 'Readsrc/backoff.go'],
      ['the result of a tool call of Claude Code', claudeReadResult(2n), 'Readsrc/backoff.go'],
      ['Codex', message(1n, { item: { type: 'commandExecution', id: 'c', command: 'rg limit src', cwd: '/repo', status: 'inProgress', commandActions: [{ type: 'search', command: 'rg limit src', query: 'limit', path: 'src' }] } }, { agentProvider: AgentProvider.CODEX, spanId: 'c', spanType: 'commandExecution' }), 'limit'],
      ['an ACP provider', message(1n, { sessionUpdate: 'tool_call', toolCallId: 'a', title: 'src/backoff.go', kind: 'read', status: 'in_progress', locations: [{ path: '/repo/src/backoff.go' }] }, { agentProvider: AgentProvider.DEVIN, spanId: 'a', spanType: 'read' }), 'src/backoff.go'],
    ])('shows the title of the tool call of %s', (_name, step, expected) => {
      run(...(step.seq === 2n ? [claudeRead(1n)] : []), step)
      mount()
      expect(activity()).toHaveTextContent(expected)
    })

    it('tells a thought, a tool call, and the answer apart', () => {
      run()
      mount()
      expect(activity()).toHaveTextContent('Answering…')
      send(sideChatStep(TURN, makeMessage({ id: 'thought', seq: 1n, assembledKind: AssembledMessageKind.REASONING, content: rawContent({ type: 'assembled_message', kind: 'reasoning', text: 'Hm.', completion: 'complete' }) })))
      expect(activity()).toHaveTextContent('Thinking…')
      send(sideChatStep(TURN, claudeRead(2n)))
      expect(activity()).toHaveTextContent('src/backoff.go')
      send(sideChatDelta(TURN, 'The limit'))
      expect(activity()).toHaveTextContent('Answering…')
    })

    it('ignores a message that the chat hides', () => {
      run(claudeRead(1n), claudeThought(2n, ''))
      mount()
      expect(activity()).toHaveTextContent('src/backoff.go')
    })

    it('counts the seconds, and announces a change at most every 5 seconds', async () => {
      vi.useFakeTimers()
      turn({ state: SideChatTurnState.RUNNING, askedAtMs: BigInt(Date.now()) })
      mount()
      expect(screen.getByTestId('side-chat-activity')).toHaveTextContent('0ms')
      await vi.advanceTimersByTimeAsync(2000)
      expect(screen.getByTestId('side-chat-activity')).toHaveTextContent('2s')
      const status = within(screen.getByTestId('side-chat-activity')).getByRole('status')
      expect(status).toHaveTextContent('Answering…')
      send(sideChatStep(TURN, claudeRead(1n)))
      await vi.advanceTimersByTimeAsync(2900)
      expect(status).toHaveTextContent('Answering…')
      await vi.advanceTimersByTimeAsync(200)
      expect(status).toHaveTextContent('src/backoff.go')
      await flush()
    })
  })
})

describe('countSideChatSteps', () => {
  it('counts a tool call and its result once', () => {
    expect(countSideChatSteps([])).toBe(0)
    expect(countSideChatSteps([claudeText(1n, 'a'), claudeText(2n, 'b'), claudeRead(3n, 'x'), claudeRead(4n, 'y'), claudeReadResult(5n, 'x')])).toBe(4)
  })
})
