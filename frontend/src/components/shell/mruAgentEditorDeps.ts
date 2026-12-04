import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { Tab } from '~/stores/tab.types'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { showInfoToast } from '~/components/common/Toast'
import { focusTile } from './tileLifecycle'

export interface MruAgentEditorDeps {
  mruTabs: () => Tab[]
  activate: (tab: Tab) => void
  notify?: (message: string) => void
}

/** Supply workspace recency and focus the tile that owns the chosen composer. */
export function mruAgentEditorDeps(deps: {
  view: TabView
  selection: TabSelectionStore
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore: ReturnType<typeof createFloatingWindowStore> | undefined
  getWorkspaceId: () => string | undefined
}): MruAgentEditorDeps {
  return {
    mruTabs: () => deps.view.mruOrder(deps.getWorkspaceId() ?? ''),
    activate: (tab) => {
      deps.selection.setActive(tab)
      if (tab.tileId)
        focusTile(deps.layoutStore, deps.floatingWindowStore, tab.tileId, tab.workspaceId)
    },
    notify: showInfoToast,
  }
}
