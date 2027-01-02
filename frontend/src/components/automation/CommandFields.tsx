import type { LucideIcon } from 'lucide-solid'
import type { Component, JSX } from 'solid-js'
import type { CommandDraft } from './automationForm'
import type { AutomationCommandOutcome } from '~/generated/proto/leapmux/v1/automation_pb'
import type { useAvailableShells } from '~/hooks/useAvailableShells'
import CircleCheck from 'lucide-solid/icons/circle-check'
import CircleMinus from 'lucide-solid/icons/circle-minus'
import CircleStop from 'lucide-solid/icons/circle-stop'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import { createEffect, createSignal, createUniqueId, Match, on, onCleanup, Show, Switch } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { NoticeBox } from '~/components/common/NoticeBox'
import { Spinner } from '~/components/common/Spinner'
import { textLabel } from '~/components/common/textParts.css'
import { Tooltip } from '~/components/common/Tooltip'
import { ShellSelector } from '~/components/shell/ShellSelector'
import { TerminalCommandInput } from '~/components/shell/TerminalCommandInput'
import { AutomationAnswer } from '~/generated/proto/leapmux/v1/automation_pb'
import { durationText } from '~/lib/durationText'
import { formatErrorMessage } from '~/lib/errors'
import { isShellCommandIncomplete, shellDialect } from '~/lib/shellCommand'
import { errorText } from '~/styles/shared.css'
import * as styles from './automation.css'
import { shellNote } from './automationForm'

export type CommandKind = 'check' | 'condition'
export type AvailableShells = ReturnType<typeof useAvailableShells>

const MAX_HEIGHT_PX = 320

/** What the user reads about a test, in words. The exit code 0 has the opposite meaning in a check and in a condition. */
export interface OutcomeWords {
  icon: LucideIcon
  look: 'good' | 'attention' | 'failed' | 'neutral'
  /** The answer of a condition. A check says it in `detail`. */
  answer?: string
  detail: string
  /** The line above the output. */
  outputLabel?: string
  /** Undefined when nobody needs it. */
  output?: string
}

/** The time that a command took: "0.4 seconds", and "12 seconds". */
function secondsText(ms: number): string {
  const seconds = ms / 1000
  return seconds < 10
    ? `${seconds.toFixed(1)} seconds`
    : durationText(Math.round(seconds) * 1000)
}

/** An exit code explains only a program that did not run. Every other failure has a sentence of the Worker. */
const explainsFailure = (code: number) => code < 0 || code >= 126

export function outcomeWords(kind: CommandKind, { answer, exitCode, failure, output, durationMs }: AutomationCommandOutcome): OutcomeWords {
  const ended = exitCode === undefined ? '' : `Exit code ${exitCode} after ${secondsText(durationMs)}`
  if (kind === 'condition') {
    switch (answer) {
      case AutomationAnswer.RUN:
        return { icon: CircleCheck, look: 'good', answer: 'A run would start.', detail: ended }
      case AutomationAnswer.NO_RUN:
        return { icon: CircleMinus, look: 'neutral', answer: 'No run would start.', detail: ended }
      default:
        return { icon: TriangleExclamationPoint, look: 'attention', answer: 'The condition failed, so no run would start.', detail: ended || failure, output }
    }
  }
  switch (answer) {
    case AutomationAnswer.RUN:
      return { icon: TriangleExclamationPoint, look: 'attention', detail: `${ended}. The check found a problem. A run would start.`, outputLabel: 'Check output', output }
    case AutomationAnswer.NO_RUN:
      return { icon: CircleCheck, look: 'good', detail: `${ended}. The check found no problem. No run would start.`, outputLabel: 'The output:', output }
    default: {
      const reason = exitCode !== undefined && explainsFailure(exitCode) ? `${ended}.` : failure
      return { icon: CircleStop, look: 'failed', detail: `${reason} The check itself failed.`.trimStart(), outputLabel: 'The output:', output }
    }
  }
}

type Test
  = | { kind: 'running', seconds: number }
    | { kind: 'done', words: OutcomeWords }
    | { kind: 'refused', reason: string }

export interface CommandFieldsProps {
  kind: CommandKind
  label: string
  placeholder: string
  value: CommandDraft
  onChange: (patch: Partial<CommandDraft>) => void
  /** The shells of the machine. The host loads them once for all of its commands. */
  shells: AvailableShells
  /** The sentences below the command. */
  notes: JSX.Element
  /** A field at the right of the shell. */
  beside?: JSX.Element
  /** What stands between the shell and the test. */
  below?: JSX.Element
  commandFault: string | undefined
  shellFault: string | undefined
  /** The machine and the folder of the test. Another one makes the last result out of date. */
  place: string
  onTest: (signal: AbortSignal) => Promise<AutomationCommandOutcome>
}

