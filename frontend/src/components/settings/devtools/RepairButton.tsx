import type { SetupNote } from '~/generated/proto/leapmux/v1/setup_pb'
import type { SetupMachine } from '~/lib/devtoolsRepair'
import { Show } from 'solid-js'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { isReplacement, selectionKey } from '~/lib/devtoolsRepair'

export interface RepairTriggerProps {
  resetKey: string | false | 0 | undefined
  confirm: boolean
  disabled: boolean
  label: string
  confirmLabel: string
  class?: string
  onTrigger: (button: HTMLButtonElement) => void
}

export function RepairTrigger(props: RepairTriggerProps) {
  const handleClick = (event: MouseEvent & { currentTarget: HTMLButtonElement }) => {
    if (!props.disabled)
      props.onTrigger(event.currentTarget)
  }
  const classProp = () => (props.class !== undefined
    ? { class: props.class }
    : {})
  return (
    <Show keyed when={props.resetKey}>
      {_key => (
        <Show
          when={props.confirm}
          fallback={(
            <button type="button" {...classProp()} aria-disabled={props.disabled} onClick={handleClick}>
              {props.label}
            </button>
          )}
        >
          <ConfirmButton
            {...classProp()}
            aria-disabled={props.disabled}
            confirmLabel={props.confirmLabel}
            fitActiveLabel
            onClick={handleClick}
          >
            {props.label}
          </ConfirmButton>
        </Show>
      )}
    </Show>
  )
}

export interface RepairButtonProps {
  machine: SetupMachine
  notes: SetupNote[]
  disabled: boolean
  onResolve: (notes: SetupNote[], button: HTMLButtonElement) => void
  /** Label shown when replacement confirmation is required. Defaults to `'Fix'`. */
  label?: string
}

export function RepairButton(props: RepairButtonProps) {
  const count = () => props.notes.filter(isReplacement).length
  const label = () => props.label ?? 'Fix'
  return (
    <RepairTrigger
      resetKey={props.notes.length && selectionKey(props.machine, props.notes)}
      confirm={count() > 0}
      disabled={props.disabled}
      class="outline"
      label={count() > 0
        ? `${label()} (${count()})`
        : 'Fix'}
      confirmLabel="Confirm fix (saves backups)"
      onTrigger={button => props.onResolve(props.notes, button)}
    />
  )
}
