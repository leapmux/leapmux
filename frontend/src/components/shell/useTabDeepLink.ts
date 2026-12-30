import type { Tab } from '~/stores/tab.types'
import { createEffect, onCleanup, untrack } from 'solid-js'

export interface UseTabDeepLinkOptions {
  /** Requested tab ID from `searchParams.tab`, if present. */
  tabId: () => string | undefined
  /** True once workspace lists, sections, and layout projection are ready on the workspace route. */
  ready: () => boolean
  /** Look up a placed tab by its ID. */
  findTab: (tabId: string) => Tab | undefined
  /** Load the archived workspace that hosts `tabId`, if any. */
  loadArchivedWorkspaceOfTab?: (tabId: string) => Promise<void>
  /** Focus and switch to the resolved tab. */
  revealTab: (tab: Tab) => void
  /** Clear `tab` from the URL query string once applied or exhausted. */
  clearTabParam: () => void
}

/**
 * Resolves a `/?tab=<id>` deep link (such as a Web Push notification click)
 * once workspaces and the layout projection are hydrated, reveals the target
 * tab, and clears `tab` from the query string with `replace: true`.
 */
export function useTabDeepLink(opts: UseTabDeepLinkOptions): void {
  createEffect(() => {
    const raw = opts.tabId()
    if (raw === undefined || !opts.ready())
      return

    const id = raw.trim()
    if (!id) {
      untrack(() => opts.clearTabParam())
      return
    }

    const existing = opts.findTab(id)
    if (existing) {
      untrack(() => {
        opts.revealTab(existing)
        opts.clearTabParam()
      })
      return
    }

    const loadArchived = opts.loadArchivedWorkspaceOfTab
    if (!loadArchived) {
      untrack(() => opts.clearTabParam())
      return
    }

    let disposed = false
    onCleanup(() => {
      disposed = true
    })

    void loadArchived(id).then(() => {
      if (disposed)
        return
      untrack(() => {
        const archivedTab = opts.findTab(id)
        if (archivedTab)
          opts.revealTab(archivedTab)
        opts.clearTabParam()
      })
    }).catch(() => {
      if (disposed)
        return
      untrack(() => opts.clearTabParam())
    })
  })
}
