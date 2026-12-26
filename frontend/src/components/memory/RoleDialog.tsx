import type { Component } from 'solid-js'
import type { AgentChoices } from '~/components/shell/agentChoices'
import type { MemoryRoleView } from '~/generated/proto/leapmux/v1/memory_pb'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { createSignal, createUniqueId, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Dialog } from '~/components/common/Dialog'
import { Spinner } from '~/components/common/Spinner'
import { Tooltip } from '~/components/common/Tooltip'
import { BYPASS, choicesOf, permissionsOf } from '~/components/shell/agentChoices'
import { OptionalAgentChoices } from '~/components/shell/OptionalAgentChoices'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { MemoryRoleSchema } from '~/generated/proto/leapmux/v1/memory_pb'
import { refusalCode } from '~/lib/channelError'
import { formatErrorMessage } from '~/lib/errors'
import { generateId } from '~/lib/sync/id'
import { utf8ByteLength } from '~/lib/validate'
import { isUnconfirmed } from '~/stores/memory.store'
import { errorText } from '~/styles/shared.css'
import * as styles from './memory.css'
import { MemoryTextEditor } from './MemoryTextEditor'
import { useMemoryView } from './memoryView'
import { NoticeBox } from './NoticeBox'
import { noAnswerText } from './useMemoryWriter'

export interface RoleDialogProps {
  /** The role to change. Without one, the dialog creates a role. */
  role: MemoryRoleView | undefined
  onSaved: (roleId: string) => void
  onClose: () => void
}

/** Create a role, or change its name, its instructions, and its four choices. */
export const RoleDialog: Component<RoleDialogProps> = (props) => {
  const view = useMemoryView()
  const { store } = view
  const id = createUniqueId()
  // oxlint-disable solid/reactivity -- The dialog keeps the values of the user when the role changes.
  const roleId = props.role?.roleId ?? generateId()
  const [name, setName] = createSignal(props.role?.role?.name ?? '')
  const [instructions, setInstructions] = createSignal(props.role?.role?.instructions ?? '')
  const [choices, setChoices] = createSignal(choicesOf(props.role?.role))
  const start = { name: name(), instructions: instructions(), choices: choices() }
  const initialChangeId = props.role?.changeId ?? ''
  // oxlint-enable solid/reactivity
  /** The user knows that another device changed the role, so the next save replaces the present version. */
  const [replaces, setReplaces] = createSignal(false)
  const [busy, setBusy] = createSignal(false)
  const [problem, setProblem] = createSignal<string>()
  const [pending, setPending] = createSignal<string>()

  const nameTooLong = () => utf8ByteLength(name().trim()) > MEMORY_LIMITS.roleNameMaxBytes
  const size = () => utf8ByteLength(instructions())
  const canSave = () => !busy() && !view.block() && name().trim() !== '' && !nameTooLong() && size() <= MEMORY_LIMITS.instructionsMaxBytes

  const isChanged = () => name() !== start.name
    || instructions() !== start.instructions
    || Object.entries(start.choices).some(([choice, value]) => choices()[choice as keyof AgentChoices] !== value)

  const save = async () => {
    if (!canSave())
      return
    if (!isChanged()) {
      props.onClose()
      return
    }
    const changeId = pending() ?? generateId()
    const { provider, model, effort, permissions } = choices()
    const expected = replaces()
      ? store.roles().find(role => role.roleId === roleId)?.changeId ?? ''
      : initialChangeId
    setBusy(true)
    setProblem(undefined)
    try {
      await store.saveRole(roleId, create(MemoryRoleSchema, {
        name: name().trim(),
        instructions: instructions(),
        provider,
        model,
        effort,
        permissions: permissionsOf(permissions),
      }), expected, changeId)
      props.onSaved(roleId)
      props.onClose()
    }
    catch (err) {
      const missing = isUnconfirmed(err)
      setPending(missing
        ? changeId
        : undefined)
      if (missing) {
        setProblem(`${noAnswerText(store, 'the role')} Your text is still here.`)
      }
      else if (refusalCode(err) === Code.Aborted) {
        setReplaces(true)
        setProblem('Another device changed this role while you edited it. Save again to replace that change, or cancel to keep it.')
      }
      else {
        setProblem(formatErrorMessage(err))
      }
    }
    finally {
      setBusy(false)
    }
  }

  return (
    <Dialog title={props.role ? 'Edit Role' : 'New Role'} class={styles.dialog} busy={busy()} onClose={props.onClose} data-testid="memory-role-dialog">
      <div
        class={styles.dialogBody}
        onKeyDown={(e) => {
          // The editor saves with its own key, and an open menu owns its keys.
          if (e.key === 'Enter' && (e.metaKey || e.ctrlKey) && !e.isComposing && !e.defaultPrevented && !e.target.closest('[popover]')) {
            e.preventDefault()
            void save()
          }
        }}
      >
        <div>
          <label class={styles.label} for={`${id}-name`}>Name</label>
          <input id={`${id}-name`} type="text" class={styles.field} value={name()} readOnly={busy() || pending() !== undefined} aria-invalid={nameTooLong()} onInput={e => setName(e.currentTarget.value)} />
          <Show when={nameTooLong()}>
            <div role="alert" class={errorText}>{`The name is longer than ${MEMORY_LIMITS.roleNameMaxBytes} bytes.`}</div>
          </Show>
        </div>
        <MemoryTextEditor
          label="Instructions"
          initialText={start.instructions}
          maxBytes={MEMORY_LIMITS.instructionsMaxBytes}
          readOnly={busy() || pending() !== undefined}
          autoFocus={false}
          onChange={setInstructions}
          onSave={() => void save()}
        />
        <OptionalAgentChoices
          legend="Starts with"
          choices={choices()}
          onChange={setChoices}
          workerId={store.workerId}
          disabled={busy() || pending() !== undefined}
        />
        <Show when={choices().permissions === BYPASS}>
          <NoticeBox warning>With Bypass, the agent runs commands and changes files without a question.</NoticeBox>
        </Show>
        <p class={styles.muted}>Leave a choice on “Not set” to use the last one of the launcher.</p>
        <Show when={problem()}>
          {text => (
            <NoticeBox
              warning
              actions={pending() !== undefined && (
                <button type="button" class="outline small" disabled={!canSave()} onClick={() => void save()}>Retry</button>
              )}
            >
              {text()}
            </NoticeBox>
          )}
        </Show>
      </div>
      <footer class={actionsFooter}>
        <button type="button" class="outline" disabled={busy()} onClick={() => props.onClose()}>Cancel</button>
        <Tooltip text={view.block()}>
          <button type="button" disabled={!canSave() || pending() !== undefined} onClick={() => void save()}>
            <Show when={busy()}><Spinner /></Show>
            {props.role ? 'Save' : 'Create Role'}
          </button>
        </Tooltip>
      </footer>
    </Dialog>
  )
}
