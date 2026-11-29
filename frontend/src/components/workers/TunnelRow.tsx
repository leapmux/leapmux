import type { Component, JSX } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { createContextMenuAnchor } from '~/components/common/DropdownMenu'
import * as shared from '~/components/tree/sharedTree.css'
import { sidebarActions } from '~/components/tree/sidebarActions.css'
import * as listStyles from '~/components/workspace/workspaceList.css'
import { TunnelContextMenu } from './TunnelContextMenu'
import * as styles from './workerSection.css'

export interface TunnelRowProps {
  /** The icon of the tunnel's kind, before the label. */
  icon: JSX.Element
  /** The text of the row. It clips to the width of the row. */
  label: string
  /** The text of the menu's one item, such as "Delete..." or "Stop...". */
  menuLabel: string
  /** Choose the menu's one item. */
  onSelect: () => void
  /** The test id of the row element. */
  testId?: string
}

/**
 * One tunnel row under a Worker in the Workers section: the icon, the label,
 * and a menu with one action that ends the tunnel. A right-click or a long
 * press on the row opens the same menu.
 */
export const TunnelRow: Component<TunnelRowProps> = (props) => {
  const [rowEl, setRowEl] = createContextMenuAnchor()
  return (
    <div ref={setRowEl} class={`${shared.node} ${styles.tunnelItem}`} data-testid={props.testId}>
      {props.icon}
      <ClippedText text={props.label} class={listStyles.itemTitle} />
      <div class={sidebarActions}>
        <TunnelContextMenu
          contextMenuFor={rowEl}
          label={props.menuLabel}
          onSelect={() => props.onSelect()}
        />
      </div>
    </div>
  )
}
