import type { LaunchBinding } from '~/components/shell/useLauncher'
import type { FormLaunchMode } from '~/stores/draftTabs.store'
import { createDraftTabStore } from '~/stores/draftTabs.store'

export function testLaunch<M extends FormLaunchMode>(mode: M, workerId = '', workingDir = '', forkId?: string, workspaceId = 'workspace'): LaunchBinding<M> {
  const store = createDraftTabStore()
  const draft = store.openDraft({
    workspaceId,
    tileId: 'tile',
    workerId,
    workingDir,
    mode,
    forkId,
  })
  return {
    mode,
    draft,
    form: draft.forms[mode],
    isEditing: () => draft.mode === mode && draft.phase === 'editing',
    shortcutsActive: () => true,
    edit: (patch, user) => store.editForm(draft.id, mode, patch, user),
    setScratch: scratch => store.update(draft.id, { scratch }),
    pins: [],
    recent: [],
  }
}
