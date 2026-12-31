import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AgentChoices } from '~/components/shell/agentChoices'
import type { FailoverAgentRequestSchema, FailoverAgentResponse, QueuedAgentInput, RoleAgent } from '~/generated/proto/leapmux/v1/agent_pb'
import type { AgentTab } from '~/stores/tab.types'
import { createEffect, createMemo, createSignal, createUniqueId, For, onCleanup, Show, untrack } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { Dialog } from '~/components/common/Dialog'
import { LabeledField } from '~/components/common/LabeledField'
import { NoticeBox } from '~/components/common/NoticeBox'
import { SelectMenu } from '~/components/common/SelectMenu'
import { choicesOf, extraOptionGroups, permissionsOf, replacementChoices } from '~/components/shell/agentChoices'
import { AgentStartupOptions } from '~/components/shell/AgentStartupOptions'
import { LaunchOptionsPanel, LaunchOptionsToggle } from '~/components/shell/LaunchOptionsDisclosure'
import { OptionalAgentChoices } from '~/components/shell/OptionalAgentChoices'
import { AgentInputKind, AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { useAvailableProviders } from '~/hooks/useAvailableProviders'
import { useTextareaCompletion } from '~/lib/completion/useTextareaCompletion'
import * as css from './FailoverAgentDialog.css'
import { pluginFor } from './providers/registry'
import { resolveStartupOptionValues } from './providers/startupOptions'
import { OPTION_ID_EFFORT, OPTION_ID_MODEL, OPTION_ID_PERMISSION_MODE } from './settingsGroups'

export function countFailoverPendingInputs(items: readonly Pick<QueuedAgentInput, 'kind'>[] | undefined): number {
  if (!items?.length)
    return 0
  return items.filter(
    item => item.kind !== AgentInputKind.AUTO_RETRY_USAGE_LIMIT
      && item.kind !== AgentInputKind.AUTO_RETRY_SERVER_ERROR,
  ).length
}

export interface FailoverAgentDialogProps {
  tab: AgentTab
  roleName?: string | undefined
  roleChoices?: readonly RoleAgent[] | undefined
  childCount: number
  pendingInputCount: number
  onClose: () => void
  onFailover: (request: MessageInitShape<typeof FailoverAgentRequestSchema>, signal: AbortSignal) => Promise<FailoverAgentResponse>
  onReplaced: (response: FailoverAgentResponse) => void
}

export function FailoverAgentDialog(props: FailoverAgentDialogProps) {
  const workerId = () => props.tab.workerId ?? ''
  const machine = useAvailableProviders(workerId)
  const [choices, setChoices] = createSignal<AgentChoices>(choicesOf(undefined))
  const [note, setNote] = createSignal(untrack(() => props.tab.failedTurnSummary || props.tab.startupError || ''))
  const [noteEl, setNoteEl] = createSignal<HTMLTextAreaElement | undefined>(undefined)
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
  const startupGroups = createMemo(() => pluginFor(choices().provider)?.configuration?.startupOptionGroups ?? [])
  const startupIds = createMemo(() => new Set(startupGroups().map(group => group.id)))
  const startupValues = () => Object.fromEntries(startupGroups().flatMap((group) => {
    const value = extra()[group.id]
    return group.options.some(option => option.value === value) ? [[group.id, value!]] : []
  }))
  const extraGroups = createMemo(() => extraOptionGroups(
    chooser.records()?.find(record => record.provider === choices().provider),
    choices(),
    extra(),
  ).filter(group => !startupIds().has(group.id)))
  const changeOption = (id: string, value: string) => edit(() => setExtra(current => ({ ...current, [id]: value })))
  function edit(update: () => void) {
    requestId = crypto.randomUUID()
    setFailure('')
    update()
  }
  const noteCompletion = useTextareaCompletion({
    element: noteEl,
    value: note,
    setValue: nextValue => edit(() => setNote(nextValue)),
    config: () => ({
      triggers: ['mention', 'emoji', 'character'],
      getTarget: () => ({
        workerId: props.tab.workerId || undefined,
        agentId: props.tab.id || undefined,
        workingDir: props.tab.workingDir || undefined,
        workspaceId: props.tab.workspaceId || undefined,
      }),
      placement: 'above',
    }),
  })
  async function submit() {
    const choice = choices()
    if (busy() || candidates().target(choice) === undefined)
      return
    const permissions = permissionsOf(choice.permissions)
    setBusy(true)
    setFailure('')
    try {
      const options = {
        ...Object.fromEntries(extraGroups().flatMap(({ id }) => extra()[id] ? [[id, extra()[id]]] : [])),
        ...resolveStartupOptionValues(startupGroups(), startupValues()),
        ...choice.model && { [OPTION_ID_MODEL]: choice.model },
        ...choice.effort && { [OPTION_ID_EFFORT]: choice.effort },
        ...(permissions?.case === 'permissionMode' ? { [OPTION_ID_PERMISSION_MODE]: permissions.value } : {}),
      }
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
  ].join(' · ')
  function changeChoices(value: AgentChoices) {
    if (untrack(choices).provider !== value.provider)
      setExtra({})
    edit(() => setChoices(value))
  }
  function submitForm(event: SubmitEvent) {
    event.preventDefault()
    void submit()
  }
  return (
    <Dialog title="Failover to Another Agent" class={css.dialog} busy={busy()} onClose={props.onClose} data-testid="failover-agent-dialog">
      <form onSubmit={submitForm}>
        <section class={css.fields}>
          <p class={css.subtitle}>Replace this agent in place while keeping its tile, role, shared memory, and child tabs.</p>
          <dl class={css.details}>
            <dt class={css.label}>Current tab</dt>
            <dd class={css.value}><strong>{currentTab()}</strong></dd>
            <dt class={css.label}>Carried over</dt>
            <dd class={css.value}>{carriedOver()}</dd>
            <dt class={css.label}>Pending on this attempt</dt>
            <dd class={css.value}>{`${props.pendingInputCount} ${props.pendingInputCount === 1 ? 'message' : 'messages'}`}</dd>
          </dl>
          <LabeledField label="Target agent">
            <div class={css.targetChoices}>
              <OptionalAgentChoices
                choices={choices()}
                onChange={changeChoices}
                workerId={workerId}
                machine={chooser}
                disabled={busy()}
                testIdPrefix="failover"
              />
            </div>
          </LabeledField>
          <Show when={startupGroups().length > 0 || extraGroups().length > 0}>
            <LaunchOptionsToggle open={optionsOpen()} onOpenChange={setOptionsOpen} hasError={false} defaultHint="Agent startup options" controlsId={optionsId} overrides={[]} />
            <LaunchOptionsPanel open={optionsOpen()} id={optionsId}>
              <AgentStartupOptions groups={startupGroups()} selected={startupValues()} onChange={changeOption} disabled={busy()} />
              <For each={extraGroups()}>
                {group => (
                  <LabeledField label={group.label}>
                    <SelectMenu
                      variant="field"
                      ariaLabel={group.label}
                      value={extra()[group.id] ?? ''}
                      options={group.options}
                      emptyLabel="No options"
                      disabled={busy()}
                      onChange={value => changeOption(group.id, value)}
                    />
                  </LabeledField>
                )}
              </For>
            </LaunchOptionsPanel>
          </Show>
          <LabeledField label="Handoff note (optional)">
            <textarea
              ref={setNoteEl}
              aria-label="Handoff note (optional)"
              class={css.note}
              value={note()}
              disabled={busy()}
              onInput={event => edit(() => setNote(event.currentTarget.value))}
            />
            <noteCompletion.Popover />
          </LabeledField>
          <NoticeBox>LeapMux starts the replacement first and keeps the previous transcript. Inputs that depend on the previous agent session stay with that attempt.</NoticeBox>
          <Show when={failure()}>{error => <div role="alert">{error()}</div>}</Show>
        </section>
        <footer class={actionsFooter}>
          <button type="button" class="outline" disabled={busy()} onClick={() => props.onClose()}>Cancel</button>
          <button type="submit" disabled={busy() || candidates().target(choices()) === undefined}>{busy() ? 'Replacing agent…' : 'Fail Over'}</button>
        </footer>
      </form>
    </Dialog>
  )
}
