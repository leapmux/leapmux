import type { Component } from 'solid-js'
import type { RoleAgentDraft } from '~/components/shell/agentChoices'
import type { AvailableAgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { createMemo, createSignal, createUniqueId, For, Show } from 'solid-js'
import {
  DropdownMenu,
  DropdownMenuDivider,
  DropdownMenuItemContent,
  DropdownMenuSectionHeader,
} from '~/components/common/DropdownMenu'
import { moreHorizontalTrigger } from '~/components/common/moreHorizontalTrigger'
import { SubMenu } from '~/components/common/SubMenu'
import { extraOptionGroups, SYSTEM_OPTIONS, systemLabel } from '~/components/shell/agentChoices'
import { OptionalProviderOptionSubmenu } from '~/components/shell/ProviderOptionSubmenu'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { machineName } from './memoryNames'
import * as styles from './RoleAgentRow.css'

export interface RoleAgentMenuProps {
  draft: RoleAgentDraft
  index: number
  total: number
  catalog: AvailableAgentProvider | undefined
  workers: readonly Worker[]
  disabled?: boolean | undefined
  onChangeOption: (optionId: string, value: string) => void
  onChangeWorkers: (workers: string[]) => void
  onChangeSystems: (systems: string[]) => void
  onMove: (delta: -1 | 1) => void
}

/** The `…` menu of one agent row: extra program options, machine/system limits, and move actions. */
export const RoleAgentMenu: Component<RoleAgentMenuProps> = (props) => {
  const patternInputId = createUniqueId()
  const [patternText, setPatternText] = createSignal('')
  // Keep custom patterns seen in this row so unchecking one leaves the row available to re-check.
  const [extraPatterns, setExtraPatterns] = createSignal<string[]>([])

  const extraGroups = createMemo(() => extraOptionGroups(props.catalog, props.draft, props.draft.options))

  const knownMachines = createMemo(() =>
    props.workers.map(worker => ({
      name: machineName(worker.id),
      online: worker.online,
    })),
  )

  const machineEntries = createMemo(() => {
    const seen = new Set<string>()
    const rows: { name: string, offline: boolean }[] = []
    for (const machine of knownMachines()) {
      if (!machine.name || seen.has(machine.name))
        continue
      seen.add(machine.name)
      rows.push({ name: machine.name, offline: !machine.online })
    }
    for (const custom of [...props.draft.workers, ...extraPatterns()]) {
      if (!custom || seen.has(custom))
        continue
      seen.add(custom)
      rows.push({ name: custom, offline: false })
    }
    return rows
  })

  const toggleWorker = (name: string) => {
    const current = props.draft.workers
    if (current.includes(name)) {
      if (!knownMachines().some(m => m.name === name) && !extraPatterns().includes(name))
        setExtraPatterns(prev => [...prev, name])
      props.onChangeWorkers(current.filter(item => item !== name))
    }
    else if (current.length < MEMORY_LIMITS.roleLimitsMax) {
      props.onChangeWorkers([...current, name])
    }
  }

  const addPattern = () => {
    const trimmed = patternText().trim()
    if (!trimmed)
      return
    setPatternText('')
    if (!extraPatterns().includes(trimmed))
      setExtraPatterns(prev => [...prev, trimmed])
    if (!props.draft.workers.includes(trimmed) && props.draft.workers.length < MEMORY_LIMITS.roleLimitsMax)
      props.onChangeWorkers([...props.draft.workers, trimmed])
  }

  const toggleSystem = (value: string) => {
    const current = props.draft.systems
    props.onChangeSystems(
      current.includes(value)
        ? current.filter(item => item !== value)
        : [...current, value],
    )
  }

  const machinesDetail = () => props.draft.workers.length === 0
    ? 'Any'
    : props.draft.workers.join(', ')

  const systemsDetail = () => props.draft.systems.length === 0
    ? 'Any'
    : props.draft.systems.map(systemLabel).join(', ')

  return (
    <DropdownMenu
      aria-label="More Agent Options"
      data-testid={`role-agent-menu-${props.index}`}
      trigger={moreHorizontalTrigger({
        'title': 'More Agent Options',
        'data-testid': `role-agent-more-${props.index}`,
      })}
    >
      <Show when={extraGroups().length > 0}>
        <DropdownMenuSectionHeader>Options</DropdownMenuSectionHeader>
        <For each={extraGroups()}>
          {group => (
            <OptionalProviderOptionSubmenu
              label={group.label}
              options={group.options}
              value={props.draft.options[group.id] ?? ''}
              testIdPrefix={`role-agent-${props.index}-opt-${group.id}`}
              onSelect={value => props.onChangeOption(group.id, value)}
            />
          )}
        </For>
      </Show>

      <DropdownMenuSectionHeader>Can start on</DropdownMenuSectionHeader>
      <SubMenu
        as="div"
        label={<DropdownMenuItemContent label="Machines" detail={machinesDetail()} />}
        aria-label="Machines"
        data-testid={`role-agent-machines-${props.index}`}
        popoverTestId={`role-agent-machines-popover-${props.index}`}
      >
        <div class={styles.subPanel}>
          <div class={styles.subTitle}>Machines</div>
          <div class={styles.checkList}>
            <For each={machineEntries()}>
              {entry => (
                <label class={styles.checkRow}>
                  <input
                    type="checkbox"
                    class={styles.checkInput}
                    checked={props.draft.workers.includes(entry.name)}
                    disabled={props.disabled || (!props.draft.workers.includes(entry.name) && props.draft.workers.length >= MEMORY_LIMITS.roleLimitsMax)}
                    onChange={() => toggleWorker(entry.name)}
                  />
                  <span class={styles.checkLabel}>{entry.name}</span>
                  <Show when={entry.offline}>
                    <span class={styles.offlineTag}>Offline</span>
                  </Show>
                </label>
              )}
            </For>
          </div>
          <hr class={styles.subDivider} />
          <div class={styles.patternSection}>
            <label class={styles.patternLabel} for={patternInputId}>Add a name with *</label>
            <input
              id={patternInputId}
              type="text"
              class={styles.patternInput}
              placeholder="gpu-*"
              value={patternText()}
              disabled={props.disabled || props.draft.workers.length >= MEMORY_LIMITS.roleLimitsMax}
              data-testid={`role-agent-machine-pattern-${props.index}`}
              onInput={e => setPatternText(e.currentTarget.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault()
                  e.stopPropagation()
                  addPattern()
                }
              }}
            />
            <p class={styles.patternHint}>Without a choice, each machine is possible.</p>
          </div>
        </div>
      </SubMenu>

      <SubMenu
        as="div"
        label={<DropdownMenuItemContent label="Systems" detail={systemsDetail()} />}
        aria-label="Systems"
        data-testid={`role-agent-systems-${props.index}`}
        popoverTestId={`role-agent-systems-popover-${props.index}`}
      >
        <div class={styles.subPanel}>
          <div class={styles.subTitle}>Systems</div>
          <div class={styles.checkList}>
            <For each={SYSTEM_OPTIONS}>
              {option => (
                <label class={styles.checkRow}>
                  <input
                    type="checkbox"
                    class={styles.checkInput}
                    checked={props.draft.systems.includes(option.value)}
                    disabled={props.disabled}
                    onChange={() => toggleSystem(option.value)}
                  />
                  <span class={styles.checkLabel}>{option.label}</span>
                </label>
              )}
            </For>
          </div>
        </div>
      </SubMenu>

      <Show when={props.total >= 2}>
        <DropdownMenuDivider />
        <button
          type="button"
          role="menuitem"
          disabled={props.disabled || props.index === 0}
          data-testid={`role-agent-move-up-${props.index}`}
          onClick={() => props.onMove(-1)}
        >
          Move Up
        </button>
        <button
          type="button"
          role="menuitem"
          disabled={props.disabled || props.index === props.total - 1}
          data-testid={`role-agent-move-down-${props.index}`}
          onClick={() => props.onMove(1)}
        >
          Move Down
        </button>
      </Show>
    </DropdownMenu>
  )
}
