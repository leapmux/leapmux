import type { Component } from 'solid-js'
import type { RunsInTheWay } from './automationActions'
import type { AutomationRef } from './automationShell'
import { createEffect, createSignal, createUniqueId, on, onCleanup, Show } from 'solid-js'
import { formatNumber } from '~/components/chat/rendererUtils'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Dialog } from '~/components/common/Dialog'
import { DiscardDialog } from '~/components/common/DiscardDialog'
import { createDiscardGuard } from '~/components/common/discardGuard'
import { Spinner } from '~/components/common/Spinner'
import { textLabel } from '~/components/common/textParts.css'
import { Tooltip } from '~/components/common/Tooltip'
import { AUTOMATION } from '~/generated/contracts/automations'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { useTextareaCompletion } from '~/lib/completion/useTextareaCompletion'
import { generateId } from '~/lib/sync/id'
import { utf8ByteLength } from '~/lib/validate'
import { automationsStore } from '~/stores/automations.store'
import { errorText } from '~/styles/shared.css'
import * as styles from './automation.css'
import { failureText, folderRefusal, NO_RUN_IN_THE_WAY, readRunsInTheWay, startRun } from './automationActions'
import { onSaveKey } from './saveKey'

/** A text for a run by hand. While such a run works, its agent gets the text as a message. */
export const RunWithTextDialog: Component<{ automation: AutomationRef, onClose: () => void }> = (props) => {
  const ids = { text: createUniqueId(), hint: createUniqueId() }
  // oxlint-disable-next-line solid/reactivity -- The host shows one dialog for one Automation.
  const { automation } = props
  const [text, setText] = createSignal('')
  const [textEl, setTextEl] = createSignal<HTMLTextAreaElement | undefined>(undefined)
  const [sending, setSending] = createSignal(false)
  const [failure, setFailure] = createSignal<string>()
  const [runs, setRuns] = createSignal<RunsInTheWay>(NO_RUN_IN_THE_WAY)
  const guard = createDiscardGuard({ isChanged: () => text().trim() !== '' })

  const { run: readRuns } = createGuardedFetch<void, RunsInTheWay>({
    fetch: (_, signal) => readRunsInTheWay(automation, signal),
    applySuccess: setRuns,
    // The machine decides again when the text arrives, so the dialog works without this answer.
    onError: () => setRuns(NO_RUN_IN_THE_WAY),
  })
  createEffect(on(() => automationsStore.runsVersion(automation.workerId, automation.automationId), () => void readRuns()))

  /** One request, so that a second try after a lost answer starts nothing twice. Another text is another request. */
  let request = { id: generateId(), text: '' }
  let isClosed = false
  onCleanup(() => {
    isClosed = true
  })

  const tooLong = () => {
    const bytes = utf8ByteLength(text())
    return bytes > AUTOMATION.runTextMaxBytes
      ? `The text has ${formatNumber(bytes)} bytes. Use at most ${formatNumber(AUTOMATION.runTextMaxBytes)}.`
      : undefined
  }
  const refusal = () => text().trim() === '' ? 'Write a text first.' : tooLong() ?? folderRefusal(runs())

  const send = async () => {
    if (sending() || refusal() !== undefined)
      return
    if (request.text !== text())
      request = { id: generateId(), text: text() }
    const { onClose } = props
    setFailure(undefined)
    setSending(true)
    try {
      await startRun(automation, { requestId: request.id, text: request.text })
      if (!isClosed)
        onClose()
    }
    catch (err) {
      if (isClosed)
        return
      setFailure(failureText(err, automation.workerId))
      setSending(false)
    }
  }

  const textCompletion = useTextareaCompletion({
    element: textEl,
    value: text,
    setValue: setText,
    config: () => ({
      triggers: ['mention', 'emoji', 'character'],
      getTarget: () => ({
        workerId: automation.workerId || undefined,
        workspaceId: automation.workspaceId || undefined,
        provider: automationsStore.find(automation.automationId)?.automation.agentProvider ?? AgentProvider.UNSPECIFIED,
      }),
      placement: 'below',
    }),
  })

  return (
    <Dialog title="Run Now with Text" class={styles.smallDialog} busy={sending()} onClose={() => guard.leave(props.onClose)} data-testid="run-with-text-dialog">
      <section onKeyDown={event => onSaveKey(event, () => void send())}>
        <label class={textLabel} for={ids.text}>{`Text for the agent of “${automation.name}”`}</label>
        <textarea
          ref={setTextEl}
          id={ids.text}
          class={styles.runText}
          value={text()}
          readOnly={sending()}
          autofocus
          aria-describedby={ids.hint}
          aria-invalid={tooLong() !== undefined}
          onInput={event => setText(event.currentTarget.value)}
        />
        <textCompletion.Popover />
        <p id={ids.hint} class={styles.runTextHint} aria-live="polite">
          {runs().byHand
            ? 'A run that you started still works. Its agent gets this text as your message, and no time limit stops this run any more.'
            : 'The agent gets this text as data, beside the instruction.'}
        </p>
        <Show when={tooLong() ?? failure()}>
          {reason => <div class={`${errorText} ${styles.runTextFault}`} role="alert">{reason()}</div>}
        </Show>
        <DiscardDialog guard={guard} what="Text" />
      </section>
      <footer class={actionsFooter}>
        <button type="button" class="outline" disabled={sending()} onClick={() => guard.leave(props.onClose)}>Cancel</button>
        <Tooltip text={refusal()}>
          <button type="button" disabled={sending() || refusal() !== undefined} onClick={() => void send()} data-testid="run-with-text-send">
            <Show when={sending()}><Spinner size="xs" /></Show>
            {runs().byHand ? 'Send' : 'Run Now'}
          </button>
        </Tooltip>
      </footer>
    </Dialog>
  )
}
