import type { Projection } from '~/lib/layout'
import type { WorkerMetaSyncRegistry } from '~/lib/workerMetaSync'
import type { QuakeTerminalStore } from '~/stores/quakeTerminal.store'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabStatusStore } from '~/stores/tabStatus.store'
import type { TabTunnelStore } from '~/stores/tabTunnel.store'
import type { DetachedTerminal, TabView } from '~/stores/tabView'
import { createMemo } from 'solid-js'
import { useFocusInvariant } from '~/components/shell/useFocusInvariant'
import { createLayoutProjectionMemo, getLayoutBridge } from '~/lib/layout'
import { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import { createLayoutStore } from '~/stores/layout.store'
import { createQuakeTerminalStore } from '~/stores/quakeTerminal.store'
import { createTabMetadataStore } from '~/stores/tabMetadata.store'
import { createTabSelectionStore } from '~/stores/tabSelection.store'
import { createTabStatusStore } from '~/stores/tabStatus.store'
import { createTabTunnelStore } from '~/stores/tabTunnel.store'
import { createTabView } from '~/stores/tabView'
import { createTilePlacement } from '~/stores/tilePlacement'
import { createWorkerOnlineStore } from '~/stores/workerOnline.store'

/**
 * The store bundle AppShell builds, for tests.
 *
 * Mirrors the production wiring in one place so a change to how the projection
 * feeds the stores doesn't have to be re-applied across every spec. Call inside
 * `withTestLayoutBridge` + `createRoot`.
 *
 * `equals: false` on the state accessor ensures every reactive snapshot update
 * propagates to downstream memos.
 */
export interface TestTabStores {
  view: TabView
  workerOnline: ReturnType<typeof createWorkerOnlineStore>
  metadata: TabMetadataStore
  statuses: TabStatusStore
  tunnels: TabTunnelStore
  selection: TabSelectionStore
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore: ReturnType<typeof createFloatingWindowStore>
  projection: () => Projection | null
}

/**
 * The state + projection memo pair, in ONE place.
 *
 * Every factory below needs it, and the state accessor's `equals: false` is
 * exactly the kind of detail that survives in one copy and quietly not the
 * other. Exported because specs that build a single store directly need the
 * same wiring.
 *
 * The projection half goes through `createProjectionMemo`, the same factory the
 * shell uses, so the `ProjectionCache` and its lifecycle cannot differ here.
 * That is not an optimisation the harness may skip: the cache is what makes an
 * unchanged workspace / tab / subtree keep its object identity across ticks,
 * which several stores' `equals` guards and `<For>` keying depend on. A double
 * without it would exercise a reactive graph the app never runs.
 */
export function projectionMemo() {
  const bridge = getLayoutBridge()
  const state = createMemo(() => bridge?.speculativeState() ?? null, undefined, { equals: false })
  return {
    state,
    projection: createLayoutProjectionMemo(state),
  }
}

export function createTestTabStores(
  workspaceId: string,
  /**
   * The shells behind the quake panels, for a test that must drive
   * one. They exist on a worker but not in the Hub layout, so a caller
   * supplies them directly.
   */
  detachedTerminals?: () => readonly DetachedTerminal[],
  /**
   * Optional workspace mutability predicate forwarded into `createTabView`
   * (returning `false` models an archived workspace where local view-mode
   * overrides apply).
   */
  isWorkspaceMutatable?: (workspaceId: string) => boolean,
  metaSync?: WorkerMetaSyncRegistry,
): TestTabStores {
  const { state, projection } = projectionMemo()
  const metadata = createTabMetadataStore()
  const statuses = createTabStatusStore()
  const workerOnline = createWorkerOnlineStore()
  const view = createTabView({
    isWorkerOnline: workerOnline.isOnline,
    projection,
    state,
    metadata,
    statuses,
    ...(detachedTerminals !== undefined
      ? { detachedTerminals }
      : {}),
    ...(isWorkspaceMutatable !== undefined
      ? { isWorkspaceMutatable }
      : {}),
    ...(metaSync !== undefined
      ? { metaSync }
      : {}),
  })
  const selection = createTabSelectionStore(view, metadata)
  const placement = createTilePlacement()
  const layoutStore = createLayoutStore({
    placement,
    getWorkspaceId: () => workspaceId,
    projection,
  })
  const floatingWindowStore = createFloatingWindowStore({
    placement,
    getWorkspaceId: () => workspaceId,
    projection,
  })
  // Part of the production wiring, and easy to leave out because it returns
  // nothing: `layout.store` deliberately does NOT enforce the focus invariant
  // itself (see its own note), so without this the double is the one
  // configuration in which a focused tile can survive its own tile tree. A spec
  // that closes a tile, merges into an heir, or drops a floating window would
  // then assert on a focus value the real shell repairs.
  useFocusInvariant({ layoutStore, floatingWindowStore })
  return {
    view,
    workerOnline,
    metadata,
    statuses,
    tunnels: createTabTunnelStore(),
    selection,
    layoutStore,
    floatingWindowStore,
    projection,
  }
}

/**
 * A layout store wired to the installed test bridge's workspace.
 *
 * Layout tests drive the store through real layout commands against `withTestLayoutBridge`, whose
 * seeded workspace id is `ws-test` unless overridden — so the store only needs
 * to know which workspace to project, and reads its tree from the same shared
 * projection AppShell uses.
 */
export function createTestLayoutStore(workspaceId = 'ws-test') {
  const { projection } = projectionMemo()
  return createLayoutStore({
    getWorkspaceId: () => workspaceId,
    projection,
  })
}

/**
 * A floating-window store wired the way production wires it, from the installed
 * test bridge's own workspace.
 *
 * The store derives its windows from the shared projection rather than walking
 * the raw state itself, so a spec that built it with an ad-hoc projection would
 * be testing a different object than the app runs.
 */
export function createTestFloatingWindowStore(workspaceId?: string) {
  const { projection } = projectionMemo()
  const bridge = getLayoutBridge()
  return createFloatingWindowStore({
    getWorkspaceId: () => workspaceId ?? bridge?.workspaceId() ?? null,
    projection,
  })
}

/**
 * A real quake-terminal store with inert dependencies, for the hooks that now
 * take one.
 *
 * The REAL store rather than a fake: it is a plain reactive container with no
 * I/O of its own until something opens a panel, so a double would only be a
 * second implementation to keep in step.
 */
export function createTestQuakeStore(view?: TabView): QuakeTerminalStore {
  return createQuakeTerminalStore({
    metadata: createTabMetadataStore(),
    tabForKey: key => view?.findTabInWorkingDir(key.workerId, key.workingDir),
    closeDelayMs: () => 0,
    isWorkspaceMutatable: () => true,
  })
}
