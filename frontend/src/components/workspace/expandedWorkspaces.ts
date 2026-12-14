import { createAccountScopedStringSet } from '~/lib/accountScopedSignal'
import { KEY_EXPANDED_WORKSPACES } from '~/lib/browserStorage'
import { registerTestResetHook } from '~/lib/testResetHooks'

/**
 * Which workspace rows have their tab tree expanded, for the WHOLE app.
 *
 * One module-scope signal, because the set is one document under one key and
 * several components read it at once. `sections/defaults.go` seeds In progress
 * AND Archived into the left sidebar, and `CollapsibleSidebar` calls
 * `content()` for every expandable section -- so one sidebar mounts one
 * `WorkspaceSectionContent` per workspace section, and a custom workspace
 * section can now live on the right sidebar as well.
 *
 * Each instance used to hold its own `createSignal(readExpandedWorkspaceIds())`
 * and write the WHOLE set back with no merge, so expanding a row in one
 * instance stored a set that omitted every row the others had expanded. There
 * is no divergence at mount -- every instance reads the same value -- so the
 * bug only appears after the first toggle.
 *
 * The lifecycle (lazy first read, quiet persist, re-read on an account switch
 * and peer-tab change) belongs to `~/lib/accountScopedSignal`.
 */

const expanded = createAccountScopedStringSet(KEY_EXPANDED_WORKSPACES)

/** Whether `workspaceId`'s tab tree is expanded. Reactive. */
export function isWorkspaceExpanded(workspaceId: string): boolean {
  return expanded.has(workspaceId)
}

/** Flip `workspaceId` between expanded and collapsed. */
export function toggleWorkspaceExpanded(workspaceId: string): void {
  expanded.toggle(workspaceId)
}

/**
 * Expand or collapse every id in `workspaceIds`, leaving every other id alone.
 *
 * A SET operation rather than a replace, because the caller is one section's
 * "Collapse all" / "Expand all" and the other sections' rows are not its to
 * touch. That is exactly the merge the per-instance signals could not do.
 */
export function setWorkspacesExpanded(workspaceIds: readonly string[], expandedState: boolean): void {
  expanded.setMany(workspaceIds, expandedState)
}

/**
 * Drop the in-memory mirror. FOR TESTS ONLY.
 *
 * A suite that swaps the storage account, or that seeds IndexedDB after
 * this module already read it, needs the next access to read again.
 */
export function resetExpandedWorkspacesForTests(): void {
  expanded.reset()
}

registerTestResetHook(resetExpandedWorkspacesForTests, 'afterStorageAccount')
