import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Accessor, Setter } from 'solid-js'
import type { SideChatWatch, SideChatWatchHandlers } from '~/api/workerRpc'
import type { SelectionSource } from '~/components/common/selectionDestination'
import type { SideChatAgent, SideChatAgentRequest, SideChatAgents, SideChatSettings } from '~/components/shell/sideChatTarget'
import type { AgentChatMessage, AskSideChatRequestSchema, ListSideChatStepsResponse, SideChat, SideChatEvent, SideChatSource, SideChatTextDelta, SideChatTurn } from '~/generated/proto/leapmux/v1/agent_pb'
import type { UnsavedComment } from '~/stores/unsavedComments'
import { Code } from '@connectrpc/connect'
import { createMemo, createRoot, createSignal, onCleanup, untrack, useContext } from 'solid-js'
import { NO_SIDE_CHAT_AGENT } from '~/components/shell/sideChatTarget'
import { sideChatAnchor } from '~/components/sidechat/sideChatSource'
import { SideChatTurnState } from '~/generated/proto/leapmux/v1/agent_pb'
import { ChannelError } from '~/lib/channelError'
import { createStableContext } from '~/lib/createStableContext'
import { mapWith, mapWithout, setWith, setWithout } from '~/lib/immutableCollections'
import { createLogger } from '~/lib/logger'
import { createExponentialBackoff } from '~/lib/retry'
import { isRefusedInput } from '~/lib/sendAgentInput'
import { shallowEqual, shallowEqualArrays } from '~/lib/shallowEqual'
import { WORKER_STREAM_RECONNECT_BACKOFF } from '~/lib/workerPrivateEvents'
import { createUnsavedComment } from '~/stores/unsavedComments'

const log = createLogger('sideChats')

export const SIDE_CHAT_DELETED = 'This side chat was deleted.'

export interface SideChatPosition {
  left: number
  top: number
}

/** What a new floating card must leave visible. All rectangles are in the viewport. */
export interface SideChatAnchor {
  selection: DOMRect
  /** The whole quoted content, such as the message of a selection. Absent when it is the selection. */
  content?: DOMRect | undefined
  /** The bottom edge of the quoted surface, such as the top of the composer below a chat. */
  bottomLimit?: number | undefined
}

/**
 * The place that the layer chose for a card. The card keeps one edge, and grows from it up to `maxHeight`, so
 * that it never grows over the quoted text.
 */
export type SideChatSpot = { left: number, maxHeight: number } & ({ top: number, bottom?: undefined } | { bottom: number, top?: undefined })

/** The size that the user gave a floating card. Without a height, the card grows with its text. */
export interface SideChatSize {
  width: number
  height?: number | undefined
}

/** Where a card shows. */
export type SideChatPlacement
  = | { kind: 'composer', agentId: string }
    | { kind: 'code' }
    | {
      kind: 'floating'
      anchor: SideChatAnchor | undefined
      /** The open modal dialog that holds the source. Everything outside it is inert. */
      dialog: HTMLDialogElement | undefined
      /** Where the layer put the card when it opened. */
      spot?: SideChatSpot | undefined
      /** Where the user put the card. It wins over `spot`. */
      position?: SideChatPosition | undefined
      /** Absent until the user resizes the card. */
      size?: SideChatSize | undefined
      /** From the mouse wheel on the title bar. Absent means opaque. */
      opacity?: number | undefined
    }

export interface SideChatCard {
  placement: SideChatPlacement
  /** The workspace in which the card opened, also when the chat belongs to another one. */
  workspaceId: string
  collapsed: boolean
  /** A card with a higher number covers a lower one. */
  order: number
  /** The user just opened the card, so the first copy of it that shows takes the focus. */
  wantsFocus: boolean
}

/** A question on its way to the Worker. The same IDs go out again after a lost reply, so it is asked once. */
export interface SentQuestion {
  workerId: string
  request: MessageInitShape<typeof AskSideChatRequestSchema> & { chatId: string, turnId: string, question: string }
  /** `unknown`: the call failed without an answer of the Worker, so only a retry tells whether the turn exists. */
  state: 'inFlight' | 'unknown' | 'accepted'
  /** The question repeats a failed turn, so the editor holds another text. */
  repeatsTurn: boolean
}

