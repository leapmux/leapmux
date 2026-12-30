import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AgentChoices } from '~/components/shell/agentChoices'
import type { FailoverAgentRequestSchema, FailoverAgentResponse, RoleAgent } from '~/generated/proto/leapmux/v1/agent_pb'
import type { AgentTab } from '~/stores/tab.types'
import { createEffect, createMemo, createSignal, createUniqueId, onCleanup, Show, untrack } from 'solid-js'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { Dialog } from '~/components/common/Dialog'
import { NoticeBox } from '~/components/common/NoticeBox'
import { changedAgentProvider, choicesOf, permissionsOf, replacementChoices } from '~/components/shell/agentChoices'
import { AgentStartupOptions } from '~/components/shell/AgentStartupOptions'
import { LaunchOptionsPanel, LaunchOptionsToggle } from '~/components/shell/LaunchOptionsDisclosure'
import { OptionalAgentChoices } from '~/components/shell/OptionalAgentChoices'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { useAvailableProviders } from '~/hooks/useAvailableProviders'
import * as css from './FailoverAgentDialog.css'
import { pluginFor } from './providers/registry'
import { resolveStartupOptionValues } from './providers/startupOptions'
import { OPTION_ID_EFFORT, OPTION_ID_MODEL, OPTION_ID_PERMISSION_MODE } from './settingsGroups'

export interface FailoverAgentDialogProps {
  tab: AgentTab
  roleName?: string | undefined
  roleChoices?: readonly RoleAgent[] | undefined
  childCount: number
  queuedCount: number
  onClose: () => void
  onFailover: (request: MessageInitShape<typeof FailoverAgentRequestSchema>, signal: AbortSignal) => Promise<FailoverAgentResponse>
  onReplaced: (response: FailoverAgentResponse) => void
}

export function FailoverAgentDialog(props: FailoverAgentDialogProps) {
  const workerId = () => props.tab.workerId ?? ''
  const machine = useAvailableProviders(workerId)
  const [choices, setChoices] = createSignal<AgentChoices>(choicesOf(undefined))
  const [note, setNote] = createSignal(untrack(() => props.tab.failedTurnSummary || props.tab.startupError || ''))
  const [extra, setExtra] = createSignal<Record<string, string>>({})
  const [optionsOpen, setOptionsOpen] = createSignal(false)
  const optionsId = createUniqueId()
  const [busy, setBusy] = createSignal(false)
  const [failure, setFailure] = createSignal('')
  const abort = new AbortController()
  onCleanup(() => abort.abort())
  let autoSelected = false
  let requestId = crypto.randomUUID()
  const candidates = createMemo(() => replacementChoices(props.tab.agentProvider, machine.records(), machine.providers(), props.roleChoices ?? []))
  const chooser = { ...machine, records: () => candidates().records, providers: () => candidates().providers }
  createEffect(() => {
    const { providers, preferred } = candidates()
    if (autoSelected || !providers?.length)
      return
    autoSelected = true
    setChoices(preferred ? choicesOf(preferred) : { ...choicesOf(undefined), provider: providers[0]! })
    if (preferred)
      setExtra({ ...preferred.options })
  })
  const startupGroups = () => pluginFor(choices().provider)?.configuration?.startupOptionGroups ?? []
  function edit(update: () => void) {
    requestId = crypto.randomUUID()
    setFailure('')
    update()
  }
  async function submit() {
    const choice = choices()
    if (busy() || candidates().target(choice) === undefined)
      return
    const permissions = permissionsOf(choice.permissions)
    const options = {
      ...resolveStartupOptionValues(startupGroups(), extra()),
      ...choice.model && { [OPTION_ID_MODEL]: choice.model },
      ...choice.effort && { [OPTION_ID_EFFORT]: choice.effort },
      ...(permissions?.case === 'permissionMode' ? { [OPTION_ID_PERMISSION_MODE]: permissions.value } : {}),
    }
    setBusy(true)
    setFailure('')
    try {
      const response = await props.onFailover({
        agentId: props.tab.id,
        targetProvider: choice.provider,
        options,
        handoffNote: note(),
        requestId,
        ...permissions?.case === 'permissionPreset' && { permissionPreset: permissions.value },
      }, abort.signal)
      if (!abort.signal.aborted)
        props.onReplaced(response)
    }
    catch (error) {
      if (!abort.signal.aborted)
        setFailure(error instanceof Error ? error.message : 'Could not replace this agent.')
    }
    finally {
      if (!abort.signal.aborted)
        setBusy(false)
    }
  }
  const currentTab = () => `${props.tab.title || 'Agent'} (${agentProviderLabel(props.tab.agentProvider ?? AgentProvider.UNSPECIFIED)} · Attempt ${props.tab.attemptNumber || 1})`
  const carriedOver = () => [
    ...(props.roleName ? [`Role: ${props.roleName}`] : []),
    `${props.childCount} child ${props.childCount === 1 ? 'tab' : 'tabs'}`,
    `${props.queuedCount} queued ${props.queuedCount === 1 ? 'message' : 'messages'}`,
  ].join(' · ')
  function changeChoices(value: AgentChoices) {
    if (changedAgentProvider(untrack(choices), value))
      setExtra({})
    edit(() => setChoices(value))
  }
  function submitForm(event: SubmitEvent) {
    event.preventDefault()
    void submit()
  }
  return (
    <Dialog title="Failover to Another Provider" class={css.dialog} busy={busy()} onClose={props.onClose} data-testid="failover-agent-dialog">
      <form class={css.fields} onSubmit={submitForm}>
        <p>Replace this agent in place while keeping its tile, role, shared memory, child tabs, and queued messages.</p>
        <dl class={css.details}>
          <dt class={css.label}>Current tab</dt>
          <dd class={css.value}><strong>{currentTab()}</strong></dd>
          <dt class={css.label}>Carried over</dt>
          <dd class={css.value}>{carriedOver()}</dd>
        </dl>
        <div>
          <span>Target agent</span>
          <OptionalAgentChoices
            choices={choices()}
            onChange={changeChoices}
            workerId={workerId}
            machine={chooser}
            disabled={busy()}
            testIdPrefix="failover"
          />
        </div>
        <Show when={startupGroups().length > 0}>
          <LaunchOptionsToggle open={optionsOpen()} onOpenChange={setOptionsOpen} hasError={false} defaultHint="Provider startup options" controlsId={optionsId} overrides={[]} />
          <LaunchOptionsPanel open={optionsOpen()} id={optionsId}>
            <AgentStartupOptions groups={startupGroups()} selected={extra()} onChange={(id, value) => edit(() => setExtra(current => ({ ...current, [id]: value })))} disabled={busy()} />
          </LaunchOptionsPanel>
        </Show>
        <label>
          Handoff note (optional)
          <textarea class={css.note} value={note()} disabled={busy()} onInput={event => edit(() => setNote(event.currentTarget.value))} />
        </label>
        <NoticeBox>LeapMux starts the replacement first and keeps the previous transcript. Inputs that depend on the previous provider session stay with that attempt.</NoticeBox>
        <Show when={failure()}>{error => <div role="alert">{error()}</div>}</Show>
        <footer class={css.footer}>
          <button type="button" class="outline" disabled={busy()} onClick={() => props.onClose()}>Cancel</button>
          <button type="submit" disabled={busy() || candidates().target(choices()) === undefined}>{busy() ? 'Replacing agent…' : 'Fail Over'}</button>
        </footer>
      </form>
    </Dialog>
  )
}
