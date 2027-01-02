import type { Component } from 'solid-js'
import type { CheckDraft } from './automationForm'
import type { AvailableShells } from './CommandFields'
import type { AutomationCommandOutcome } from '~/generated/proto/leapmux/v1/automation_pb'
import { createUniqueId } from 'solid-js'
import { LabeledField } from '~/components/common/LabeledField'
import { SelectMenu } from '~/components/common/SelectMenu'
import { AUTOMATION } from '~/generated/contracts/automations'
import { durationText } from '~/lib/durationText'
import * as styles from './automation.css'
import { everyText } from './automationForm'
import { CommandFields } from './CommandFields'
import { choicesWith } from './durationChoices'

const INTERVALS = [60, 120, 300, 600, 900, 1800, 3600, 7200, 21_600, 43_200, AUTOMATION.check.maxIntervalSeconds]

export interface CheckEventFieldsProps {
  value: CheckDraft
  onChange: (patch: Partial<CheckDraft>) => void
  shells: AvailableShells
  /** The fault of a value, by its key in the file. */
  faultAt: (key: string) => string | undefined
  place: string
  onTest: (signal: AbortSignal) => Promise<AutomationCommandOutcome>
}

/** The fields of a check: a command that finds a problem, and how often it looks. */
export const CheckEventFields: Component<CheckEventFieldsProps> = (props) => {
  const intervalFaultId = createUniqueId()
  return (
    <>
      <p class={styles.note}>{`LeapMux runs this command ${everyText(props.value.intervalSeconds)}. A run starts only when the check finds a problem.`}</p>
      <CommandFields
        kind="check"
        label="Command"
        placeholder="A command that finds a problem"
        value={props.value}
        onChange={props.onChange}
        shells={props.shells}
        commandFault={props.faultAt('check')}
        shellFault={props.faultAt('shell')}
        place={props.place}
        onTest={props.onTest}
        notes={(
          <>
            <p class={styles.note}>Exit code 0 means no problem. Codes 1 to 125 start a run. Codes 126 and above mean the check failed.</p>
            <p class={styles.note}>Agent runs receive the output. Terminal runs do not. Do not use a command that prints text from strangers, such as titles of public issues.</p>
          </>
        )}
        beside={(
          <LabeledField label="Every" error={props.faultAt('every') ?? null} errorId={intervalFaultId}>
            <SelectMenu
              ariaLabel="Every"
              value={String(props.value.intervalSeconds)}
              options={choicesWith(INTERVALS, props.value.intervalSeconds, seconds => durationText(seconds * 1000))}
              emptyLabel="No interval"
              filter={false}
              ariaInvalid={props.faultAt('every') !== undefined}
              ariaDescribedBy={props.faultAt('every') === undefined ? undefined : intervalFaultId}
              data-testid="automation-check-interval"
              onChange={seconds => props.onChange({ intervalSeconds: Number(seconds) })}
            />
          </LabeledField>
        )}
        below={<p class={styles.note}>{`While the problem stays, the next run starts ${durationText(AUTOMATION.waitAfterRunSeconds * 1000)} after the last one. After ${AUTOMATION.unsolvedRunsBeforePause} runs, LeapMux stops and tells you.`}</p>}
      />
    </>
  )
}
