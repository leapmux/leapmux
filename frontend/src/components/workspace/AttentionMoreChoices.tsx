import type { Component, JSX } from 'solid-js'
import type { AttentionRow } from './attentionRow'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import { createEffect, createMemo, on } from 'solid-js'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { splitChevron } from '~/components/common/splitButton.css'
import { Tooltip } from '~/components/common/Tooltip'

export interface AttentionMoreChoicesProps {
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
  /** The menu closes when this changes, because its entries then act on something else. */
  subject?: string
  children: JSX.Element
}

/**
 * One entry of the menu. The menu follows its button, so it moves when the entries of the queue move. A click at that
 * moment can hit another choice, so it does nothing, and the menu stays open for the next click.
 */
export const AttentionChoice: Component<{
  'row': AttentionRow
  'onChoose': (button: HTMLButtonElement) => void
  'children': JSX.Element
  'aria-label'?: string | undefined
  'aria-description'?: string | undefined
}> = props => (
  <button
    type="button"
    role="menuitem"
    aria-label={props['aria-label']}
    aria-description={props['aria-description']}
    aria-disabled={props.row.settling() || undefined}
    onClick={(event) => {
      if (props.row.settling())
        event.stopPropagation()
      else
        props.onChoose(event.currentTarget)
    }}
  >
    {props.children}
  </button>
)

/** The second half of a split button: a chevron that opens the other forms of the action. */
export const AttentionMoreChoices: Component<AttentionMoreChoicesProps> = (props) => {
  let menu: HTMLElement | undefined
  // A memo, because the queue gives new objects at each change of the memory, also for the same subject.
  const subject = createMemo(() => props.subject)
  createEffect(on(subject, () => {
    if (menu?.matches(':popover-open'))
      menu.hidePopover()
  }, { defer: true }))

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
            ref={trigger.ref}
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
