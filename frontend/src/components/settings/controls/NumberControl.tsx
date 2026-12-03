import type { Component } from 'solid-js'
import { createEffect, createSignal, createUniqueId, on, Show } from 'solid-js'
import * as styles from '../SettingRow.css'

export interface NumberControlProps {
  value: number | undefined
  min?: number
  max?: number
  step?: number
  unit?: string
  ariaLabel: string
  errorDescriptionId?: string
  discardRevision: number
  onDiscard?: () => void
  onChange: (value: number) => Promise<boolean>
}

/**
 * A numeric input with optional bounds and a unit rendered as adjacent text
 * (the unit is a label, not part of the value the field edits).
 */
export const NumberControl: Component<NumberControlProps> = (props) => {
  const unitId = createUniqueId()
  const [draft, setDraft] = createSignal<string>()
  let input: HTMLInputElement | undefined
  let editRevision = 0

  const restoreValue = () => {
    editRevision++
    setDraft(undefined)
    if (input !== undefined)
      input.value = String(props.value ?? '')
  }
  createEffect(on(() => props.discardRevision, restoreValue, { defer: true }))

  const description = () => [
    props.unit ? unitId : undefined,
    props.errorDescriptionId,
  ].filter(id => id !== undefined).join(' ') || undefined

  return (
    <span class={styles.numberRow}>
      <input
        ref={input}
        type="number"
        class={styles.numberInput}
        aria-label={props.ariaLabel}
        aria-describedby={description()}
        aria-invalid={props.errorDescriptionId !== undefined || undefined}
        inputMode={props.step !== undefined && !Number.isInteger(props.step)
          ? 'decimal'
          : undefined}
        min={props.min}
        max={props.max}
        step={props.step}
        // An unset/empty field must not coerce to 0 on the wire; undefined
        // keeps the control controlled-but-empty until a number is typed.
        value={draft() ?? props.value ?? ''}
        onInput={() => { editRevision++ }}
        // `valueAsNumber` is NaN for a blank or unparseable field, where
        // `Number('')` is 0. Several keys read 0 as a real setting — a
        // per-user cap of 0 means unlimited, a queue budget of 0 means
        // auto-size — so committing the blank field would silently remove
        // the cap. A typed 0 still commits; only a blank field commits
        // nothing.
        onChange={(e) => {
          const next = e.currentTarget.valueAsNumber
          if (Number.isNaN(next)) {
            restoreValue()
            props.onDiscard?.()
            return
          }

          // An older account reply can change the stored value during this edit.
          // Keep the submitted text until this write succeeds or the user discards it.
          const revision = ++editRevision
          setDraft(e.currentTarget.value)
          void props.onChange(next).then((accepted) => {
            if (accepted && editRevision === revision)
              restoreValue()
          })
        }}
      />
      <Show when={props.unit}><span id={unitId} class={styles.unitLabel}>{props.unit}</span></Show>
    </span>
  )
}