/** The answer of a turn on its way to a draft comment. The conversation holds it, so it counts as unsent text. */
export interface SideChatCommentDraft {
  turnId: string
  comment: UnsavedComment<true>
}

export interface SideChatConversation {
  id: string
  /** Undefined until the first question chooses the Worker. */
  workerId: string | undefined
  /** The workspace of the chat. A saved chat has it from its first snapshot. */
  workspaceId: string | undefined
  /** What the chat is about. A saved chat has it from its first snapshot. */
  source: SideChatSource | undefined
  /** Where the chat started, for the automatic choice of the agent. */
  origin: SelectionSource | undefined
  /** The Worker holds the chat, so the store can watch it. */
  saved: boolean
  deleted: boolean
  /** The last snapshot with the text that came after it. */
  chat: SideChat | undefined
  /** What the helper of the running turn did so far. They stay after the end until another turn runs. */
  steps: { turnId: string, messages: readonly AgentChatMessage[] } | undefined
  /** The turns whose steps the user opened. Each copy of a card shows the same, also after the layout changed. */
  openSteps: ReadonlySet<string>
  /** The text that the user did not send. */
  question: string
  /** The choice in **About:**. Undefined means the automatic choice. */
  agentId: string | undefined
  /** The model and the effort that the user chose for the next question. */
  choice: SideChatSettings | undefined
  sent: SentQuestion | undefined
  /** Why the last question failed before it had a turn, or why the Worker cannot send the chat. */
  failure: string | undefined
  commentDraft: SideChatCommentDraft | undefined
  card: SideChatCard | undefined
  /** What happens when the user discards the unsent text. Undefined means that nobody asks. */
  discard: (() => void) | undefined
}

export interface OpenSideChat {
  source: SideChatSource
  placement: SideChatPlacement
  origin?: SelectionSource | undefined
}

export interface SideChatsStoreDeps {
  /** The active workspace. */
  workspaceId: () => string
  agents: SideChatAgents
  generateId: () => string
  ask: (workerId: string, request: SentQuestion['request']) => Promise<unknown>
  stop: (workerId: string, request: { chatId: string, turnId: string }) => Promise<unknown>
  /** One page of the saved steps behind an answer. */
  steps: (workerId: string, request: { chatId: string, turnId: string, afterOrdinal: number }, signal: AbortSignal) => Promise<Pick<ListSideChatStepsResponse, 'messages' | 'hasMore'>>
  watch: (workerId: string, chatId: string, handlers: SideChatWatchHandlers) => SideChatWatch
  notify: (message: string) => void
}

/** Whether the text of the user would be lost. An accepted question is saved, so it does not count. */
export function hasUnsentText(conversation: SideChatConversation): boolean {
  return conversation.question.trim() !== ''
    || (conversation.sent !== undefined && conversation.sent.state !== 'accepted')
    || conversation.commentDraft !== undefined
}

/** A chat with a card in the active workspace, without its text, so that text changes no list of cards. */
export interface ShownSideChat {
  id: string
  card: SideChatCard
  source: SideChatSource | undefined
}

/** The turn that answers now. */
export function runningTurn(conversation: SideChatConversation): SideChatTurn | undefined {
  return conversation.chat?.turns.find(turn => turn.state === SideChatTurnState.RUNNING)
}

function originOf(source: SideChatSource | undefined): SelectionSource {
  const target = sideChatAnchor(source)?.target
  return {
    ...(source?.workerId ? { workerId: source.workerId } : {}),
    ...(target?.case === 'chatMessage' ? { agentId: target.value.agentId } : {}),
    ...(target && 'value' in target && target.value && 'workingDir' in target.value && target.value.workingDir
      ? { workingDir: target.value.workingDir }
      : {}),
  }
}

/** Where the chat started. A chat from the Worker knows only what it is about. */
export function conversationOrigin(conversation: SideChatConversation): SelectionSource {
  return conversation.origin ?? originOf(conversation.source)
}

function applyDelta(chat: SideChat, { turnId, text, replace }: SideChatTextDelta): SideChat {
  return { ...chat, turns: chat.turns.map(turn => turn.id === turnId ? { ...turn, answer: replace ? text : turn.answer + text } : turn) }
}

