import type { JSX } from 'solid-js'
import type { MessageContextResolver } from '~/components/chat/messageContextResolver'
import type { MessageUiKey } from '~/components/chat/messageUiKeys'
import type { AgentChatMessage, SideChatTurn } from '~/generated/proto/leapmux/v1/agent_pb'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import { createEffect, createMemo, createSignal, For, Match, on, onCleanup, Show, Switch, untrack } from 'solid-js'
import { createDetachedTranscript } from '~/components/chat/detachedTranscript'
import { MessageBubble } from '~/components/chat/MessageBubble'
import { classifyAgentMessage } from '~/components/chat/messageClassifier'
import { formatShortWait } from '~/components/chat/rendererUtils'
import { ToolActivity } from '~/components/chat/ToolActivity'
import { Icon } from '~/components/common/Icon'
import { StatusDot } from '~/components/common/StatusDot'
import { Tooltip } from '~/components/common/Tooltip'
import { SideChatTurnState } from '~/generated/proto/leapmux/v1/agent_pb'
import { createSharedTicker } from '~/lib/createSharedTicker'
import { mapWith } from '~/lib/immutableCollections'
import { createLogger } from '~/lib/logger'
import { messageSpanKey } from '~/lib/messageSpan'
import { pluralize } from '~/lib/plural'
import { useSideChats } from '~/stores/sideChats.store'
import { srOnly } from '~/styles/shared.css'
import * as css from './SideChatSteps.css'

const log = createLogger('sideChatSteps')

/** A screen reader hears the activity at most this often. */
const ANNOUNCE_MS = 5000

const secondTick = createSharedTicker(1000)

/** The rows that the transcript would draw. Some messages of a provider only carry its state. */
function shownSteps(messages: readonly AgentChatMessage[]): AgentChatMessage[] {
  return messages.filter(message => classifyAgentMessage(message).kind !== 'hidden')
}

/** A tool call and its result are one step, as the Worker counts them. */
export function countSideChatSteps(messages: readonly AgentChatMessage[]): number {
  return new Set(messages.map(message => (message.spanId ? messageSpanKey(message) : `#${message.seq}`))).size
}

/** The newest step decides. Text that arrives after it ends its activity. */
function Activity(props: {
  turn: SideChatTurn
  newest: AgentChatMessage | undefined
  messages: MessageContextResolver
}): JSX.Element {
  let text: HTMLSpanElement | undefined
  secondTick.subscribe()
  const elapsed = () => {
    secondTick.tick()
    return Math.max(0, Date.now() - Number(props.turn.askedAtMs))
  }
  const kind = createMemo(() => {
    if (props.turn.answer || !props.newest)
      return 'answer'
    return classifyAgentMessage(props.newest).kind === 'assistant_thinking' ? 'thought' : 'tool'
  })

  const [announced, setAnnounced] = createSignal('Answering…')
  const announce = setInterval(() => setAnnounced(text?.textContent ?? ''), ANNOUNCE_MS)
  onCleanup(() => clearInterval(announce))

  return (
    <div class={css.activity} data-testid="side-chat-activity">
      <StatusDot class={css.activityDot} label="Working" status="working" />
      <Tooltip contentFactory={() => text?.textContent ?? ''}>
        <span ref={text} class={css.activityText} data-testid="side-chat-activity-text">
          <Switch fallback="Answering…">
            <Match when={kind() === 'thought'}>Thinking…</Match>
            <Match when={kind() === 'tool'}>
              <ToolActivity message={props.newest!} messages={props.messages} workingDir={props.turn.workingDir} fallback="Answering…" />
            </Match>
          </Switch>
        </span>
      </Tooltip>
      <span class={css.elapsed}>{formatShortWait(elapsed())}</span>
      <span class={srOnly} role="status">{announced()}</span>
    </div>
  )
}

