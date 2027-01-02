import type { Component } from 'solid-js'
import type { CommandDraft } from './automationForm'
import type { AvailableShells } from './CommandFields'
import type { AutomationCommandOutcome } from '~/generated/proto/leapmux/v1/automation_pb'
import { createSignal, createUniqueId } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Dialog } from '~/components/common/Dialog'
import { DiscardDialog } from '~/components/common/DiscardDialog'
import { createDiscardGuard } from '~/components/common/discardGuard'
import { LabeledField } from '~/components/common/LabeledField'
import { PillGroup } from '~/components/common/PillGroup'
import { SelectMenu } from '~/components/common/SelectMenu'
import { textLabel } from '~/components/common/textParts.css'
import { Tooltip } from '~/components/common/Tooltip'
import { AUTOMATION } from '~/generated/contracts/automations'
import { durationText } from '~/lib/durationText'
import { utf8ByteLength } from '~/lib/validate'
import * as styles from './automation.css'
import { CommandFields } from './CommandFields'
import { choicesWith } from './durationChoices'
import { firstFault } from './faultFocus'
import { onSaveKey } from './saveKey'

const LIMITS_MS = [AUTOMATION.run.minMs, 900_000, 1_800_000, 3_600_000, 7_200_000, 14_400_000, 28_800_000, 43_200_000, AUTOMATION.run.maxMs]

export interface RunOptions {
  condition: CommandDraft
  runLimitMs: number
  notifyWhenDone: boolean
}

export interface AutomationOptionsDialogProps {
  options: RunOptions
  shells: AvailableShells
  faultAt: (field: string) => string | undefined
  place: string
  onTest: (condition: CommandDraft, signal: AbortSignal) => Promise<AutomationCommandOutcome>
  onDone: (options: RunOptions) => void
  onClose: () => void
}

export const RunOptionFields: Component<Omit<AutomationOptionsDialogProps, 'onDone' | 'onClose'> & {
  onChange: (patch: Partial<RunOptions>) => void
}> = (props) => {
  const limitFaultId = createUniqueId()
  const limitFault = () => props.faultAt('stop_after')
  return (
    <div class={styles.fields}>
      <div class={styles.group}>
        <CommandFields
          kind="condition"
          label="Only if"
          placeholder="Without a command, each event starts a run."
          value={props.options.condition}
          onChange={patch => props.onChange({ condition: { ...props.options.condition, ...patch } })}
          shells={props.shells}
          commandFault={props.faultAt('only_if')}
          shellFault={props.faultAt('only_if_shell')}
          place={props.place}
          onTest={signal => props.onTest(props.options.condition, signal)}
          notes={<p class={styles.note}>LeapMux runs this command directly before each run. Exit code 0: the run starts. 1: no run starts. Another code is an error.</p>}
        />
      </div>
      <div class={styles.runOptions}>
        <LabeledField label="Stop a run after" error={limitFault() ?? null} errorId={limitFaultId}>
          <SelectMenu
            ariaLabel="Stop a run after"
            value={String(props.options.runLimitMs)}
            options={choicesWith(LIMITS_MS, props.options.runLimitMs, durationText)}
            emptyLabel="No limit"
            filter={false}
            ariaInvalid={limitFault() !== undefined}
            ariaDescribedBy={limitFault() === undefined ? undefined : limitFaultId}
            data-testid="automation-run-limit"
            onChange={ms => props.onChange({ runLimitMs: Number(ms) })}
          />
        </LabeledField>
        <p class={styles.note}>The time stops while a run waits for you. How many finished runs stay is a setting of the machine.</p>
      </div>
      <div class={styles.group}>
        <div class={textLabel}>When a run ends</div>
        <PillGroup<'quiet' | 'tell'>
          label="When a run ends"
          options={[{ key: 'quiet', label: 'Quiet' }, { key: 'tell', label: 'Tell Me' }]}
          selectedKey={props.options.notifyWhenDone ? 'tell' : 'quiet'}
          onSelect={key => props.onChange({ notifyWhenDone: key === 'tell' })}
        />
        <p class={styles.note}>You always hear about a question, an error, and the time limit.</p>
      </div>
    </div>
  )
}

/** What holds for every run of an Automation: the condition before it, its time limit, and whether its end tells the user. */
export const AutomationOptionsDialog: Component<AutomationOptionsDialogProps> = (props) => {
  let section!: HTMLElement
  // oxlint-disable-next-line solid/reactivity -- The dialog keeps the values of the user until Done.
  const start = structuredClone(props.options)
  const [values, setValues] = createSignal(start)
  const guard = createDiscardGuard({ isChanged: () => JSON.stringify(values()) !== JSON.stringify(start) })

  /** A fault of the last save belongs to the value that the Worker saw. */
  const refused = (field: string, isSame: boolean) => isSame ? props.faultAt(field) : undefined
  const tooLong = () => {
    const bytes = utf8ByteLength(values().condition.command)
    return bytes > AUTOMATION.check.commandMaxBytes
      ? `The command has ${bytes} bytes. Use at most ${AUTOMATION.check.commandMaxBytes}.`
      : undefined
  }
  const faultAt = (field: string) => {
    switch (field) {
      case 'only_if': return tooLong() ?? refused(field, values().condition.command === start.condition.command)
      case 'only_if_shell': return refused(field, values().condition.shell === start.condition.shell)
      default: return refused(field, values().runLimitMs === start.runLimitMs)
    }
  }

  const done = () => {
    if (tooLong())
      return
    props.onDone(values())
    props.onClose()
  }

  return (
    <Dialog title="Run Options" class={styles.optionsDialog} initialFocus={() => firstFault(section)} onClose={() => guard.leave(props.onClose)} data-testid="automation-options-dialog">
      <section ref={section} onKeyDown={e => onSaveKey(e, done)}>
        <RunOptionFields
          options={values()}
          shells={props.shells}
          faultAt={faultAt}
          place={props.place}
          onTest={props.onTest}
          onChange={patch => setValues(prev => ({ ...prev, ...patch }))}
        />
      </section>
      <footer class={actionsFooter}>
        <button type="button" class="outline" onClick={() => guard.leave(props.onClose)}>Cancel</button>
        <Tooltip text={tooLong()}>
          <button type="button" disabled={tooLong() !== undefined} onClick={done}>Done</button>
        </Tooltip>
      </footer>
      <DiscardDialog guard={guard} what="Changes" />
    </Dialog>
  )
}