/**
 * Puts a step in its place. The Worker sends a newer form of an earlier step with the same `seq`, and a new watch sends
 * each step again. Returns the same array when nothing changes.
 */
function withStep(steps: readonly AgentChatMessage[], step: AgentChatMessage): readonly AgentChatMessage[] {
  const at = steps.findLastIndex(({ seq }) => seq <= step.seq)
  const known = steps[at]
  if (known?.seq !== step.seq)
    return steps.toSpliced(at + 1, 0, step)
  return step.supplementalRevision > known.supplementalRevision ? steps.with(at, step) : steps
}

function sameSettings(a: SideChatSettings, b: SideChatSettings) {
  return a.provider === b.provider && shallowEqual(a.options, b.options)
}

function sentSettings({ request }: SentQuestion): SideChatSettings | undefined {
  return request.provider ? { provider: request.provider, options: request.options ?? {} } : undefined
}

interface Entry {
  /** Each change replaces the whole value, so an `on()` over a part of it needs a memo of that part. */
  get: Accessor<SideChatConversation>
  set: Setter<SideChatConversation>
  /** The parts that decide which card shows where. They keep still while text changes. */
  card: Accessor<SideChatCard | undefined>
  source: Accessor<SideChatSource | undefined>
  /** The saved steps of each ended turn that somebody opened. */
  steps: Map<string, Promise<readonly AgentChatMessage[]>>
  /** Ends with the entry. */
  signal: AbortSignal
  dispose: () => void
  /** The views without a card that show the chat, such as the detail of the Side Chats tab. */
  observers: number
  watch: SideChatWatch | undefined
}

/** The root keeps the memos alive, because an effect can add an entry and run again. */
function createEntry(conversation: SideChatConversation): Entry {
  return createRoot((dispose) => {
    const [get, set] = createSignal(conversation)
    const lifetime = new AbortController()
    onCleanup(() => lifetime.abort())
    return {
      get,
      set,
      card: createMemo(() => get().card),
      source: createMemo(() => get().source),
      steps: new Map(),
      signal: lifetime.signal,
      dispose,
      observers: 0,
      watch: undefined,
    }
  })
}

/**
 * Every side chat that a card or the Side Chats tab of this window shows.
 *
 * All state is here and not in the cards. One card can exist twice, because the plain and the highlighted
 * body of a file can both be mounted, and a card and the tab can show one chat together.
 */
