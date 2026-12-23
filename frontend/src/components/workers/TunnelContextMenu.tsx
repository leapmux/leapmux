import type { Component } from 'solid-js'
import type { ContextMenuTargetProps } from '~/components/common/DropdownMenu'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { rowContextMenuTrigger } from '~/components/common/moreHorizontalTrigger'
import { dangerMenuItem } from '~/styles/shared.css'

interface TunnelContextMenuProps extends ContextMenuTargetProps {
  /** The text of the menu's one item, such as "Delete..." or "Stop...". */
  label: string
  onSelect: () => void
}

/**
 * The menu of one tunnel row. It holds one item, in the danger style: the
 * action that ends the tunnel of that row.
 */
export const TunnelContextMenu: Component<TunnelContextMenuProps> = (props) => {
  return (
    <DropdownMenu
      trigger={rowContextMenuTrigger()}
      {...(props.contextMenuFor !== undefined
        ? { contextMenuFor: props.contextMenuFor }
        : {})}
    >
      <button type="button" role="menuitem" class={dangerMenuItem} onClick={() => props.onSelect()}>
        {props.label}
      </button>
    </DropdownMenu>
  )
}
