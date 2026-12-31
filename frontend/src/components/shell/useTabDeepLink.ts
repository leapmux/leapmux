import type { Tab } from '~/stores/tab.types'
import { batch, createEffect, onCleanup, untrack } from 'solid-js'

export interface UseTabDeepLinkOptions {
  /** Requested tab ID from `searchParams.tab`, if present. */
  tabId: () => string | undefined
  /** True once workspace lists, sections, and layout projection are ready on the workspace route. */
  ready: () => boolean
  /** Look up a placed tab by its ID. */
  findTab: (tabId: string) => Tab | undefined
  /** Load the archived workspace that hosts `tabId`, if any, returning the located tab ID when known. */
  loadArchivedWorkspaceOfTab?: (tabId: string) => Promise<string | undefined | void>
  /** Resolve a retired tab ID (for example after agent failover) to its current live tab ID. */
  resolveTabId?: (tabId: string) => Promise<string | undefined>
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
      untrack(() => batch(() => {
        opts.revealTab(existing)
        opts.clearTabParam()
      }))
      return
    }

    const loadArchived = opts.loadArchivedWorkspaceOfTab
    const resolveTabId = opts.resolveTabId
    if (!loadArchived && !resolveTabId) {
      untrack(() => opts.clearTabParam())
      return
    }

    let disposed = false
    onCleanup(() => {
      disposed = true
    })

    void (async () => {
      let targetId = id
      if (loadArchived) {
        const located = await loadArchived(targetId)
        if (disposed)
          return
        if (typeof located === 'string' && located)
          targetId = located
        const archivedTab = untrack(() => opts.findTab(targetId))
        if (archivedTab) {
          untrack(() => batch(() => {
            opts.revealTab(archivedTab)
            opts.clearTabParam()
          }))
          return
        }
      }
      if (resolveTabId) {
        const resolved = await resolveTabId(targetId)
        if (disposed)
          return
        if (resolved && resolved !== targetId) {
          targetId = resolved
          let successor = untrack(() => opts.findTab(targetId))
          if (!successor && loadArchived) {
            await loadArchived(targetId)
            if (disposed)
              return
            successor = untrack(() => opts.findTab(targetId))
          }
          if (successor) {
            untrack(() => batch(() => {
              opts.revealTab(successor)
              opts.clearTabParam()
            }))
            return
          }
        }
      }
      untrack(() => opts.clearTabParam())
    })().catch(() => {
      if (disposed)
        return
      untrack(() => opts.clearTabParam())
    })
  })
}
