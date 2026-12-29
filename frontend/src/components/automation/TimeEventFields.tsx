import type { Component } from 'solid-js'
import type { DaysChoice, TimeControls, TimeDraft } from './automationForm'
import type { PreviewTime } from './useNextStart'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { GetMemoryTidyStatusResponse } from '~/generated/proto/leapmux/v1/memory_pb'
import type { Weekday } from '~/lib/automationSchedule'
import { createMemo, createUniqueId, For, Show } from 'solid-js'
import { LabeledField } from '~/components/common/LabeledField'
import { SelectMenu } from '~/components/common/SelectMenu'
import { chip } from '~/components/shell/LauncherContextBar.css'
import { AUTOMATION } from '~/generated/contracts/automations'
import { pluralize } from '~/lib/plural'
import { errorText } from '~/styles/shared.css'
import * as styles from './automation.css'
import { expressionOf, startText } from './automationForm'
import { choicesWith } from './durationChoices'
import { useNextStart } from './useNextStart'

const DAYS: readonly { day: Weekday, name: string }[] = [
  { day: 'mon', name: 'Monday' },
  { day: 'tue', name: 'Tuesday' },
  { day: 'wed', name: 'Wednesday' },
  { day: 'thu', name: 'Thursday' },
  { day: 'fri', name: 'Friday' },
  { day: 'sat', name: 'Saturday' },
  { day: 'sun', name: 'Sunday' },
]

const DAY_CHOICES: readonly (SelectMenuOption & { value: DaysChoice })[] = [
  { value: 'daily', label: 'Daily' },
  { value: 'weekdays', label: 'Weekdays' },
  ...DAYS.map(({ day, name }, i) => ({ value: day, label: name, dividerBefore: i === 0 })),
  { value: 'several', label: 'Several days', dividerBefore: true },
  { value: 'cron', label: 'Cron' },
]

const DELAYS = [0, 300, 900, 1800, AUTOMATION.randomDelay.maxSeconds]

/** "9:5" becomes "09:05", as the Worker needs it. Any other text stays for the user to correct. */
export function completeTime(text: string): string {
  const [, hour, minute] = /^\s*(\d{1,2}):(\d{1,2})\s*$/.exec(text) ?? []
  return hour && minute ? `${hour.padStart(2, '0')}:${minute.padStart(2, '0')}` : text.trim()
}

function zoneOptions(present: string): SelectMenuOption[] {
  // `Intl` lists no "UTC", although it knows this zone.
  return [...new Set([...Intl.supportedValuesOf('timeZone'), 'UTC', present])].filter(Boolean).sort().map(zone => ({ value: zone, label: zone }))
}

export interface TimeEventFieldsProps {
  value: TimeDraft
  onChange: (patch: Partial<TimeDraft>) => void
  /** The fault of a value, by its key in the file. */
  faultAt: (key: string) => string | undefined
  /** The machine that calculates the next run. */
  workerId: string
  onPreview: PreviewTime
  /** True when the Automation tidies up the shared memory and requires a minimum number of changes. */
  tidiesMemory?: boolean | undefined
  /** Live changed-entry counts from the selected machine, when available. */
  tidyStatus?: GetMemoryTidyStatusResponse | undefined
}

