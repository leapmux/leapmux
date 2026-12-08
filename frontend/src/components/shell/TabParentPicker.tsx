import type { Accessor, Component } from 'solid-js'
import type { Tab } from '~/stores/tab.types'
import { ChevronDown } from 'lucide-solid'
import { createEffect, createMemo, createSignal, For, Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { PillGroup } from '~/components/common/PillGroup'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { canParentTab } from '~/stores/tab.types'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { fieldTriggerChevron } from '~/styles/shared.css'
import * as styles from './TabParentPicker.css'

type Placement = 'top-level' | 'child'
const placementOptions = [
  { key: 'top-level', label: 'Top-level' },
  { key: 'child', label: 'Child tab' },
] as const

export interface TabParentOptions {
  tabs: Accessor<readonly Tab[]>
  defaultParentId?: string | undefined
  initialPlacement?: Placement | undefined
}

const tabTypes = {
  [TabType.UNSPECIFIED]: 'Tab',
  [TabType.AGENT]: 'Agent',
  [TabType.TERMINAL]: 'Terminal',
  [TabType.FILE]: 'File',
  [TabType.IMAGE]: 'Image',
  [TabType.ARTIFACT]: 'Artifact',
  [TabType.ARTIFACTS]: 'Artifacts Library',
  [TabType.BROWSER]: 'Browser',
} satisfies Record<TabType, string>

function parentDetails(tabs: readonly Tab[]) {
  const tileNumbers = new Map<string, number>()
  for (const tab of tabs) {
    if (tab.tileId && !tileNumbers.has(tab.tileId))
      tileNumbers.set(tab.tileId, tileNumbers.size + 1)
  }
  const details = new Map<string, string>()
  const groups = new Map<string, Tab[]>()
  for (const tab of tabs) {
    const worker = tab.workerId
      ? workerInfoStore.workerInfo(tab.workerId)?.name || tab.workerId
      : ''
    const detail = [
      tabTypes[tab.type],
      tab.workingDir || tab.gitToplevel,
      worker,
      tab.tileId
        ? `Tile ${tileNumbers.get(tab.tileId)}`
        : '',
    ].filter(Boolean).join(' · ')
    details.set(tab.id, detail)
    const key = JSON.stringify([
      tabDisplayLabel(tab),
      detail,
    ])
    const group = groups.get(key)
    if (group)
      group.push(tab)
    else
      groups.set(key, [tab])
  }
  for (const group of groups.values()) {
    if (group.length > 1) {
      for (const tab of group)
        details.set(tab.id, `${details.get(tab.id)} · ${tab.id}`)
    }
  }
  return details
}

export function createTabParentDraft(options: Accessor<TabParentOptions | undefined>) {
  const initial = options()
  const initialParentId = initial?.defaultParentId
    && initial.tabs().some(tab => tab.id === initial.defaultParentId && canParentTab(tab))
    ? initial.defaultParentId
    : ''
  const [placement, setPlacement] = createSignal<Placement>(initial?.initialPlacement ?? 'top-level')
  const [selected, setSelected] = createSignal(initialParentId)
  const [unavailable, setUnavailable] = createSignal(false)
  const parents = createMemo(() => options()?.tabs().filter(tab => canParentTab(tab)) ?? [])
  const parent = createMemo(() => parents().find(tab => tab.id === selected()))
  createEffect(() => {
    if (!selected() || parent())
      return
    setSelected('')
    setUnavailable(true)
  })
  const choose = (id: string) => {
    setSelected(id)
    setUnavailable(false)
  }
  return {
    placement,
    setPlacement,
    selected,
    parents,
    parent,
    choose,
    invalidate(id: string) {
      if (selected() === id) {
        setSelected('')
        setUnavailable(true)
      }
    },
    issue: () => placement() === 'child' && !parent()
      ? (unavailable()
          ? 'The selected parent is unavailable. Choose another tab.'
          : 'Choose a parent tab.')
      : undefined,
    parentTabId: () => placement() === 'child'
      ? selected() || undefined
      : undefined,
  }
}

export type TabParentDraft = ReturnType<typeof createTabParentDraft>

export const TabParentPicker: Component<{
  draft: TabParentDraft
  disabled?: boolean | undefined
  hidePlacement?: boolean | undefined
}> = (props) => {
  const [query, setQuery] = createSignal('')
  let panel: HTMLElement | undefined
  let search: HTMLInputElement | undefined
  const details = createMemo(() => parentDetails(props.draft.parents()))
  const matches = createMemo(() => {
    const term = query().trim().toLocaleLowerCase()
    return props.draft.parents().filter(tab =>
      `${tabDisplayLabel(tab)} ${details().get(tab.id)} ${tab.id}`.toLocaleLowerCase().includes(term),
    )
  })

  return (
    <div class={styles.fields}>
      <Show when={!props.hidePlacement}>
        <div class={styles.field}>
          <span class={styles.label}>Placement</span>
          <PillGroup
            label="Placement"
            options={placementOptions}
            selectedKey={props.draft.placement()}
            disabled={props.disabled ?? false}
            onSelect={props.draft.setPlacement}
          />
        </div>
      </Show>
      <Show when={props.draft.placement() === 'child'}>
        <div class={styles.field}>
          <span class={styles.label}>Parent tab</span>
          <DropdownMenu
            as="div"
            aria-label="Parent tab choices"
            class={styles.menu}
            matchTriggerWidth
            popoverRef={(value) => { panel = value }}
            trigger={trigger => (
              <button
                type="button"
                aria-label={props.draft.parent()
                  ? `Parent tab, ${tabDisplayLabel(props.draft.parent()!)}`
                  : 'Choose parent tab'}
                {...trigger}
                class={styles.trigger}
                disabled={props.disabled ?? false}
                onClick={() => {
                  trigger.onClick()
                  setQuery('')
                  queueMicrotask(() => search?.focus())
                }}
              >
                <ClippedText text={props.draft.parent()
                  ? tabDisplayLabel(props.draft.parent()!)
                  : 'Choose a tab'}
                />
                <ChevronDown size={16} class={fieldTriggerChevron} aria-hidden="true" />
              </button>
            )}
          >
            <input
              ref={(element) => { search = element }}
              type="search"
              aria-label="Filter tabs"
              placeholder="Filter tabs"
              value={query()}
              onInput={event => setQuery(event.currentTarget.value)}
              onKeyDown={(event) => {
                if (event.key === 'ArrowDown') {
                  event.preventDefault()
                  panel?.querySelector<HTMLElement>('[role="menuitemradio"]')?.focus()
                }
              }}
            />
            <For each={matches()} fallback={<p class={styles.empty}>No matching tabs</p>}>
              {tab => (
                <DropdownMenuCheckableItem
                  kind="radio"
                  label={tabDisplayLabel(tab)}
                  detail={() => details().get(tab.id) ?? ''}
                  checked={props.draft.selected() === tab.id}
                  onSelect={() => {
                    props.draft.choose(tab.id)
                    panel?.hidePopover()
                  }}
                />
              )}
            </For>
          </DropdownMenu>
        </div>
        <Show when={props.draft.issue()}>
          <p class={styles.empty} role="status">{props.draft.issue()}</p>
        </Show>
      </Show>
    </div>
  )
}
