import type { Component } from 'solid-js'
import type { AttentionQueueActions, AutomationAttentionItem } from './attentionQueue'
import type { AttentionRow } from './attentionRow'
import type { AutomationSubject } from './automationAttention'
import { createMemo, For, Match, Show, Switch } from 'solid-js'
import { deleteAutomation, dismissEntry, pauseAutomation, restoreAutomation, resumeAutomation, retryEvent, stopRun } from '~/components/automation/automationActions'
import { automationShell, editAutomation, openAutomationDialog, refOf } from '~/components/automation/automationShell'
import { eventStartText, isPaused, permissionWords } from '~/components/automation/automationState'
import { ClippedText } from '~/components/common/ClippedText'
import { showWarnToast } from '~/components/common/Toast'
import { AutomationNews, AutomationPauseReason } from '~/generated/proto/leapmux/v1/automation_pb'
import { showHiddenCharacters, showHiddenInCode, trimBlanks } from '~/lib/hiddenCharacters'
import { pluralize } from '~/lib/plural'
import { utf8ByteLength } from '~/lib/validate'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { AttentionButton } from './AttentionButton'
import { AttentionSnooze } from './AttentionSnooze'
import { AttentionText } from './AttentionText'
import * as css from './needsAttentionSection.css'

type SubjectKind = AutomationSubject['kind']
type SubjectOf<K extends SubjectKind> = Extract<AutomationSubject, { kind: K }>

/** The subject of an entry when it has one of these kinds, for a part that only they have. */
function subjectOf<K extends SubjectKind>({ subject }: AutomationAttentionItem, kind: K): SubjectOf<K> | undefined {
  return subject.kind === kind
    ? subject as SubjectOf<K>
    : undefined
}

/** Open what an entry is about: the tab of its run, the dialog with the whole text, or the workspace of the Automation. */
export function openAutomationEntry(item: AutomationAttentionItem, review: () => void): void {
  const { automation } = item.known
  const { subject } = item
  switch (subject.kind) {
    case 'waits':
    case 'blocks':
    case 'ended':
      void openRunOf(item, subject)
      return
    case 'news':
      review()
      return
    default:
      if (automation.pauseReason === AutomationPauseReason.WORKSPACE_DELETED)
        editAutomation(refOf(item.known))
      else
        automationShell()?.openWorkspace(automation.workspaceId)
  }
}

/** Show the tab of a run. A run that failed needs no more attention then, and the older ones stay. */
async function openRunOf(item: AutomationAttentionItem, subject: SubjectOf<'blocks' | 'ended' | 'waits'>): Promise<void> {
  if (subject.kind === 'ended' && !subject.hasTab)
    return
  automationShell()?.openRun(subject.alert.terminalId ? [subject.alert.terminalId] : subject.alert.agentIds, item.known.automation.workspaceId)
  if (subject.kind === 'ended')
    await dismissEntry(item.known, item.entry)
}

