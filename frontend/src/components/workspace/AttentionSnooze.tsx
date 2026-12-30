import type { Component } from 'solid-js'
import type { AttentionRow } from './attentionRow'
import AlarmClock from 'lucide-solid/icons/alarm-clock'
import { For } from 'solid-js'
import { MoreChoices } from '~/components/common/MoreChoices'
import { splitLabel } from '~/components/common/splitButton.css'
import { showWarnToast } from '~/components/common/Toast'
import { AttentionButton } from './AttentionButton'
import { AttentionChoice } from './AttentionChoice'
import * as css from './needsAttentionSection.css'
import { DEFAULT_SNOOZE, DEFAULT_SNOOZE_NAME, SNOOZE_CHOICES } from './snoozeTimes'

/** The alarm clock of an entry, with the menu of the other times. */
export const AttentionSnooze: Component<{
  row: AttentionRow
  /** Hide the entry until a time. It rejects when nobody hides it. */
  onSnooze: (until: Date) => Promise<unknown>
}> = (props) => {
  let split: HTMLElement | undefined
  const send = (button: HTMLButtonElement, until: Date) => {
    const { onSnooze } = props
    props.row.run(button, 'snooze', () => onSnooze(until))?.catch((error: unknown) => showWarnToast('Cannot snooze the entry', error))
  }
  return (
    <div ref={(element) => { split = element }} class={css.splitStart} role="group" aria-label="Snooze">
      <AttentionButton
        id="snooze"
        row={props.row}
        label={DEFAULT_SNOOZE_NAME}
        icon={AlarmClock}
        hint={DEFAULT_SNOOZE_NAME}
        look="outline"
        class={`${css.iconAction} ${splitLabel}`}
        onPress={button => send(button, DEFAULT_SNOOZE.until(new Date()))}
      />
      <MoreChoices
        label="Choose How Long"
        class={`outline ${css.action}`}
        disabled={props.row.pressed() !== undefined}
        settling={props.row.settling()}
        testId="needs-attention-snooze"
        anchor={() => split}
        align="start"
      >
        <For each={SNOOZE_CHOICES}>
          {choice => (
            <AttentionChoice row={props.row} onChoose={button => send(button, choice.until(new Date()))}>{choice.label}</AttentionChoice>
          )}
        </For>
      </MoreChoices>
    </div>
  )
}
