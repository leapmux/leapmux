/**
 * Registry of what the keyboard layer may ask of a mounted Browser tab's pane.
 *
 * `browser.selectElement` acts on the pane that HOLDS FOCUS, so it resolves
 * through `document.activeElement.closest('[data-browser-pane]')`, keyed by
 * the pane's root element. A `WeakMap` drops the entry when the element
 * detaches, and every Browser tab mounts its own pane, hidden or not, so
 * focus is the one thing that tells them apart.
 */

/** What the keyboard layer can do with one Browser tab's pane. */
export interface FocusedBrowserPane {
  /** Start the element picker, or stop it while it runs. */
  toggleElementPicker: () => void
}

/** The attribute that marks a pane's root element. */
export const BROWSER_PANE_ATTRIBUTE = 'data-browser-pane'

const paneHandles = new WeakMap<Element, FocusedBrowserPane>()

/** Register a pane's root element; returns the function that unregisters it. */
export function registerBrowserPane(pane: Element, handle: FocusedBrowserPane): () => void {
  paneHandles.set(pane, handle)
  return () => {
    if (paneHandles.get(pane) === handle)
      paneHandles.delete(pane)
  }
}

/** The pane that contains `document.activeElement`, if focus is inside one. */
export function getFocusedBrowserPane(): FocusedBrowserPane | undefined {
  const pane = document.activeElement?.closest(`[${BROWSER_PANE_ATTRIBUTE}]`)
  return pane
    ? paneHandles.get(pane)
    : undefined
}
