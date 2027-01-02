import type { FocusablePane } from '~/lib/paneRegistry'
import { createPaneRegistry } from '~/lib/paneRegistry'

/**
 * Registry of what the keyboard and navigation layers may ask of a mounted Browser tab's pane.
 *
 * `browser.selectElement` and history page-first chaining act on the focused or hovered pane, and
 * global history restoration focuses the pane of a tab. See `~/lib/paneRegistry`.
 */

export type BrowserHistoryStepOutcome = 'stepped' | 'in-flight' | 'boundary'

/** What the keyboard and navigation layers can do with one Browser tab's pane. */
export interface FocusedBrowserPane extends FocusablePane {
  /** Start the element picker, or stop it while it runs. */
  toggleElementPicker: () => void
  /** Attempt to step remote Chromium history before chaining into global history. */
  tryStepHistory?: (direction: -1 | 1) => BrowserHistoryStepOutcome
}

/** The attribute that marks a pane's root element. */
export const BROWSER_PANE_ATTRIBUTE = 'data-browser-pane'

export const {
  /** Register a pane's root element; returns the function that unregisters it. */
  register: registerBrowserPane,
  /** The pane that contains `el`, if `el` sits inside a mounted Browser pane. */
  forElement: getBrowserPaneForElement,
  /** The pane that contains `document.activeElement`, if focus is inside one. */
  focused: getFocusedBrowserPane,
  /** Focus the mounted Browser pane for `tabId` (if user-controlled and on screen). */
  focusTab: focusBrowserPane,
} = createPaneRegistry<FocusedBrowserPane>(BROWSER_PANE_ATTRIBUTE)
