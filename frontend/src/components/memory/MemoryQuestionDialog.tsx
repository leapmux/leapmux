import type { Component } from 'solid-js'
import type { MemoryNames } from './memoryNames'
import type { MemoryQuestion } from './memoryQuestions'
import type { QuestionTarget } from './memoryShell'
import type { ReviewButton } from '~/components/common/ReviewDialog'
import type {
  MemoryEntryDraft,
  MemoryLevel,
  MemoryRemoteChange,
  MemoryRequestView,
} from '~/generated/proto/leapmux/v1/memory_pb'
import type { MemoryStore, QuestionAnswer } from '~/stores/memory.store'
import { createEffect, createMemo, createSignal, createUniqueId, Index, on, onCleanup, Show } from 'solid-js'
import { AgentProviderIcon } from '~/components/common/AgentProviderIcon'
import { NoticeBox } from '~/components/common/NoticeBox'
import { ReviewDialog } from '~/components/common/ReviewDialog'
import { sourcePart } from '~/components/common/sourceLine.css'
import { readOnlyText, textLabel } from '~/components/common/textParts.css'
import { MemoryRequestState } from '~/generated/proto/leapmux/v1/memory_pb'
import { showHiddenCharacters, showHiddenInCode } from '~/lib/hiddenCharacters'
import { tildifyForWorker } from '~/lib/workerPaths'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { keyOfLevel, levelKey } from './levelKeys'
import * as styles from './memory.css'
import { createMemoryNames, machineName } from './memoryNames'
import {
  answerQuestion,
  createMemoryQuestions,
  fileText,
} from './memoryQuestions'
import { memoryShell } from './memoryShell'

/** One text of the question, such as "The entry, in acme/payments-api". */
interface TextBox {
  label: string
  title: string
  text: string
}

/** What each answer does with the memory of a clone whose remote changed. An agent can set a remote with hidden characters. */
const RemoteChange: Component<{ remote: MemoryRemoteChange, names: MemoryNames }> = props => (
  <>
    <dl class={styles.facts}>
      <dt>Before</dt>
      <dd>{showHiddenCharacters(props.names.repositoryLabel(props.remote.previousKey))}</dd>
      <dt>Now</dt>
      <dd>{showHiddenCharacters(props.names.repositoryLabel(props.remote.presentKey))}</dd>
    </dl>
    <NoticeBox>
      {`Keep: both count as one repository, so agents in either of them read the entries of both. Start Empty: the entries stay with ${showHiddenCharacters(props.names.nameOf(levelKey('repository', props.remote.previousKey)))}, and agents in this clone do not read them.`}
    </NoticeBox>
  </>
)

function dialogTitle({ subject, title }: MemoryQuestion): string {
  switch (subject.kind) {
    case 'remoteChange':
      return `The Remote of ${title} Changed`
    case 'fileMatch':
      return 'Delete an Entry That a File Holds Now'
  }
}

const OVER = 'This question does not wait any more.'

/** Why a question is over. `ended` is what a machine knows about it, and it is undefined while none has said it. */
function overText(ended: MemoryRequestView | undefined): string {
  if (!ended)
    return `${OVER} Somebody answered it, or no machine is online.`
  return ended.request?.state === MemoryRequestState.WITHDRAWN
    ? ended.refusal
    : `${OVER} Somebody answered it.`
}

