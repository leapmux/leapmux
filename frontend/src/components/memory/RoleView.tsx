import type { Component } from 'solid-js'
import type { RoleAgent } from '~/generated/proto/leapmux/v1/agent_pb'
import type { MemoryRoleView } from '~/generated/proto/leapmux/v1/memory_pb'
import { createEffect, createMemo, createSignal, on, onCleanup, Show } from 'solid-js'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { useAvailableProviders } from '~/hooks/useAvailableProviders'
import { formatErrorMessage } from '~/lib/errors'
import { generateId } from '~/lib/sync/id'
import { isUnconfirmed } from '~/stores/memory.store'
import * as styles from './memory.css'
import { machineName } from './memoryNames'
import { MemoryText } from './MemoryText'
import { useMemoryView } from './memoryView'
import { RoleAgentsSummaryList } from './RoleAgentsSummaryList'
import { isRepositoryRole } from './roleMenu'
import { countedEntries, noAnswerText } from './useMemoryWriter'

export interface RoleViewProps {
  role: MemoryRoleView
  /** The Worker whose installed programs and `allowedHere` flags are evaluated. Defaults to the memory store's active Worker. */
  workerId?: string | undefined
}

/** The when-to-use hint, instructions, and preferred agent list of a role. */
export const RoleView: Component<RoleViewProps> = (props) => {
  const { store } = useMemoryView()
  const activeWorkerId = () => props.workerId || store.workerId()
  const agents = () => props.role.role?.agents ?? []
  const allowedHere = () => props.role.allowedHere
  const hasAnyProvider = () => agents().some(agent => agent.provider !== AgentProvider.UNSPECIFIED)
  const providers = useAvailableProviders(activeWorkerId, hasAnyProvider)
  const catalogOf = (provider: AgentProvider) => providers.records()?.find(record => record.provider === provider)
  const machineLabel = createMemo(() => {
    const id = activeWorkerId()
    return id ? machineName(id) : 'this machine'
  })
  const installedProviders = createMemo(() => providers.providers())

  const unavailableReason = (agent: RoleAgent, index: number): string | undefined => {
    const allowed = allowedHere()[index]
    if (allowed === false)
      return `Not for ${machineLabel()}`
    const installed = installedProviders()
    if (agent.provider !== AgentProvider.UNSPECIFIED && installed !== undefined && !installed.includes(agent.provider))
      return `Not installed on ${machineLabel()}`
    return undefined
  }

  const fromRepository = () => isRepositoryRole(props.role.roleId)

  return (
    <>
      <Show when={props.role.role?.whenToUse}>
        {when => (
          <section class={styles.card} aria-label="When to use it">
            <span class={styles.cardTitle}>When to use it</span>
            <p class={styles.entryText}>{when()}</p>
          </section>
        )}
      </Show>
      <section class={styles.card} aria-label="Instructions">
        <span class={styles.cardTitle}>Instructions</span>
        <Show when={props.role.role?.instructions} fallback={<p class={styles.muted}>This role has no instructions yet.</p>}>
          {text => <MemoryText text={text()} formatted />}
        </Show>
      </section>
      <section class={styles.card} aria-label="Starts with">
        <span class={styles.cardTitle}>Starts with</span>
        <RoleAgentsSummaryList
          agents={agents()}
          catalogOf={catalogOf}
          unavailableReason={unavailableReason}
          listTestId="role-view-agents"
          itemTestIdPrefix="role-view-agent"
          emptyFallback={<p class={styles.muted}>The last choices of the launcher.</p>}
        />
        <Show when={agents().length > 0}>
          <p class={styles.muted}>The launcher fills these in. You can change each one before the start.</p>
        </Show>
      </section>
      <Show when={fromRepository()}>
        <p class={styles.muted}>This role has no memory of its own. What its agents learn goes to the repository.</p>
      </Show>
    </>
  )
}

/** Ask before a role goes away with its entries. */
export const DeleteRoleDialog: Component<{ role: MemoryRoleView, onClose: () => void }> = (props) => {
  const view = useMemoryView()
  const { store } = view
  const [agents, setAgents] = createSignal(0)
  const [busy, setBusy] = createSignal(false)
  const [pending, setPending] = createSignal<string>()

  createEffect(on(() => props.role.roleId, (roleId) => {
    let current = true
    onCleanup(() => {
      current = false
    })
    void store.runningAgentsWithRole(roleId).then(count => current && setAgents(count))
  }))

  const remove = async () => {
    const changeId = pending() ?? generateId()
    const name = props.role.role?.name
    setBusy(true)
    try {
      await store.deleteRole(props.role.roleId, props.role.changeId, changeId)
      props.onClose()
      showInfoToast(`Deleted the role “${name}”.`)
    }
    catch (err) {
      if (isUnconfirmed(err)) {
        setPending(changeId)
        showWarnToast(`${noAnswerText(err, 'the deletion')} Try again.`)
      }
      else {
        setPending(undefined)
        showWarnToast(formatErrorMessage(err), err)
      }
    }
    finally {
      setBusy(false)
    }
  }

  return (
    <ConfirmDialog
      title={`Delete the Role “${props.role.role?.name}”`}
      confirmLabel="Delete"
      danger
      busy={busy()}
      confirmDisabled={Boolean(view.block())}
      onConfirm={() => void remove()}
      onCancel={props.onClose}
      data-testid="memory-delete-role"
    >
      <p>
        {props.role.entries === 0
          ? 'This role has no entries.'
          : `${countedEntries(props.role.entries)} ${props.role.entries === 1 ? 'goes' : 'go'} to Deleted for ${MEMORY_LIMITS.recoverDays} days.`}
        <Show when={agents() > 0}>
          {agents() === 1
            ? ' 1 running agent has this role, and it loses its memory with its next input.'
            : ` ${agents()} running agents have this role, and they lose its memory with their next input.`}
        </Show>
      </p>
    </ConfirmDialog>
  )
}
