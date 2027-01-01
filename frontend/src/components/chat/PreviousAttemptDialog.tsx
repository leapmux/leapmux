import type { ChatScrollApi } from './ChatView'
import { batch, createEffect, createSignal, onCleanup, onMount, Show, untrack } from 'solid-js'
import { workerAgent } from '~/api/workerRpc'
import { Dialog } from '~/components/common/Dialog'
import { MESSAGE_PAGE_LIMIT, RETAINED_MESSAGE_LIMIT } from '~/generated/contracts/chat-history'
import { MessagePageAnchor } from '~/generated/proto/leapmux/v1/agent_pb'
import { messageSpanKey } from '~/lib/messageSpan'
import { createChatStore } from '~/stores/chat.store'
import { firstMessageSeq, lastMessageSeq, mergeWindow } from '~/stores/chatMessageOrder'
import { ChatView } from './ChatView'
import { createMessageContextResolver } from './messageContextResolver'
import * as css from './PreviousAttemptDialog.css'
import { readWorkerImage, readWorkerImageSize } from './readWorkerImage'

interface TranscriptWindow {
  hasOlder: boolean
  hasNewer: boolean
}

export function PreviousAttemptDialog(props: {
  agentId: string
  workerId: string
  /** The title of the agent of this attempt, for the source of a side chat. */
  agentTitle?: string | undefined
  workingDir?: string | undefined
  targetSeq?: bigint | undefined
  targetMessageId?: string | undefined
  targetPartId?: string | undefined
  targetPartField?: string | undefined
  highlightQuery?: string | undefined
  onClose: () => void
}) {
  // The caller remounts this dialog for a different attempt. Every page uses this identity.
  const [agentId, workerId] = untrack(() => [props.agentId, props.workerId] as const)
  const [transcript, setTranscript] = createSignal<TranscriptWindow>()
  const [loading, setLoading] = createSignal<MessagePageAnchor>()
  const [failed, setFailed] = createSignal<{ anchor: MessagePageAnchor, cursorSeq?: bigint | undefined }>()
  const [chatApi, setChatApi] = createSignal<ChatScrollApi | undefined>(undefined)
  let revealApplied = false
  const history = createChatStore()
  const messages = () => history.getMessages(agentId)
  const messageContext = createMessageContextResolver({
    scopeKey: agentId,
    messages,
    messageVersion: () => history.getMessageVersion(agentId),
    contentVersion: history.getMessageContentVersion,
    spanMessage: (identity, side) => history.getSpanMessage(agentId, identity, side),
    messageBySeq: seq => history.getLoadedMessageBySeq(agentId, seq),
    // Related rows come from this attempt's pages. Live lookup can follow a replacement.
    fetchSpan: async (identity) => {
      const key = messageSpanKey(identity)
      return messages().filter(message => messageSpanKey(message) === key)
    },
    fetchMessage: async seq => history.getLoadedMessageBySeq(agentId, seq),
    fetchFileImage: (path, signal) => readWorkerImage(workerId, path, props.workingDir, signal),
    fetchFileImageSize: (path, signal) => readWorkerImageSize(workerId, path, props.workingDir, signal),
    subscribe: observer => history.subscribeMessages(agentId, observer),
    subscribeWindowChanges: observer => history.subscribeWindowChanges(agentId, observer),
    retainContentVersion: id => history.retainMessageContentVersion(agentId, id),
    backgroundTask: () => undefined,
    progress: () => undefined,
    holdsOldest: () => transcript()?.hasOlder === false,
    holdsNewest: () => transcript()?.hasNewer === false,
  })
  const lifetime = new AbortController()
  onCleanup(() => lifetime.abort())

  async function load(anchor: MessagePageAnchor, navigationSignal?: AbortSignal, explicitCursorSeq?: bigint): Promise<boolean> {
    if (loading() !== undefined)
      return false
    const previous = transcript()
    const previousMessages = messages()
    const older = anchor === MessagePageAnchor.BEFORE
    const newer = anchor === MessagePageAnchor.AFTER
    const cursorSeq = explicitCursorSeq !== undefined
      ? explicitCursorSeq
      : (older
          ? firstMessageSeq(previousMessages)
          : newer
            ? lastMessageSeq(previousMessages)
            : undefined)
    if ((older || newer) && cursorSeq === undefined)
      return false
    const signal = navigationSignal
      ? AbortSignal.any([lifetime.signal, navigationSignal])
      : lifetime.signal
    if (signal.aborted)
      return false

    setLoading(anchor)
    setFailed(undefined)
    try {
      const page = await workerAgent.listAgentMessages(workerId, {
        agentId,
        historicalAttempt: true,
        anchor,
        ...(cursorSeq === undefined ? {} : { cursorSeq }),
        limit: MESSAGE_PAGE_LIMIT,
      }, { signal })
      if (signal.aborted)
        return false

      let nextMessages = page.messages
      let hasOlder = (anchor === MessagePageAnchor.LATEST || (explicitCursorSeq !== undefined && older)) && page.hasMore
      let hasNewer = (anchor === MessagePageAnchor.OLDEST && page.hasMore) || (explicitCursorSeq !== undefined && older)
      if (previous && explicitCursorSeq === undefined && (older || newer)) {
        nextMessages = mergeWindow(previousMessages, nextMessages, older ? 'older' : 'newer')
        const evicted = nextMessages.length > RETAINED_MESSAGE_LIMIT
        if (evicted)
          nextMessages = older ? nextMessages.slice(0, RETAINED_MESSAGE_LIMIT) : nextMessages.slice(-RETAINED_MESSAGE_LIMIT)
        hasOlder = older ? page.hasMore : previous.hasOlder || evicted
        hasNewer = newer ? page.hasMore : previous.hasNewer || evicted
      }

      batch(() => {
        history.setMessages(agentId, nextMessages, hasOlder)
        setTranscript({ hasOlder, hasNewer })
      })
      return true
    }
    catch {
      if (!signal.aborted)
        setFailed({ anchor, cursorSeq: explicitCursorSeq })
      return false
    }
    finally {
      if (!lifetime.signal.aborted)
        setLoading(undefined)
    }
  }

  onMount(() => {
    const seq = untrack(() => props.targetSeq)
    if (seq !== undefined && seq > 0n) {
      void load(MessagePageAnchor.BEFORE, undefined, seq + 1n)
    }
    else {
      void load(MessagePageAnchor.LATEST)
    }
  })

  createEffect(() => {
    if (revealApplied)
      return
    const seq = props.targetSeq
    const api = chatApi()
    const loaded = messages()
    if (seq === undefined || seq <= 0n || !api?.revealSearchMatch || loaded.length === 0)
      return
    revealApplied = true
    void api.revealSearchMatch(seq, props.targetMessageId ?? '', props.targetPartId, props.highlightQuery, props.targetPartField)
  })

  return (
    <Dialog title="Previous Attempt" tall wide onClose={props.onClose} data-testid="previous-attempt-dialog">
      <Show when={failed()}>
        {failure => (
          <div class={css.controls}>
            <p role="alert">Could not load the previous transcript.</p>
            <button type="button" class="outline" onClick={() => void load(failure().anchor, undefined, failure().cursorSeq)}>Retry</button>
          </div>
        )}
      </Show>
      <Show when={transcript()} fallback={<Show when={failed() === undefined}><p role="status">Loading the previous transcript…</p></Show>}>
        {window => (
          <Show when={messages().length} fallback={<p>No messages recorded.</p>}>
            <div class={css.transcript} data-testid="previous-attempt-transcript">
              <ChatView
                agentId={agentId}
                messages={messages()}
                messageContext={messageContext}
                workingDir={props.workingDir}
                sourceWorkerId={workerId}
                tabTitle={id => id === agentId ? props.agentTitle : undefined}
                onScrollApiReady={(api) => { setChatApi(api) }}
                pagination={{
                  get hasOlderMessages() { return window().hasOlder && failed() === undefined },
                  get hasNewerMessages() { return window().hasNewer && failed() === undefined },
                  get fetchingOlder() { return loading() === MessagePageAnchor.BEFORE },
                  get fetchingNewer() { return loading() === MessagePageAnchor.AFTER },
                  get atWindowCeiling() { return messages().length >= RETAINED_MESSAGE_LIMIT - MESSAGE_PAGE_LIMIT },
                  onLoadOlderMessages: () => void load(MessagePageAnchor.BEFORE),
                  onLoadNewerMessages: () => void load(MessagePageAnchor.AFTER),
                  onJumpToOldest: signal => load(MessagePageAnchor.OLDEST, signal),
                  onJumpToLatest: signal => load(MessagePageAnchor.LATEST, signal),
                }}
              />
            </div>
            <Show when={window().hasOlder || window().hasNewer}>
              <div class={css.controls}>
                <Show when={window().hasOlder}>
                  <button type="button" class="outline" disabled={loading() !== undefined} onClick={() => void load(MessagePageAnchor.BEFORE)}>Load Earlier Messages</button>
                </Show>
                <Show when={window().hasNewer}>
                  <button type="button" class="outline" disabled={loading() !== undefined} onClick={() => void load(MessagePageAnchor.AFTER)}>Load Later Messages</button>
                </Show>
              </div>
            </Show>
          </Show>
        )}
      </Show>
    </Dialog>
  )
}
