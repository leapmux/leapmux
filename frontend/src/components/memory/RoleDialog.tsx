import type { Component } from 'solid-js'
import type { MemoryRoleView } from '~/generated/proto/leapmux/v1/memory_pb'
import { createEffect, createSignal, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { DiscardDialog } from '~/components/common/DiscardDialog'
import { createDiscardGuard } from '~/components/common/discardGuard'
import { NoticeBox } from '~/components/common/NoticeBox'
import { Spinner } from '~/components/common/Spinner'
import { Tooltip } from '~/components/common/Tooltip'
import { generateId } from '~/lib/sync/id'
import * as styles from './memory.css'
import { MemoryPanel } from './MemoryPanel'
import { useMemoryView } from './memoryView'
import { createRoleForm } from './roleForm'
import { RoleFormFields } from './RoleFormFields'
import { savedOrConflict, useMemorySave } from './useMemorySave'

export interface RoleDialogProps {
  /** The role to change. Without one, the dialog creates a role. */
  role: MemoryRoleView | undefined
  onSaved: (roleId: string) => void
  onClose: () => void
}

/** Create a role, or change its name, when-to-use hint, instructions, and preferred agent list. */
export const RoleDialog: Component<RoleDialogProps> = (props) => {
  const view = useMemoryView()
  const { store } = view
  // oxlint-disable solid/reactivity -- The dialog keeps the values of the user when the role changes.
  const roleId = props.role?.roleId ?? generateId()
  const initialChangeId = props.role?.changeId ?? ''
  const form = createRoleForm(props.role?.role)
  // oxlint-enable solid/reactivity
  /** The user knows that another device changed the role, so the next save replaces the present version. */
  const [replaces, setReplaces] = createSignal(false)
  const { busy, refusal, pending, run } = useMemorySave(() => 'the role')

  const saveBlock = () => view.block() ?? form.missingProgramReason()
  const canSave = () => !busy()
    && !saveBlock()
    && form.name().trim() !== ''
    && !form.nameTooLong()
    && !form.whenTooLong()
    && !form.instructionsTooLong()

  const guard = view.inline ? view.guard : createDiscardGuard({ isChanged: form.isChanged })
  if (view.inline)
    createEffect(() => view.setDirty(form.isChanged()))

  const problem = () => {
    if (refusal())
      return refusal()
    if (pending())
      return `${pending()!.text} Your text is still here.`
    return replaces() && !busy()
      ? 'Another device changed this role while you edited it. Save again to replace that change, or cancel to keep it.'
      : undefined
  }

  const isReadOnly = () => busy() || pending() !== undefined

  const save = () => {
    if (!canSave())
      return
    if (!form.isChanged()) {
      props.onClose()
      return
    }
    const expected = replaces()
      ? store.roles().find(role => role.roleId === roleId)?.changeId ?? ''
      : initialChangeId
    const role = form.buildRole()
    void run({
      send: changeId => savedOrConflict(store.saveRole(roleId, role, expected, changeId)),
      saved: () => {
        if (view.inline)
          view.setDirty(false)
        props.onSaved(roleId)
        props.onClose()
      },
      conflict: () => setReplaces(true),
    })
  }

  return (
    <MemoryPanel inline={view.inline} title={props.role ? 'Edit Role' : 'New Role'} class={styles.dialog} busy={busy()} onClose={() => guard.leave(props.onClose)} data-testid={view.inline ? 'memory-role-editor' : 'memory-role-dialog'}>
      <section
        class={styles.dialogBody}
        onKeyDown={(e) => {
          // The editor saves with its own key, and an open menu owns its keys.
          if (e.key === 'Enter' && (e.metaKey || e.ctrlKey) && !e.isComposing && !e.defaultPrevented && !e.target.closest('[popover]')) {
            e.preventDefault()
            save()
          }
        }}
      >
        <RoleFormFields
          form={form}
          workerId={store.workerId}
          workers={store.workers()}
          readOnly={isReadOnly()}
          onSave={save}
        />
        <Show when={problem()}>
          {text => (
            <NoticeBox
              warning
              actions={pending() !== undefined && (
                <button type="button" class="outline small" disabled={!canSave()} onClick={save}>Retry</button>
              )}
            >
              {text()}
            </NoticeBox>
          )}
        </Show>
      </section>
      <footer class={actionsFooter}>
        <button type="button" class="outline" disabled={busy()} onClick={() => guard.leave(props.onClose)}>Cancel</button>
        <Tooltip text={saveBlock()}>
          <button type="button" disabled={!canSave() || pending() !== undefined} onClick={save}>
            <Show when={busy()}><Spinner /></Show>
            {props.role ? 'Save' : 'Create Role'}
          </button>
        </Tooltip>
      </footer>
      <Show when={!view.inline}><DiscardDialog guard={guard} what="Changes" /></Show>
    </MemoryPanel>
  )
}
