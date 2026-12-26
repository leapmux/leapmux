import type { Component } from 'solid-js'
import type { MemoryRoleView } from '~/generated/proto/leapmux/v1/memory_pb'
import { createEffect, createMemo, createSignal, on, onCleanup, Show } from 'solid-js'
import { AgentProviderIcon, agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { choicesOf, effortOptions, labelOf, modelLabel, permissionOptions } from '~/components/shell/agentChoices'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { useAvailableProviders } from '~/hooks/useAvailableProviders'
import { formatErrorMessage } from '~/lib/errors'
import { generateId } from '~/lib/sync/id'
import { isUnconfirmed } from '~/stores/memory.store'
import * as styles from './memory.css'
import { MemoryText } from './MemoryText'
import { useMemoryView } from './memoryView'
import { countedEntries, noAnswerText } from './useMemoryWriter'

/** The instructions of a role, and what a new agent with this role starts with. */
export const RoleView: Component<{ role: MemoryRoleView }> = (props) => {
  const { store } = useMemoryView()
  const choices = createMemo(() => choicesOf(props.role.role))
  const providers = useAvailableProviders(store.workerId, () => choices().provider !== AgentProvider.UNSPECIFIED)
  const catalog = () => providers.records()?.find(({ provider }) => provider === choices().provider)
  const parts = () => {
    const { model, effort, permissions } = choices()
    return [
      model && modelLabel(catalog(), model),
      effort && labelOf(effortOptions(catalog(), choices()), effort),
      permissions && labelOf(permissionOptions(catalog(), choices()), permissions),
    ].filter(Boolean)
  }

  return (
    <>
      <section class={styles.card} aria-label="Instructions">
        <span class={styles.cardTitle}>Instructions</span>
        <Show when={props.role.role?.instructions} fallback={<p class={styles.muted}>This role has no instructions yet.</p>}>
          {text => <MemoryText text={text()} formatted />}
        </Show>
      </section>
      <section class={styles.card} aria-label="Starts with">
        <span class={styles.cardTitle}>Starts with</span>
        <Show
          when={choices().provider !== AgentProvider.UNSPECIFIED || parts().length > 0}
          fallback={<p class={styles.muted}>The last choices of the launcher.</p>}
        >
          <div class={styles.sourcePart}>
            <Show when={choices().provider !== AgentProvider.UNSPECIFIED}>
              <AgentProviderIcon provider={choices().provider} size={12} />
            </Show>
            <span>{[choices().provider !== AgentProvider.UNSPECIFIED && agentProviderLabel(choices().provider), ...parts()].filter(Boolean).join(' · ')}</span>
          </div>
          <p class={styles.muted}>The launcher fills these in. You can change each one before the start.</p>
        </Show>
      </section>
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
        showWarnToast(`${noAnswerText(store, 'the deletion')} Try again.`)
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
