import type { Component, JSX } from 'solid-js'
import type { AgentChoices } from '~/components/shell/agentChoices'
import type { DefaultPermission } from '~/generated/proto/leapmux/v1/agent_pb'
import type { LaunchDefaultContext } from '~/lib/launchDefaults'
import type { NormalizedLaunchDefault } from '~/stores/accountStore.store'
import { create } from '@bufbuild/protobuf'
import { batch, createMemo, createSignal, For, onCleanup, Show } from 'solid-js'
import { workerPrivate } from '~/api/workerRpc'
import { AxisChipTrigger } from '~/components/chat/composer/AxisChipTrigger'
import { PillGroup } from '~/components/common/PillGroup'
import { SelectMenu } from '~/components/common/SelectMenu'
import { showWarnToast } from '~/components/common/Toast'
import { machineName } from '~/components/memory/memoryNames'
import { effortOptions, withAgentAndModel } from '~/components/shell/agentChoices'
import { LauncherModelPicker } from '~/components/shell/LauncherModelPicker'
import { ChoiceChip, NO_AGENT } from '~/components/shell/OptionalAgentChoices'
import {
  ALL_PROVIDERS,
  PROVIDER_DISPLAY_NAME,
  PROVIDER_HAS_SMART_PERMISSIONS,
  PROVIDER_NEVER_ASKS_FOR_PERMISSION,
} from '~/generated/contracts/providers'
import { AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import { AgentProvider, LaunchDefaultSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { useAvailableProviders } from '~/hooks/useAvailableProviders'
import { formatErrorMessage } from '~/lib/errors'
import { DEFAULT_PERMISSION_OPTIONS, LAUNCH_DEFAULT_ROW_TITLES } from '~/lib/launchDefaults'
import { generateId } from '~/lib/sync/id'
import { accountStore } from '~/stores/accountStore.store'
import { memory } from '~/stores/memory.store'
import * as styles from './LaunchDefaults.css'

const oxfordListFormat = new Intl.ListFormat('en', { style: 'long', type: 'conjunction' })

type KnownProvider = Exclude<AgentProvider, AgentProvider.UNSPECIFIED>

const KNOWN_PROVIDERS: readonly KnownProvider[] = ALL_PROVIDERS.filter(
  (provider): provider is KnownProvider => provider !== AgentProvider.UNSPECIFIED,
)

function sortedProviderNames(providers: readonly KnownProvider[]): string[] {
  return [...new Set(
    providers
      .map(provider => PROVIDER_DISPLAY_NAME[provider])
      .filter((name): name is string => Boolean(name)),
  )].toSorted((a, b) => a.localeCompare(b))
}

export function providersWithoutSmartSentence(): string {
  const withoutSmartNames = sortedProviderNames(
    KNOWN_PROVIDERS.filter(provider => !PROVIDER_NEVER_ASKS_FOR_PERMISSION[provider] && !PROVIDER_HAS_SMART_PERMISSIONS[provider]),
  )
  const neverAskNames = sortedProviderNames(
    KNOWN_PROVIDERS.filter(provider => PROVIDER_NEVER_ASKS_FOR_PERMISSION[provider]),
  )
  const sentences: string[] = []
  if (withoutSmartNames.length > 0) {
    const list = oxfordListFormat.format(withoutSmartNames)
    sentences.push(withoutSmartNames.length === 1
      ? `${list} has no Smart permissions, so it starts with its own default.`
      : `${list} have no Smart permissions, so they start with their own default.`)
  }
  if (neverAskNames.length > 0) {
    const list = oxfordListFormat.format(neverAskNames)
    sentences.push(neverAskNames.length === 1
      ? `${list} always works without asking.`
      : `${list} always work without asking.`)
  }
  return sentences.join(' ')
}

interface RowSpec {
  readonly context: LaunchDefaultContext
  readonly title: string
  readonly help: () => JSX.Element
}

const ROWS: readonly RowSpec[] = [
  {
    context: 'newTabs',
    title: LAUNCH_DEFAULT_ROW_TITLES.newTabs,
    help: () => (
      <>
        {'The launcher, and '}
        <code class={styles.mono}>leapmux agent open</code>
      </>
    ),
  },
  {
    context: 'openedByAgents',
    title: LAUNCH_DEFAULT_ROW_TITLES.openedByAgents,
    help: () => 'For a part of its work, or as a reviewer',
  },
  {
    context: 'newAutomations',
    title: LAUNCH_DEFAULT_ROW_TITLES.newAutomations,
    help: () => 'Already selected in the form. Existing ones do not change.',
  },
]

type Availability
  = | { kind: 'ready' }
    | { kind: 'loading' }
    | { kind: 'blocked', reason: string }

function availabilityOf(
  status: AccountStoreStatus | undefined,
  hasConnectingWorker: boolean,
  memoryLoading: boolean,
): Availability {
  switch (status) {
    case AccountStoreStatus.READY:
      return { kind: 'ready' }
    case AccountStoreStatus.WAITS_FOR_FIRST_COPY:
    case AccountStoreStatus.WAITS_FOR_COPY:
      return { kind: 'blocked', reason: 'This machine waits for a copy from another machine, so it cannot change this now.' }
    case undefined:
      return hasConnectingWorker || memoryLoading
        ? { kind: 'loading' }
        : { kind: 'blocked', reason: 'No machine is online. Start one to change this.' }
    default:
      return { kind: 'loading' }
  }
}

function sameLaunchDefault(a: NormalizedLaunchDefault, b: NormalizedLaunchDefault): boolean {
  return a.provider === b.provider
    && a.model === b.model
    && a.effort === b.effort
    && a.permission === b.permission
}

function toAgentChoices(value: NormalizedLaunchDefault): AgentChoices {
  return {
    provider: value.provider,
    model: value.model,
    effort: value.effort,
    permissions: '',
  }
}

export const LaunchDefaults: Component = () => {
  const [drafts, setDrafts] = createSignal<Partial<Record<LaunchDefaultContext, NormalizedLaunchDefault>>>({})
  const [selectedCatalogWorkerId, setSelectedCatalogWorkerId] = createSignal<string | undefined>(undefined)

  const editSeq: Record<LaunchDefaultContext, number> = {
    newTabs: 0,
    openedByAgents: 0,
    newAutomations: 0,
  }
  const queued = new Map<LaunchDefaultContext, { value: NormalizedLaunchDefault, seq: number }>()
  let flushing = false
  let disposed = false
  onCleanup(() => {
    disposed = true
    queued.clear()
  })

  const source = () => accountStore.source()
  const onlineWorkers = createMemo(() => [...accountStore.levels().keys()])
  const catalogWorkerId = createMemo(() => {
    const picked = selectedCatalogWorkerId()
    const levels = accountStore.levels()
    if (picked && levels.has(picked))
      return picked
    return source()?.workerId ?? onlineWorkers()[0] ?? ''
  })
  const workerMenuOptions = createMemo(() =>
    onlineWorkers().map(workerId => ({
      value: workerId,
      label: machineName(workerId),
    })),
  )

  // Fetch provider catalog once for all three rows from the selected online Worker.
  const machine = useAvailableProviders(catalogWorkerId, () => catalogWorkerId() !== '')
  const catalogOf = (provider: AgentProvider) => machine.records()?.find(record => record.provider === provider)

  const hasConnectingWorker = createMemo(() =>
    [...accountStore.levels().values()].some(level => level.status === AccountStoreStatus.CONNECTING))
  const availability = createMemo(() =>
    availabilityOf(source()?.level.status, hasConnectingWorker(), memory()?.status().kind === 'loading'))
  const blockReason = () => {
    const current = availability()
    return current.kind === 'blocked' ? current.reason : undefined
  }
  const isDisabled = () => availability().kind !== 'ready'

  const valueOf = (context: LaunchDefaultContext): NormalizedLaunchDefault =>
    drafts()[context] ?? accountStore.launchDefaults()[context]

  const clearSettledDrafts = (sent: ReadonlyMap<LaunchDefaultContext, { value: NormalizedLaunchDefault, seq: number }>) => {
    setDrafts((prev) => {
      let changed = false
      const next = { ...prev }
      for (const [context, entry] of sent) {
        if (editSeq[context] === entry.seq && context in next) {
          delete next[context]
          changed = true
        }
      }
      return changed ? next : prev
    })
  }

  const flushQueue = async () => {
    if (flushing)
      return
    flushing = true
    try {
      while (queued.size > 0) {
        if (disposed)
          break
        const pendingBatch = new Map<LaunchDefaultContext, { value: NormalizedLaunchDefault, seq: number }>()
        const noops = new Map<LaunchDefaultContext, { value: NormalizedLaunchDefault, seq: number }>()
        const stored = accountStore.launchDefaults()
        for (const [context, entry] of queued) {
          if (sameLaunchDefault(entry.value, stored[context]))
            noops.set(context, entry)
          else
            pendingBatch.set(context, entry)
        }
        queued.clear()
        if (noops.size > 0)
          clearSettledDrafts(noops)
        if (pendingBatch.size === 0)
          continue

        const defaultsPatch: Partial<Record<LaunchDefaultContext, ReturnType<typeof create<typeof LaunchDefaultSchema>>>> = {}
        for (const [context, entry] of pendingBatch)
          defaultsPatch[context] = create(LaunchDefaultSchema, entry.value)

        let applied = false
        try {
          const changeId = generateId()
          const expectedChangeId = accountStore.launchDefaultsChangeId()
          await accountStore.call(async (workerId) => {
            const resp = await workerPrivate.setLaunchDefaults(workerId, {
              changeId,
              expectedChangeId,
              defaults: defaultsPatch,
            })
            batch(() => {
              if (resp.defaults)
                accountStore.applyLaunchDefaults(workerId, resp.defaults, resp.changeId)
              clearSettledDrafts(pendingBatch)
            })
            applied = true
          })
        }
        catch (err) {
          if (!disposed)
            showWarnToast(formatErrorMessage(err, 'Failed to save launch defaults.'))
        }
        finally {
          if (!applied)
            clearSettledDrafts(pendingBatch)
        }
      }
    }
    finally {
      flushing = false
    }
  }

  const commitRow = (context: LaunchDefaultContext, nextRow: NormalizedLaunchDefault) => {
    if (isDisabled() || sameLaunchDefault(nextRow, valueOf(context)))
      return
    const seq = ++editSeq[context]
    queued.set(context, { value: nextRow, seq })
    setDrafts(prev => ({ ...prev, [context]: nextRow }))
    void flushQueue()
  }

  const handleSelectAgentModel = (context: LaunchDefaultContext, provider: AgentProvider, model: string) => {
    const current = valueOf(context)
    const updated = withAgentAndModel(toAgentChoices(current), catalogOf(provider), provider, model)
    commitRow(context, {
      provider: updated.provider,
      model: updated.model,
      effort: updated.effort,
      permission: current.permission,
    })
  }

  const handleSelectEffort = (context: LaunchDefaultContext, effort: string) => {
    const current = valueOf(context)
    if (current.provider === AgentProvider.UNSPECIFIED)
      return
    commitRow(context, { ...current, effort })
  }

  const handleSelectPermission = (context: LaunchDefaultContext, permission: DefaultPermission) => {
    const current = valueOf(context)
    commitRow(context, { ...current, permission })
  }

  return (
    <div class={styles.editor}>
      <div class={styles.introRow}>
        <p class={styles.intro}>
          {'Defaults when neither you nor a role chooses otherwise. If the default agent is not installed on a Worker, LeapMux uses another available agent and keeps these permissions. '}
          <strong>Smart:</strong>
          {' a safety check of the agent decides what needs your approval. '}
          <strong>Bypass:</strong>
          {' runs without asking on each of your machines.'}
        </p>
        <Show when={onlineWorkers().length >= 2}>
          <div class={styles.catalogSwitcher}>
            <span class={styles.catalogLabel}>Models from</span>
            <SelectMenu
              options={workerMenuOptions()}
              value={catalogWorkerId()}
              ariaLabel="Models from"
              emptyLabel="No Worker"
              matchTriggerWidth={false}
              data-testid="launch-defaults-catalog-worker"
              optionTestIdPrefix="launch-defaults-catalog-worker"
              onChange={setSelectedCatalogWorkerId}
              trigger={triggerProps => (
                <AxisChipTrigger
                  triggerProps={triggerProps}
                  text={machineName(catalogWorkerId())}
                  tooltip={`Models from ${machineName(catalogWorkerId())}`}
                  ariaLabel={`Models from ${machineName(catalogWorkerId())}`}
                  mutable
                  size="bar"
                  testId="launch-defaults-catalog-worker-trigger"
                />
              )}
            />
          </div>
        </Show>
      </div>
      <div class={styles.rows}>
        <For each={ROWS}>
          {(row) => {
            const current = () => valueOf(row.context)
            const noAgent = () => current().provider === AgentProvider.UNSPECIFIED
            const catalog = createMemo(() => catalogOf(current().provider))
            const choices = createMemo(() => toAgentChoices(current()))
            return (
              <div class={styles.row} data-testid={`launch-defaults-${row.context}`}>
                <div class={styles.rowText}>
                  <span class={styles.rowTitle}>{row.title}</span>
                  <span class={styles.rowHelp}>{row.help()}</span>
                </div>
                <div class={styles.controlsRow}>
                  <div class={styles.chips}>
                    <LauncherModelPicker
                      provider={() => (noAgent() ? undefined : current().provider)}
                      modelId={() => current().model}
                      catalogs={() => machine.records() ?? []}
                      availableProviders={machine.providers}
                      loading={machine.loading()}
                      onRefresh={() => void machine.refreshWithCatalogs()}
                      refreshingProvider={machine.refreshingProvider}
                      onRefreshProviderCatalog={provider => void machine.refreshProviderCatalog(provider)}
                      workerId={() => catalogWorkerId() || undefined}
                      disabled={isDisabled()}
                      onSelect={(provider, model) => handleSelectAgentModel(row.context, provider, model ?? '')}
                      onClear={() => handleSelectAgentModel(row.context, AgentProvider.UNSPECIFIED, '')}
                    />
                    <ChoiceChip
                      label="Effort"
                      options={effortOptions(catalog(), choices())}
                      value={current().effort}
                      off={noAgent() ? NO_AGENT : undefined}
                      disabled={isDisabled()}
                      testId={`launch-defaults-${row.context}-effort`}
                      onChange={effort => handleSelectEffort(row.context, effort)}
                    />
                  </div>
                  <PillGroup<DefaultPermission>
                    label={row.title}
                    options={DEFAULT_PERMISSION_OPTIONS}
                    selectedKey={current().permission}
                    disabled={isDisabled()}
                    onSelect={permission => handleSelectPermission(row.context, permission)}
                  />
                </div>
              </div>
            )
          }}
        </For>
      </div>
      <Show when={blockReason()}>
        {reason => <p class={styles.statusHint} role="status">{reason()}</p>}
      </Show>
      <p class={styles.footer}>{providersWithoutSmartSentence()}</p>
    </div>
  )
}
