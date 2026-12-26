import type { Component } from 'solid-js'
import type { MemoryNames } from './memoryNames'
import type { MemoryQuestion } from './memoryQuestions'
import type { QuestionTarget } from './memoryShell'
import type { MemoryEntryDraft, MemoryLevel, MemoryRemoteChange } from '~/generated/proto/leapmux/v1/memory_pb'
import type { MemoryStore, QuestionAnswer } from '~/stores/memory.store'
import { createEffect, createMemo, createSignal, createUniqueId, For, onCleanup, onMount, Show, untrack } from 'solid-js'
import { RelativeTime } from '~/components/chat/RelativeTime'
import { formatNumber } from '~/components/chat/rendererUtils'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { AgentProviderIcon, agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { BusyLabel } from '~/components/common/BusyLabel'
import { Dialog } from '~/components/common/Dialog'
import { split, splitLabel } from '~/components/common/splitButton.css'
import { Tooltip } from '~/components/common/Tooltip'
import { AttentionMoreChoices } from '~/components/workspace/AttentionMoreChoices'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { utf8ByteLength } from '~/lib/validate'
import { tildifyForWorker } from '~/lib/workerPaths'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { errorText } from '~/styles/shared.css'
import { keyOfLevel, levelKey } from './levelKeys'
import * as styles from './memory.css'
import { createMemoryNames, machineName } from './memoryNames'
import { answerQuestion, createMemoryQuestions, entryBefore, fileText } from './memoryQuestions'
import { memoryShell } from './memoryShell'
import { NoticeBox } from './NoticeBox'
import { workspaceOnlyNames, WorkspaceOnlyText } from './WorkspaceOnlyText'

/** One text of the question, such as "Now, in acme/payments-api". */
interface TextBox {
  label: string
  title: string
  text: string
  /** The text that **Allow** saves, and that the user can write anew. */
  isProposal?: boolean
}

const CHANGE_TITLES = {
  add: 'Wants to Add an Entry',
  edit: 'Wants to Change an Entry',
  move: 'Wants to Move an Entry',
  restore: 'Wants to Restore an Entry',
  delete: 'Wants to Delete an Entry',
}

function dialogTitle({ change, remote, request, title }: MemoryQuestion): string {
  if (change) {
    const agent = request.askedBy?.actor.case === 'agent'
      ? agentProviderLabel(request.askedBy.actor.value.provider)
      : 'Someone'
    return `${agent} ${CHANGE_TITLES[change]}`
  }
  return remote
    ? `The Remote of ${title} Changed`
    : 'Delete an Entry That a File Holds Now'
}

/** What each answer does with the memory of a clone whose remote changed. */
const RemoteChange: Component<{ remote: MemoryRemoteChange, names: MemoryNames }> = props => (
  <>
    <dl class={styles.facts}>
      <dt>Before</dt>
      <dd>{props.names.repositoryLabel(props.remote.previousKey)}</dd>
      <dt>Now</dt>
      <dd>{props.names.repositoryLabel(props.remote.presentKey)}</dd>
    </dl>
    <NoticeBox>
      {`Keep: both count as one repository, so agents in either of them read the entries of both. Start Empty: the entries stay with ${props.names.nameOf(levelKey('repository', props.remote.previousKey))}, and agents in this clone do not read them.`}
    </NoticeBox>
  </>
)

/** The texts of a question, and its answers. */
const QuestionForm: Component<{
  question: MemoryQuestion
  names: MemoryNames
  /** The dialog starts with the text in a field. */
  edit: boolean
  busy: 'deny' | 'allow' | undefined
  /** The question does not wait any more, or nobody can answer it now. */
  over: boolean
  onAnswer: (id: 'deny' | 'allow', answer: Omit<QuestionAnswer, 'requestId' | 'expectedChangeId'>) => void
  onClose: () => void
}> = (props) => {
  const ids = { text: createUniqueId(), size: createUniqueId(), note: createUniqueId() }
  const question = () => props.question
  const proposedText = () => question().view.proposed?.text ?? ''
  /** What the user writes in place of the proposal. It stays when the question changes. */
  const [text, setText] = createSignal(untrack(() => props.edit && question().canEdit
    ? proposedText()
    : undefined))
  const [note, setNote] = createSignal('')
  let field: HTMLTextAreaElement | undefined
  let allowButton: HTMLElement | undefined

  const isEditing = () => text() !== undefined
  const textBytes = () => utf8ByteLength(text() ?? '')
  const noteTooLong = () => utf8ByteLength(note()) > MEMORY_LIMITS.reasonMaxBytes
  const isBusy = () => props.busy !== undefined
  const inLevel = (level: MemoryLevel | undefined) => {
    const key = keyOfLevel(level)
    return key
      ? `, in ${props.names.nameOf(key)}`
      : ''
  }

  const agent = () => {
    const actor = question().request.askedBy?.actor
    return actor?.case === 'agent'
      ? actor.value
      : undefined
  }
  const askedIn = () => {
    const asker = agent()
    const workspace = asker && memoryShell()?.workspaceTitle(asker.workspaceId)
    return [asker?.title, workspace && `in ${workspace}`].filter(Boolean).join(', ')
  }

  const boxes = createMemo((): TextBox[] => {
    const { change, passage, request, view } = question()
    const { proposed } = view
    const box = (label: string, entry: Pick<MemoryEntryDraft, 'title' | 'text'> | undefined, isProposal = false): TextBox[] => entry
      ? [{ label, title: entry.title, text: entry.text, isProposal }]
      : []
    const present = view.present?.entry
    if (passage)
      return [...box(`The entry${inLevel(present?.level)}`, present), { label: fileText(passage), title: '', text: passage.passage }]
    if (!change)
      return []
    const before = entryBefore({ request, view })
    // The level stands at the proposal when it is new, or when the entry moves.
    const moves = keyOfLevel(before?.level) !== keyOfLevel(proposed?.level)
    return [
      ...box(`${view.outdated ? 'When it asked' : 'Now'}${inLevel(before?.level)}`, before),
      ...box(`Proposed${moves ? inLevel(proposed?.level) : ''}`, proposed, true),
      ...(!view.outdated
        ? []
        : view.present?.deleted === false
          ? box(`Now${inLevel(present?.level)}`, present)
          : [{ label: 'Now', title: '', text: 'Deleted' }]),
    ]
  })
  /** A title stands in a box only when it tells the user something: when it changes, or when the box has no other one beside it. */
  const showTitles = () => boxes().length === 1 || new Set(boxes().map(({ title }) => title).filter(Boolean)).size > 1

  const refusal = () => {
    if (props.over)
      return undefined
    if (!isEditing())
      return question().refusal
    return text()!.trim() === '' || textBytes() > MEMORY_LIMITS.entryTextMaxBytes
      ? `The text needs 1 to ${formatNumber(MEMORY_LIMITS.entryTextMaxBytes)} bytes.`
      : undefined
  }
  const allow = (level?: QuestionAnswer['level']) => props.onAnswer('allow', {
    allow: true,
    ...(isEditing() && { text: text()! }),
    ...(level && { level }),
  })
  const startEdit = () => {
    setText(proposedText())
    field?.focus()
  }
  onMount(() => field?.focus())

  return (
    <>
      <div class={styles.dialogBody}>
        <div class={styles.source}>
          <Show
            when={question().remote}
            fallback={(
              <span class={styles.sourcePart}>
                <Show when={agent()}>
                  {asker => <AgentProviderIcon provider={asker().provider} size={14} />}
                </Show>
                {askedIn()}
              </span>
            )}
          >
            {clone => <span class={styles.sourcePart}>{`${tildifyForWorker(clone().folder, workerInfoStore.workerInfo(clone().workerId))} on ${machineName(clone().workerId)}`}</span>}
          </Show>
          <Show when={question().askedAt > 0}>
            <RelativeTime class={styles.age} timestamp={question().askedAt} />
          </Show>
        </div>

        <Show when={question().request.reason}>
          {reason => (
            <NoticeBox data-testid="memory-question-reason">
              <strong>Why it asks:</strong>
              {' '}
              {reason()}
            </NoticeBox>
          )}
        </Show>
        <Show when={question().passage}>
          <NoticeBox>
            Each agent in the repository reads the file and the entry, so one of them is enough. Keep leaves the entry, and LeapMux does not ask about this passage again.
          </NoticeBox>
        </Show>
        <Show when={question().remote}>
          {remote => <RemoteChange remote={remote()} names={props.names} />}
        </Show>

        <Show when={boxes().length > 0}>
          <div class={boxes().length > 1 ? styles.sideBySide : undefined}>
            <For each={boxes()}>
              {(box, i) => {
                const labelId = createUniqueId()
                return (
                  <div class={i() === 2 ? styles.wholeRow : undefined}>
                    <Show
                      when={isEditing() && box.isProposal}
                      fallback={(
                        <>
                          <div class={styles.label} id={labelId}>{box.label}</div>
                          <div class={styles.otherText} role="group" aria-labelledby={labelId}>
                            <Show when={showTitles() && box.title}>
                              <div class={styles.cardTitle}>{box.title}</div>
                            </Show>
                            {box.text}
                          </div>
                        </>
                      )}
                    >
                      <label class={styles.label} for={ids.text}>{box.label}</label>
                      <textarea
                        ref={field}
                        id={ids.text}
                        class={styles.textField}
                        value={text()}
                        readOnly={isBusy() || props.over}
                        aria-invalid={textBytes() > MEMORY_LIMITS.entryTextMaxBytes}
                        aria-describedby={ids.size}
                        onInput={e => setText(e.currentTarget.value)}
                      />
                      <div id={ids.size} class={textBytes() > MEMORY_LIMITS.entryTextMaxBytes ? errorText : styles.muted}>
                        {`${formatNumber(textBytes())} of ${formatNumber(MEMORY_LIMITS.entryTextMaxBytes)} bytes`}
                      </div>
                    </Show>
                  </div>
                )
              }}
            </For>
          </div>
        </Show>

        <Show when={question().change}>
          <div>
            <label class={styles.label} for={ids.note}>Reason for a denial (the agent reads it)</label>
            <input
              id={ids.note}
              type="text"
              class={styles.field}
              value={note()}
              readOnly={isBusy() || props.over}
              aria-invalid={noteTooLong()}
              onInput={e => setNote(e.currentTarget.value)}
            />
            <Show when={noteTooLong()}>
              <div role="alert" class={errorText}>{`The reason is longer than ${MEMORY_LIMITS.reasonMaxBytes} bytes.`}</div>
            </Show>
          </div>
        </Show>
        <Show when={props.over}>
          <NoticeBox warning>This question does not wait any more. Another device answered it, or no machine is online.</NoticeBox>
        </Show>
      </div>

      <footer class={actionsFooter}>
        <Show
          when={!props.over}
          fallback={<button type="button" onClick={() => props.onClose()}>Close</button>}
        >
          <Show when={question().canEdit && !isEditing()}>
            <button type="button" class={`outline ${styles.footerStart}`} disabled={isBusy()} onClick={startEdit}>Edit Before Allowing…</button>
          </Show>
          <button
            type="button"
            class="outline"
            data-variant={question().change ? 'danger' : undefined}
            aria-label={props.busy === 'deny' ? question().words.deny : undefined}
            disabled={isBusy() || noteTooLong()}
            onClick={() => props.onAnswer('deny', { allow: false, ...(note().trim() && { note: note().trim() }) })}
          >
            <BusyLabel busy={props.busy === 'deny'}>{question().words.deny}</BusyLabel>
          </button>
          <div ref={(element) => { allowButton = element }} class={split} role="group" aria-label={question().words.allow}>
            <Tooltip text={refusal()}>
              <button
                type="button"
                class={question().workspaceOnly ? splitLabel : undefined}
                aria-label={props.busy === 'allow' ? question().words.allow : undefined}
                disabled={isBusy() || refusal() !== undefined}
                onClick={() => allow()}
              >
                <BusyLabel busy={props.busy === 'allow'}>{question().words.allow}</BusyLabel>
              </button>
            </Tooltip>
            <Show when={question().workspaceOnly}>
              {only => (
                <AttentionMoreChoices
                  label="More Ways to Allow"
                  refusal={refusal()}
                  disabled={isBusy()}
                  testId="memory-question-allow"
                  anchor={() => allowButton}
                  align="end"
                >
                  <button type="button" role="menuitem" {...workspaceOnlyNames(only())} onClick={() => allow(only().level)}>
                    <WorkspaceOnlyText only={only()} />
                  </button>
                </AttentionMoreChoices>
              )}
            </Show>
          </div>
        </Show>
      </footer>
    </>
  )
}

/** A question about the memory with everything that the user needs for the answer. */
export const MemoryQuestionDialog: Component<{ store: MemoryStore, target: QuestionTarget, onClose: () => void }> = (props) => {
  // oxlint-disable-next-line solid/reactivity -- The host shows one dialog for one store.
  const { store } = props
  const names = createMemoryNames(store)
  const questions = createMemoryQuestions(store, names)
  const waiting = createMemo(() => questions().find(({ view }) => view.requestId === props.target.requestId))
  /** The last known form of the question, which stays on the screen when another device answers it. */
  const question = createMemo<MemoryQuestion | undefined>(last => waiting() ?? last)
  const [busy, setBusy] = createSignal<'deny' | 'allow'>()
  let closed = false
  onCleanup(() => {
    closed = true
  })

  // The question can be over before the dialog has loaded.
  createEffect(() => {
    if (!question() && store.status().kind === 'loaded')
      props.onClose()
  })

  const send = async (id: 'deny' | 'allow', answer: Omit<QuestionAnswer, 'requestId' | 'expectedChangeId'>) => {
    const asked = question()
    if (!asked || busy())
      return
    setBusy(id)
    const over = await answerQuestion(store, asked, answer)
    setBusy(undefined)
    // The dialog of another question can be open now.
    if (over && !closed)
      props.onClose()
  }

  return (
    <Show when={question()}>
      {asked => (
        <Dialog title={dialogTitle(asked())} class={styles.dialog} busy={busy() !== undefined} onClose={() => props.onClose()} data-testid="memory-question">
          <QuestionForm
            question={asked()}
            names={names}
            edit={props.target.edit === true}
            busy={busy()}
            over={busy() === undefined && waiting() === undefined}
            onAnswer={(id, answer) => void send(id, answer)}
            onClose={() => props.onClose()}
          />
        </Dialog>
      )}
    </Show>
  )
}