/** The texts of a question, and its answers. */
const QuestionForm: Component<{
  question: MemoryQuestion
  names: MemoryNames
  busy: 'deny' | 'allow' | undefined
  /** Why nobody can answer the question any more, or `undefined` while it waits. */
  over: string | undefined
  onAnswer: (id: 'deny' | 'allow', answer: Pick<QuestionAnswer, 'allow'>) => void
  onClose: () => void
}> = (props) => {
  const question = () => props.question
  const remoteSubject = () => {
    const subj = question().subject
    return subj.kind === 'remoteChange' ? subj.remote : undefined
  }
  const inLevel = (level: MemoryLevel | undefined) => {
    const key = keyOfLevel(level)
    return key
      ? `, in ${showHiddenCharacters(props.names.nameOf(key))}`
      : ''
  }

  const boxes = createMemo((): TextBox[] => {
    const { subject, view } = question()
    if (subject.kind !== 'fileMatch')
      return []
    const box = (label: string, entry: Pick<MemoryEntryDraft, 'title' | 'text'> | undefined): TextBox[] => entry
      ? [{ label, title: entry.title, text: entry.text }]
      : []
    const present = view.present?.entry
    return [
      ...box(`The entry${inLevel(present?.level)}`, present),
      ...(subject.passage ? [{ label: fileText(subject.passage), title: '', text: subject.passage.passage }] : []),
    ]
  })

  const agent = () => {
    const actor = question().request.askedBy?.actor
    return actor?.case === 'agent'
      ? actor.value
      : undefined
  }
  const askedIn = () => {
    const asker = agent()
    const workspace = asker && memoryShell()?.workspaceTitle(asker.workspaceId)
    return showHiddenCharacters([asker?.title, workspace && `in ${workspace}`].filter(Boolean).join(', '))
  }

  const refusal = () => props.over ? undefined : question().refusal
  const subject = () => JSON.stringify([question().view.present?.changeId ?? '', boxes()])

  const buttons = createMemo((): ReviewButton[] => [
    {
      id: 'deny',
      label: question().words.deny,
      look: 'outline',
      onPress: () => props.onAnswer('deny', { allow: false }),
    },
    {
      id: 'allow',
      label: question().words.allow,
      refusal: refusal(),
      onPress: () => props.onAnswer('allow', { allow: true }),
    },
  ])

  return (
    <ReviewDialog
      title={dialogTitle(question())}
      source={(
        <Show
          when={remoteSubject()}
          fallback={(
            <Show when={agent() || askedIn()}>
              <span class={sourcePart}>
                <Show when={agent()}>
                  {asker => <AgentProviderIcon provider={asker().provider} size={14} />}
                </Show>
                {askedIn()}
              </span>
            </Show>
          )}
        >
          {remote => (
            <span class={sourcePart}>
              {showHiddenInCode(`${tildifyForWorker(remote().folder, workerInfoStore.workerInfo(remote().workerId))} on ${machineName(remote().workerId)}`)}
            </span>
          )}
        </Show>
      )}
      askedAt={question().askedAt}
      subject={subject()}
      buttons={buttons()}
      busy={props.busy}
      over={props.over}
      onClose={() => props.onClose()}
      testId="memory-question"
    >
      <Show when={question().subject.kind === 'fileMatch'}>
        <NoticeBox>
          Each agent in the repository reads the file and the entry, so one of them is enough. Keep leaves the entry, and LeapMux does not ask about this passage again.
        </NoticeBox>
      </Show>
      <Show when={remoteSubject()}>
        {remote => <RemoteChange remote={remote()} names={props.names} />}
      </Show>

      <Show when={!props.over && refusal()}>
        {problem => <NoticeBox warning data-testid="memory-question-problem">{problem()}</NoticeBox>}
      </Show>

      <Show when={boxes().length > 0}>
        <div class={boxes().length > 1 ? styles.sideBySide : undefined}>
          <Index each={boxes()}>
            {(box) => {
              const labelId = createUniqueId()
              return (
                <div>
                  <div class={textLabel} id={labelId}>{box().label}</div>
                  <div class={readOnlyText} role="group" aria-labelledby={labelId}>
                    <Show when={box().title}>
                      <div class={styles.cardTitle}>{showHiddenCharacters(box().title)}</div>
                    </Show>
                    {showHiddenCharacters(box().text)}
                  </div>
                </div>
              )
            }}
          </Index>
        </div>
      </Show>
    </ReviewDialog>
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

  const isOver = () => busy() === undefined && question() !== undefined && waiting() === undefined
  /** The question after its end, which says why. The list has only the ones that wait. */
  const [ended, setEnded] = createSignal<MemoryRequestView>()
  createEffect(on(isOver, (over) => {
    setEnded(undefined)
    if (over)
      void store.endedQuestion(props.target.requestId).then(view => !closed && isOver() && setEnded(view))
  }))

  // The question can be over before the dialog has loaded.
  createEffect(() => {
    if (!question() && store.status().kind === 'loaded')
      props.onClose()
  })

  const send = async (id: 'deny' | 'allow', answer: Pick<QuestionAnswer, 'allow'>) => {
    const asked = question()
    if (!asked || busy())
      return
    setBusy(id)
    const result = await answerQuestion(store, asked, answer)
    setBusy(undefined)
    if (result !== 'failed' && !closed)
      props.onClose()
  }

  return (
    <Show when={question()}>
      {asked => (
        <QuestionForm
          question={asked()}
          names={names}
          busy={busy()}
          over={isOver()
            ? overText(ended())
            : undefined}
          onAnswer={(id, answer) => void send(id, answer)}
          onClose={() => props.onClose()}
        />
      )}
    </Show>
  )
}
