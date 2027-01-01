import type { Accessor, Component } from 'solid-js'
import type { CheckoutLaunchBinding } from './useLauncher'
import type { ParentChoice, TabPlacement } from '~/stores/draftTabs.store'
import type { Tab } from '~/stores/tab.types'
import { ChevronDown } from 'lucide-solid'
import { createEffect, createMemo, createSignal, Show, untrack } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { TabRef, TabRefIcons } from '~/components/common/EntityRef'
import { PillGroup } from '~/components/common/PillGroup'
import { SelectMenu } from '~/components/common/SelectMenu'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { canParentTab } from '~/stores/tab.types'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { fieldTriggerChevron, fullWidthFieldTrigger } from '~/styles/shared.css'
import * as styles from './TabParentPicker.css'

const placementOptions = [
  { key: 'top-level', label: 'Top-level' },
  { key: 'child', label: 'Child tab' },
] as const

export interface TabParentOptions {
  tabs: Accessor<readonly Tab[]>
  /** Full persisted or live choice; takes precedence over `defaultParentId`/`initialPlacement`/`initialParentUnavailable`. */
  initialChoice?: ParentChoice | undefined
  defaultParentId?: string | undefined
  initialPlacement?: TabPlacement | undefined
  reportMissingParent?: boolean
  initialParentUnavailable?: boolean
  onChoiceChange?: ((choice: ParentChoice, user: boolean) => void) | undefined
}