/** The messages behind an answer, as the chat of an agent draws them. */
function StepList(props: { messages: readonly AgentChatMessage[], messageContext: MessageContextResolver, workingDir: string | undefined }): JSX.Element {
  const [ui, setUi] = createSignal<ReadonlyMap<string, boolean>>(new Map())
  return (
    <div class={css.list} tabIndex={0} role="group" aria-label="Steps" data-testid="side-chat-step-list">
      <For each={props.messages}>
        {(message) => {
          const uiKey = (key: MessageUiKey) => `${message.id}:${key}`
          return (
            <MessageBubble
              message={message}
              workingDir={props.workingDir}
              host={{
                messages: props.messageContext,
                plain: true,
                // A result row repeats its request only when the list does not draw it.
                requestRowDrawn: (identity) => {
                  const id = props.messageContext.request(identity)?.message.id
                  return id !== undefined && props.messages.some(({ id: drawn }) => drawn === id)
                },
                getMessageUiState: key => ui().get(uiKey(key)),
                setMessageUiState: (key, value) => setUi(previous => mapWith(previous, uiKey(key), value)),
              }}
            />
          )
        }}
      </For>
    </div>
  )
}

/** What the helper did before its answer: one row that opens, and the present activity while the turn runs. */
export function SideChatSteps(props: { chatId: string, workerId: string, turn: SideChatTurn, onToggle?: (() => void) | undefined }): JSX.Element {
  const store = useSideChats()
  const [chatId, workerId, turnId] = untrack(() => [props.chatId, props.workerId, props.turn.id] as const)
  const transcriptId = `side-chat:${turnId}`
  const running = () => props.turn.state === SideChatTurnState.RUNNING
  const live = createMemo(() => {
    const steps = store.get(chatId)?.steps
    return steps?.turnId === turnId ? steps.messages : []
  })
  const [saved, setSaved] = createSignal<readonly AgentChatMessage[]>()
  const [failed, setFailed] = createSignal(false)
  const open = createMemo(() => store.get(chatId)?.openSteps.has(turnId) === true)

  // After the end, the saved steps replace the live ones, because the answer is no longer among them.
  const messages = createMemo(() => saved() ?? live())
  const { history, messageContext } = createDetachedTranscript({
    transcriptId,
    workerId,
    workingDir: () => props.turn.workingDir,
    holdsOldest: () => true,
    holdsNewest: () => true,
  })
  createEffect(on(messages, list => history.setMessages(transcriptId, [...list], false)))

  // The Worker leaves out a message without text, but not a tool call that the chat hides, so the steps that are here
  // count better.
  const shown = createMemo(() => shownSteps(messages()))
  const count = () => (running() || saved() !== undefined ? countSideChatSteps(shown()) : props.turn.stepCount)
  let alive = true
  onCleanup(() => {
    alive = false
  })
  const load = async () => {
    setFailed(false)
    try {
      const steps = await store.loadSteps(chatId, turnId)
      if (alive)
        setSaved(steps)
    }
    catch (error) {
      if (!alive)
        return
      log.debug('cannot load the steps of a side chat', { chatId, turnId, error })
      setFailed(true)
    }
  }
  const wantsSaved = createMemo(() => open() && !running())
  createEffect(on(wantsSaved, (wanted) => {
    if (wanted && saved() === undefined)
      void load()
  }))

  return (
    <>
      <Show when={count() > 0 || open()}>
        <div class={css.steps} data-testid="side-chat-steps">
          <button
            type="button"
            class={css.toggle}
            aria-expanded={open()}
            data-testid="side-chat-steps-toggle"
            onClick={() => {
              // The button must stay under the pointer while the list grows below it.
              props.onToggle?.()
              store.toggleSteps(chatId, turnId)
            }}
          >
            <Icon icon={open() ? ChevronDown : ChevronRight} size="xs" />
            {pluralize(count(), 'step')}
          </button>
          <Show when={open()}>
            <Switch>
              <Match when={failed()}>
                <div class={css.notice}>
                  <span role="alert">Could not load the steps.</span>
                  <button type="button" class="outline small" data-testid="side-chat-steps-retry" onClick={() => void load()}>Retry</button>
                </div>
              </Match>
              <Match when={shown().length > 0}>
                <StepList messages={shown()} messageContext={messageContext} workingDir={props.turn.workingDir} />
              </Match>
              <Match when={saved() === undefined}>
                <div class={css.notice} role="status">Loading the steps…</div>
              </Match>
              <Match when={shown().length === 0}>
                <div class={css.notice}>These steps have nothing to show.</div>
              </Match>
            </Switch>
          </Show>
        </div>
      </Show>
      <Show when={props.turn.stepsTruncated && open()}>
        <div class={css.notice}>Later steps were not saved.</div>
      </Show>
      <Show when={running()}>
        <Activity turn={props.turn} newest={shown().at(-1)} messages={messageContext} />
      </Show>
    </>
  )
}