export function createSideChatsStore(deps: SideChatsStoreDeps) {
  const [entries, setEntries] = createSignal<ReadonlyMap<string, Entry>>(new Map())
  const backoff = createExponentialBackoff<string>({ ...WORKER_STREAM_RECONNECT_BACKOFF })
  let order = 0

  const entry = (id: string) => untrack(entries).get(id)
  const get = (id: string): SideChatConversation | undefined => entries().get(id)?.get()
  const peek = (id: string) => untrack(() => get(id))

  function patch(id: string, change: Partial<SideChatConversation>) {
    entry(id)?.set(previous => ({ ...previous, ...change }))
  }

  function add(conversation: SideChatConversation) {
    setEntries(previous => mapWith(previous, conversation.id, createEntry(conversation)))
  }

  function endWatch(id: string) {
    const current = entry(id)
    backoff.reset(id)
    current?.watch?.close()
    if (current)
      current.watch = undefined
  }

  /** Forgets a conversation with its unsent text. */
  function drop(id: string) {
    const current = entry(id)
    endWatch(id)
    setEntries(previous => mapWithout(previous, id))
    current?.dispose()
  }

  /** Forgets a conversation that nothing shows, unless text of the user would be lost. */
  function dropUnused(id: string) {
    const current = entry(id)
    const conversation = peek(id)
    if (!current || !conversation || conversation.card || current.observers > 0)
      return
    if (hasUnsentText(conversation))
      endWatch(id)
    else
      drop(id)
  }

  function onDeleted(id: string) {
    const conversation = peek(id)
    if (!conversation)
      return
    if (!hasUnsentText(conversation)) {
      drop(id)
      if (conversation.card)
        deps.notify(SIDE_CHAT_DELETED)
      return
    }
    endWatch(id)
    const { sent } = conversation
    // A question without an answer of the Worker goes back to the editor, because its text is nowhere else.
    const unsent = sent && sent.state !== 'accepted' && !sent.repeatsTurn ? sent.request.question : ''
    patch(id, { deleted: true, sent: undefined, question: conversation.question || unsent })
  }

  function onEvent(id: string, event: SideChatEvent) {
    const conversation = peek(id)
    if (!conversation)
      return
    if (event.event.case === 'snapshot') {
      backoff.reset(id)
      const chat = event.event.value
      patch(id, {
        chat,
        source: conversation.source ?? chat.source,
        workspaceId: conversation.workspaceId ?? chat.workspaceId,
        // The turn exists, also when the reply to the question was lost.
        ...(chat.turns.some(turn => turn.id === conversation.sent?.request.turnId) ? { sent: undefined } : {}),
      })
    }
    else if (event.event.case === 'step' && event.event.value.message) {
      const { turnId, message } = event.event.value
      const known = conversation.steps?.turnId === turnId ? conversation.steps.messages : []
      const messages = withStep(known, message)
      if (messages !== known)
        patch(id, { steps: { turnId, messages } })
    }
    else if (event.event.case === 'textDelta' && conversation.chat) {
      patch(id, { chat: applyDelta(conversation.chat, event.event.value) })
    }
  }

  /** Watches a saved chat while something shows it. */
  function ensureWatch(id: string) {
    const current = entry(id)
    const conversation = peek(id)
    if (!current || !conversation?.workerId || !conversation.saved || conversation.deleted || current.watch
      || (!conversation.card && current.observers === 0)) {
      return
    }
    backoff.cancelTimer(id)
    const { workerId } = conversation
    const watch = deps.watch(workerId, id, {
      onEvent: (event) => {
        if (current.watch === watch)
          onEvent(id, event)
      },
      onEnd: (error) => {
        if (current.watch !== watch)
          return
        current.watch = undefined
        // Only the watch itself knows that the chat is gone. A failed call has another source.
        if (error instanceof ChannelError && error.source === 'stream' && error.code === Code.NotFound) {
          onDeleted(id)
          return
        }
        // The Worker cannot fit the chat into a message, and the next watch ends in the same way.
        if (error instanceof ChannelError && error.source === 'stream' && error.code === Code.ResourceExhausted) {
          patch(id, { failure: error.message })
          return
        }
        log.debug('side chat watch ended', { chatId: id, error })
        if (error instanceof ChannelError && error.fatal)
          return
        backoff.schedule(id, () => ensureWatch(id))
      },
    })
    current.watch = watch
  }

  const agentRequest = (conversation: SideChatConversation): SideChatAgentRequest => ({
    source: conversationOrigin(conversation),
    ...(conversation.saved ? { chatWorkerId: conversation.workerId } : {}),
    lastAgentId: conversation.chat?.turns.at(-1)?.agentId,
  })

  /** The agents that the user can choose for the next question. */
  function agents(id: string): SideChatAgent[] {
    const conversation = get(id)
    return conversation ? deps.agents.agents(agentRequest(conversation)) : []
  }

  /** The agent that answers the next question. */
  function target(id: string): SideChatAgent | undefined {
    const conversation = get(id)
    if (!conversation)
      return undefined
    const request = agentRequest(conversation)
    const chosen = conversation.agentId
      ? deps.agents.agents(request).find(agent => agent.agentId === conversation.agentId)
      : undefined
    return chosen ?? deps.agents.resolve(request)
  }

  /** What answers the next question, and while one is on its way, what answers that one. */
  function settings(id: string): SideChatSettings | undefined {
    const conversation = get(id)
    if (!conversation)
      return undefined
    const agent = target(id)
    const last = conversation.chat?.turns.at(-1)
    // A follow-up keeps the settings of the last answer. Another agent brings its own.
    const repeated = last && last.agentId === agent?.agentId
      ? { provider: last.agentProvider, options: last.options }
      : undefined
    const { sent } = conversation
    return (sent ? sentSettings(sent) : conversation.choice) ?? repeated ?? agent?.settings
  }

  /** Why the next question cannot go out. An empty text and an answer that still runs are no reason here. */
  function askRefusal(id: string): string | undefined {
    const refusal = deps.agents.workspaceRefusal()
    if (refusal)
      return refusal
    const agent = target(id)
    // The source can be on another Worker, and then only the user chooses an agent of the Worker that holds the chat.
    if (!agent)
      return agents(id).length > 0 ? 'Choose an agent first.' : NO_SIDE_CHAT_AGENT
    const chosen = settings(id)
    return chosen ? deps.agents.settingsRefusal(agent.workerId, chosen) : 'The Worker did not list its agents yet.'
  }

  /** What the request says about the settings. The Worker knows the ones of the agent itself. */
  function requestedSettings(id: string, agent: SideChatAgent): Pick<SentQuestion['request'], 'provider' | 'options'> {
    const wanted = untrack(() => settings(id))
    return wanted === undefined || (agent.answers && agent.settings !== undefined && sameSettings(wanted, agent.settings))
      ? {}
      : { provider: wanted.provider, options: { ...wanted.options } }
  }

  async function deliver(id: string, sent: SentQuestion): Promise<void> {
    patch(id, { sent: { ...sent, state: 'inFlight' }, failure: undefined })
    const chosen = peek(id)?.choice
    /** A snapshot can answer first, and the user can ask again after it. */
    const isCurrent = () => peek(id)?.sent?.request.turnId === sent.request.turnId
    const accept = () => {
      patch(id, { saved: true })
      // The next question starts with what this one used, unless the user already chose again.
      if (peek(id)?.choice === chosen)
        patch(id, { choice: undefined })
      if (isCurrent())
        patch(id, { sent: { ...sent, state: 'accepted' } })
      ensureWatch(id)
      // Nothing shows the chat any more, and the Worker holds its text now.
      dropUnused(id)
    }
    try {
      await deps.ask(sent.workerId, sent.request)
      accept()
    }
    catch (error) {
      if (!isCurrent())
        return
      if (!isRefusedInput(error)) {
        log.debug('side chat question has no answer', { chatId: id, error })
        patch(id, { sent: { ...sent, state: 'unknown' } })
        return
      }
      const conversation = peek(id)!
      patch(id, {
        sent: undefined,
        failure: error instanceof Error ? error.message : 'The Worker refused the question.',
        ...(sent.repeatsTurn ? {} : { question: sent.request.question }),
        // No Worker holds the chat yet, so the next question can go to another one.
        ...(conversation.saved ? {} : { workerId: undefined }),
      })
    }
  }

  function send(id: string, question: string, repeatsTurn: boolean): boolean {
    const conversation = peek(id)
    const text = question.trim()
    if (!conversation || conversation.sent || conversation.deleted || !text || runningTurn(conversation))
      return false
    const agent = untrack(() => target(id))
    if (!agent || untrack(() => askRefusal(id)) !== undefined)
      return false
    const workerId = conversation.workerId ?? agent.workerId
    const sent: SentQuestion = {
      workerId,
      state: 'inFlight',
      repeatsTurn,
      request: {
        chatId: id,
        turnId: deps.generateId(),
        agentId: agent.agentId,
        question: text,
        ...requestedSettings(id, agent),
        ...(conversation.saved ? {} : { create: { workspaceId: conversation.workspaceId ?? '', source: conversation.source! } }),
      },
    }
    patch(id, { workerId, ...(repeatsTurn ? {} : { question: '' }) })
    void deliver(id, sent)
    return true
  }

  /** Asks the unsent text. Returns whether a question went out. */
  const ask = (id: string): boolean => send(id, peek(id)?.question ?? '', false)

  /** Sends a question without an answer again, with the same IDs to the same Worker. */
  function retry(id: string) {
    const sent = peek(id)?.sent
    if (sent?.state === 'unknown')
      void deliver(id, sent)
  }

  /** Asks the question of a failed turn again, as a new turn. */
  function askAgain(id: string, turnId: string): boolean {
    const turn = peek(id)?.chat?.turns.find(item => item.id === turnId)
    return turn !== undefined && send(id, turn.question, true)
  }

  async function stop(id: string): Promise<void> {
    const conversation = peek(id)
    const turn = conversation && runningTurn(conversation)
    if (!conversation?.workerId || !turn)
      return
    try {
      await deps.stop(conversation.workerId, { chatId: id, turnId: turn.id })
    }
    catch (error) {
      log.debug('cannot stop a side chat', { chatId: id, error })
      deps.notify('Could not stop the answer. Try again.')
    }
  }

  /** Takes the card away with its unsent text. It never stops an answer. */
  function close(id: string) {
    const current = entry(id)
    if (!current)
      return
    patch(id, { card: undefined, question: '', sent: undefined, failure: undefined, commentDraft: undefined, discard: undefined })
    dropUnused(id)
  }

  /** Takes the card away, and leaves the unsent text for another place that shows the chat. */
  function releaseCard(id: string) {
    patch(id, { card: undefined })
    dropUnused(id)
  }

  /** Closes each card that `isEnded` accepts, with its unsent text. */
  function closeCards(isEnded: (card: SideChatCard) => boolean) {
    for (const [id, item] of untrack(entries)) {
      const card = untrack(item.card)
      if (card && isEnded(card))
        close(id)
    }
  }

  /** Runs `action` at once, or after the user agreed to lose the unsent text. Returns whether it ran. */
  function guard(id: string, action: () => void): boolean {
    const conversation = peek(id)
    if (conversation && hasUnsentText(conversation)) {
      patch(id, { discard: action })
      return false
    }
    action()
    return true
  }

  const cardOf = (placement: SideChatPlacement): SideChatCard => ({
    placement,
    workspaceId: untrack(deps.workspaceId),
    collapsed: false,
    order: ++order,
    wantsFocus: true,
  })

  const blank = (id: string): SideChatConversation => ({
    id,
    workerId: undefined,
    workspaceId: undefined,
    source: undefined,
    origin: undefined,
    saved: false,
    deleted: false,
    chat: undefined,
    steps: undefined,
    openSteps: new Set(),
    question: '',
    agentId: undefined,
    choice: undefined,
    sent: undefined,
    failure: undefined,
    commentDraft: undefined,
    card: undefined,
    discard: undefined,
  })

  /** Shows a card for a new side chat and returns its ID. */
  function open({ source, placement, origin }: OpenSideChat): string {
    const id = deps.generateId()
    add({
      ...blank(id),
      workspaceId: untrack(deps.workspaceId),
      source,
      origin: { ...originOf(source), ...origin },
      ...(placement.kind === 'composer' ? { agentId: placement.agentId } : {}),
      card: cardOf(placement),
    })
    return id
  }

  /**
   * Opens a side chat above the composer of an agent, and asks `question` when there is one. It replaces the
   * chat that is there. With unsent text in that one, the user must agree first, and `onOpened` tells the
   * caller when that happened. Returns whether the chat opened at once.
   */
  function openComposer(opts: { agentId: string, source: SideChatSource, origin?: SelectionSource, question?: string, onOpened?: () => void }): boolean {
    const previous = untrack(() => forComposer(opts.agentId))
    const replace = () => {
      if (previous)
        close(previous.id)
      const id = open({ source: opts.source, origin: opts.origin, placement: { kind: 'composer', agentId: opts.agentId } })
      if (opts.question) {
        patch(id, { question: opts.question })
        ask(id)
      }
      opts.onOpened?.()
    }
    return previous ? guard(previous.id, replace) : (replace(), true)
  }

  function ensureSaved(workerId: string, chatId: string) {
    if (!entry(chatId))
      add({ ...blank(chatId), workerId, saved: true })
  }

  /**
   * Gives the chat of a Worker a card in the active workspace. A card in another place or another workspace moves,
   * and a card that is between the lines of its file there already stays. A chat whose first question is still on
   * its way does not become a saved one.
   */
  function openSaved(workerId: string, chatId: string, placement: SideChatPlacement) {
    ensureSaved(workerId, chatId)
    const card = peek(chatId)?.card
    const isInPlace = placement.kind === 'code' && card?.placement.kind === 'code' && card.workspaceId === untrack(deps.workspaceId)
    if (!isInPlace)
      patch(chatId, { card: cardOf(placement) })
    ensureWatch(chatId)
  }

  /**
   * Holds a saved chat without a card. The result releases it. The ID comes from the list of the Worker, so the
   * Worker holds the chat, also when the reply to its first question did not arrive.
   */
  function observe(workerId: string, chatId: string): () => void {
    ensureSaved(workerId, chatId)
    if (!peek(chatId)!.saved)
      patch(chatId, { workerId, saved: true })
    const held = entry(chatId)!
    held.observers++
    ensureWatch(chatId)
    let released = false
    return () => {
      if (released)
        return
      released = true
      held.observers--
      // A chat that the store forgot and loaded again is another entry.
      if (entry(chatId) !== held)
        return
      if (peek(chatId)?.card === undefined && held.observers === 0)
        endWatch(chatId)
      dropUnused(chatId)
    }
  }

  const shown = (): ShownSideChat[] => {
    const workspaceId = deps.workspaceId()
    return [...entries()].flatMap(([id, item]) => {
      const card = item.card()
      return card?.workspaceId === workspaceId ? [{ id, card, source: item.source() }] : []
    })
  }

  /** Every workspace with a card. */
  const cardWorkspaceIds = createMemo<string[]>(() =>
    [...new Set([...entries().values()].flatMap(item => item.card()?.workspaceId ?? []))], [], { equals: shallowEqualArrays })

  /** The chat above the composer of an agent. */
  function forComposer(agentId: string): ShownSideChat | undefined {
    return shown().find(({ card }) => card.placement.kind === 'composer' && card.placement.agentId === agentId)
  }

  /** The chats with a card between the lines of a file that `matches` accepts. */
  function forFile(workerId: string, matches: (source: SideChatSource) => boolean): ShownSideChat[] {
    return shown().filter(({ card, source }) =>
      card.placement.kind === 'code' && source !== undefined && source.workerId === workerId && matches(source))
  }

  /** The chats with a floating card, the lowest one first. */
  function floating(): ShownSideChat[] {
    return shown().filter(({ card }) => card.placement.kind === 'floating').sort((a, b) => a.card.order - b.card.order)
  }

  async function readSteps(workerId: string, chatId: string, turnId: string, signal: AbortSignal): Promise<readonly AgentChatMessage[]> {
    const messages: AgentChatMessage[] = []
    for (let more = true; more;) {
      const page = await deps.steps(workerId, { chatId, turnId, afterOrdinal: Number(messages.at(-1)?.seq ?? 0n) }, signal)
      messages.push(...page.messages)
      more = page.hasMore && page.messages.length > 0 && !signal.aborted
    }
    return messages
  }

  /**
   * Every saved step of an ended turn, in order. The steps of such a turn never change, so each copy of a card shares
   * one load, also a copy that the layout builds again. A load that failed starts again with the next call.
   */
  function loadSteps(id: string, turnId: string): Promise<readonly AgentChatMessage[]> {
    const current = entry(id)
    const workerId = peek(id)?.workerId
    if (!current || !workerId)
      return Promise.resolve([])
    const known = current.steps.get(turnId)
    if (known)
      return known
    const load = readSteps(workerId, id, turnId, current.signal)
    current.steps.set(turnId, load)
    load.catch(() => current.steps.delete(turnId))
    return load
  }

  function patchCard(id: string, change: Partial<SideChatCard>) {
    const card = peek(id)?.card
    if (card)
      patch(id, { card: { ...card, ...change } })
  }

  function patchFloating(id: string, change: Partial<Extract<SideChatPlacement, { kind: 'floating' }>>) {
    const placement = peek(id)?.card?.placement
    if (placement?.kind === 'floating')
      patchCard(id, { placement: { ...placement, ...change } })
  }

  function clearAll() {
    for (const id of untrack(entries).keys())
      drop(id)
    backoff.cancelAll()
  }
  onCleanup(clearAll)

  return {
    get,
    agents,
    target,
    settings,
    setChoice: (id: string, choice: SideChatSettings) => {
      if (!peek(id)?.sent)
        patch(id, { choice })
    },
    toggleSteps: (id: string, turnId: string) => {
      const openSteps = peek(id)?.openSteps
      if (openSteps)
        patch(id, { openSteps: openSteps.has(turnId) ? setWithout(openSteps, turnId) : setWith(openSteps, turnId) })
    },
    loadSteps,
    /** Whether a side chat can be about the agent. */
    acceptsAgent: deps.agents.accepts,
    /** The agent that would answer a new question. */
    resolveAgent: (request: SideChatAgentRequest) => deps.agents.resolve(request),
    /** Why nobody can ask in the active workspace, whoever answers. */
    workspaceRefusal: deps.agents.workspaceRefusal,
    askRefusal,
    open,
    openComposer,
    openSaved,
    observe,
    ask,
    retry,
    askAgain,
    stop,
    close,
    releaseCard,
    remove: drop,
    /** Closes the cards above the composers of agents whose tabs closed. */
    dropTabs: (tabIds: ReadonlySet<string>) =>
      closeCards(({ placement }) => placement.kind === 'composer' && tabIds.has(placement.agentId)),
    cardWorkspaceIds,
    /** Closes the cards of a deleted workspace. */
    dropWorkspace: (workspaceId: string) => closeCards(card => card.workspaceId === workspaceId),
    guard,
    /**
     * Closes the card. The user must first agree to lose unsent text, unless the tab shows the chat and keeps the
     * text. Returns whether the card closed at once.
     */
    requestClose: (id: string): boolean => {
      if (!entry(id)?.observers)
        return guard(id, () => close(id))
      releaseCard(id)
      return true
    },
    forComposer,
    forFile,
    floating,
    clearAll,
    setQuestion: (id: string, question: string) => {
      const conversation = peek(id)
      if (conversation && !conversation.sent && conversation.question !== question)
        patch(id, { question })
    },
    setAgent: (id: string, agentId: string) => {
      if (!peek(id)?.sent)
        patch(id, { agentId })
    },
    /** Starts a draft comment with the answer of a turn. */
    startCommentDraft: (id: string, { turnId, body }: { turnId: string, body: string }) => {
      const comment = createUnsavedComment<true>()
      comment.open(true, { body })
      patch(id, { commentDraft: { turnId, comment } })
    },
    /** Ends a draft comment. The user can discard it during its save, and start another one, which stays. */
    endCommentDraft: (id: string, { comment }: SideChatCommentDraft) => {
      if (peek(id)?.commentDraft?.comment === comment)
        patch(id, { commentDraft: undefined })
    },
    collapse: (id: string, collapsed: boolean) => patchCard(id, { collapsed }),
    /** Puts a card above the others. */
    raise: (id: string) => {
      if (peek(id)?.card?.order !== order)
        patchCard(id, { order: ++order })
    },
    /** Reports whether the card still wants the focus, and ends the wish. */
    takeFocus: (id: string): boolean => {
      const wanted = peek(id)?.card?.wantsFocus === true
      if (wanted)
        patchCard(id, { wantsFocus: false })
      return wanted
    },
    settle: (id: string, spot: SideChatSpot) => patchFloating(id, { spot }),
    move: (id: string, position: SideChatPosition) => patchFloating(id, { position }),
    setOpacity: (id: string, opacity: number) => patchFloating(id, { opacity }),
    resize: (id: string, position: SideChatPosition, size: SideChatSize) => patchFloating(id, { position, size }),
    /** The dialog of a card closed, so the card moves to the page. */
    leaveDialog: (id: string) => patchFloating(id, { dialog: undefined }),
    keepText: (id: string) => patch(id, { discard: undefined }),
    discardText: (id: string) => {
      const action = peek(id)?.discard
      patch(id, { discard: undefined })
      action?.()
    },
  }
}

export type SideChatsStore = ReturnType<typeof createSideChatsStore>

export const SideChatsContext = createStableContext<SideChatsStore>('stores/sideChats')

/** The store, for a component that exists only together with a side chat. A surface without side chats reads the context. */
export function useSideChats(): SideChatsStore {
  const store = useContext(SideChatsContext)
  if (!store)
    throw new Error('useSideChats must be used within SideChatsContext.Provider')
  return store
}
