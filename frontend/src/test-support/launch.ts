import type { LaunchBinding } from '~/components/shell/useLauncher'
import type { LaunchMode } from '~/stores/draftTabs.store'
import { createDraftTabStore } from '~/stores/draftTabs.store'

export function testLaunch(mode: LaunchMode, workerId = '', workingDir = '', forkId?: string): LaunchBinding {
  const store = createDraftTabStore()
  const draft = store.openDraft({
    workspaceId: 'workspace',
    tileId: 'tile',
    workerId,
    workingDir,
    mode,
    forkId,
  })
  return {
    draft,
    form: draft.forms[mode],
    isEditing: () => draft.mode === mode && draft.phase === 'editing',
    shortcutsActive: () => true,
    edit: (patch, user) => store.edit(draft.id, patch, user),
    pins: [],
    recent: [],
    confirm: (_, accept) => accept(),
  }
}