/** The fields of a time: the days, the time, the zone, the random delay, and what happens after an absence. */
export const TimeEventFields: Component<TimeEventFieldsProps> = (props) => {
  const ids = { time: createUniqueId(), zone: createUniqueId(), delay: createUniqueId() }
  const controls = () => props.value.controls
  const change = (patch: Partial<TimeControls>) => props.onChange({ controls: { ...controls(), ...patch } })
  const isCron = () => controls().days === 'cron'
  const expression = createMemo(() => expressionOf(controls()))
  const nextStart = useNextStart(
    () => {
      const { zone, randomDelaySeconds } = props.value
      return expression() === '' ? undefined : { expression: expression(), timeZone: zone, randomDelaySeconds }
    },
    () => props.workerId,
    (time, signal) => props.onPreview(time, signal),
  )
  /** What is missing. The machine says what is wrong in a complete schedule. */
  const missing = () => {
    if (expression() !== '')
      return undefined
    if (isCron())
      return 'Use the five fields of cron, such as 0 9 * * mon-fri.'
    return controls().days === 'several' && controls().weekdays.length === 0
      ? 'Select at least one day.'
      : 'Use a time such as 09:00.'
  }
  const timeFault = () => props.faultAt('time') ?? missing() ?? nextStart().fault
  const zones = createMemo(() => zoneOptions(props.value.zone))

  const selectDays = (days: DaysChoice) => {
    const own = DAYS.find(({ day }) => day === days)
    // "Several days" starts with the day that stood there.
    change({ days, ...(own && { weekdays: [own.day] }) })
  }
  const toggleDay = (day: Weekday) => {
    const { weekdays } = controls()
    change({ weekdays: DAYS.map(entry => entry.day).filter(other => weekdays.includes(other) !== (other === day)) })
  }

  return (
    <>
      <p class={styles.note}>Time</p>
      <div class={styles.row}>
        <LabeledField label="Days">
          <SelectMenu
            ariaLabel="Days"
            value={controls().days}
            options={DAY_CHOICES}
            emptyLabel="No days"
            filter={false}
            data-testid="automation-time-days"
            onChange={days => selectDays(days as DaysChoice)}
          />
        </LabeledField>
        <Show
          when={isCron()}
          fallback={(
            <LabeledField label="Time">
              <input
                type="text"
                inputmode="numeric"
                aria-label="Time"
                placeholder="09:00"
                value={controls().time}
                aria-invalid={timeFault() !== undefined}
                aria-describedby={timeFault() === undefined ? undefined : ids.time}
                onInput={e => change({ time: e.currentTarget.value })}
                onChange={e => change({ time: completeTime(e.currentTarget.value) })}
              />
            </LabeledField>
          )}
        >
          <LabeledField label="Cron">
            <input
              type="text"
              aria-label="Cron"
              placeholder="0 9 * * mon-fri"
              autocomplete="off"
              autocapitalize="off"
              spellcheck={false}
              value={controls().cron}
              aria-invalid={timeFault() !== undefined}
              aria-describedby={timeFault() === undefined ? undefined : ids.time}
              onInput={e => change({ cron: e.currentTarget.value })}
            />
          </LabeledField>
        </Show>
        <LabeledField label="Time zone" error={props.faultAt('zone') ?? null} errorId={ids.zone}>
          <SelectMenu
            ariaLabel="Time zone"
            value={props.value.zone}
            options={zones()}
            emptyLabel="The zone of the machine"
            ariaInvalid={props.faultAt('zone') !== undefined}
            ariaDescribedBy={props.faultAt('zone') === undefined ? undefined : ids.zone}
            data-testid="automation-time-zone"
            onChange={zone => props.onChange({ zone })}
          />
        </LabeledField>
      </div>
      <Show when={controls().days === 'several'}>
        <div class={styles.dayButtons} role="group" aria-label="Days of the week">
          <For each={DAYS}>
            {({ day, name }) => (
              <button
                type="button"
                class={chip}
                aria-label={name}
                aria-pressed={controls().weekdays.includes(day)}
                data-active={controls().weekdays.includes(day)}
                onClick={() => toggleDay(day)}
              >
                {name.slice(0, 3)}
              </button>
            )}
          </For>
        </div>
      </Show>
      <LabeledField class={styles.third} label="Start" error={props.faultAt('random_delay') ?? null} errorId={ids.delay}>
        <SelectMenu
          ariaLabel="Start"
          value={String(props.value.randomDelaySeconds)}
          options={choicesWith(DELAYS, props.value.randomDelaySeconds, startText)}
          emptyLabel="No start"
          filter={false}
          ariaInvalid={props.faultAt('random_delay') !== undefined}
          ariaDescribedBy={props.faultAt('random_delay') === undefined ? undefined : ids.delay}
          data-testid="automation-time-start"
          onChange={seconds => props.onChange({ randomDelaySeconds: Number(seconds) })}
        />
      </LabeledField>
      <Show
        when={timeFault()}
        fallback={(
          <>
            <Show when={nextStart().text !== undefined || props.tidiesMemory}>
              <p class={styles.nextRun} data-testid="automation-next-run">
                {props.tidiesMemory
                  ? [
                      nextStart().text && `Next run: ${nextStart().text}.`,
                      `A run starts only when at least ${props.tidyStatus?.minChanges || 10} entries changed since the last tidying.`,
                    ].filter(Boolean).join(' ')
                  : (nextStart().text && `Next run: ${nextStart().text}`)}
              </p>
            </Show>
            <Show when={props.tidiesMemory && props.tidyStatus}>
              {status => (
                <p class={styles.nextRun} data-testid="automation-tidy-counts">
                  {`Now: ${pluralize(status().changedEntries, 'changed entry', 'changed entries')} in ${pluralize(status().changedLevels, 'level')}, ${pluralize(status().runs, 'run')}.`}
                </p>
              )}
            </Show>
          </>
        )}
      >
        {text => <div id={ids.time} role="alert" class={errorText}>{text()}</div>}
      </Show>
      <label class={styles.checkbox}>
        <input type="checkbox" checked={props.value.runAfterAbsence} onChange={e => props.onChange({ runAfterAbsence: e.currentTarget.checked })} />
        When the machine was off, run once after it returns
      </label>
    </>
  )
}