/** What an Automation of an agent does, on as few lines as possible, and the way to its complete content. */
const NewsContent: Component<{ item: AutomationAttentionItem, row: AttentionRow, onReview: (button: HTMLButtonElement) => void }> = (props) => {
  const automation = () => props.item.known.automation
  const permissions = () => automation().terminal
    ? { text: 'Terminal command', isWarning: true }
    : permissionWords(automation())
  const isDeleted = () => automation().news === AutomationNews.DELETED
  const starts = () => automation().events.map(eventStartText).join(', ')
  /** What starts it, or what holds in the place of that. */
  const state = () => {
    if (isDeleted())
      return `It had ${pluralize(automation().runs, 'run')}`
    return isPaused(automation())
      ? 'Paused'
      : starts()
  }
  /** Each command, and what starts a paused Automation, because the line below has its state then. */
  const lines = createMemo(() => {
    const command = (start: string, bytes: number, label = '') => ({ label, text: `${showHiddenInCode(trimBlanks(start))}${bytes > utf8ByteLength(start) ? '…' : ''}`, isCommand: true })
    const { condition, events, terminal } = automation()
    return [
      ...events.flatMap(({ kind }) => kind.case === 'check' ? [command(kind.value.commandStart, kind.value.commandBytes)] : []),
      ...(terminal ? [command(terminal.commandStart, terminal.commandBytes, 'Terminal ')] : []),
      ...(condition ? [command(condition.commandStart, condition.commandBytes, 'Only if ')] : []),
      ...(isPaused(automation()) ? [{ label: '', text: starts(), isCommand: false }] : []),
    ]
  })
  const text = () => lines().map(line => line.label + line.text).join('\n')
  const tidyRight = () => {
    if (!automation().tidiesMemory || isDeleted())
      return ''
    const machine = workerInfoStore.getName(props.item.known.workerId) || props.item.known.workerId
    return `Its agent can change the entries of every level except the workspaces, and read the committed files of your repositories on ${machine}.`
  }
  return (
    <>
      <Show when={tidyRight()}>
        {right => (
          <AttentionText text={right()} tooltip={right()} onFits={() => {}}>
            {right()}
          </AttentionText>
        )}
      </Show>
      <Show when={lines().length > 0}>
        <AttentionText code text={text()} tooltip={text()} onFits={() => {}}>
          <For each={lines()}>
            {(line, i) => (
              <>
                {i() > 0 && '\n'}
                <span class={css.commandLabel}>{line.label}</span>
                <span class={line.isCommand ? undefined : css.approvalNote}>{line.text}</span>
              </>
            )}
          </For>
        </AttentionText>
      </Show>
      <div class={css.newsLine}>
        <ClippedText text={state()} class={css.newsStart} />
        <span class={css.newsPermissions} data-testid="needs-attention-permissions">
          {' · '}
          <span classList={{ [css.warningWord]: permissions().isWarning }}>{permissions().text}</span>
        </span>
        <button
          type="button"
          class={css.reviewLink}
          aria-label={`Review: ${props.item.title}`}
          aria-haspopup="dialog"
          aria-disabled={props.row.settling() || undefined}
          disabled={props.row.pressed() !== undefined}
          data-testid="needs-attention-review"
          onClick={event => props.onReview(event.currentTarget)}
        >
          Review…
        </button>
      </div>
      <Show when={automation().earlierVersions > (isDeleted() ? 1 : 0)}>
        <div class={css.below}>{pluralize(automation().earlierVersions, 'earlier version')}</div>
      </Show>
    </>
  )
}

