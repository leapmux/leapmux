import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { focusBrowserPane } from './focusedBrowserPane.store'
import { focusComputerPane } from './focusedComputerPane.store'

/** Whether the pane of a tab type takes the focus on its root element, before the user selects a control in it. */
export function hasFocusablePane(type: TabType): boolean {
  return type === TabType.BROWSER || type === TabType.COMPUTER
}

/** Focus the root of the mounted pane of a tab. Returns false when no pane took the focus. */
export function focusTabPane(type: TabType, tabId: string): boolean {
  switch (type) {
    case TabType.BROWSER:
      return focusBrowserPane(tabId)
    case TabType.COMPUTER:
      return focusComputerPane(tabId)
    default:
      return false
  }
}