/** A command, its shell, and the button that tries it: for a check, and for the condition of an Automation. */
export const CommandFields: Component<CommandFieldsProps> = (props) => {
  const ids = { command: createUniqueId(), shell: createUniqueId() }
  const [test, setTest] = createSignal<Test>()
  const shell = () => props.value.shell || props.shells.defaultShell()
  const isBlank = () => props.value.command.trim() === ''
  const testLabel = () => props.kind === 'check' ? 'Test Check' : 'Test Condition'

  let running: AbortController | undefined
  let timer: ReturnType<typeof setInterval> | undefined
  const stop = () => {
    running?.abort()
    running = undefined
    clearInterval(timer)
  }
  onCleanup(stop)
  createEffect(on([() => props.value.command, () => props.value.shell, () => props.place], () => {
    stop()
    setTest(undefined)
  }, { defer: true }))

  const run = async () => {
    stop()
    const current = new AbortController()
    running = current
    setTest({ kind: 'running', seconds: 0 })
    timer = setInterval(() => setTest(now => now?.kind === 'running' ? { ...now, seconds: now.seconds + 1 } : now), 1000)
    let result: Test
    try {
      result = { kind: 'done', words: outcomeWords(props.kind, await props.onTest(current.signal)) }
    }
    catch (error) {
      result = { kind: 'refused', reason: formatErrorMessage(error, 'Try again.') }
    }
    if (running !== current)
      return
    stop()
    setTest(result)
  }

  const words = () => {
    const now = test()
    return now?.kind === 'done' ? now.words : undefined
  }

  return (
    <>
      <div>
        <div class={textLabel} aria-hidden="true">{props.label}</div>
        <TerminalCommandInput
          label={props.label}
          placeholder={props.placeholder}
          testId={`automation-${props.kind}-command`}
          maxHeight={MAX_HEIGHT_PX}
          value={props.value.command}
          shell={shell()}
          onInput={command => props.onChange({ command })}
          ariaInvalid={props.commandFault !== undefined}
          ariaDescribedBy={props.commandFault === undefined ? undefined : ids.command}
        />
        <Show when={props.commandFault}>
          {text => <div id={ids.command} role="alert" class={errorText}>{text()}</div>}
        </Show>
      </div>
      <Show when={isShellCommandIncomplete(props.value.command, shell())}>
        <NoticeBox warning>The command has an open quote. Check it before you save.</NoticeBox>
      </Show>
      {props.notes}
      <div class={styles.shellRow}>
        <ShellSelector
          state={{
            ...props.shells,
            // The Worker refuses cmd.exe, because it reads no profile.
            shells: () => props.shells.shells().filter(path => shellDialect(path) !== 'cmd'),
            shell,
            // The default stays the one of the machine, also when the machine gets another one.
            setShell: path => props.onChange({ shell: path === null || path === props.shells.defaultShell() ? '' : path }),
          }}
          ariaInvalid={props.shellFault !== undefined}
          ariaDescribedBy={props.shellFault === undefined ? undefined : ids.shell}
        />
        {props.beside}
      </div>
      <Show when={props.shellFault}>
        {text => <div id={ids.shell} role="alert" class={errorText}>{text()}</div>}
      </Show>
      <Show when={shellNote(props.kind, shell())}>
        {text => <p class={styles.note}>{text()}</p>}
      </Show>
      {props.below}
      <div class={styles.test}>
        <Tooltip text={isBlank() ? 'Write a command first.' : undefined}>
          <button type="button" class="outline small" disabled={isBlank() || test()?.kind === 'running'} onClick={() => void run()}>{testLabel()}</button>
        </Tooltip>
        <div class={styles.outcome} role="status">
          <Switch>
            <Match when={(() => {
              const now = test()
              return now?.kind === 'running' ? now : undefined
            })()}
            >
              {now => (
                <>
                  <span class={styles.outcomeIcon}><Spinner /></span>
                  <span class={styles.outcomeText}>{now().seconds === 0 ? 'Running…' : `Running for ${durationText(now().seconds * 1000)}…`}</span>
                </>
              )}
            </Match>
            <Match when={(() => {
              const now = test()
              return now?.kind === 'refused' ? now : undefined
            })()}
            >
              {now => <span class={errorText}>{`LeapMux could not test the ${props.kind}. ${now().reason}`}</span>}
            </Match>
            <Match when={words()}>
              {now => (
                <>
                  <span class={`${styles.outcomeIcon} ${styles[now().look]}`}><Icon icon={now().icon} size="sm" /></span>
                  <span class={styles.outcomeText}>
                    <Show when={now().answer}><strong class={styles.outcomeAnswer}>{now().answer}</strong></Show>
                    <span class={styles.outcomeDetail}>{now().detail}</span>
                  </span>
                </>
              )}
            </Match>
          </Switch>
        </div>
      </div>
      <Show when={words()?.output !== undefined && words()}>
        {now => (
          <Show when={now().output} fallback={<Show when={props.kind === 'check'}><p class={styles.note}>The command printed nothing.</p></Show>}>
            <div>
              <Show when={now().outputLabel}><p class={styles.note}>{now().outputLabel}</p></Show>
              <pre class={styles.output} data-testid="automation-test-output">{now().output}</pre>
            </div>
          </Show>
        )}
      </Show>
    </>
  )
}
