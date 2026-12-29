import type { Component, JSX } from 'solid-js'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import { createEffect, createMemo, on, onCleanup } from 'solid-js'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { splitChevron } from '~/components/common/splitButton.css'
import { focusWithoutTooltip, Tooltip } from '~/components/common/Tooltip'

export interface MoreChoicesProps {
  /** The name of the button and of its menu. */
  label: string
  /** Why the menu is off, or `undefined` when it is on. */
  refusal?: string | undefined
  /** The look of the button that the chevron belongs to. */
  class?: string
  disabled: boolean
  settling?: boolean
  testId: string
  /** The whole split button, which the menu lines up with. */
  anchor: () => HTMLElement | undefined
  /** The edge of the split button that the menu lines up with, so that the menu does not cover the chat beside the sidebar. */
  align: 'start' | 'end'
  /** The menu closes when this changes, because its entries then act on something else, or other entries stand there. */
  subject?: string
  children: JSX.Element
}

/** The second half of a split button: a chevron that opens the other forms of the action. */
export const MoreChoices: Component<MoreChoicesProps> = (props) => {
  let menu: HTMLElement | undefined
  let chevron!: HTMLButtonElement
  // A memo, because the queue gives new objects at each change of the memory, also for the same subject.
  const subject = createMemo(() => props.subject)
  createEffect(on(subject, () => {
    if (menu?.matches(':popover-open'))
      menu.hidePopover()
  }, { defer: true }))
  // The menu can leave while the user is in it, such as when the text beside it does not fit any more. The main button
  // stays, so it takes the focus.
  onCleanup(() => {
    const focused = document.activeElement
    const main = props.anchor()?.querySelector('button')
    if (main && (chevron.contains(focused) || menu?.contains(focused)))
      focusWithoutTooltip(main, { preventScroll: true })
  })

  return (
    <DropdownMenu
      aria-label={props.label}
      data-testid={`${props.testId}-menu`}
      anchorRef={props.anchor}
      placement={{ align: props.align }}
      popoverRef={(element) => { menu = element }}
      trigger={trigger => (
        <Tooltip text={props.refusal ?? props.label} ariaLabel={props.label}>
          <button
            ref={(element) => {
              chevron = element
              trigger.ref(element)
            }}
            type="button"
            class={`${props.class ?? ''} ${splitChevron}`}
            aria-haspopup="menu"
            aria-expanded={trigger['aria-expanded']}
            disabled={props.disabled || props.refusal !== undefined}
            aria-disabled={props.settling || undefined}
            data-testid={`${props.testId}-choose`}
            onPointerDown={() => {
              if (!props.settling)
                trigger.onPointerDown()
            }}
            onClick={() => {
              if (!props.settling)
                trigger.onClick()
            }}
          >
            <Icon icon={ChevronDown} size="xs" />
          </button>
        </Tooltip>
      )}
    >
      {props.children}
    </DropdownMenu>
  )
}
