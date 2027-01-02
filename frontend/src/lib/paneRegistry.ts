/** What the navigation layer can do with every registered pane. */
export interface FocusablePane {
  /**
   * Focus the root element of the pane, and not the element that sends keys to the remote page or
   * desktop. Returns false when the pane cannot take the focus now.
   */
  focusPane?: () => boolean
}

export interface PaneRegistry<T extends FocusablePane> {
  /** Register the root element of a pane; returns the function that unregisters it. */
  register: (root: Element, handle: T, tabId?: string) => () => void
  /** The handle of the pane that contains `element`. */
  forElement: (element: Element | null) => T | undefined
  /** The handle of the pane that contains the focused element. */
  focused: () => T | undefined
  /** Focus the mounted pane of a tab. Returns false when no pane took the focus. */
  focusTab: (tabId: string) => boolean
}

/**
 * The mounted panes of one tab type, for the keyboard layer and the navigation layer.
 *
 * `attribute` marks the root element of each pane, so an element finds its pane through `closest`. A
 * `WeakMap` holds the handles, so an entry does not outlive its element. A second index finds a pane
 * by the ID of its tab, which `register` reads from `data-tab-id` when the caller gives none.
 */
export function createPaneRegistry<T extends FocusablePane>(attribute: string): PaneRegistry<T> {
  const byRoot = new WeakMap<Element, T>()
  const byTab = new Map<string, T>()
  const forElement = (element: Element | null) => {
    const root = element?.closest(`[${attribute}]`)
    return root
      ? byRoot.get(root)
      : undefined
  }
  return {
    register(root, handle, tabId) {
      byRoot.set(root, handle)
      const resolvedTabId = tabId ?? root.getAttribute('data-tab-id') ?? undefined
      if (resolvedTabId)
        byTab.set(resolvedTabId, handle)
      return () => {
        if (byRoot.get(root) === handle)
          byRoot.delete(root)
        if (resolvedTabId && byTab.get(resolvedTabId) === handle)
          byTab.delete(resolvedTabId)
      }
    },
    forElement,
    focused: () => forElement(document.activeElement),
    focusTab(tabId) {
      if (!tabId)
        return false
      const handle = byTab.get(tabId)
      if (handle)
        return handle.focusPane?.() ?? false
      if (typeof document === 'undefined')
        return false
      return forElement(document.querySelector(`[${attribute}][data-tab-id="${CSS.escape(tabId)}"]`))?.focusPane?.() ?? false
    },
  }
}