/** What an entry of an Automation shows below its title, with its buttons. */
export const AutomationAttentionActions: Component<{
  item: AutomationAttentionItem
  row: AttentionRow
  actions: AttentionQueueActions
}> = (props) => {
  const known = () => props.item.known
  const automation = () => known().automation
  const ref = () => refOf(known())

  const review = (button: HTMLButtonElement) => {
    const { actions, item, row } = props
    row.review(button, () => actions.review(item))
  }
  /** One button of the entry. Without a look, it is the main one, which stands last. */
  const Action: Component<{ id: string, label: string, look?: 'danger' | 'outline', refusal?: string | undefined, opensDialog?: boolean, action: () => Promise<unknown> }> = action => (
    <AttentionButton
      id={action.id}
      row={props.row}
      label={action.label}
      {...(action.look && { look: action.look })}
      refusal={action.refusal}
      opensDialog={action.opensDialog ?? false}
      onPress={button => void props.row.run(button, action.id, action.action)}
    />
  )
  const edit = () => Promise.resolve(editAutomation(ref()))
  const Edit: Component<{ look?: 'outline' }> = button => <Action id="edit" label="Edit…" {...(button.look && { look: button.look })} opensDialog action={edit} />
  const Delete = () => <Action id="delete" label="Delete" look="danger" opensDialog action={() => deleteAutomation(ref())} />
  /** Give back the single version before a plain deletion. */
  const restore = async () => {
    const result = await restoreAutomation(known(), 1)
    if (result.kind === 'refused')
      showWarnToast(`LeapMux could not restore “${props.item.title}”. ${result.reason}`)
  }
  const Retry: Component<{ label: string, eventId: string }> = retry => <Action id="retry" label={retry.label} action={() => retryEvent(ref(), retry.eventId)} />

  /** Why a run failed. The title of the entry says it for a time limit. */
  const runFailure = () => {
    const ended = subjectOf(props.item, 'ended')
    return ended && !ended.isTimeLimit
      ? showHiddenCharacters(trimBlanks(ended.alert.text))
      : ''
  }
  /** The last lines of a command that could not look. */
  const commandFailure = () => showHiddenInCode(trimBlanks(subjectOf(props.item, 'condition')?.condition.failure ?? subjectOf(props.item, 'check')?.event.failure ?? ''))

  return (
    <div class={css.request}>
      <Show when={runFailure()}>
        {text => <AttentionText text={text()} tooltip={text()} onFits={() => {}}>{text()}</AttentionText>}
      </Show>
      <Show when={subjectOf(props.item, 'ended')?.others}>
        {others => <div class={css.below}>{pluralize(others(), 'more run')}</div>}
      </Show>
      <Show when={subjectOf(props.item, 'blocks')}>
        <div class={css.sentence}>You continued this run, so it holds back other runs.</div>
      </Show>
      <Show when={commandFailure()}>
        {text => <AttentionText code text={text()} tooltip={text()} onFits={() => {}}>{text()}</AttentionText>}
      </Show>
      <Show when={subjectOf(props.item, 'news')}>
        <NewsContent item={props.item} row={props.row} onReview={review} />
      </Show>

      <div class={css.actions} data-testid="needs-attention-actions">
        <Show when={props.item.canSnooze}>
          <AttentionSnooze row={props.row} onSnooze={until => props.actions.snooze(props.item, until)} />
        </Show>
        <div class={css.answers}>
          <Switch>
            <Match when={subjectOf(props.item, 'waits')}>
              {waits => <Action id="open" label="Open" action={() => openRunOf(props.item, waits())} />}
            </Match>
            <Match when={subjectOf(props.item, 'ended')}>
              {ended => (
                <>
                  <Action id="runs" label="Show Runs" look="outline" opensDialog action={() => Promise.resolve(openAutomationDialog({ kind: 'runs', automation: ref() }))} />
                  <Action id="open" label="Open" refusal={ended().hasTab ? undefined : 'This run has no tab.'} action={() => openRunOf(props.item, ended())} />
                </>
              )}
            </Match>
            <Match when={subjectOf(props.item, 'blocks')}>
              {blocks => (
                <>
                  <Action id="stop" label="Stop" look="danger" action={() => stopRun(known().workerId, blocks().alert.runId)} />
                  <Action id="open" label="Open" action={() => openRunOf(props.item, blocks())} />
                </>
              )}
            </Match>
            <Match when={subjectOf(props.item, 'condition')}>
              <Edit look="outline" />
              <Retry label="Try Again" eventId="" />
            </Match>
            <Match when={subjectOf(props.item, 'check')}>
              {check => (
                <>
                  <Edit look="outline" />
                  <Retry label="Try Again" eventId={check().event.eventId} />
                </>
              )}
            </Match>
            <Match when={subjectOf(props.item, 'problem')}>
              {problem => <Retry label="Resume" eventId={problem().event.eventId} />}
            </Match>
            <Match when={subjectOf(props.item, 'paused')}>
              {paused => (
                <Show when={paused().reason !== AutomationPauseReason.ROLE_DELETED} fallback={<Edit />}>
                  <Show when={paused().reason === AutomationPauseReason.WORKSPACE_DELETED}><Delete /></Show>
                  <Action id="resume" label="Resume" action={() => resumeAutomation(ref())} />
                </Show>
              )}
            </Match>
            <Match when={subjectOf(props.item, 'news')?.news === AutomationNews.DELETED}>
              <Show
                when={automation().earlierVersions > 1}
                fallback={<Action id="restore" label="Restore" look="outline" action={restore} />}
              >
                <AttentionButton
                  id="restore"
                  row={props.row}
                  label="Restore"
                  look="outline"
                  opensDialog
                  onPress={review}
                />
              </Show>
            </Match>
            <Match when={subjectOf(props.item, 'news')}>
              <Delete />
              <Show
                when={isPaused(automation())}
                fallback={<Action id="pause" label="Pause" look="outline" action={() => pauseAutomation(ref())} />}
              >
                <Action id="resume" label="Resume" look="outline" action={() => resumeAutomation(ref())} />
              </Show>
            </Match>
          </Switch>
        </div>
      </div>
    </div>
  )
}
