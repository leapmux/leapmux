import type { SideChatsFixture, TestSideChatTurn } from '~/test-support/sideChats'
import { Code } from '@connectrpc/connect'
import { createEffect, createMemo, createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentProvider, SideChatTurnState } from '~/generated/proto/leapmux/v1/agent_pb'
import { ChannelError } from '~/lib/channelError'
import { makeMessage } from '~/test-support/messageFactory'
import { acceptQuestion, codeSource, deletedError, failQuestion, lostError, refusedError, selectionSource, sideChatAgent, sideChatDelta, sideChatProvider, sideChatsFixture, sideChatSnapshot, sideChatStep, tooLargeError } from '~/test-support/sideChats'
import { hasUnsentText } from './sideChats.store'

/** Opens a card and asks its first question, which the Worker accepts. */
async function askedChat(f: SideChatsFixture) {
  const id = f.store.open({ source: selectionSource, placement: { kind: 'code' } })
  f.store.setQuestion(id, 'first')
  f.store.ask(id)
  await acceptQuestion(f)
  return id
}

describe('createSideChatsStore', () => {
  let f: SideChatsFixture
  beforeEach(() => {
    vi.useFakeTimers()
    f = sideChatsFixture()
  })
  afterEach(() => {
    f.dispose()
    vi.useRealTimers()
  })

  it('shows the question until a snapshot holds its turn', async () => {
    const id = f.store.open({ source: selectionSource, placement: { kind: 'code' } })
    f.store.setQuestion(id, '  first  ')
    expect(f.store.ask(id)).toBe(true)
    expect(f.ask).toHaveBeenCalledWith('worker', expect.objectContaining({
      chatId: id,
      question: 'first',
      agentId: 'agent',
      create: { workspaceId: 'ws-1', source: selectionSource },
    }))
    expect(f.store.get(id)).toMatchObject({ question: '', sent: { state: 'inFlight' } })
    expect(f.watches).toHaveLength(0)

    await acceptQuestion(f)
    expect(f.store.get(id)!.sent).toMatchObject({ state: 'accepted', request: { question: 'first' } })
    expect(f.openWatches()).toHaveLength(1)

    const { turnId } = f.store.get(id)!.sent!.request
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot(id, selectionSource, { id: turnId, state: SideChatTurnState.RUNNING }))
    expect(f.store.get(id)!.sent).toBeUndefined()
    f.openWatches()[0]!.handlers.onEvent(sideChatDelta(turnId, 'one '))
    f.openWatches()[0]!.handlers.onEvent(sideChatDelta(turnId, 'two'))
    expect(f.store.get(id)!.chat!.turns[0]!.answer).toBe('one two')
    // A remark leaves the answer: the next text takes its place, and an empty one only ends it.
    f.openWatches()[0]!.handlers.onEvent(sideChatDelta(turnId, 'three', true))
    f.openWatches()[0]!.handlers.onEvent(sideChatDelta(turnId, ' four'))
    expect(f.store.get(id)!.chat!.turns[0]!.answer).toBe('three four')
    f.openWatches()[0]!.handlers.onEvent(sideChatDelta(turnId, '', true))
    expect(f.store.get(id)!.chat!.turns[0]!.answer).toBe('')
  })

  it('sends the same request again after a lost reply, and asks once', async () => {
    const id = f.store.open({ source: selectionSource, placement: { kind: 'code' } })
    f.store.setQuestion(id, 'first')
    f.store.ask(id)
    await failQuestion(f, lostError)
    expect(f.store.get(id)!.sent!.state).toBe('unknown')
    expect(f.watches).toHaveLength(0)
    // The question and the agent stay as they were sent.
    f.store.setQuestion(id, 'changed')
    f.store.setAgent(id, 'other')
    expect(f.store.get(id)).toMatchObject({ question: '', agentId: undefined })
    expect(f.store.ask(id)).toBe(false)

    f.store.retry(id)
    expect(f.ask).toHaveBeenCalledTimes(2)
    expect(f.ask.mock.calls[1]).toEqual(f.ask.mock.calls[0])
    await acceptQuestion(f)
    expect(f.store.get(id)!.sent!.state).toBe('accepted')
  })

  it('puts a refused first question back, and lets another Worker answer the next one', async () => {
    const id = f.store.open({ source: selectionSource, placement: { kind: 'code' } })
    f.store.setQuestion(id, 'first')
    f.store.ask(id)
    const firstTurn = f.ask.mock.calls[0]![1].turnId
    await failQuestion(f, refusedError)
    expect(f.store.get(id)).toMatchObject({ question: 'first', sent: undefined, failure: refusedError.message, workerId: undefined })
    expect(f.watches).toHaveLength(0)

    f.store.setAgent(id, 'other')
    f.store.ask(id)
    expect(f.ask.mock.calls[1]![0]).toBe('worker-2')
    expect(f.ask.mock.calls[1]![1].turnId).not.toBe(firstTurn)
    expect(f.store.get(id)!.failure).toBeUndefined()
  })

  it('reads a NotFound of a question as a refusal, and not as a deletion', async () => {
    const id = await askedChat(f)
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot(id, selectionSource, { id: f.ask.mock.calls[0]![1].turnId }))
    f.store.setQuestion(id, 'second')
    f.store.ask(id)
    await failQuestion(f, new ChannelError('rpc', 'agent not found', { code: Code.NotFound }))
    expect(f.store.get(id)).toMatchObject({ question: 'second', failure: 'agent not found', deleted: false, workerId: 'worker' })
    expect(f.store.get(id)!.card).toBeDefined()
  })

  it('accepts a snapshot that arrives before the reply', async () => {
    const id = await askedChat(f)
    const watch = f.openWatches()[0]!
    watch.handlers.onEvent(sideChatSnapshot(id, selectionSource, { id: f.ask.mock.calls[0]![1].turnId }))
    f.store.setQuestion(id, 'second')
    f.store.ask(id)
    const second = f.ask.mock.calls[1]![1]
    expect(second.create).toBeUndefined()
    watch.handlers.onEvent(sideChatSnapshot(id, selectionSource, { id: f.ask.mock.calls[0]![1].turnId }, { id: second.turnId, state: SideChatTurnState.RUNNING }))
    expect(f.store.get(id)!.sent).toBeUndefined()
    await acceptQuestion(f)
    expect(f.store.get(id)!.sent).toBeUndefined()
  })

  it.each([
    ['before the snapshot that holds the turn', true],
    ['after the snapshot that holds the turn', false],
  ])('needs no retry when the reply is lost %s', async (_name, lostFirst) => {
    const id = await askedChat(f)
    const watch = f.openWatches()[0]!
    const first = { id: f.ask.mock.calls[0]![1].turnId, question: 'first' }
    watch.handlers.onEvent(sideChatSnapshot(id, selectionSource, first))
    f.store.setQuestion(id, 'second')
    f.store.ask(id)
    const second = { id: f.ask.mock.calls[1]![1].turnId, question: 'second' }
    const showTurn = () => watch.handlers.onEvent(sideChatSnapshot(id, selectionSource, first, second))

    if (lostFirst) {
      await failQuestion(f, lostError)
      expect(f.store.get(id)!.sent!.state).toBe('unknown')
      showTurn()
    }
    else {
      showTurn()
      expect(f.store.get(id)!.sent).toBeUndefined()
      await failQuestion(f, lostError)
    }

    expect(f.store.get(id)).toMatchObject({ question: '', sent: undefined, failure: undefined })
    expect(f.store.get(id)!.chat!.turns.map(turn => turn.question)).toEqual(['first', 'second'])
    f.store.retry(id)
    expect(f.ask).toHaveBeenCalledTimes(2)
  })

  it('repeats a failed turn without the unsent text', async () => {
    const id = await askedChat(f)
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot(id, selectionSource, { id: f.ask.mock.calls[0]![1].turnId, question: 'first', state: SideChatTurnState.FAILED }))
    const failed = f.store.get(id)!.chat!.turns[0]!
    f.store.setQuestion(id, 'typed')
    expect(f.store.askAgain(id, failed.id)).toBe(true)
    expect(f.ask.mock.calls[1]![1]).toMatchObject({ question: 'first' })
    expect(f.ask.mock.calls[1]![1].turnId).not.toBe(failed.id)
    await failQuestion(f, refusedError)
    expect(f.store.get(id)).toMatchObject({ question: 'typed', sent: undefined, failure: refusedError.message })
  })

  it('asks nothing while a turn runs, without text, and without an agent', async () => {
    const id = await askedChat(f)
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot(id, selectionSource, { id: f.ask.mock.calls[0]![1].turnId, state: SideChatTurnState.RUNNING }))
    f.store.setQuestion(id, 'second')
    expect(f.store.ask(id)).toBe(false)
    await f.store.stop(id)
    expect(f.stop).toHaveBeenCalledWith('worker', { chatId: id, turnId: f.ask.mock.calls[0]![1].turnId })

    const other = f.store.open({ source: selectionSource, placement: { kind: 'code' } })
    expect(f.store.ask(other)).toBe(false)
    f.resolve.mockReturnValue(undefined)
    f.store.setQuestion(other, 'no agent')
    expect(f.store.ask(other)).toBe(false)
    expect(f.store.get(other)!.question).toBe('no agent')
  })

  it('asks nothing while there is a reason against it, also for a failed turn, and says the reason', async () => {
    const id = await askedChat(f)
    const turnId = f.ask.mock.calls[0]![1].turnId
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot(id, selectionSource, { id: turnId, question: 'first', state: SideChatTurnState.FAILED }))
    f.store.setQuestion(id, 'typed')
    const refuses = (reason: string) => {
      expect(f.store.askRefusal(id)).toBe(reason)
      expect(f.store.ask(id)).toBe(false)
      expect(f.store.askAgain(id, turnId)).toBe(false)
      expect(f.store.get(id)).toMatchObject({ question: 'typed', sent: undefined })
      expect(f.ask).toHaveBeenCalledOnce()
    }
    f.setOffered([sideChatProvider(AgentProvider.CLAUDE_CODE, { opus: [] }), sideChatProvider(AgentProvider.CODEX, { sol: [] }, false)])
    f.store.setChoice(id, { provider: AgentProvider.CODEX, options: { model: 'sol' } })
    refuses('Codex cannot answer on this Worker.')
    f.setArchived(true)
    refuses('Unarchive this workspace to ask.')
    f.setArchived(false)
    // The user can still choose an agent, so this is not the sentence for a Worker without one.
    f.resolve.mockReturnValue(undefined)
    refuses('Choose an agent first.')
    f.agents.mockReturnValue([])
    refuses('No agent on this Worker can answer side chats.')

    f.resolve.mockReturnValue(sideChatAgent)
    f.store.setChoice(id, { provider: AgentProvider.CLAUDE_CODE, options: { model: 'opus' } })
    expect(f.store.askRefusal(id)).toBeUndefined()
    expect(f.store.ask(id)).toBe(true)
  })

  it('reconnects, and takes the whole answer from the next snapshot', async () => {
    const id = await askedChat(f)
    const { turnId } = f.ask.mock.calls[0]![1]
    const first = f.openWatches()[0]!
    first.handlers.onEvent(sideChatSnapshot(id, selectionSource, { id: turnId, state: SideChatTurnState.RUNNING, answer: 'par' }))
    first.handlers.onEnd(lostError)
    first.closed = true
    await vi.advanceTimersByTimeAsync(400)
    expect(f.openWatches()).toHaveLength(1)
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot(id, selectionSource, { id: turnId, answer: 'partial and complete' }))
    // An event of the old stream changes nothing.
    first.handlers.onEvent(sideChatDelta(turnId, ' twice'))
    expect(f.store.get(id)!.chat!.turns[0]!.answer).toBe('partial and complete')
  })

  it('takes the text again from the start after a snapshot in the middle of an answer', async () => {
    const id = await askedChat(f)
    const { turnId } = f.ask.mock.calls[0]![1]
    const { onEvent } = f.openWatches()[0]!.handlers
    const answer = () => f.store.get(id)!.chat!.turns[0]!.answer
    onEvent(sideChatSnapshot(id, selectionSource, { id: turnId, state: SideChatTurnState.RUNNING }))
    onEvent(sideChatDelta(turnId, 'It stops'))
    onEvent(sideChatStep(turnId, makeMessage({ id: 'step', seq: 1n })))
    // The Worker sends one more snapshot when the helper reports other options. It holds no text, and the Worker then
    // sends the whole text again, so the part that is here must go. The steps do not come again.
    onEvent(sideChatSnapshot(id, selectionSource, { id: turnId, state: SideChatTurnState.RUNNING, options: { model: 'opus-5' } }))
    expect(answer()).toBe('')
    onEvent(sideChatDelta(turnId, 'It stops'))
    onEvent(sideChatDelta(turnId, ' at ten.'))
    expect(answer()).toBe('It stops at ten.')
    expect(f.store.get(id)!.chat!.turns[0]!.options).toEqual({ model: 'opus-5' })
    expect(f.store.get(id)!.steps!.messages.map(({ seq }) => seq)).toEqual([1n])
  })

  it('shows why the Worker cannot send the chat, and does not ask again', async () => {
    const id = await askedChat(f)
    f.openWatches()[0]!.handlers.onEnd(tooLargeError)
    expect(f.store.get(id)!.failure).toBe('The side chat is too large to show.')
    await vi.advanceTimersByTimeAsync(20_000)
    expect(f.watches).toHaveLength(1)

    // The same code from another source says nothing about the chat, so the watch starts again.
    const other = await askedChat(f)
    f.watches[1]!.handlers.onEnd(new ChannelError('transport', 'Too many frames.', { code: Code.ResourceExhausted }))
    expect(f.store.get(other)!.failure).toBeUndefined()
    await vi.advanceTimersByTimeAsync(400)
    expect(f.watches).toHaveLength(3)
  })

  it('ends the watch and keeps the answer running when the card closes', async () => {
    const id = await askedChat(f)
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot(id, selectionSource, { id: f.ask.mock.calls[0]![1].turnId, state: SideChatTurnState.RUNNING }))
    f.store.close(id)
    expect(f.store.get(id)).toBeUndefined()
    expect(f.openWatches()).toHaveLength(0)
    expect(f.stop).not.toHaveBeenCalled()
  })

  it('closes without a question when the Worker accepted the text', async () => {
    const id = await askedChat(f)
    expect(hasUnsentText(f.store.get(id)!)).toBe(false)
    expect(f.store.guard(id, () => f.store.close(id))).toBe(true)
    expect(f.store.get(id)).toBeUndefined()
  })

  it('keeps the unsent text until the user discards it', () => {
    const id = f.store.open({ source: selectionSource, placement: { kind: 'code' } })
    f.store.setQuestion(id, 'typed')
    expect(f.store.guard(id, () => f.store.close(id))).toBe(false)
    expect(f.store.get(id)).toMatchObject({ question: 'typed', discard: expect.any(Function) })
    f.store.keepText(id)
    expect(f.store.get(id)!.discard).toBeUndefined()
    f.store.guard(id, () => f.store.close(id))
    f.store.discardText(id)
    expect(f.store.get(id)).toBeUndefined()
  })

  it('closes the card of a deleted chat with a toast, and keeps one with unsent text', async () => {
    const plain = await askedChat(f)
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot(plain, selectionSource, { id: f.ask.mock.calls[0]![1].turnId }))
    f.openWatches()[0]!.handlers.onEnd(deletedError)
    expect(f.store.get(plain)).toBeUndefined()
    expect(f.notify).toHaveBeenCalledExactlyOnceWith('This side chat was deleted.')

    const typed = await askedChat(f)
    const watch = f.openWatches().find(item => item.chatId === typed)!
    watch.handlers.onEvent(sideChatSnapshot(typed, selectionSource, { id: f.ask.mock.calls[1]![1].turnId }))
    f.store.setQuestion(typed, 'typed')
    f.store.ask(typed)
    await failQuestion(f, lostError)
    watch.handlers.onEnd(deletedError)
    expect(f.store.get(typed)).toMatchObject({ deleted: true, question: 'typed', sent: undefined })
    expect(f.store.get(typed)!.card).toBeDefined()
    expect(f.notify).toHaveBeenCalledOnce()
    expect(f.store.ask(typed)).toBe(false)
  })

  it('replaces the chat above the composer, and asks first when its text is unsent', () => {
    expect(f.store.openComposer({ agentId: 'agent', source: selectionSource })).toBe(true)
    const first = f.store.forComposer('agent')!.id
    f.store.setQuestion(first, 'typed')
    const onOpened = vi.fn()
    expect(f.store.openComposer({ agentId: 'agent', source: selectionSource, question: 'next', onOpened })).toBe(false)
    expect(f.store.forComposer('agent')!.id).toBe(first)
    expect(onOpened).not.toHaveBeenCalled()
    f.store.discardText(first)
    expect(onOpened).toHaveBeenCalledOnce()
    expect(f.store.get(first)).toBeUndefined()
    expect(f.store.get(f.store.forComposer('agent')!.id)!.sent!.request.question).toBe('next')
    expect(f.store.forComposer('other')).toBeUndefined()
  })

  it('watches a chat while the tab or a card shows it', async () => {
    const release = f.store.observe('worker', 'saved')
    expect(f.openWatches()).toHaveLength(1)
    expect(f.store.get('saved')!.source).toBeUndefined()
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot('saved', selectionSource, { id: 't', state: SideChatTurnState.RUNNING }))
    expect(f.store.get('saved')).toMatchObject({ source: { excerpt: 'selected' }, workspaceId: 'ws-saved' })

    f.store.openSaved('worker', 'saved', { kind: 'code' })
    expect(f.openWatches()).toHaveLength(1)
    f.store.close('saved')
    f.openWatches()[0]!.handlers.onEvent(sideChatDelta('t', 'more'))
    expect(f.store.get('saved')!.chat!.turns[0]!.answer).toBe('more')

    release()
    release()
    expect(f.openWatches()).toHaveLength(0)
    expect(f.store.get('saved')).toBeUndefined()
  })

  it.each([
    ['typed text', async (f: SideChatsFixture) => f.store.setQuestion('saved', 'typed')],
    ['a question without an answer', async (f: SideChatsFixture) => {
      f.store.setQuestion('saved', 'typed')
      f.store.ask('saved')
      await failQuestion(f, lostError)
    }],
    ['an open comment', async (f: SideChatsFixture) => f.store.startCommentDraft('saved', { turnId: 't', body: 'typed' })],
  ])('keeps %s after the tab released the chat', async (_name, write) => {
    const release = f.store.observe('worker', 'saved')
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot('saved', selectionSource, { id: 't' }))
    await write(f)
    release()
    expect(f.openWatches()).toHaveLength(0)
    expect(hasUnsentText(f.store.get('saved')!)).toBe(true)
    f.store.observe('worker', 'saved')
    expect(f.openWatches()).toHaveLength(1)
  })

  it.each([
    ['forgets', ''],
    ['keeps the new text of', 'And then?'],
  ])('%s a chat that nothing shows any more when the Worker accepts its question', async (_name, typed) => {
    const release = f.store.observe('worker', 'saved')
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot('saved', selectionSource, { id: 't' }))
    f.store.setQuestion('saved', 'second')
    f.store.ask('saved')
    release()
    // Its text is not safe yet.
    expect(f.store.get('saved')).toBeDefined()
    if (typed) {
      const again = f.store.observe('worker', 'saved')
      f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot('saved', selectionSource, { id: 't' }, { id: f.ask.mock.calls[0]![1].turnId }))
      f.store.setQuestion('saved', typed)
      again()
    }
    await acceptQuestion(f)
    expect(f.store.get('saved')?.question).toBe(typed || undefined)
    expect(f.openWatches()).toHaveLength(0)
  })

  it('watches a chat that the tab shows after the reply to its first question was lost', async () => {
    const id = f.store.open({ source: selectionSource, placement: { kind: 'code' } })
    f.store.setQuestion(id, 'first')
    f.store.ask(id)
    const { turnId } = f.ask.mock.calls[0]![1]
    await failQuestion(f, lostError)
    expect(f.store.get(id)).toMatchObject({ saved: false, sent: { state: 'unknown' } })

    // The list of the Worker has the chat, so the Worker accepted the question.
    f.store.observe('worker', id)
    expect(f.store.get(id)).toMatchObject({ saved: true, workerId: 'worker' })
    expect(f.openWatches().map(({ workerId, chatId }) => ({ workerId, chatId }))).toEqual([{ workerId: 'worker', chatId: id }])
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot(id, selectionSource, { id: turnId, question: 'first', answer: 'One.' }))
    expect(f.store.get(id)).toMatchObject({ sent: undefined, chat: { turns: [{ id: turnId, answer: 'One.' }] } })

    // The Worker holds the chat, so the next question does not create it again, also after the card closed.
    f.store.close(id)
    f.store.setQuestion(id, 'second')
    expect(f.store.ask(id)).toBe(true)
    expect(f.ask.mock.calls[1]![1].create).toBeUndefined()
  })

  it('shows a card only in the workspace where it opened', () => {
    f.store.openSaved('worker', 'saved', { kind: 'floating', anchor: undefined, dialog: undefined })
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot('saved', selectionSource, { id: 't' }))
    expect(f.store.floating().map(item => item.id)).toEqual(['saved'])
    f.setWorkspaceId('ws-2')
    expect(f.store.floating()).toEqual([])
    expect(f.store.get('saved')).toBeDefined()
    f.setWorkspaceId('ws-1')
    expect(f.store.floating()).toHaveLength(1)
  })

  it('orders the floating cards, and finds the cards of a file', () => {
    const placement = { kind: 'floating' as const, anchor: undefined, dialog: undefined }
    const low = f.store.open({ source: selectionSource, placement })
    const high = f.store.open({ source: selectionSource, placement })
    expect(f.store.floating().map(item => item.id)).toEqual([low, high])
    f.store.raise(low)
    expect(f.store.floating().map(item => item.id)).toEqual([high, low])
    f.store.move(low, { left: 4, top: 5 })
    expect(f.store.get(low)!.card!.placement).toMatchObject({ position: { left: 4, top: 5 } })

    const inFile = f.store.open({ source: selectionSource, placement: { kind: 'code' } })
    expect(f.store.forFile('worker', () => true).map(item => item.id)).toEqual([inFile])
    expect(f.store.forFile('worker', () => false)).toEqual([])
    expect(f.store.forFile('worker-2', () => true)).toEqual([])
  })

  it('tells the lists of cards nothing about text, and about each change of a card', async () => {
    const floating = { kind: 'floating' as const, anchor: undefined, dialog: undefined }
    f.store.openSaved('worker', 'inline', { kind: 'code' })
    f.store.openSaved('worker', 'float', floating)
    f.store.openComposer({ agentId: 'agent', source: selectionSource })
    const watchOf = (id: string) => f.openWatches().find(watch => watch.chatId === id)!.handlers
    const runs = vi.fn()
    const dispose = createRoot((end) => {
      createMemo(() => runs([f.store.forFile('worker', () => true), f.store.floating(), f.store.forComposer('agent')]))
      return end
    })
    const changes = (change: () => void) => {
      runs.mockClear()
      change()
      return runs.mock.calls.length
    }
    expect(f.store.forFile('worker', () => true)).toEqual([])
    // The first snapshot brings the source, and with it the place.
    expect(changes(() => watchOf('inline').onEvent(sideChatSnapshot('inline', codeSource, { id: 't', state: SideChatTurnState.RUNNING })))).toBe(1)
    expect(f.store.forFile('worker', () => true)).toEqual([{ id: 'inline', card: f.store.get('inline')!.card, source: f.store.get('inline')!.source }])
    expect(changes(() => watchOf('inline').onEvent(sideChatDelta('t', 'more')))).toBe(0)
    expect(changes(() => watchOf('inline').onEvent(sideChatSnapshot('inline', codeSource, { id: 't' })))).toBe(0)
    expect(changes(() => f.store.setQuestion('float', 'typed'))).toBe(0)
    expect(changes(() => f.store.raise('float'))).toBe(1)
    expect(changes(() => f.store.openSaved('worker', 'inline', floating))).toBe(1)
    expect(changes(() => f.store.close('inline'))).toBeGreaterThan(0)
    expect(f.store.floating().map(item => item.id)).toEqual(['float'])
    dispose()
  })

  it('still reports the card of a chat that an effect added, after that effect ran again', () => {
    const [selected, setSelected] = createSignal('saved')
    const dispose = createRoot((end) => {
      createEffect(() => f.store.observe('worker', selected()))
      return end
    })
    setSelected('next')
    f.store.openSaved('worker', 'saved', { kind: 'floating', anchor: undefined, dialog: undefined })
    expect(f.store.floating().map(item => item.id)).toEqual(['saved'])
    f.store.raise('saved')
    f.store.close('saved')
    expect(f.store.floating()).toEqual([])
    dispose()
  })

  it('ends the cards above the composers of agents whose tabs closed', async () => {
    for (const agentId of ['a', 'b'])
      f.store.openComposer({ agentId, source: selectionSource, question: 'Why?' })
    const [a, b] = ['a', 'b'].map(agentId => f.store.forComposer(agentId)!.id) as [string, string]
    await acceptQuestion(f, 0)
    f.store.setQuestion(a, 'typed')
    const floating = f.store.open({ source: selectionSource, placement: { kind: 'floating', anchor: undefined, dialog: undefined } })
    f.store.observe('worker', 'observed')
    f.store.dropTabs(new Set(['a', 'observed', floating]))
    expect(f.store.get(a)).toBeUndefined()
    expect(f.openWatches().map(watch => watch.chatId)).toEqual(['observed'])
    for (const id of [b, floating, 'observed'])
      expect(f.store.get(id)).toBeDefined()
  })

  it('ends the cards of a deleted workspace, and keeps a chat that the tab shows', () => {
    const inFile = f.store.open({ source: selectionSource, placement: { kind: 'code' } })
    f.store.setQuestion(inFile, 'typed')
    f.store.observe('worker', 'saved')
    f.store.openSaved('worker', 'saved', { kind: 'floating', anchor: undefined, dialog: undefined })
    f.setWorkspaceId('ws-2')
    const other = f.store.open({ source: selectionSource, placement: { kind: 'code' } })
    expect(f.store.cardWorkspaceIds()).toEqual(['ws-1', 'ws-2'])
    f.store.dropWorkspace('ws-1')
    expect(f.store.get(inFile)).toBeUndefined()
    expect(f.store.get('saved')!.card).toBeUndefined()
    expect(f.store.get(other)!.card).toBeDefined()
    expect(f.store.cardWorkspaceIds()).toEqual(['ws-2'])
  })

  it('takes a card away and leaves its unsent text to the tab', () => {
    f.store.openSaved('worker', 'saved', { kind: 'floating', anchor: undefined, dialog: undefined })
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot('saved', selectionSource, { id: 't' }))
    f.store.setQuestion('saved', 'typed')
    f.store.releaseCard('saved')
    expect(f.store.get('saved')).toMatchObject({ card: undefined, question: 'typed' })
    expect(f.openWatches()).toHaveLength(0)

    f.store.openSaved('worker', 'empty', { kind: 'floating', anchor: undefined, dialog: undefined })
    f.store.releaseCard('empty')
    expect(f.store.get('empty')).toBeUndefined()
  })

  it('asks nothing when a card closes while the tab shows the chat, and leaves the unsent text to the tab', () => {
    f.store.openSaved('worker', 'saved', { kind: 'floating', anchor: undefined, dialog: undefined })
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot('saved', selectionSource, { id: 't' }))
    const release = f.store.observe('worker', 'saved')
    f.store.setQuestion('saved', 'typed')
    expect(f.store.requestClose('saved')).toBe(true)
    expect(f.store.get('saved')).toMatchObject({ card: undefined, discard: undefined, question: 'typed' })

    // Without the tab, the card is the only place of the text.
    f.store.openSaved('worker', 'saved', { kind: 'floating', anchor: undefined, dialog: undefined })
    release()
    expect(f.store.requestClose('saved')).toBe(false)
    expect(f.store.get('saved')!.card).toBeDefined()
    f.store.discardText('saved')
    expect(f.store.get('saved')).toBeUndefined()
  })

  it('ends only the draft comment that it gets, and not the one that the user started after it', () => {
    f.store.openSaved('worker', 'saved', { kind: 'code' })
    f.store.startCommentDraft('saved', { turnId: 't', body: 'One.' })
    const first = f.store.get('saved')!.commentDraft!
    f.store.startCommentDraft('saved', { turnId: 't', body: 'Two.' })
    const second = f.store.get('saved')!.commentDraft!
    f.store.endCommentDraft('saved', first)
    expect(f.store.get('saved')!.commentDraft).toBe(second)
    f.store.endCommentDraft('saved', second)
    expect(f.store.get('saved')!.commentDraft).toBeUndefined()
  })

  it('forgets everything when the account ends', async () => {
    const id = await askedChat(f)
    f.store.setQuestion(id, 'typed')
    f.openWatches()[0]!.handlers.onEnd(lostError)
    f.store.clearAll()
    expect(f.store.get(id)).toBeUndefined()
    await vi.advanceTimersByTimeAsync(20_000)
    expect(f.watches).toHaveLength(1)
  })

  describe('settings', () => {
    const codex = { provider: AgentProvider.CODEX, options: { model: 'sol', effort: 'low' } }
    const deliver = (id: string, ...turns: TestSideChatTurn[]) =>
      f.openWatches().find(watch => watch.chatId === id)!.handlers.onEvent(sideChatSnapshot(id, selectionSource, ...turns))
    const lastRequest = () => f.ask.mock.lastCall![1]
    const ask = (id: string, question: string) => {
      f.store.setQuestion(id, question)
      return f.store.ask(id)
    }

    it('leaves the settings of the agent to the Worker', () => {
      const id = f.store.open({ source: selectionSource, placement: { kind: 'code' } })
      expect(f.store.settings(id)).toEqual(sideChatAgent.settings)
      ask(id, 'first')
      expect(lastRequest()).not.toHaveProperty('provider')
      expect(lastRequest()).not.toHaveProperty('options')
    })

    it('keeps the choice for a retry, and starts a follow-up with what answered last', async () => {
      const id = f.store.open({ source: selectionSource, placement: { kind: 'code' } })
      f.store.setChoice(id, codex)
      ask(id, 'first')
      expect(lastRequest()).toMatchObject(codex)
      // The settings of a question on its way stay as they were sent.
      f.store.setChoice(id, { provider: AgentProvider.PI, options: {} })
      expect(f.store.settings(id)).toEqual(codex)
      await failQuestion(f, lostError)
      f.store.retry(id)
      expect(f.ask.mock.calls[1]).toEqual(f.ask.mock.calls[0])
      await acceptQuestion(f)
      expect(f.store.get(id)!.choice).toBeUndefined()

      deliver(id, { id: lastRequest().turnId, agentProvider: codex.provider, options: { ...codex.options, model: 'sol-2' } })
      expect(f.store.settings(id)).toEqual({ provider: codex.provider, options: { model: 'sol-2', effort: 'low' } })
      ask(id, 'second')
      expect(lastRequest()).toMatchObject({ provider: codex.provider, options: { model: 'sol-2', effort: 'low' } })
    })

    it('takes the settings of another agent, but keeps a choice for this question', async () => {
      const other = { ...sideChatAgent, agentId: 'other', settings: { provider: AgentProvider.CLAUDE_CODE, options: { model: 'haiku' } } }
      f.agents.mockReturnValue([sideChatAgent, other])
      const id = await askedChat(f)
      deliver(id, { id: lastRequest().turnId, agentProvider: codex.provider, options: codex.options })
      f.store.setAgent(id, 'other')
      expect(f.store.settings(id)).toEqual(other.settings)
      f.store.setAgent(id, 'agent')
      expect(f.store.settings(id)).toEqual(codex)
      const chosen = { provider: AgentProvider.CLAUDE_CODE, options: { model: 'sonnet' } }
      f.store.setChoice(id, chosen)
      f.store.setAgent(id, 'other')
      expect(f.store.settings(id)).toEqual(chosen)
    })

    it('keeps the choice after a refusal', async () => {
      const id = f.store.open({ source: selectionSource, placement: { kind: 'code' } })
      f.store.setChoice(id, codex)
      ask(id, 'first')
      await failQuestion(f, refusedError)
      expect(f.store.get(id)).toMatchObject({ question: 'first', choice: codex })
    })

    it('states the provider for an agent whose own provider cannot answer, and waits until one is known', () => {
      f.resolve.mockReturnValue({ ...sideChatAgent, answers: false, settings: undefined })
      const id = f.store.open({ source: selectionSource, placement: { kind: 'code' } })
      expect(ask(id, 'first')).toBe(false)
      expect(f.store.get(id)!.question).toBe('first')
      f.resolve.mockReturnValue({ ...sideChatAgent, answers: false, settings: { provider: AgentProvider.CODEX, options: {} } })
      expect(f.store.ask(id)).toBe(true)
      expect(lastRequest()).toMatchObject({ provider: AgentProvider.CODEX, options: {} })
    })
  })

  describe('steps', () => {
    const step = (seq: bigint) => makeMessage({ id: `step-${seq}`, seq })

    it('takes each step once, also when a new watch sends them again', async () => {
      const id = await askedChat(f)
      const send = (event: ReturnType<typeof sideChatStep>) => f.openWatches()[0]!.handlers.onEvent(event)
      const shown = () => f.store.get(id)!.steps
      send(sideChatStep('turn', step(1n)))
      send(sideChatStep('turn', step(2n)))
      send(sideChatStep('turn', step(1n)))
      send(sideChatStep('turn', step(2n)))
      send(sideChatStep('turn', step(3n)))
      expect(shown()).toMatchObject({ turnId: 'turn', messages: [{ seq: 1n }, { seq: 2n }, { seq: 3n }] })
      send(sideChatStep('next', step(1n)))
      expect(shown()).toMatchObject({ turnId: 'next', messages: [{ seq: 1n }] })
    })

    it('puts the newer form of a step in its place, and never an older one', async () => {
      const id = await askedChat(f)
      const send = (seq: bigint, supplementalRevision: bigint, content = '') =>
        f.openWatches()[0]!.handlers.onEvent(sideChatStep('turn', makeMessage({ id: `step-${seq}`, seq, supplementalRevision, spanType: content })))
      const shown = () => f.store.get(id)!.steps!.messages.map(({ seq, supplementalRevision, spanType }) => [Number(seq), Number(supplementalRevision), spanType])
      send(1n, 0n, 'call')
      send(3n, 0n, 'remark')
      send(1n, 2n, 'call with its path')
      expect(shown()).toEqual([[1, 2, 'call with its path'], [3, 0, 'remark']])
      // A new watch sends the latest form of each step, in the order of the changes.
      send(3n, 0n, 'remark again')
      send(1n, 1n, 'older call')
      send(1n, 2n, 'call again')
      send(2n, 1n, 'late step')
      expect(shown()).toEqual([[1, 2, 'call with its path'], [2, 1, 'late step'], [3, 0, 'remark']])
    })

    it('loads every page of the saved steps once, and again after a failure', async () => {
      const id = await askedChat(f)
      f.steps.mockRejectedValueOnce(new Error('offline'))
      await expect(f.store.loadSteps(id, 'turn')).rejects.toThrow('offline')
      f.steps.mockClear()
      f.steps.mockResolvedValueOnce({ messages: [step(1n), step(3n)], hasMore: true }).mockResolvedValueOnce({ messages: [step(4n)], hasMore: false })
      const first = f.store.loadSteps(id, 'turn')
      const second = f.store.loadSteps(id, 'turn')
      await expect(first).resolves.toMatchObject([{ seq: 1n }, { seq: 3n }, { seq: 4n }])
      await expect(second).resolves.toBe(await first)
      expect(f.steps.mock.calls.map(([workerId, request]) => [workerId, request.afterOrdinal])).toEqual([['worker', 0], ['worker', 3]])
      await f.store.loadSteps(id, 'next')
      expect(f.steps).toHaveBeenCalledTimes(3)
    })

    it('ends a load when the store forgets the chat', async () => {
      const id = await askedChat(f)
      f.steps.mockReturnValue(new Promise(() => {}))
      void f.store.loadSteps(id, 'turn')
      const signal = f.steps.mock.calls[0]![2]
      expect(signal.aborted).toBe(false)
      f.store.close(id)
      expect(signal.aborted).toBe(true)
    })
  })
})