const tabTypes = {
  [TabType.UNSPECIFIED]: 'Tab',
  [TabType.AGENT]: 'Agent',
  [TabType.TERMINAL]: 'Terminal',
  [TabType.FILE]: 'File',
  [TabType.IMAGE]: 'Image',
  [TabType.ARTIFACT]: 'Artifact',
  [TabType.ARTIFACT_GROUP]: 'Artifact Group',
  [TabType.ARTIFACTS]: 'Artifacts Library',
  [TabType.BROWSER]: 'Browser',
  [TabType.USAGE]: 'Usage',
  [TabType.SIDE_CHATS]: 'Side Chats',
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
      ? workerInfoStore.getName(tab.workerId) || tab.workerId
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
  const isValidParent = (id: string | undefined) => Boolean(
    id && initial?.tabs().some(tab => tab.id === id && canParentTab(tab)),
  )
  let initPlacement: TabPlacement
  let initSelected = ''
  let initUnavailable = false
  if (initial?.initialChoice) {
    const c = initial.initialChoice
    initPlacement = c.placement
    if (c.placement === 'top-level') {
      const remembered = c.lastParentTabId ?? initial.defaultParentId
      initSelected = isValidParent(remembered)
        ? remembered!
        : ''
    }
    else if (c.status === 'unavailable') {
      initUnavailable = true
    }
    else if (c.status === 'selected') {
      if (isValidParent(c.tabId))
        initSelected = c.tabId
      else if (initial.reportMissingParent)
        initUnavailable = true
    }
  }
  else {
    initPlacement = initial?.initialPlacement ?? 'top-level'
    initSelected = isValidParent(initial?.defaultParentId)
      ? initial!.defaultParentId!
      : ''
    initUnavailable = Boolean(
      initial?.initialParentUnavailable
      || (initial?.reportMissingParent && initial.defaultParentId && !initSelected),
    )
  }

  const [placement, setParentPlacement] = createSignal<TabPlacement>(initPlacement)
  const [selected, setSelected] = createSignal(initSelected)
  const [unavailable, setUnavailable] = createSignal(initUnavailable)
  const parents = createMemo(() => options()?.tabs().filter(tab => canParentTab(tab)) ?? [])
  const parent = createMemo(() => parents().find(tab => tab.id === selected()))

  const currentChoice = (): ParentChoice => {
    if (placement() === 'top-level') {
      const last = selected()
      return last
        ? { placement: 'top-level', lastParentTabId: last }
        : { placement: 'top-level' }
    }
    if (unavailable())
      return { placement: 'child', status: 'unavailable' }
    const id = selected()
    return id
      ? { placement: 'child', status: 'selected', tabId: id }
      : { placement: 'child', status: 'unset' }
  }

  createEffect(() => {
    if (!selected() || parent())
      return
    setSelected('')
    if (placement() === 'child') {
      setUnavailable(true)
      options()?.onChoiceChange?.({ placement: 'child', status: 'unavailable' }, false)
    }
  })
  const choose = (id: string) => {
    setSelected(id)
    setUnavailable(false)
    options()?.onChoiceChange?.(currentChoice(), true)
  }
  return {
    placement,
    setPlacement(next: TabPlacement) {
      if (placement() === next)
        return
      setParentPlacement(next)
      if (next === 'top-level')
        setUnavailable(false)
      options()?.onChoiceChange?.(currentChoice(), true)
    },
    selected,
    unavailable,
    choice: currentChoice,
    parents,
    parent,
    choose,
    invalidate(id: string) {
      if (selected() === id) {
        setSelected('')
        if (placement() === 'child') {
          setUnavailable(true)
          options()?.onChoiceChange?.({ placement: 'child', status: 'unavailable' }, false)
        }
      }
    },
    markUnavailable() {
      setSelected('')
      setParentPlacement('child')
      setUnavailable(true)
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

export function useLaunchParentDraft(launch: CheckoutLaunchBinding, options: Accessor<TabParentOptions | undefined>) {
  const initialParent = untrack(() => launch.form.parent)
  const draft = createTabParentDraft(() => {
    const config = options()
    if (!config)
      return undefined
    return {
      ...config,
      initialChoice: initialParent,
      reportMissingParent: true,
      onChoiceChange: (choice, user) => {
        if (options())
          launch.edit({ parent: choice }, user)
      },
    }
  })
  // A parent can disappear while another mode owns the view. Persist that
  // loss on mount so returning to this mode requires an explicit choice.
  if (initialParent.placement === 'child' && initialParent.status === 'selected' && draft.unavailable()) {
    launch.edit({
      parent: { placement: 'child', status: 'unavailable' },
    }, false)
  }
  return draft
}

export type TabParentDraft = ReturnType<typeof createTabParentDraft>

export const TabParentPicker: Component<{
  draft: TabParentDraft
  disabled?: boolean | undefined
  hidePlacement?: boolean | undefined
  hideIssue?: boolean | undefined
}> = (props) => {
  const details = createMemo(() => parentDetails(props.draft.parents()))
  const options = createMemo(() =>
    props.draft.parents().map((tab) => {
      const label = tabDisplayLabel(tab)
      const detailText = details().get(tab.id) ?? ''
      return {
        value: tab.id,
        label,
        leading: () => <TabRefIcons tab={tab} size="xs" />,
        searchText: `${label} ${detailText} ${tab.id}`,
        detail: {
          text: () => details().get(tab.id) ?? '',
        },
      }
    }),
  )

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
            small
            onSelect={props.draft.setPlacement}
          />
        </div>
      </Show>
      <Show when={props.draft.placement() === 'child'}>
        <div class={styles.field}>
          <span class={styles.label}>Parent tab</span>
          <SelectMenu
            variant="field"
            ariaLabel="Parent tab choices"
            value={props.draft.selected()}
            onChange={props.draft.choose}
            options={options()}
            filter
            filterPlaceholder="Filter tabs"
            filterAriaLabel="Filter tabs"
            emptyLabel="No matching tabs"
            noMatchesLabel="No matching tabs"
            disabled={props.disabled ?? false}
            data-testid="tab-parent-picker-menu"
            trigger={trigger => (
              <button
                type="button"
                aria-label={props.draft.parent()
                  ? `Parent tab, ${tabDisplayLabel(props.draft.parent()!)}`
                  : 'Choose Parent Tab'}
                {...trigger}
                class={fullWidthFieldTrigger}
                disabled={props.disabled ?? false}
              >
                <Show
                  when={props.draft.parent()}
                  fallback={<ClippedText text="Choose a tab" />}
                >
                  {parent => (
                    <TabRef
                      tab={parent()}
                      label={tabDisplayLabel(parent())}
                      size="xs"
                      clipLabel
                    />
                  )}
                </Show>
                <ChevronDown size={16} class={fieldTriggerChevron} aria-hidden="true" />
              </button>
            )}
          />
        </div>
        <Show when={!props.hideIssue && props.draft.issue()}>
          <p class={styles.empty} role="status">{props.draft.issue()}</p>
        </Show>
      </Show>
    </div>
  )
}
