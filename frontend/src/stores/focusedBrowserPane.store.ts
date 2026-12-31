/**
 * Registry of what the keyboard and navigation layers may ask of a mounted Browser tab's pane.
 *
 * `browser.selectElement` and history page-first chaining act on the focused or hovered
 * pane (`closest('[data-browser-pane]')`), keyed by the pane's root element. A `WeakMap`
 * drops the entry when the element detaches, and `tabHandles` indexes mounted panes by
 * `tabId` so global history restoration can focus `[data-browser-pane]` cleanly.
 */

export type BrowserHistoryStepOutcome = 'stepped' | 'in-flight' | 'boundary'

/** What the keyboard and navigation layers can do with one Browser tab's pane. */
export interface FocusedBrowserPane {
  /** Start the element picker, or stop it while it runs. */
  toggleElementPicker: () => void
  /** Attempt to step remote Chromium history before chaining into global history. */
  tryStepHistory?: (direction: -1 | 1) => BrowserHistoryStepOutcome
  /** Focus the `[data-browser-pane]` container without focusing the remote keyboard textarea. */
  focusPane?: () => boolean
}

/** The attribute that marks a pane's root element. */
export const BROWSER_PANE_ATTRIBUTE = 'data-browser-pane'

const paneHandles = new WeakMap<Element, FocusedBrowserPane>()
const tabHandles = new Map<string, FocusedBrowserPane>()

/** Register a pane's root element; returns the function that unregisters it. */
export function registerBrowserPane(pane: Element, handle: FocusedBrowserPane, tabId?: string): () => void {
  paneHandles.set(pane, handle)
  const resolvedTabId = tabId ?? pane.getAttribute('data-tab-id') ?? undefined
  if (resolvedTabId)
    tabHandles.set(resolvedTabId, handle)
  return () => {
    if (paneHandles.get(pane) === handle)
      paneHandles.delete(pane)
    if (resolvedTabId && tabHandles.get(resolvedTabId) === handle)
      tabHandles.delete(resolvedTabId)
  }
}

/** The pane that contains `el`, if `el` sits inside a mounted Browser pane. */
export function getBrowserPaneForElement(el: Element | null): FocusedBrowserPane | undefined {
  const pane = el?.closest(`[${BROWSER_PANE_ATTRIBUTE}]`)
  return pane
    ? paneHandles.get(pane)
    : undefined
}

/** The pane that contains `document.activeElement`, if focus is inside one. */
export function getFocusedBrowserPane(): FocusedBrowserPane | undefined {
  return getBrowserPaneForElement(document.activeElement)
}

/** Focus the mounted Browser pane for `tabId` (if user-controlled and on screen). */
export function focusBrowserPane(tabId: string): boolean {
  if (!tabId)
    return false
  const handle = tabHandles.get(tabId)
  if (handle)
    return handle.focusPane?.() ?? false
  if (typeof document === 'undefined')
    return false
  const pane = document.querySelector(`[${BROWSER_PANE_ATTRIBUTE}][data-tab-id="${CSS.escape(tabId)}"]`)
  return pane
    ? (paneHandles.get(pane)?.focusPane?.() ?? false)
    : false
}
