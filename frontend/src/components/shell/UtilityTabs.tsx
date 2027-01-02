import type { Accessor } from 'solid-js'
import type { SearchController } from './createSearchController'
import type { OverviewOverlayProps, OverviewSelection } from './OverviewOverlay'
import type { AutomationTabViewProps } from '~/components/automation/AutomationTabView'
import type { MemoryTabViewProps } from '~/components/memory/MemoryTabView'
import type { MemoryStore } from '~/stores/memory.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { Tab, UtilityTab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabView } from '~/stores/tabView'
import { createEffect, createMemo, createRenderEffect, createSignal, For, on, onCleanup, onMount, Show, untrack } from 'solid-js'
import { createStore } from 'solid-js/store'
import { knownAutomation } from '~/components/automation/automationShell'
import { PreviousAttemptTranscript } from '~/components/chat/PreviousAttemptDialog'
import { createLazySurface } from '~/components/common/lazySurface'
import { SearchExperience } from '~/components/search/SearchExperience'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { startOverviewVisit } from '~/stores/digest.store'
import { createSearchStore } from '~/stores/search.store'
import { isUtilityTabType } from '~/stores/tab.types'
import * as styles from './AppShell.css'
import { OverviewOverlay } from './OverviewOverlay'

const MemoryTabView = createLazySurface<MemoryTabViewProps>({
  load: async () => (await import('~/components/memory/MemoryTabView')).MemoryTabView,
  loadingMessage: 'Loading Memory…',
  unavailableMessage: 'Memory is unavailable.',
  keepMounted: true,
})
const AutomationTabView = createLazySurface<AutomationTabViewProps>({
  load: async () => (await import('~/components/automation/AutomationTabView')).AutomationTabView,
  loadingMessage: 'Loading the Automation…',
  unavailableMessage: 'The Automation is unavailable.',
  keepMounted: true,
})

type Guard = () => Promise<boolean>
type RegisterGuard = (guard: Guard) => () => void

/** A tile owns the location. The open tab owns the editor, including while a split or a layout change replaces the tile. */
export function createUtilityPanes() {
  const [slots, setSlots] = createSignal(new Map<string, HTMLElement>())
  const guards = new Map<string, Guard>()
  function attach(key: string, slot: HTMLElement) {
    setSlots(current => new Map(current).set(key, slot))
    onCleanup(() => {
      setSlots((current) => {
        if (current.get(key) !== slot)
          return current
        const next = new Map(current)
        next.delete(key)
        return next
      })
    })
  }
  function register(id: string, guard: Guard) {
    guards.set(id, guard)
    return () => {
      if (guards.get(id) === guard)
        guards.delete(id)
    }
  }
  return { slots, attach, register, guard: (id: string) => guards.get(id) }
}

interface UtilityTabsProps {
  panes: ReturnType<typeof createUtilityPanes>
  view: TabView
  metadata: TabMetadataStore
  memory: MemoryStore
  repoGitStore: ReturnType<typeof createRepoGitStore>
  search: SearchController
  overview: Pick<OverviewOverlayProps, 'workers' | 'workspaceTitle' | 'workspaceCount' | 'working' | 'attention' | 'onJump' | 'onInterrupt'>
}

function isUtilityTab(tab: Tab | undefined): tab is UtilityTab {
  return !!tab && isUtilityTabType(tab.type)
}

export function UtilityTabs(props: UtilityTabsProps) {
  // Mount on the first visit. A workspace can leave the warm layout cache while its edits still belong to this window.
  const visited = createMemo<string[]>((previous) => {
    const live = new Set(previous.filter(key => props.view.get(key)))
    for (const key of props.panes.slots().keys()) {
      if (props.view.get(key))
        live.add(key)
    }
    return [...live]
  }, [])
  return (
    <For each={visited()}>
      {(key) => {
        const initial = untrack(() => props.view.get(key))
        if (!isUtilityTab(initial))
          return null
        const slot = createMemo(() => props.panes.slots().get(key))
        const pane = (
          <div role="tabpanel" id={`panel-${initial.id}`} class={styles.tilePane}>
            {renderUtility(props, initial, () => !!slot(), guard => props.panes.register(initial.id, guard))}
          </div>
        ) as HTMLDivElement
        createRenderEffect(() => {
          const target = slot()
          if (target)
            target.append(pane)
          else
            pane.remove()
        })
        onCleanup(() => pane.remove())
        return null
      }}
    </For>
  )
}

function renderUtility(props: UtilityTabsProps, tab: UtilityTab, visible: Accessor<boolean>, register: RegisterGuard) {
  const meta = () => props.metadata.get(tab.id)
  switch (tab.type) {
    case TabType.MEMORY: {
      const empty = {}
      return <MemoryTabView store={props.memory} target={meta()?.memoryTarget ?? empty} visible={visible()} registerCloseGuard={register} />
    }
    case TabType.AUTOMATION: {
      const id = () => meta()?.automationId
      const workerId = tab.workerId
      if (!workerId)
        return <p role="status">The Worker is unavailable.</p>
      const name = () => knownAutomation({ workerId, automationId: id() ?? '' })?.automation.name || 'Automation'
      return (
        <Show when={id()} keyed fallback={<p role="status">Waiting for the Automation…</p>}>
          {automationId => (
            <AutomationTabView
              automation={{ automationId, workspaceId: tab.workspaceId, workerId, name: name() }}
              visible={visible()}
              repoGitStore={props.repoGitStore}
              registerCloseGuard={register}
              target={meta()?.automationTarget}
            />
          )}
        </Show>
      )
    }
    case TabType.PREVIOUS_ATTEMPT: {
      const target = createMemo(() => {
        const agentId = meta()?.attemptAgentId
        return agentId && tab.workerId
          ? { ...meta()?.attemptTarget, agentId, workerId: tab.workerId }
          : undefined
      })
      return (
        <Show when={target()} keyed fallback={<p role="status">Waiting for the transcript…</p>}>
          {attempt => <PreviousAttemptTranscript {...attempt} />}
        </Show>
      )
    }
    case TabType.SEARCH: {
      const store = createSearchStore({
        seed: untrack(() => meta()?.searchSeed),
        getContext: () => props.search.readSearchContext(tab.workspaceId),
      })
      props.search.registerTab(tab.id, store)
      onMount(() => {
        if (store.rawQuery().trim())
          void store.runSearchNow()
      })
      return (
        <SearchExperience
          mode="tab"
          store={store}
          workers={props.search.workerOptions()}
          onOpenHit={hit => props.search.handleOpenHit(hit, { query: store.rawQuery() })}
        />
      )
    }
    case TabType.OVERVIEW: {
      const now = Date.now()
      const initial = untrack(() => meta()?.overviewTarget)
      const [selection, setSelection] = createStore<OverviewSelection>(initial
        ? { ...initial }
        : {
            scope: 'current',
            interval: 'last',
            openedAt: now,
            lastVisit: startOverviewVisit(now),
          })
      createEffect(on(() => meta()?.overviewTarget, (next) => {
        if (next)
          setSelection(next)
      }, { defer: true }))
      return (
        <OverviewOverlay
          {...props.overview}
          inTab
          open={visible()}
          workspaceId={tab.workspaceId}
          selection={selection}
          onScopeChange={scope => setSelection('scope', scope)}
          onIntervalChange={interval => setSelection('interval', interval)}
          onClose={() => {}}
        />
      )
    }
  }
}
