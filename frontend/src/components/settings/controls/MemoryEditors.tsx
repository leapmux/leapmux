import type { Component, JSX } from 'solid-js'
import type { AccountStoreMachine } from '~/generated/proto/leapmux/v1/account_store_pb'
import type { MemoryStore } from '~/stores/memory.store'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import Monitor from 'lucide-solid/icons/monitor'
import { createEffect, createMemo, createSignal, For, on, onCleanup, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { PillGroup } from '~/components/common/PillGroup'
import { ImportMemoriesDialog } from '~/components/memory/ImportMemoriesDialog'
import { machineName } from '~/components/memory/memoryNames'
import { blockOf } from '~/components/memory/memoryNotice'
import { openMemory } from '~/components/memory/memoryShell'
import { nextStartText } from '~/components/memory/MemorySwitchCard'
import { NoticeBox } from '~/components/memory/NoticeBox'
import { noAnswerText } from '~/components/memory/useMemoryWriter'
import { closePreferences } from '~/components/shell/UserMenuState'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import { MemoryMode } from '~/generated/proto/leapmux/v1/memory_pb'
import { formatErrorMessage } from '~/lib/errors'
import { pluralize } from '~/lib/plural'
import { generateId } from '~/lib/sync/id'
import { isUnconfirmed, memory } from '~/stores/memory.store'
import { errorText } from '~/styles/shared.css'
import * as styles from './MemoryEditors.css'
import { ToggleControl } from './ToggleControl'

/** Renders an editor over the store of the shell. The row is hidden without one. */
function withMemory(Editor: Component<{ store: MemoryStore }>): Component {
  return () => <Show keyed when={memory()}>{store => <Editor store={store} />}</Show>
}

type Settings = Parameters<MemoryStore['setSettings']>[0]

/**
 * Saves one setting of the memory. The control shows the new value while the machine works, and it goes back when the
 * machine refuses. After a missing answer, the same change goes out again, so nothing changes twice.
 */
function useSettingChange(store: MemoryStore) {
  const [pending, setPending] = createSignal<Settings>()
  const [problem, setProblem] = createSignal<string>()
  const [unconfirmed, setUnconfirmed] = createSignal<{ settings: Settings, changeId: string }>()

  const save = async (settings: Settings, changeId = generateId()) => {
    setPending(settings)
    setProblem(undefined)
    setUnconfirmed(undefined)
    try {
      await store.setSettings(settings, changeId)
    }
    catch (err) {
      if (isUnconfirmed(err)) {
        setProblem(noAnswerText(store, 'the setting'))
        setUnconfirmed({ settings, changeId })
      }
      else {
        setProblem(formatErrorMessage(err))
      }
    }
    finally {
      setPending(undefined)
    }
  }

  return {
    save,
    pending,
    block: () => blockOf(store.status()),
    /** What went wrong, below the control. */
    message: (): JSX.Element => (
      <Show when={problem()}>
        {text => (
          <div class={styles.controlRow} role="alert">
            <span class={errorText}>{text()}</span>
            <Show when={unconfirmed()}>
              {missing => <button type="button" class="outline small" onClick={() => void save(missing().settings, missing().changeId)}>Retry</button>}
            </Show>
          </div>
        )}
      </Show>
    ),
  }
}

const Switch: Component<{ store: MemoryStore }> = (props) => {
  // oxlint-disable-next-line solid/reactivity -- One store belongs to one mount.
  const change = useSettingChange(props.store)
  const enabled = () => change.pending()?.enabled ?? props.store.settings()?.enabled
  const [agents, setAgents] = createSignal(0)
  createEffect(on(() => props.store.settings()?.enabled, () => {
    let current = true
    onCleanup(() => {
      current = false
    })
    void props.store.agentsAtNextStart().then(count => current && setAgents(count))
  }))
  return (
    <div class={styles.editor}>
      <div class={styles.controlRow}>
        <ToggleControl
          ariaLabel="Shared memory"
          value={enabled()}
          disabled={change.block() !== undefined || change.pending() !== undefined}
          onChange={enabled => void change.save({ enabled })}
        />
        <Show when={change.block()}>{reason => <span class={styles.hint}>{reason()}</span>}</Show>
      </div>
      {change.message()}
      <Show when={nextStartText(agents())}>{text => <p class={styles.hint}>{text()}</p>}</Show>
    </div>
  )
}

const Mode: Component<{ store: MemoryStore }> = (props) => {
  // oxlint-disable-next-line solid/reactivity -- One store belongs to one mount.
  const change = useSettingChange(props.store)
  return (
    <div class={styles.editor}>
      <p class={styles.hint}>
        <strong>Smart:</strong>
        {' an agent asks you only when a person must decide, for example when a fact contradicts your rules. '}
        <strong>Bypass:</strong>
        {` agents save, change, and delete entries without asking. This does not change what they may run. In both modes, LeapMux refuses a secret that it recognizes, and you can undo each change for ${MEMORY_LIMITS.recoverDays} days.`}
      </p>
      <div class={styles.controlRow}>
        <PillGroup<MemoryMode | undefined>
          label="When an agent changes the memory"
          options={[{ key: MemoryMode.SMART, label: 'Smart' }, { key: MemoryMode.BYPASS, label: 'Bypass' }] as const}
          selectedKey={change.pending()?.mode ?? props.store.settings()?.mode}
          disabled={change.block() !== undefined || change.pending() !== undefined}
          onSelect={mode => mode !== undefined && void change.save({ mode })}
        />
        <Show when={change.block()}>{reason => <span class={styles.hint}>{reason()}</span>}</Show>
      </div>
      {change.message()}
    </div>
  )
}

const HOUR_MS = 60 * 60 * 1000

/** What the list says about a machine. An offline one has no status. */
export function machineStateText(machine: AccountStoreMachine, status: AccountStoreStatus | undefined, now: Date): string {
  if (machine.keyChanged)
    return 'Its key changed, so it gets nothing'
  if (status === AccountStoreStatus.WAITS_FOR_FIRST_COPY)
    return 'Waits for its first copy'
  if (status !== undefined) {
    return machine.upToDate
      ? 'Up to date'
      : 'Gets the last changes…'
  }
  const hours = machine.lastContactAt
    ? Math.floor((now.getTime() - timestampDate(machine.lastContactAt).getTime()) / HOUR_MS)
    : 0
  const since = hours < 1
    ? 'Offline'
    : `Offline for ${hours < 24 ? pluralize(hours, 'hour') : pluralize(Math.floor(hours / 24), 'day')}`
  // The Hub keeps the changes of 30 days. A machine that was away longer cannot continue from its copy.
  return !machine.hasCopy || hours >= MEMORY_LIMITS.recoverDays * 24
    ? `${since}. It gets a full copy when it is back.`
    : `${since}. It gets the changes when it is back.`
}

const Machines: Component<{ store: MemoryStore }> = (props) => {
  // The section asks when it opens, and again when a machine reports something new.
  createEffect(on(() => props.store.levels(), () => void props.store.refreshMachines()))
  const online = createMemo(() => new Set(props.store.workers().filter(worker => worker.online).map(worker => worker.id)))
  const isOffline = () => props.store.status().kind === 'offline'
  const states = createMemo(() => new Map(props.store.machines().map(machine => [machine.workerId, machine])))
  const byState = (a: string, b: string) => Number(online().has(b)) - Number(online().has(a)) || machineName(a).localeCompare(machineName(b))
  const ids = createMemo(() => {
    const known = isOffline() || states().size === 0
      ? props.store.workers().map(worker => worker.id)
      : [...states().keys()]
    return known.toSorted(byState)
  })
  return (
    <div class={styles.editor}>
      <Show when={isOffline()}>
        <NoticeBox>No machine is online, so LeapMux cannot say which ones are up to date.</NoticeBox>
      </Show>
      <ul class={styles.machines} aria-label="Machines">
        <For each={ids()}>
          {id => (
            <li class={styles.machine}>
              <Icon icon={Monitor} size="sm" />
              <span class={styles.machineName}>{machineName(id)}</span>
              <Show when={!isOffline() && states().get(id)}>
                {machine => <span class={styles.machineState}>{machineStateText(machine(), props.store.levels().get(id)?.status, new Date())}</span>}
              </Show>
            </li>
          )}
        </For>
      </ul>
    </div>
  )
}

const Import: Component<{ store: MemoryStore }> = (props) => {
  const [open, setOpen] = createSignal(false)
  return (
    <div class={styles.editor}>
      <button type="button" class="outline" onClick={() => setOpen(true)}>Import Their Memories…</button>
      <Show when={open()}>
        <ImportMemoriesDialog store={props.store} onClose={() => setOpen(false)} />
      </Show>
    </div>
  )
}

export const MemorySwitchEditor = withMemory(Switch)
export const MemoryModeEditor = withMemory(Mode)
export const MemoryMachinesEditor = withMemory(Machines)
export const MemoryImportEditor = withMemory(Import)

/** Opens the memory view in the place of Preferences. */
export const MemoryEntriesEditor: Component = () => (
  <div class={styles.editor}>
    <button
      type="button"
      class="outline"
      onClick={() => {
        closePreferences()
        openMemory()
      }}
    >
      Open Memory…
    </button>
  </div>
)
