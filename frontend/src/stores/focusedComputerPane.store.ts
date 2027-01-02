import type { FocusablePane } from '~/lib/paneRegistry'
import { createPaneRegistry } from '~/lib/paneRegistry'

/**
 * Registry of what the keyboard and navigation layers may ask of a mounted Computer tab's pane.
 *
 * `computer.selectElement` acts on the focused pane, and global history restoration focuses the pane
 * of a tab. See `~/lib/paneRegistry`.
 */

/** What the keyboard and navigation layers can do with one Computer tab's pane. */
export interface FocusedComputerPane extends FocusablePane {
  /** Start Point & Ask selection, or stop it while it runs. */
  toggleElementPicker: () => void
}

/** The attribute that marks a pane's root element. */
export const COMPUTER_PANE_ATTRIBUTE = 'data-computer-pane'

export const {
  /** Register a pane's root element; returns the function that unregisters it. */
  register: registerComputerPane,
  /** The Computer pane that contains `document.activeElement`, if focus is inside one. */
  focused: getFocusedComputerPane,
  /** Focus the root of the mounted Computer pane for `tabId`, which sends no key to the desktop. */
  focusTab: focusComputerPane,
} = createPaneRegistry<FocusedComputerPane>(COMPUTER_PANE_ATTRIBUTE)
