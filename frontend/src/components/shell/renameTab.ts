import type { WorkerMetaSyncRegistry } from '~/lib/workerPrivateEvents'
import type { Tab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabView } from '~/stores/tabView'
import { showWarnToast } from '~/components/common/Toast'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { storageAccountId } from '~/lib/browserStorage'
import { cleanName } from '~/lib/validate'
import { workerMetaSync } from '~/lib/workerPrivateEvents'
import { tabDisplayLabel } from '~/stores/tab.helpers'

/**
 * The stores a rename touches: the tab lookup and the local metadata.
 *
 * Narrowed to the three methods this module calls, so a caller can pass the
 * shell's real stores and a test can pass exactly what the rename reads.
 */
export interface RenameTabDeps {
  view: Pick<TabView, 'getAgentTab' | 'getTerminalTab'>
  metadata: Pick<TabMetadataStore, 'patch'>
  /** Optional `worker-meta` SyncEngine registry (defaults to shared `workerMetaSync`). */
  metaSync?: WorkerMetaSyncRegistry
}

/**
 * Applies a user-typed tab title: cleans it, patches the local metadata at 0 ms,
 * and routes the mutation through the Worker's `worker-meta` `SyncEngine`.
 *
 * This is the ONE client-side write point for a tab title, so the tab strip and
 * the sidebar tree cannot rename a tab two different ways. Both used to inline
 * their own copy, and the sidebar's copy never called `renameTerminal` —
 * renaming a terminal there survived until the next reload and reached no other
 * client.
 *
 * `cleanName` is the same rule the worker applies at `RenameAgent` and
 * `RenameTerminal` (see `testdata/title_cleaning_conformance.json`), so
 * the optimistic patch below holds exactly what the worker stores. Sending the
 * raw string instead left the tab showing a 400-byte title the worker had cut
 * to 128, with no error to say so.
 *
 * Routing through `workerMetaSync.engineFor(workerId)` tags every `RenameAgent`
 * and `RenameTerminal` call with `clientId: laneClientId('worker-meta')` and a
 * monotonic `clientSeq`. Stale Option 1b `AgentStateLevel` / `TerminalStateLevel`
 * frames arriving with an older `ackedClientSeq` therefore keep the optimistic
 * title with zero echo flicker, while a server rejection or transport failure
 * rolls `tabMetadata` back to the SyncEngine's authoritative/speculative title
 * and warns the user.
 *
 * Two titles are dropped rather than sent:
 *
 * - One that cleaning empties. The worker keeps the current title for it, so
 *   patching the metadata would put the tab out of step with the row.
 * - One that equals the label the tab already shows, which is what a commit
 *   after an untouched edit produces.
 */
export function renameTab(deps: RenameTabDeps, tab: Tab, typed: string): void {
  const title = cleanName(typed)
  if (!title || title === tabDisplayLabel(tab))
    return

  const metaSync = deps.metaSync ?? workerMetaSync
  const account = storageAccountId()

  if (tab.type === TabType.AGENT) {
    const previousTitle = tab.title ?? ''
    const workerId = deps.view.getAgentTab(tab.id)?.workerId ?? ''
    deps.metadata.patch(tab.id, { title })
    const engine = metaSync.engineFor(workerId)
    void engine.commit({ kind: 'renameAgent', agentId: tab.id, title }).then((outcome) => {
      if (outcome.kind === 'committed' || storageAccountId() !== account)
        return
      const rollbackTitle = metaSync.speculativeAgentTitle(workerId, tab.id) ?? previousTitle
      deps.metadata.patch(tab.id, { title: rollbackTitle })
      showWarnToast('Failed to rename agent', outcome.reason)
    })
    return
  }

  if (tab.type === TabType.TERMINAL) {
    const previousTitle = tab.title ?? ''
    const previousPtyTitle = tab.ptyTitle
    const workerId = deps.view.getTerminalTab(tab.id)?.workerId ?? ''
    // Clearing ptyTitle lets a manual rename stick: TitleChanged only patches
    // ptyTitle, and tabDisplayLabel prefers title.
    deps.metadata.patch(tab.id, { title, ptyTitle: '' })
    const engine = metaSync.engineFor(workerId)
    void engine.commit({ kind: 'renameTerminal', terminalId: tab.id, title }).then((outcome) => {
      if (outcome.kind === 'committed' || storageAccountId() !== account)
        return
      const rollbackTitle = metaSync.speculativeTerminalTitle(workerId, tab.id) ?? previousTitle
      const currentPtyTitle = deps.view.getTerminalTab(tab.id)?.ptyTitle
      const restorePtyTitle = rollbackTitle === previousTitle
        && previousPtyTitle !== undefined
        && previousPtyTitle !== ''
        && (!currentPtyTitle || currentPtyTitle === previousPtyTitle)
      deps.metadata.patch(
        tab.id,
        restorePtyTitle
          ? { title: rollbackTitle, ptyTitle: previousPtyTitle }
          : { title: rollbackTitle },
      )
      showWarnToast('Failed to rename terminal', outcome.reason)
    })
  }

  // A FILE tab has no rename: its title IS its path, and no RPC carries one.
  // Both call sites already refuse to open the editor on one, so reaching here
  // means a new caller — do nothing rather than patch a title the tab derives.
}
