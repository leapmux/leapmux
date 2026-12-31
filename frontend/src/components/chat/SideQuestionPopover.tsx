import type { AskSideQuestionChunk } from '~/generated/proto/leapmux/v1/agent_pb'
import type { CompletionConfig } from '~/lib/completion/types'
import { createSignal, onCleanup, onMount, Show } from 'solid-js'
import { bufferStreamHandle } from '~/api/streamBuffer'
import { channelManager } from '~/api/workerRpc'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { WorkerAgentService } from '~/generated/proto/leapmux/v1/agent_pb'
import { copyTextToClipboard } from '~/lib/clipboard'
import { hasOpenMenuPopover } from '~/lib/textInputBehavior'
import { MarkdownEditor } from './markdownEditor/MarkdownEditor'
import { MarkdownText } from './MarkdownText'
import * as css from './SideQuestionPopover.css'

export type AskSideQuestion = (question: string, onChunk: (chunk: AskSideQuestionChunk) => void, signal: AbortSignal) => Promise<void>

export function askSideQuestion(workerId: string, agentId: string): AskSideQuestion {
  return async (question, onChunk, signal) => {
    const channelId = await channelManager.getOrOpenChannel(workerId)
    signal.throwIfAborted()
    const stream = channelManager.stream(channelId, WorkerAgentService.method.askSideQuestion, { agentId, question })
    const buffered = bufferStreamHandle(stream)
    try {
      await new Promise<void>((resolve, reject) => {
        const cancel = () => {
          stream.cancel()
          reject(signal.reason)
        }
        const cleanup = () => signal.removeEventListener('abort', cancel)
        signal.addEventListener('abort', cancel, { once: true })
        buffered.onEnd(() => {
          cleanup()
          resolve()
        })
        buffered.onError((error) => {
          cleanup()
          reject(error)
        })
        buffered.onEvent(onChunk)
        if (signal.aborted) {
          cleanup()
          cancel()
        }
      })
    }
    finally {
      stream.cancel()
    }
  }
}

export interface SideQuestionPopoverProps {
  initialQuestion?: string | undefined
  ask: AskSideQuestion
  canInsert?: boolean
  completion?: CompletionConfig | undefined
  onInsert: (answer: string) => void
  onDismiss: () => void
}

export function SideQuestionPopover(props: SideQuestionPopoverProps) {
  const [question, setQuestion] = createSignal(props.initialQuestion?.trim() ?? '')
  const [answer, setAnswer] = createSignal('')
  const [status, setStatus] = createSignal('')
  const [failure, setFailure] = createSignal('')
  const [busy, setBusy] = createSignal(false)
  let sendQuestion: (() => void | Promise<void>) | undefined
  const [canAsk, setCanAsk] = createSignal(false)
  let heading: HTMLElement | undefined
  const abort = new AbortController()
  onCleanup(() => abort.abort())
  async function submit(value: string) {
    const text = value.trim()
    if (!text || busy())
      return false
    setQuestion(text)
    setAnswer('')
    setStatus('')
    setFailure('')
    setBusy(true)
    try {
      await props.ask(text, (chunk) => {
        if (abort.signal.aborted)
          return
        const data = chunk.payload
        if (data.case === 'textDelta') {
          setAnswer(previous => previous + data.value)
        }
        else if (data.case === 'done') {
          setAnswer(data.value.fullText)
          const label = data.value.model || agentProviderLabel(data.value.provider)
          setStatus(`Answered by ${label} · ${(Number(data.value.durationMs) / 1000).toFixed(1)}s`)
        }
      }, abort.signal)
      if (!abort.signal.aborted && !status())
        setFailure('The side question ended without a complete answer.')
    }
    catch (error) {
      if (!abort.signal.aborted)
        setFailure(error instanceof Error ? error.message : 'Could not ask the side question.')
    }
    finally {
      if (!abort.signal.aborted)
        setBusy(false)
    }
    return true
  }
  onMount(() => {
    if (props.initialQuestion) {
      heading?.focus()
      void submit(props.initialQuestion)
    }
  })
  function dismiss() {
    abort.abort()
    props.onDismiss()
  }
  function onKeyDown(event: KeyboardEvent) {
    if (event.key === 'Escape') {
      if (event.defaultPrevented || hasOpenMenuPopover())
        return
      event.preventDefault()
      event.stopPropagation()
      dismiss()
    }
  }
  function insert() {
    if (props.canInsert === false)
      return
    props.onInsert(answer())
    dismiss()
  }
  return (
    <section class={css.panel} aria-label="Side question" data-testid="side-question-popover" onKeyDown={onKeyDown}>
      <header class={css.bar}>
        <strong ref={heading} class={css.heading} tabIndex={-1}>Side question</strong>
        <span class="badge compact" data-variant="secondary">Read-only · Ephemeral</span>
        <span class={css.detail}>Not saved to chat history</span>
      </header>
      <Show
        when={question()}
        fallback={(
          <MarkdownEditor
            surface="side-question"
            ariaLabel="Side question"
            placeholder="Ask about this agent’s work…"
            maxHeight={100}
            {...(props.completion !== undefined ? { completion: props.completion } : {})}
            onSend={submit}
            onContentChange={setCanAsk}
            imperative={{ sendRef: send => (sendQuestion = send) }}
          />
        )}
      >
        {text => (
          <div class={css.question}>
            <strong>/btw</strong>
            {' '}
            {text()}
          </div>
        )}
      </Show>
      <Show when={question()}>
        <div class={css.body} aria-live="polite" aria-busy={busy()} data-testid="side-question-answer">
          <Show when={answer()} fallback={busy() ? 'Waiting for the answer…' : ''}>
            {text => <MarkdownText text={text()} />}
          </Show>
        </div>
      </Show>
      <footer class={css.bar}>
        <span role="status">{failure() || status()}</span>
        <div class={css.actions}>
          <button type="button" class={`outline ${css.button}`} onClick={dismiss}>{busy() ? 'Cancel' : 'Dismiss'}</button>
          <Show when={answer()}>
            <button type="button" class={`outline ${css.button}`} onClick={() => void copyTextToClipboard(answer())}>Copy</button>
            <button type="button" class={`outline ${css.button}`} disabled={props.canInsert === false} onClick={insert}>Insert into Draft</button>
          </Show>
          <Show when={!question()}>
            <button type="button" class={css.button} disabled={!canAsk()} onClick={() => void sendQuestion?.()}>Ask</button>
          </Show>
        </div>
      </footer>
    </section>
  )
}
