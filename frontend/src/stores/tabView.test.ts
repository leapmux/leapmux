import type { Tab } from './tab.types'
import type { TabMetadataStore } from './tabMetadata.store'
import type { LayoutState, Projection } from '~/lib/layout'
import type { TestLayoutBridgeHandle } from '~/test-support/layoutBridge'
import type { createTestLayoutStore } from '~/test-support/tabStores'

/// <reference types="vitest/globals" />
import { create } from '@bufbuild/protobuf'
import { createComputed, createEffect, createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { AgentActivityState, AgentProvider, AgentStatus, QueuedInputDispatch } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ComputerSessionMode } from '~/generated/proto/leapmux/v1/computer_pb'
import { LayoutCommandSchema, NodeKind, SetTabAttentionModeCommandSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { TabAttentionMode, TabDisplayMode, TabFileDiffBase, TabFileViewMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { TabAttentionKind, TabAttentionStateSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { KEY_TAB_TITLES, localStorageSet, setStorageAccountForTests } from '~/lib/browserStorage'
import { getLayoutBridge } from '~/lib/layout'
import { addTestTab, installTestLayoutBridge, seedWorkspace, withTestLayoutBridge } from '~/test-support/layoutBridge'
import { createTestTabStores, projectionMemo } from '~/test-support/tabStores'
import { createAgentActivityStore } from './agentActivity.store'
import { tabDisplayLabel, tabKey } from './tab.helpers'
import { createTabMetadataStore, liveTabIds, tabPayloadMetadata } from './tabMetadata.store'
import { createTabStatusStore } from './tabStatus.store'
import { createTabView } from './tabView'
import { buildCloseTileCommand } from './tileOps'

function patchTab(
  harness: TestLayoutBridgeHandle,
  tabId: string,
  patch: Partial<LayoutState['tabs'][string]>,
) {
  harness.mutateConfirmed((state) => {
    const existing = state.tabs[tabId]
    if (!existing)
      return state
    return {
      ...state,
      tabs: {
        ...state.tabs,
        [tabId]: {
          ...existing,
          ...patch,
        },
      },
    }
  })
}

function removeTab(harness: TestLayoutBridgeHandle, tabId: string) {
  harness.mutateConfirmed((state) => {
    const tabs = { ...state.tabs }
    delete tabs[tabId]
    return { ...state, tabs }
  })
}

function removeNode(harness: TestLayoutBridgeHandle, nodeId: string) {
  harness.mutateConfirmed((state) => {
    const nodes = { ...state.nodes }
    delete nodes[nodeId]
    return { ...state, nodes }
  })
}

function splitTwoLeaves(harness: TestLayoutBridgeHandle, parentId: string, leftId: string, rightId: string) {
  harness.mutateConfirmed(state => ({
    ...state,
    nodes: {
      ...state.nodes,
      [parentId]: {
        ...state.nodes[parentId]!,
        kind: NodeKind.SPLIT,
        ratios: [0.5, 0.5],
      },
      [leftId]: {
        nodeId: leftId,
        workspaceId: state.nodes[parentId]?.workspaceId ?? harness.workspaceId,
        parentId,
        kind: NodeKind.LEAF,
        direction: 0,
        ratios: [],
        gridRows: 0,
        gridCols: 0,
        rowRatios: [],
        colRatios: [],
        position: 'N',
      },
      [rightId]: {
        nodeId: rightId,
        workspaceId: state.nodes[parentId]?.workspaceId ?? harness.workspaceId,
        parentId,
        kind: NodeKind.LEAF,
        direction: 0,
        ratios: [],
        gridRows: 0,
        gridCols: 0,
        rowRatios: [],
        colRatios: [],
        position: 'V',
      },
    },
  }))
}

/**
 * What the join buys, stated as behaviour.
 *
 * Two of these were impossible before: the tab store held only the active
 * workspace and every other workspace was a snapshot refreshed on switch. A
 * remote change to an inactive workspace reached nothing, and switching
 * workspaces cleared and refetched.
 */

function mountView() {
  const metadata = createTabMetadataStore()
  // `projectionMemo` rather than a local copy of it: it holds the state accessor's
  // load-bearing `equals: false` AND the `ProjectionCache` in the one place the
  // shell wires them, and `placedTabs`' short-circuit only exists because the
  // cache keeps `renderedTabs` identity-stable. A hand-rolled projection here
  // would be a different reactive graph than the app runs.
  const { state, projection } = projectionMemo()
  const view = createTabView({
    projection,
    state,
    metadata,
    statuses: createTabStatusStore(),
  })
  return { view, metadata }
}

describe('tabView title of a Computer tab', () => {
  it('shows the title of the Worker, and until then the name of the Worker when this client knows it', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        const [name, setName] = createSignal('')
        const metadata = createTabMetadataStore()
        const { state, projection } = projectionMemo()
        const view = createTabView({ projection, state, metadata, statuses: createTabStatusStore(), workerName: id => id === 'w1' ? name() : '' })
        addTestTab({ type: TabType.COMPUTER, id: 'c1', tileId: harness.rootTileId, position: 'a', workerId: 'w1' })
        const title = () => tabDisplayLabel(view.getComputerTab('c1')!)
        expect(title()).toBe('Computer')
        setName('imac')
        expect(title()).toBe('imac · Computer')
        const fromWorker = (title: string) => metadata.patchPayload('c1', tabPayloadMetadata({
          kind: 'computer',
          workingDir: '',
          workerId: 'w1',
          mode: ComputerSessionMode.PHYSICAL,
          displayId: '',
          ownerTabId: '',
          boundAgentId: '',
          title,
        }))
        fromWorker('imac · Display 1')
        expect(title()).toBe('imac · Display 1')
        fromWorker('studio · Display 2')
        expect(title()).toBe('studio · Display 2')
        // The metadata goes away with the Worker. The last title stays, also when the name of the Worker is known.
        expect(metadata.getCachedTitle('c1')).toBe('studio · Display 2')
        dispose()
      })
    })
  })
})

// The companion shells behind the quake panels. They exist on a worker but not
// in the Hub layout, so they must be reachable by the terminal DATA path and by
// nothing else -- every placement-shaped lookup has to keep refusing them, or
// one turns up in the tab strip.
describe('tabView detached terminals', () => {
  function mountWithDetached(detachedId = 'q1') {
    const metadata = createTabMetadataStore()
    const { state, projection } = projectionMemo()
    const view = createTabView({
      projection,
      state,
      metadata,
      statuses: createTabStatusStore(),
      detachedTerminals: () => [
        { id: detachedId, workerId: 'w1', workspaceId: 'ws-1' },
      ],
    })
    return { view, metadata }
  }

  it('resolves a detached terminal through the narrowed terminal lookup', () => {
    withTestLayoutBridge(() => {
      createRoot((dispose) => {
        const { view, metadata } = mountWithDetached()
        metadata.patch('q1', { title: 'Quake' })

        const tab = view.getTerminalTab('q1')
        expect(tab?.id).toBe('q1')
        expect(tab?.workerId).toBe('w1')
        expect(tab?.title).toBe('Quake')
        expect(tab?.tileId, 'a companion has no placement').toBeFalsy()
        dispose()
      })
    })
  })

  it('keeps a detached terminal out of every placement-shaped lookup', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        const { view } = mountWithDetached()

        expect(view.all().map(t => t.id)).not.toContain('q1')
        expect(view.forWorkspace(harness.workspaceId).map(t => t.id)).not.toContain('q1')
        expect(view.forTile(harness.rootTileId).map(t => t.id)).not.toContain('q1')
        expect(view.mruOrder(harness.workspaceId).map(t => t.id)).not.toContain('q1')
        expect(view.getById(TabType.TERMINAL, 'q1')).toBeUndefined()
        expect(view.get(tabKey({ type: TabType.TERMINAL, id: 'q1' }))).toBeUndefined()
        dispose()
      })
    })
  })

  // `createMemo` runs its body once at CREATION time to collect dependencies,
  // so this accessor is called from inside `createTabView` -- before the line
  // after it runs. A store built AFTER the view therefore reads `undefined`
  // here and the whole shell fails to mount, which is exactly what happened.
  //
  // Pinned as a property of the view rather than left to the call site to
  // remember: the next thing to feed this input has to be constructed first.
  it('asks for its detached terminals while it is being created', () => {
    withTestLayoutBridge(() => {
      createRoot((dispose) => {
        let askedDuringConstruction = false
        let constructed = false
        createTabView({
          projection: projectionMemo().projection,
          state: projectionMemo().state,
          metadata: createTabMetadataStore(),
          statuses: createTabStatusStore(),
          detachedTerminals: () => {
            if (!constructed)
              askedDuringConstruction = true
            return []
          },
        })
        constructed = true
        expect(askedDuringConstruction).toBe(true)
        dispose()
      })
    })
  })

  // The SAME id in both families, which is the only shape that tests a
  // precedence: with two different ids the assertion holds however the two
  // branches are ordered.
  it('finds a placed terminal before a detached one', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        const { view } = mountWithDetached('t1')
        addTestTab({
          type: TabType.TERMINAL,
          id: 't1',
          tileId: harness.rootTileId,
          position: 'a',
        })

        const tab = view.getTerminalTab('t1')
        expect(tab?.tileId).toBe(harness.rootTileId)
        expect(tab?.workerId, 'the placed row wins on every field, not only the tile').not.toBe('w1')
        dispose()
      })
    })
  })

  it('exposes every companion as a list, for the sweeps that need one', () => {
    withTestLayoutBridge(() => {
      createRoot((dispose) => {
        const { view, metadata } = mountWithDetached()
        metadata.patch('q1', { title: 'Quake' })

        expect(view.detachedTerminalTabs().map(t => t.id)).toEqual(['q1'])
        expect(view.detachedTerminalTabs()[0]?.title).toBe('Quake')
        expect(view.all().map(t => t.id), 'and never through the placed list').not.toContain('q1')
        dispose()
      })
    })
  })
})

describe('tabView', () => {
  it('renders tabs for a workspace that is not the active one', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        seedWorkspace(harness, 'ws-other', 'other-root')
        const { view } = mountView()

        addTestTab({
          type: TabType.AGENT,
          id: 'a-here',
          tileId: harness.rootTileId,
          position: 'M',
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'a-there',
          tileId: 'other-root',
          position: 'M',
        })

        // No notion of "active" anywhere in the view -- both answer.
        expect(view.forWorkspace(harness.workspaceId).map(t => t.id)).toEqual(['a-here'])
        expect(view.forWorkspace('ws-other').map(t => t.id)).toEqual(['a-there'])
        dispose()
      })
    })
  })

  it('reflects a change to a workspace nobody is looking at', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        seedWorkspace(harness, 'ws-other', 'other-root')
        const { view } = mountView()
        addTestTab({
          type: TabType.AGENT,
          id: 'a-there',
          tileId: 'other-root',
          position: 'M',
        })
        expect(view.forWorkspace('ws-other')).toHaveLength(1)

        // A remote client moves that tab into the OTHER workspace. Under the
        // old split this reached a frozen snapshot and changed nothing until
        // the user switched in.
        patchTab(harness, 'a-there', { tileId: harness.rootTileId, workspaceId: harness.workspaceId })

        expect(view.forWorkspace('ws-other')).toHaveLength(0)
        expect(view.forWorkspace(harness.workspaceId).map(t => t.id)).toEqual(['a-there'])
        dispose()
      })
    })
  })

  // A quake terminal belongs to a DIRECTORY, so `findTabInWorkingDir` answers
  // three questions with one tab: which workspace refuses a cold open, which
  // row carries a background shell's badge, and whether the directory is still
  // in use. Two of those need a tab the user can REACH.
  //
  // Ranking by MRU alone put the badge inside a collapsed archived section and
  // refused a cold open that a live tab in the same directory allows -- and
  // archiving a workspace rooted at a checkout makes its tab the MRU winner
  // straight away, so this is the state the archive action itself produces.
  it('prefers a tab in a reachable workspace over a more recent archived one', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        seedWorkspace(harness, 'ws-archived', 'archived-root')
        const metadata = createTabMetadataStore()
        const { state, projection } = projectionMemo()
        const view = createTabView({
          projection,
          state,
          metadata,
          statuses: createTabStatusStore(),
          isWorkspaceMutatable: workspaceId => workspaceId !== 'ws-archived',
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'a-live',
          tileId: harness.rootTileId,
          position: 'M',
          workerId: 'wkr-1',
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'a-archived',
          tileId: 'archived-root',
          position: 'M',
          workerId: 'wkr-1',
        })
        metadata.patch('a-live', { workingDir: '/repo' })
        metadata.touchMru('a-live')
        // The MORE recent of the two, which is what makes this a preference
        // rather than a tie-break.
        metadata.patch('a-archived', { workingDir: '/repo' })
        metadata.touchMru('a-archived')

        expect(view.findTabInWorkingDir('wkr-1', '/repo')?.id).toBe('a-live')
        dispose()
      })
    })
  })

  // The other half, and why this is a preference and not a filter: with no
  // reachable tab the archived one must still resolve, so the cold open is
  // refused in the workspace the user is actually in rather than silently
  // doing nothing.
  it('still answers with an archived tab when it is the only one', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        const metadata = createTabMetadataStore()
        const { state, projection } = projectionMemo()
        const view = createTabView({
          projection,
          state,
          metadata,
          statuses: createTabStatusStore(),
          isWorkspaceMutatable: () => false,
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'a-archived',
          tileId: harness.rootTileId,
          position: 'M',
          workerId: 'wkr-1',
        })
        metadata.patch('a-archived', { workingDir: '/repo' })
        metadata.touchMru('a-archived')

        expect(view.findTabInWorkingDir('wkr-1', '/repo')?.id).toBe('a-archived')
        dispose()
      })
    })
  })

  it('carries worker metadata that the Hub layout does not have', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        const { view, metadata } = mountView()
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'M',
          workerId: 'wkr-1',
        })
        metadata.patch('a1', {
          title: 'My Agent',
          gitToplevel: '/repo',
          queuedInputDispatch: QueuedInputDispatch.STEER,
          rootAgentId: 'root-1',
        })

        const tab = view.getAgentTab('a1')!
        // Placement from the projection...
        expect(tab.tileId).toBe(harness.rootTileId)
        expect(tab.workerId).toBe('wkr-1')
        expect(tab.workspaceId).toBe(harness.workspaceId)
        // ...metadata from the store, joined on tab id.
        expect(tab.title).toBe('My Agent')
        expect(tab.gitToplevel).toBe('/repo')
        expect(tab.queuedInputDispatch).toBe(QueuedInputDispatch.STEER)
        expect(tab.rootAgentId).toBe('root-1')
        dispose()
      })
    })
  })

  // `assemble` copies each metadata field by hand, and `satisfies Complete<AgentTab>`
  // makes a forgotten field a compile error. This test states the same contract at
  // run time: it patches every field the AGENT arm reads and asserts each arrives.
  it('copies every agent metadata field onto the assembled tab', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        const { view, metadata } = mountView()
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'M',
          workerId: 'wkr-1',
        })
        metadata.patch('a1', {
          title: 'Agent One',
          attentionEvent: { kind: 'input', at: 1 },
          workingDir: '/repo/sub',
          createdAt: '2026-01-02T03:04:05Z',
          gitToplevel: '/repo',
          agentProvider: AgentProvider.CLAUDE_CODE,
          agentStatus: AgentStatus.ACTIVE,
          agentSessionId: 'sess-1',
          optionValues: { model: 'opus' },
          optionGroups: [],
          startupError: 'boom',
          startupMessage: 'starting',
          parentAgentId: 'parent-1',
          acceptsMessages: true,
          acceptsInterrupt: true,
          queuedInputDispatch: QueuedInputDispatch.STEER,
          rootAgentId: 'root-1',
        })

        const tab = view.getAgentTab('a1')!
        expect(tab.type).toBe(TabType.AGENT)
        expect(tab.id).toBe('a1')
        expect(tab.workspaceId).toBe(harness.workspaceId)
        expect(tab.tileId).toBe(harness.rootTileId)
        expect(tab.position).toBe('M')
        expect(tab.workerId).toBe('wkr-1')
        expect(tab.title).toBe('Agent One')
        expect(tab.hasNotification).toBe(true)
        expect(tab.workingDir).toBe('/repo/sub')
        expect(tab.createdAt).toBe('2026-01-02T03:04:05Z')
        expect(tab.gitToplevel).toBe('/repo')
        expect(tab.agentProvider).toBe(AgentProvider.CLAUDE_CODE)
        expect(tab.agentStatus).toBe(AgentStatus.ACTIVE)
        expect(tab.agentSessionId).toBe('sess-1')
        expect(tab.optionValues).toEqual({ model: 'opus' })
        expect(tab.optionGroups).toEqual([])
        expect(tab.startupError).toBe('boom')
        expect(tab.startupMessage).toBe('starting')
        expect(tab.parentAgentId).toBe('parent-1')
        expect(tab.acceptsMessages).toBe(true)
        expect(tab.acceptsInterrupt).toBe(true)
        expect(tab.queuedInputDispatch).toBe(QueuedInputDispatch.STEER)
        expect(tab.rootAgentId).toBe('root-1')
        dispose()
      })
    })
  })

  it('copies every browser metadata field onto the assembled tab', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        const { view, metadata } = mountView()
        addTestTab({
          type: TabType.BROWSER,
          id: 'b1',
          tileId: harness.rootTileId,
          position: 'M',
          workerId: 'wkr-1',
        })

        const unhydrated = view.getBrowserTab('b1')!
        expect(unhydrated.type).toBe(TabType.BROWSER)
        expect(unhydrated.url).toBeUndefined()
        expect(unhydrated.ownerTabId).toBeUndefined()
        expect(unhydrated.boundAgentId).toBeUndefined()
        expect(unhydrated.networkWorkerId).toBeUndefined()

        metadata.patch('b1', {
          workingDir: '/repo',
          browserUrl: 'http://localhost:5173/settings',
          browserOwnerTabId: 'agent-1',
          browserBoundAgentId: 'agent-2',
          browserNetworkWorkerId: 'wkr-route',
        })

        const tab = view.getBrowserTab('b1')!
        expect(tab.id).toBe('b1')
        expect(tab.workspaceId).toBe(harness.workspaceId)
        expect(tab.workerId).toBe('wkr-1')
        expect(tab.workingDir).toBe('/repo')
        expect(tab.url).toBe('http://localhost:5173/settings')
        expect(tab.ownerTabId).toBe('agent-1')
        expect(tab.boundAgentId).toBe('agent-2')
        expect(tab.networkWorkerId).toBe('wkr-route')
        dispose()
      })
    })
  })

  // A tab whose tile is not in the projection yet must stay put rather than
  // blink out. The hub now orders a split's frames so this cannot happen for
  // the routine case, but a tile tombstoned by another client mid-flight, or
  // frames crossing different sockets, still produce it.
  it('holds a tab in place while its new tile has not materialized', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        const { view, metadata } = mountView()
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'M',
        })
        metadata.patch('a1', { title: 'My Agent' })
        expect(view.forWorkspace(harness.workspaceId)).toHaveLength(1)

        // The snapshot holds the tab, but not the node of its new tile.
        patchTab(harness, 'a1', { tileId: 'cell-not-yet-materialized' })

        const tabs = view.forWorkspace(harness.workspaceId)
        expect(tabs).toHaveLength(1)
        // Held at its last resolved tile, with its metadata intact.
        expect(tabs[0]?.tileId).toBe(harness.rootTileId)
        expect(tabs[0]?.title).toBe('My Agent')
        dispose()
      })
    })
  })

  // Control for the case above: a tab that genuinely leaves must not be held
  // forever by the placement memory.
  it('drops a tombstoned tab rather than holding it', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        const { view } = mountView()
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'M',
        })
        expect(view.forWorkspace(harness.workspaceId)).toHaveLength(1)

        patchTab(harness, 'a1', { tileId: 'gone' })
        removeTab(harness, 'a1')

        expect(view.forWorkspace(harness.workspaceId)).toHaveLength(0)
        dispose()
      })
    })
  })

  /**
   * The join must not propagate on ticks that changed nothing about tabs.
   *
   * `state` notifies on EVERY change of the layout state, and a tile drag
   * enqueues one command per coalesced pointermove. The
   * old tab store absorbed this for free by being a fine-grained store; the
   * join needs `placedTabs`' structural `equals`, or every drag frame hands
   * `assembled` a fresh array whose own output array is then fresh too, so
   * `byWorkspace` re-groups and re-sorts every tab in the account and
   * `byKey` / `byTile` rebuild behind it.
   */
  describe('propagation', () => {
    const flush = () => new Promise<void>(queueMicrotask)

    it('does not re-run consumers on a tick that leaves every placement unchanged', async () => {
      await withTestLayoutBridge(async (harness) => {
        const dispose = createRoot((d) => {
          const { view } = mountView()
          addTestTab({
            type: TabType.AGENT,
            id: 'a1',
            tileId: harness.rootTileId,
            position: 'a',
          })

          let runs = 0
          createEffect(() => {
            void view.forWorkspace(harness.workspaceId).length
            runs++
          })
          return {
            d,
            view,
            runs: () => runs,
          }
        })
        await flush()
        const baseline = dispose.runs()
        expect(baseline, 'the effect must have run at least once').toBeGreaterThan(0)

        // 20 state changes that touch no tab, as a geometry-only drag produces.
        for (let i = 0; i < 20; i++)
          harness.mutateConfirmed(state => ({ ...state }))
        await flush()

        expect(dispose.runs()).toBe(baseline)
        dispose.d()
      })
    })

    it('still propagates a real placement change', async () => {
      await withTestLayoutBridge(async (harness) => {
        const h = createRoot((d) => {
          const { view } = mountView()
          addTestTab({
            type: TabType.AGENT,
            id: 'a1',
            tileId: harness.rootTileId,
            position: 'a',
          })

          let runs = 0
          createEffect(() => {
            void view.forWorkspace(harness.workspaceId).map(t => t.position).join(',')
            runs++
          })
          return {
            d,
            view,
            runs: () => runs,
          }
        })
        await flush()
        const baseline = h.runs()

        addTestTab({
          type: TabType.AGENT,
          id: 'a2',
          tileId: harness.rootTileId,
          position: 'b',
        })
        await flush()

        expect(h.runs()).toBeGreaterThan(baseline)
        expect(h.view.forWorkspace(harness.workspaceId)).toHaveLength(2)
        h.d()
      })
    })

    /**
     * Consumers iterate with `<For>`, which keys by item IDENTITY. An
     * unchanged tab must therefore come back as the SAME object, or every
     * recompute tears down and re-creates every row: DOM churn on each
     * metadata write, and a detached element under anything holding a
     * reference — a drag in flight, a `boundingBox()` read, a focused input.
     */
    it('hands back the same object for a tab that did not change', async () => {
      await withTestLayoutBridge(async (harness) => {
        const h = createRoot((d) => {
          const { view, metadata } = mountView()
          addTestTab({
            type: TabType.AGENT,
            id: 'a1',
            tileId: harness.rootTileId,
            position: 'a',
          })
          addTestTab({
            type: TabType.AGENT,
            id: 'a2',
            tileId: harness.rootTileId,
            position: 'b',
          })
          return { d, view, metadata }
        })
        await flush()
        const before = h.view.forWorkspace(harness.workspaceId)
        expect(before.map(t => t.id)).toEqual(['a1', 'a2'])

        // Touch only a2; a1 must survive with its identity intact.
        h.metadata.patch('a2', { title: 'Renamed' })
        await flush()

        const after = h.view.forWorkspace(harness.workspaceId)
        expect(after[1]?.title, 'the memo really did re-run').toBe('Renamed')
        expect(after[0], 'the untouched tab is the same object').toBe(before[0])
        h.d()
      })
    })

    it('keeps identity across a tick that changes nothing at all', async () => {
      await withTestLayoutBridge(async (harness) => {
        const h = createRoot((d) => {
          const { view } = mountView()
          addTestTab({
            type: TabType.AGENT,
            id: 'a1',
            tileId: harness.rootTileId,
            position: 'a',
          })
          return { d, view }
        })
        await flush()
        const before = h.view.forWorkspace(harness.workspaceId)[0]

        for (let i = 0; i < 5; i++)
          harness.mutateConfirmed(state => ({ ...state }))
        await flush()

        expect(h.view.forWorkspace(harness.workspaceId)[0]).toBe(before)
        h.d()
      })
    })

    /**
     * The commit echo, end to end.
     *
     * An LWW write storing the value already there, under a newer HLC, replaces
     * the register object, so `ProjectionCache.tab` misses on its INPUTS and
     * rebuilds the row. Two layers then have to agree that nothing happened: the
     * cache value-compares the rebuilt row and keeps the previous one, and
     * `placedTabs`' `samePlacements` would still absorb a fresh array if it did
     * not. This asserts the outcome both exist for -- had either let it through,
     * every per-tab computation would be disposed and rebuilt and `<For>` would
     * tear down the tab strip and the sidebar tree.
     */
    it('does not re-key a tab when a same-value register rewrite lands', async () => {
      await withTestLayoutBridge(async (harness) => {
        const h = createRoot((d) => {
          const { view } = mountView()
          addTestTab({
            type: TabType.AGENT,
            id: 'a1',
            tileId: harness.rootTileId,
            position: 'a',
            workerId: 'wkr-1',
          })
          addTestTab({
            type: TabType.AGENT,
            id: 'a2',
            tileId: harness.rootTileId,
            position: 'b',
          })
          return { d, view }
        })
        await flush()
        const before = h.view.forWorkspace(harness.workspaceId)
        expect(before.map(t => t.id)).toEqual(['a1', 'a2'])

        // Re-write `worker_id` with the value it already holds. The register
        // object is replaced, so the projection rebuilds a1's row byte-identical.
        for (let i = 0; i < 5; i++)
          patchTab(harness, 'a1', { workerId: 'wkr-1' })
        await flush()

        const after = h.view.forWorkspace(harness.workspaceId)
        expect(after[0]?.workerId, 'the value is what it always was').toBe('wkr-1')
        expect(after[0], 'and the rewrite re-keyed nothing').toBe(before[0])
        expect(after[1]).toBe(before[1])
        h.d()
      })
    })

    /**
     * The HELD half of the same guarantee, and the one the projection cache
     * cannot supply.
     *
     * A held tab's row is not a `RenderedTab` the projection handed out -- it is
     * synthesized here from `lastResolved` plus the tab's live registers. Minting
     * a fresh object for it on every walk would re-key `mapArray`, which disposes
     * that tab's computation and hands `<For>` a new `Tab` with byte-identical
     * fields, remounting the row: an in-flight drag on it drops and a focused
     * rename input loses its caret.
     *
     * The trigger is an UNRELATED tab moving, because that is what swaps the
     * whole `placedTabs` array and so re-keys every item in it.
     */
    it('hands back the same object for a held tab when an unrelated tab moves', async () => {
      await withTestLayoutBridge(async (harness) => {
        const h = createRoot((d) => {
          const { view } = mountView()
          splitTwoLeaves(harness, harness.rootTileId, 'tile-b', 'tile-c')
          addTestTab({
            type: TabType.AGENT,
            id: 'held',
            tileId: 'tile-b',
            position: 'a',
          })
          addTestTab({
            type: TabType.AGENT,
            id: 'mover',
            tileId: 'tile-b',
            position: 'b',
          })
          return { d, view }
        })
        await flush()

        // Point `held` at a tile nobody has a record of: the genuinely
        // unorderable case, so the join holds it at its last placement.
        patchTab(harness, 'held', { tileId: 'not-yet' })
        await flush()
        const before = h.view.getById(TabType.AGENT, 'held')
        expect(before, 'the tab is held, not dropped').toBeDefined()
        expect(before?.tileId).toBe('tile-b')

        // An idle tick must not disturb it either.
        harness.mutateConfirmed(state => ({ ...state }))
        await flush()
        expect(h.view.getById(TabType.AGENT, 'held'), 'idle tick').toBe(before)

        // Now move the OTHER tab, which swaps the whole placement array.
        patchTab(harness, 'mover', { tileId: 'tile-c' })
        await flush()
        expect(h.view.getById(TabType.AGENT, 'mover')?.tileId, 'the move really landed').toBe('tile-c')
        expect(h.view.getById(TabType.AGENT, 'held'), 'the held tab is the same object').toBe(before)
        h.d()
      })
    })

    // Metadata is the other half of the join, and it is a separate store --
    // consumers subscribe to it through `assemble`, not through `placedTabs`.
    // The equality guard must not swallow a title arriving from a worker.
    it('propagates a metadata-only change', async () => {
      await withTestLayoutBridge(async (harness) => {
        const h = createRoot((d) => {
          const { view, metadata } = mountView()
          addTestTab({
            type: TabType.AGENT,
            id: 'a1',
            tileId: harness.rootTileId,
            position: 'a',
          })

          let seen: string | undefined
          createEffect(() => {
            seen = view.forWorkspace(harness.workspaceId)[0]?.title
          })
          return {
            d,
            metadata,
            seen: () => seen,
          }
        })
        await flush()
        expect(h.seen()).toBeUndefined()

        h.metadata.patch('a1', { title: 'Renamed' })
        await flush()

        expect(h.seen()).toBe('Renamed')
        h.d()
      })
    })
  })

  /**
   * The projection collapses a SPLIT that has one live child, rendering the
   * child under the SPLIT's node id. The child's own NodeRecord is untouched,
   * so a tab still names the child in its `tile_id` -- and used to render on no
   * tile at all: alive, untombstoned, invisible. Closing a grid next to an
   * agent made the agent vanish until the tree was split again.
   */
  describe('single-child SPLIT collapse', () => {
    function twoTiles(layoutStore: ReturnType<typeof createTestLayoutStore>) {
      const right = layoutStore.splitTile('root', 'horizontal')!
      const left = layoutStore.getAllTileIds().find(id => id !== right)!
      return { left, right }
    }

    it('keeps a tab rendered when its sibling GRID is removed', () => {
      createRoot((dispose) => {
        installTestLayoutBridge({ workspaceId: 'ws', rootTileId: 'root' })
        const { view, layoutStore } = createTestTabStores('ws')
        const { left, right } = twoTiles(layoutStore)
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: left,
          position: 'a',
          workerId: 'w',
        })

        const { gridId } = layoutStore.makeGrid(right, 2, 2)
        // The structural close of a grid submits the ops that tombstone the grid and its cells.
        const bridge = getLayoutBridge()!
        bridge.enqueue(buildCloseTileCommand(bridge.speculativeState()!, gridId, { recursive: true }))

        expect(view.getById(TabType.AGENT, 'a1'), 'the tab is still alive').toBeDefined()
        const rendered = layoutStore.getAllTileIds().flatMap(id => view.forTile(id).map(t => t.id))
        expect(rendered).toContain('a1')
        dispose()
      })
    })

    it('keeps a tab rendered when its sibling tile is closed', () => {
      createRoot((dispose) => {
        installTestLayoutBridge({ workspaceId: 'ws', rootTileId: 'root' })
        const { view, layoutStore } = createTestTabStores('ws')
        const { left, right } = twoTiles(layoutStore)
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: left,
          position: 'a',
          workerId: 'w',
        })

        getLayoutBridge()!.enqueue(buildCloseTileCommand(getLayoutBridge()!.speculativeState()!, right))

        const tiles = layoutStore.getAllTileIds()
        expect(tiles).toHaveLength(1)
        // The length assertion proves the slot; ?? '' is the type-level guard alone.
        expect(view.forTile(tiles[0] ?? '').map(t => t.id)).toEqual(['a1'])
        dispose()
      })
    })

    it('keeps a tab rendered through NESTED collapses', () => {
      // Two levels of single-child SPLIT: the alias chain has to resolve
      // transitively or the tab lands on an intermediate id nothing renders.
      createRoot((dispose) => {
        installTestLayoutBridge({ workspaceId: 'ws', rootTileId: 'root' })
        const { view, layoutStore } = createTestTabStores('ws')
        const outerRight = layoutStore.splitTile('root', 'horizontal')!
        const outerLeft = layoutStore.getAllTileIds().find(id => id !== outerRight)!
        const innerRight = layoutStore.splitTile(outerLeft, 'vertical')!
        const innerLeft = layoutStore.getAllTileIds().find(id => id !== outerRight && id !== innerRight)!
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: innerLeft,
          position: 'a',
          workerId: 'w',
        })

        getLayoutBridge()!.enqueue(buildCloseTileCommand(getLayoutBridge()!.speculativeState()!, innerRight))
        getLayoutBridge()!.enqueue(buildCloseTileCommand(getLayoutBridge()!.speculativeState()!, outerRight))

        expect(view.getById(TabType.AGENT, 'a1'), 'the tab is still alive').toBeDefined()
        const rendered = layoutStore.getAllTileIds().flatMap(id => view.forTile(id).map(t => t.id))
        expect(rendered).toContain('a1')
        dispose()
      })
    })
  })

  /**
   * The hold-in-place compensates for ONE thing: a tile id this client has no
   * record of, because the snapshot does not hold its node.
   * Everything else the projection leaves out of `renderedTabs`, it left out on
   * purpose — a live SPLIT tile is not a leaf, so its tabs are owned but not
   * rendered. Holding those would override the projection with a stale
   * placement and re-assert a tab on a tile the projection says it is not on.
   */
  describe('deliberate projection drops are not held', () => {
    it('does not re-render a tab whose tile a peer tombstoned', () => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          const { view } = mountView()
          addTestTab({
            type: TabType.AGENT,
            id: 'a1',
            tileId: harness.rootTileId,
            position: 'a',
          })
          expect(view.all().map(t => t.id), 'resolves first, so it has a held placement').toEqual(['a1'])

          // Turning the root into a non-leaf drops the tab deliberately.
          harness.mutateConfirmed(state => ({
            ...state,
            nodes: {
              ...state.nodes,
              [harness.rootTileId]: {
                ...state.nodes[harness.rootTileId]!,
                kind: NodeKind.SPLIT,
              },
            },
          }))

          expect(view.all().map(t => t.id), 'the projection dropped it on purpose')
            .toEqual([])
          dispose()
        })
      })
    })
  })

  /**
   * `assemble` reads a tab's metadata row plus ~20 tracked fields. Running it for
   * every tab in the account inside ONE computation is what made a single
   * `metadata.patch` cost 0.750ms at 300 tabs; one computation per tab is what
   * bounds it. Counting the metadata reads is how that is observable at all --
   * object identity was already preserved by the cache this replaced, so an
   * identity assertion cannot tell the two apart.
   */
  describe('per-tab scoping', () => {
    const flush = () => new Promise<void>(queueMicrotask)

    /** Wrap `metadata` so every `get(tabId)` is recorded. */
    function countingMetadata() {
      const inner = createTabMetadataStore()
      const reads: string[] = []
      return {
        reads,
        store: {
          ...inner,
          get(tabId: string) {
            reads.push(tabId)
            return inner.get(tabId)
          },
        } as TabMetadataStore,
      }
    }

    it('re-assembles only the patched tab', async () => {
      await withTestLayoutBridge(async (harness) => {
        const counting = countingMetadata()
        const h = createRoot((d) => {
          const { state, projection } = projectionMemo()
          const view = createTabView({
            projection,
            state,
            metadata: counting.store,
            statuses: createTabStatusStore(),
          })
          for (const id of ['a1', 'a2', 'a3']) {
            addTestTab({
              type: TabType.AGENT,
              id,
              tileId: harness.rootTileId,
              position: id,
            })
          }
          createEffect(() => {
            void view.forWorkspace(harness.workspaceId).map(t => t.title).join(',')
          })
          return { d, view }
        })
        await flush()
        counting.reads.length = 0

        counting.store.patch('a2', { title: 'Renamed' })
        await flush()

        expect(h.view.getById(TabType.AGENT, 'a2')?.title, 'the patch landed').toBe('Renamed')
        expect([
          ...new Set(counting.reads),
        ], 'only a2 is re-read').toEqual(['a2'])
        h.d()
      })
    })

    it('re-assembles nothing on a layout change that moves no tab', async () => {
      await withTestLayoutBridge(async (harness) => {
        const counting = countingMetadata()
        const h = createRoot((d) => {
          const { state, projection } = projectionMemo()
          const view = createTabView({
            projection,
            state,
            metadata: counting.store,
            statuses: createTabStatusStore(),
          })
          for (const id of ['a1', 'a2', 'a3']) {
            addTestTab({
              type: TabType.AGENT,
              id,
              tileId: harness.rootTileId,
              position: id,
            })
          }
          createEffect(() => {
            void view.forWorkspace(harness.workspaceId).map(t => t.title).join(',')
          })
          return { d, view }
        })
        await flush()
        counting.reads.length = 0

        // What a geometry-only drag frame plus its commit echo look like from
        // here: the version signal bumps, the projection does not move.
        for (let i = 0; i < 20; i++)
          harness.mutateConfirmed(state => ({ ...state }))
        await flush()

        expect(counting.reads, 'the join must not even look at metadata').toEqual([])
        h.d()
      })
    })

    it('re-assembles only the moved tab when one tab moves', async () => {
      await withTestLayoutBridge(async (harness) => {
        seedWorkspace(harness, 'ws-other', 'other-root')
        const counting = countingMetadata()
        const h = createRoot((d) => {
          const { state, projection } = projectionMemo()
          const view = createTabView({
            projection,
            state,
            metadata: counting.store,
            statuses: createTabStatusStore(),
          })
          for (const id of ['a1', 'a2', 'a3']) {
            addTestTab({
              type: TabType.AGENT,
              id,
              tileId: harness.rootTileId,
              position: id,
            })
          }
          createEffect(() => {
            void view.all().length
          })
          return { d, view }
        })
        await flush()
        const before = h.view.getById(TabType.AGENT, 'a1')
        counting.reads.length = 0

        patchTab(harness, 'a3', { workspaceId: 'ws-other', tileId: 'other-root' })
        await flush()

        expect(h.view.getById(TabType.AGENT, 'a3')?.workspaceId).toBe('ws-other')
        expect([
          ...new Set(counting.reads),
        ], 'only the moved tab is re-assembled').toEqual(['a3'])
        expect(h.view.getById(TabType.AGENT, 'a1'), 'the others keep their objects').toBe(before)
        h.d()
      })
    })

    it('releases a departed tab instead of leaking its assembled object', async () => {
      await withTestLayoutBridge(async (harness) => {
        const counting = countingMetadata()
        const h = createRoot((d) => {
          const { state, projection } = projectionMemo()
          const view = createTabView({
            projection,
            state,
            metadata: counting.store,
            statuses: createTabStatusStore(),
          })
          addTestTab({
            type: TabType.AGENT,
            id: 'a1',
            tileId: harness.rootTileId,
            position: 'a',
          })
          addTestTab({
            type: TabType.AGENT,
            id: 'a2',
            tileId: harness.rootTileId,
            position: 'b',
          })
          createEffect(() => {
            void view.all().length
          })
          return { d, view }
        })
        await flush()

        removeTab(harness, 'a1')
        await flush()
        expect(h.view.all().map(t => t.id)).toEqual(['a2'])
        counting.reads.length = 0

        // A patch for the departed tab reaches no computation: `mapArray` disposed
        // it, which is what replaced the hand-rolled eviction sweep.
        counting.store.patch('a1', { title: 'ghost' })
        await flush()
        expect(counting.reads).toEqual([])
        h.d()
      })
    })
  })

  /**
   * `placedTabs` runs on every layout change by construction, and its walk is
   * O(all tabs in the account). The short-circuit is what makes the steady state
   * O(1) -- and what its two gates cost is the subject here, because getting
   * either one wrong loses a tab from the UI rather than just some time.
   */
  describe('placement walk short-circuit', () => {
    it('skips the walk while the projection rows have not moved', () => {
      createRoot((dispose) => {
        const rows = [
          {
            userId: 'u',
            workspaceId: 'w',
            tabType: TabType.AGENT,
            tabId: 'a1',
            workerId: '',
            tileId: 'tile',
            position: 'a',
          },
        ]
        // A hand-built pair rather than the bridge: the walk's cost is only
        // observable by counting reads of `state.tabs`, and the sync engine
        // replaces the whole state object on each change, which would take the
        // counter with it.
        const proj = {
          userId: 'u',
          workspaces: new Map(),
          ownedTabs: rows,
          renderedTabs: rows,
        } as unknown as Projection
        let tabsReads = 0
        const tabs = {
          a1: {
            tabId: 'a1',
            tileId: 'tile',
          },
        }
        const state = {
          userId: 'u',
          nodes: { tile: {} },
          get tabs() {
            tabsReads++
            return tabs
          },
        } as unknown as LayoutState
        const [version, bump] = createSignal(0)
        const view = createTabView({
          projection: () => proj,
          // Exactly the shell's contract: notifies on every tick.
          state: () => {
            version()
            return state
          },
          metadata: createTabMetadataStore(),
          statuses: createTabStatusStore(),
        })

        expect(view.all()).toHaveLength(1)
        const afterFirstWalk = tabsReads
        expect(afterFirstWalk, 'the first run must walk').toBeGreaterThan(0)

        for (let i = 0; i < 10; i++)
          bump(v => v + 1)
        expect(view.all()).toHaveLength(1)
        expect(tabsReads, 'ten ticks, no walk').toBe(afterFirstWalk)
        dispose()
      })
    })

    /**
     * The reason the gate counts hold CANDIDATES rather than whether anything was
     * actually held.
     *
     * A tab dropped from `renderedTabs` because its tile chain died is a candidate
     * but not yet held -- the tile's record still exists. It starts being held the
     * moment that record is DELETED, and that deletion need not touch
     * `renderedTabs` at all, because the tab had already left it. Gating on "did
     * we hold anything last time" would short-circuit straight past it and lose
     * the tab from the UI until something unrelated moved.
     */
    it('starts holding a tab when its tile record is deleted, though the rows did not move', () => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          const { view } = mountView()
          const tile = 'child-tile'
          splitTwoLeaves(harness, harness.rootTileId, tile, 'sibling-tile')
          addTestTab({
            type: TabType.AGENT,
            id: 'a1',
            tileId: tile,
            position: 'M',
          })
          expect(view.getById(TabType.AGENT, 'a1')?.tileId).toBe(tile)

          // Detach `tile` from the live tree while keeping its node record so the
          // projection drops the tab on purpose and it must NOT be held.
          harness.mutateConfirmed(state => ({
            ...state,
            nodes: {
              ...state.nodes,
              [tile]: { ...state.nodes[tile]!, parentId: 'missing-parent' },
            },
          }))
          expect(view.getById(TabType.AGENT, 'a1'), 'dropped on purpose').toBeUndefined()

          // Now the hub removes the node out of this subscriber's set entirely.
          // `renderedTabs` does not change either way -- the tab was already gone from it.
          removeNode(harness, tile)

          const held = view.getById(TabType.AGENT, 'a1')
          expect(held, 'an unknown tile is the case the hold exists for').toBeDefined()
          expect(held?.tileId).toBe(tile)
          dispose()
        })
      })
    })

    /**
     * The hold must never resurrect a placement the tab has demonstrably LEFT.
     *
     * A tab moves from one tile to another, and the new tile turns out to be a
     * live SPLIT rather than a leaf -- so the projection drops the tab on
     * purpose and it is a candidate, not held. That tick is where the remembered
     * placement stops being merely unused and becomes wrong: the projection has
     * said where the tab went. If the entry survives, deleting the NEW tile's
     * record later makes the tab pop back onto the OLD tile -- a placement
     * several ticks stale, and in the general case a different workspace.
     */
    it('forgets the remembered placement once the tab moves to a tile it can see', () => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          const { view } = mountView()
          const home = 'home-tile'
          const moved = 'moved-tile'
          splitTwoLeaves(harness, harness.rootTileId, home, moved)
          addTestTab({
            type: TabType.AGENT,
            id: 'a1',
            tileId: home,
            position: 'M',
          })
          expect(view.getById(TabType.AGENT, 'a1')?.tileId, 'resolved on its home tile').toBe(home)

          // The tab moves to `moved`, and `moved` becomes a SPLIT in the same
          // update -- a live node that does not own tabs, so the projection drops
          // the tab deliberately.
          harness.mutateConfirmed(state => ({
            ...state,
            tabs: {
              ...state.tabs,
              a1: { ...state.tabs.a1!, tileId: moved },
            },
            nodes: {
              ...state.nodes,
              [moved]: { ...state.nodes[moved]!, kind: NodeKind.SPLIT },
              grandchild: {
                nodeId: 'grandchild',
                workspaceId: harness.workspaceId,
                parentId: moved,
                kind: NodeKind.LEAF,
                direction: 0,
                ratios: [],
                gridRows: 0,
                gridCols: 0,
                rowRatios: [],
                colRatios: [],
                position: 'N',
              },
            },
          }))
          expect(view.getById(TabType.AGENT, 'a1'), 'a live non-leaf owns no tabs').toBeUndefined()

          // Now the hub removes `moved` entirely. Its tile id identifies nothing this
          // client knows -- the shape that normally triggers the hold.
          removeNode(harness, moved)

          expect(
            view.getById(TabType.AGENT, 'a1'),
            'must not reappear on the tile it left; the stale memory was dropped when the move was seen',
          ).toBeUndefined()
          dispose()
        })
      })
    })

    it('keeps applying register writes to a tab that is still held', () => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          const { view } = mountView()
          addTestTab({
            type: TabType.AGENT,
            id: 'a1',
            tileId: harness.rootTileId,
            position: 'M',
            workerId: 'wkr-1',
          })
          patchTab(harness, 'a1', { tileId: 'not-yet' })
          expect(view.getById(TabType.AGENT, 'a1')?.workerId).toBe('wkr-1')

          // The short-circuit must stay OFF while a hold is in flight, or this
          // write never reaches the view.
          patchTab(harness, 'a1', { workerId: 'wkr-2' })
          expect(view.getById(TabType.AGENT, 'a1')?.workerId).toBe('wkr-2')
          dispose()
        })
      })
    })

    it.each([
      ['displayMode', TabDisplayMode.SPLIT, (tab: Tab | undefined) => tab?.type === TabType.FILE && tab.displayMode, 'split'],
      ['fileViewMode', TabFileViewMode.SPLIT_DIFF, (tab: Tab | undefined) => tab?.type === TabType.FILE && tab.fileViewMode, 'split-diff'],
      ['fileDiffBase', TabFileDiffBase.HEAD_VS_STAGED, (tab: Tab | undefined) => tab?.type === TabType.FILE && tab.fileDiffBase, 'head-vs-staged'],
    ] as const)('applies a write of %s to a held tab', (field, value, read, shown) => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          const { view } = mountView()
          addTestTab({ type: TabType.FILE, id: 'f1', tileId: harness.rootTileId, position: 'M', workerId: 'wkr-1' })
          patchTab(harness, 'f1', { tileId: 'not-yet' })
          const before = view.getById(TabType.FILE, 'f1')
          expect(read(before)).not.toBe(shown)
          patchTab(harness, 'f1', { [field]: value })
          expect(read(view.getById(TabType.FILE, 'f1'))).toBe(shown)
          dispose()
        })
      })
    })

    it('updates both lineage registers on held rows and preserves their identity on unrelated writes', () => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          const { view } = mountView()
          addTestTab({
            type: TabType.AGENT,
            id: 'parent',
            tileId: harness.rootTileId,
            position: 'a',
          })
          addTestTab({
            type: TabType.AGENT,
            id: 'child',
            tileId: harness.rootTileId,
            position: 'b',
            parentTabId: 'parent',
          })
          addTestTab({
            type: TabType.AGENT,
            id: 'native',
            tileId: harness.rootTileId,
            position: 'c',
            nativeRootAgentId: 'parent',
          })
          expect(view.getAgentTab('child')?.parentTabId).toBe('parent')
          expect(view.getAgentTab('native')?.nativeRootAgentId).toBe('parent')

          // The Hub can supply the tab's fields before this view has its destination tile.
          harness.mutateConfirmed(state => ({
            ...state,
            tabs: {
              ...state.tabs,
              child: { ...state.tabs.child!, tileId: 'not-yet', parentTabId: '' },
              native: { ...state.tabs.native!, tileId: 'not-yet', nativeRootAgentId: 'next-native-root' },
            },
          }))
          const heldChild = view.getAgentTab('child')
          const heldNative = view.getAgentTab('native')
          expect(heldChild).toMatchObject({ parentTabId: '', tileId: harness.rootTileId })
          expect(heldNative).toMatchObject({ parentTabId: undefined, nativeRootAgentId: 'next-native-root', tileId: harness.rootTileId })
          patchTab(harness, 'parent', { workerId: 'wkr-2' })
          expect(view.getAgentTab('child')).toBe(heldChild)
          expect(view.getAgentTab('native')).toBe(heldNative)
          dispose()
        })
      })
    })

    it('updates attentionMode on a held tab and preserves its identity on unrelated writes', () => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          const { view } = mountView()
          addTestTab({
            type: TabType.AGENT,
            id: 'parent',
            tileId: harness.rootTileId,
            position: 'a',
          })
          addTestTab({
            type: TabType.AGENT,
            id: 'child',
            tileId: harness.rootTileId,
            position: 'b',
            parentTabId: 'parent',
            attentionMode: TabAttentionMode.DELEGATED,
          })
          expect(view.getAgentTab('child')?.attentionMode).toBe(TabAttentionMode.DELEGATED)

          // Move child onto an unknown tile so takeCandidate holds the row.
          patchTab(harness, 'child', { tileId: 'not-yet' })
          const heldDelegated = view.getAgentTab('child')
          expect(heldDelegated).toMatchObject({
            tileId: harness.rootTileId,
            parentTabId: 'parent',
            attentionMode: TabAttentionMode.DELEGATED,
          })
          patchTab(harness, 'parent', { workerId: 'wkr-2' })
          expect(view.getAgentTab('child')).toBe(heldDelegated)

          // Change only attentionMode while held (DELEGATED -> MUTED), verifying
          // takeCandidate compares and copies attentionMode independently.
          patchTab(harness, 'child', { attentionMode: TabAttentionMode.MUTED })
          const heldMuted = view.getAgentTab('child')
          expect(heldMuted).not.toBe(heldDelegated)
          expect(heldMuted).toMatchObject({
            tileId: harness.rootTileId,
            parentTabId: 'parent',
            attentionMode: TabAttentionMode.MUTED,
          })
          patchTab(harness, 'parent', { workerId: 'wkr-3' })
          expect(view.getAgentTab('child')).toBe(heldMuted)

          // Transition held row to NORMAL as well.
          patchTab(harness, 'child', { attentionMode: TabAttentionMode.NORMAL })
          const heldNormal = view.getAgentTab('child')
          expect(heldNormal).not.toBe(heldMuted)
          expect(heldNormal).toMatchObject({
            tileId: harness.rootTileId,
            parentTabId: 'parent',
            attentionMode: TabAttentionMode.NORMAL,
          })
          patchTab(harness, 'parent', { workerId: 'wkr-4' })
          expect(view.getAgentTab('child')).toBe(heldNormal)
          dispose()
        })
      })
    })

    it('forgets a held tab whose record is redacted out of the subscriber set', () => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          const { view } = mountView()
          addTestTab({
            type: TabType.AGENT,
            id: 'a1',
            tileId: harness.rootTileId,
            position: 'M',
          })
          addTestTab({
            type: TabType.AGENT,
            id: 'a2',
            tileId: harness.rootTileId,
            position: 'V',
          })

          // a1 stops resolving and is held; `renderedTabs` now holds a2 alone and
          // stays that way, so every later tick runs the scoped candidate walk.
          patchTab(harness, 'a1', { tileId: 'not-yet' })
          expect(view.getById(TabType.AGENT, 'a1'), 'held').toBeDefined()

          removeTab(harness, 'a1')
          expect(view.getById(TabType.AGENT, 'a1'), 'gone from the layout, gone from the view').toBeUndefined()
          expect(view.all().map(t => t.id), 'and the rest are untouched').toEqual(['a2'])
          dispose()
        })
      })
    })

    /**
     * A hold must not cost an account-wide walk per tick for as long as it lasts.
     *
     * A held tab keeps `renderedTabs` still -- it left that array when it stopped
     * resolving -- so the "rows are the same" fast path is available, but the tab
     * genuinely has to be re-checked every tick: its tile record may arrive, its
     * `worker_id` may be written, its own record may be redacted. Re-checking the
     * REMEMBERED candidates is what makes that cost O(held) instead of O(every
     * tab in the account), and a hold lasts until a later snapshot resolves the
     * tab.
     *
     * `Object.values(state.tabs)` is the account-wide walk and is the only thing
     * here that ENUMERATES the tab map; a scoped re-check reads `state.tabs[id]`.
     * So an `ownKeys` trap counts exactly the full walks.
     */
    it('re-checks only the held tab on later ticks, not every tab in the account', () => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          const metadata = createTabMetadataStore()
          const { state, projection } = projectionMemo()
          const scans = { count: 0 }
          const countingState = () => {
            const s = state()
            if (!s)
              return s
            const tabs = new Proxy(s.tabs, {
              ownKeys(t) {
                scans.count++
                return Reflect.ownKeys(t)
              },
            })
            return { ...s, tabs } as LayoutState
          }
          const view = createTabView({
            projection,
            state: countingState,
            metadata,
            statuses: createTabStatusStore(),
          })
          for (const id of ['a1', 'a2', 'a3']) {
            addTestTab({
              type: TabType.AGENT,
              id,
              tileId: harness.rootTileId,
              position: id,
            })
          }

          // Enter the hold. This tick legitimately rescans: the rows moved.
          patchTab(harness, 'a1', { tileId: 'not-yet' })
          expect(view.getById(TabType.AGENT, 'a1'), 'held').toBeDefined()
          scans.count = 0

          // Twenty geometry-only frames with the hold still in flight.
          for (let i = 0; i < 20; i++) {
            harness.mutateConfirmed(st => ({ ...st }))
            void view.all()
          }
          expect(scans.count, 'no tick rescans the account').toBe(0)
          expect(view.getById(TabType.AGENT, 'a1')?.tileId, 'and the tab is still held').toBe(harness.rootTileId)

          // The scoped walk still has to SEE writes to the held tab.
          patchTab(harness, 'a1', { workerId: 'wkr-9' })
          expect(view.getById(TabType.AGENT, 'a1')?.workerId).toBe('wkr-9')
          dispose()
        })
      })
    })
  })

  describe('transiently unresolvable tabs', () => {
    it('holds an unresolvable tab at its last known placement, and the sweep spares it', () => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          const { view, metadata } = mountView()
          addTestTab({
            type: TabType.AGENT,
            id: 'a1',
            tileId: harness.rootTileId,
            position: 'a',
          })
          metadata.patch('a1', {
            title: 'Mine',
            screen: new Uint8Array([1, 2, 3]),
          })
          expect(view.all().map(t => t.id)).toEqual(['a1'])

          // Point the tab at a tile that does not exist: unresolvable, but the
          // TabRecord is untombstoned and the tab is still the user's.
          patchTab(harness, 'a1', { tileId: 'not-a-real-tile' })

          // The JOIN is what is under test: the tab must still be visible, held
          // at the placement it last resolved to, rather than vanishing for the
          // tick its tile is missing.
          const held = view.getById(TabType.AGENT, 'a1')
          expect(held, 'the tab is still rendered').toBeDefined()
          expect(held?.tileId, 'held at its last known tile').toBe(harness.rootTileId)
          expect(view.forWorkspace(harness.workspaceId).map(t => t.id)).toEqual(['a1'])

          // And the metadata sweep, keyed on the raw record set, spares it: the
          // tab is still LIVE, so nothing retires its row.
          const state = harness.speculativeState
          expect(state.tabs.a1, 'still live').toBeDefined()
          expect(liveTabIds(state).has('a1'), 'an unresolvable tab is still live').toBe(true)
          // The sweep's real question, transcribed: retire every row the layout
          // has no live record for. Passing an EMPTY set instead would assert
          // nothing -- `dropTabs` returns early on one, so the expectations
          // below would hold for any implementation, including one that
          // retired this tab.
          const live = liveTabIds(state)
          metadata.dropTabs(new Set(
            Object.keys(metadata.state.byTabId).filter(id => !live.has(id)),
          ))
          expect(metadata.get('a1')?.title, 'title survives the sweep').toBe('Mine')
          expect(metadata.get('a1')?.screen).toEqual(new Uint8Array([1, 2, 3]))
          dispose()
        })
      })
    })
  })

  /**
   * `lastOffset` is written once per PTY read -- the worker emits one
   * TerminalEvent_Data per `ptmx.Read` with no coalescing -- so if the join
   * carried it, a busy terminal would re-run the O(all-tabs) assemble and
   * re-sort every workspace on every output chunk. The field lives in
   * `tabMetadata` and is read straight from there by its two consumers.
   */
  it('does not re-run the join when only lastOffset changes', async () => {
    const flush = () => new Promise<void>(queueMicrotask)
    await withTestLayoutBridge(async (harness) => {
      const ctx = createRoot((d) => {
        const { view, metadata } = mountView()
        addTestTab({
          type: TabType.TERMINAL,
          id: 't1',
          tileId: harness.rootTileId,
          position: 'a',
        })
        metadata.patch('t1', { title: 'zsh' })
        let runs = 0
        createEffect(() => {
          void view.forWorkspace(harness.workspaceId).length
          runs++
        })
        return {
          d,
          metadata,
          runs: () => runs,
        }
      })
      await flush()
      const before = ctx.runs()

      ctx.metadata.patch('t1', { lastOffset: 4096 })
      await flush()
      expect(ctx.runs(), 'a PTY-frequency write must not invalidate the join').toBe(before)

      // Control: a field the join DOES read still propagates.
      ctx.metadata.patch('t1', { title: 'bash' })
      await flush()
      expect(ctx.runs(), 'a joined field still propagates').toBeGreaterThan(before)
      ctx.d()
    })
  })

  it('orders tabs within a tile by position', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        const { view } = mountView()
        addTestTab({
          type: TabType.AGENT,
          id: 'c',
          tileId: harness.rootTileId,
          position: 'z',
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'a',
          tileId: harness.rootTileId,
          position: 'a',
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'b',
          tileId: harness.rootTileId,
          position: 'm',
        })

        expect(view.forTile(harness.rootTileId).map(t => t.id)).toEqual(['a', 'b', 'c'])
        dispose()
      })
    })
  })

  /**
   * Both sort keys are ordered by CODE POINT everywhere else in the system —
   * `sortTabsDeterministically` and the Hub's `ORDER BY` compare the same keys
   * bytewise. Intl collation gives a different order, so the join must not use
   * `localeCompare`.
   */
  describe('ordering agrees with the layout reducer, not with Intl collation', () => {
    it('breaks a position tie by code point, so mixed-case ids do not reorder', () => {
      // nanoid ids are mixed-case (`A-Za-z0-9`). Case-insensitive collation
      // puts 'a…' before 'Z…' in EVERY locale, while code-point order puts
      // uppercase first — so this pair distinguishes the two comparators
      // regardless of which locale the test runner is under.
      expect('Zx7QpLm'.localeCompare('ax7QpLm'), 'precondition: collation disagrees').toBe(1)
      // oxlint-disable-next-line no-constant-binary-expression -- the test states its precondition about code points
      expect('Zx7QpLm' < 'ax7QpLm', 'precondition: code point disagrees').toBe(true)

      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          const { view } = mountView()
          // Identical positions force the id tie-break to decide the order.
          addTestTab({
            type: TabType.AGENT,
            id: 'ax7QpLm',
            tileId: harness.rootTileId,
            position: 'n',
          })
          addTestTab({
            type: TabType.AGENT,
            id: 'Zx7QpLm',
            tileId: harness.rootTileId,
            position: 'n',
          })

          expect(view.forTile(harness.rootTileId).map(t => t.id)).toEqual(['Zx7QpLm', 'ax7QpLm'])
          dispose()
        })
      })
    })

    // The `position` key has the same hazard — Lithuanian and Latvian
    // collation hoist `y` ahead of `j`..`x`, and LexoRank does emit `y` — but
    // it is deliberately NOT asserted here: no pair of a-z LexoRank strings
    // orders differently under this runner's en-US default, so such a test
    // would pass against either comparator and prove nothing. The tie-break
    // case above discriminates in every locale and guards the same line.
  })

  /**
   * The narrowed lookups exist so callers that only make sense for one tab kind
   * get the narrow type instead of casting at each site. Each must reject an id
   * belonging to a DIFFERENT kind rather than hand back a mistyped tab: the id
   * space is per-kind, so the type tag is the only thing that makes the answer
   * safe. TileRenderer's file pane resolves its viewer through `getFileTab` on
   * every reactive read, so a wrong answer there renders another kind's tab.
   */
  describe('narrowed lookups', () => {
    it('resolves each kind and rejects an id of another kind', () => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          const { view, metadata } = mountView()
          addTestTab({
            type: TabType.AGENT,
            id: 'a1',
            tileId: harness.rootTileId,
            position: 'a',
          })
          addTestTab({
            type: TabType.TERMINAL,
            id: 't1',
            tileId: harness.rootTileId,
            position: 'b',
          })
          addTestTab({
            type: TabType.FILE,
            id: 'f1',
            tileId: harness.rootTileId,
            position: 'c',
          })
          addTestTab({
            type: TabType.ARTIFACTS,
            id: 'lib1',
            tileId: harness.rootTileId,
            position: 'd',
          })
          // Even when git metadata is patched onto an ARTIFACTS tab id, the
          // assembled ArtifactsTab must never expose gitToplevel.
          metadata.patch('lib1', { gitToplevel: '/repo' })
          addTestTab({
            type: TabType.IMAGE,
            id: 'i1',
            tileId: harness.rootTileId,
            position: 'e',
          })
          addTestTab({
            type: TabType.BROWSER,
            id: 'b1',
            tileId: harness.rootTileId,
            position: 'f',
          })

          expect(view.getAgentTab('a1')?.type).toBe(TabType.AGENT)
          expect(view.getTerminalTab('t1')?.type).toBe(TabType.TERMINAL)
          // The view assembles a FILE tab through its own case.
          expect(view.getFileTab('f1')?.type).toBe(TabType.FILE)
          expect(view.getArtifactsTab('lib1')?.type).toBe(TabType.ARTIFACTS)
          expect(view.getArtifactsTab('lib1')?.gitToplevel).toBeUndefined()
          expect(view.getImageTab('i1')?.type).toBe(TabType.IMAGE)
          expect(view.getBrowserTab('b1')?.type).toBe(TabType.BROWSER)

          expect(view.getFileTab('a1'), 'an agent id is not a file tab').toBeUndefined()
          expect(view.getFileTab('lib1'), 'an artifacts tab id is not a file tab').toBeUndefined()
          expect(view.getArtifactsTab('f1'), 'a file id is not an artifacts tab').toBeUndefined()
          expect(view.getAgentTab('f1'), 'a file id is not an agent tab').toBeUndefined()
          expect(view.getTerminalTab('f1'), 'a file id is not a terminal tab').toBeUndefined()
          expect(view.getFileTab('b1'), 'a browser id is not a file tab').toBeUndefined()
          expect(view.getBrowserTab('f1'), 'a file id is not a browser tab').toBeUndefined()
          expect(view.getBrowserTab('i1'), 'an image id is not a browser tab').toBeUndefined()
          dispose()
        })
      })
    })

    it('projects checkoutRoot onto BrowserTab gitToplevel with fallback to gitToplevel', () => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          const { view, metadata } = mountView()
          addTestTab({
            type: TabType.BROWSER,
            id: 'b-checkout',
            tileId: harness.rootTileId,
            position: 'a',
          })
          metadata.patch('b-checkout', {
            workingDir: '/repo/sub',
            gitToplevel: '/stale',
            checkoutRoot: '/repo',
          })
          expect(view.getBrowserTab('b-checkout')?.gitToplevel).toBe('/repo')

          addTestTab({
            type: TabType.BROWSER,
            id: 'b-base',
            tileId: harness.rootTileId,
            position: 'b',
          })
          metadata.patch('b-base', {
            workingDir: '/other',
            gitToplevel: '/other',
          })
          expect(view.getBrowserTab('b-base')?.gitToplevel).toBe('/other')
          dispose()
        })
      })
    })

    it('returns undefined for an id nothing has ever used', () => {
      withTestLayoutBridge(() => {
        createRoot((dispose) => {
          const { view } = mountView()
          expect(view.getFileTab('ghost')).toBeUndefined()
          dispose()
        })
      })
    })
  })

  describe('viewer metadata and attention projection', () => {
    it('strips workingDir and gitToplevel from IMAGE tabs and projects artifactOriginAgentId on ARTIFACT tabs', () => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          const { view, metadata } = mountView()
          addTestTab({
            type: TabType.IMAGE,
            id: 'img-1',
            tileId: harness.rootTileId,
            position: 'a',
            workerId: 'wkr-1',
          })
          addTestTab({
            type: TabType.ARTIFACT,
            id: 'art-1',
            tileId: harness.rootTileId,
            position: 'b',
            workerId: 'wkr-1',
          })
          metadata.patch('img-1', {
            workingDir: '/repo/wt',
            gitToplevel: '/repo/wt',
          })
          metadata.patch('art-1', {
            artifactOriginAgentId: 'agent-origin',
          })

          const img = view.getById(TabType.IMAGE, 'img-1')
          expect(img?.workingDir).toBeUndefined()
          expect(img?.gitToplevel).toBeUndefined()

          const art = view.getById(TabType.ARTIFACT, 'art-1')
          expect(art?.type).toBe(TabType.ARTIFACT)
          if (art?.type === TabType.ARTIFACT)
            expect(art.artifactOriginAgentId).toBe('agent-origin')
          dispose()
        })
      })
    })

    it('applies unified attentionMode policy across normal children, delegated fail-open, muted tabs, and parentAgentId-only native subagents', () => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          const [failOpenIds, setFailOpenIds] = createSignal<Set<string>>(new Set())
          const [liveReqIds] = createSignal<Set<string>>(new Set(['delegated-input', 'muted-input']))
          const metadata = createTabMetadataStore()
          const statuses = createTabStatusStore()
          const { state, projection } = projectionMemo()
          const view = createTabView({
            projection,
            state,
            metadata,
            statuses,
            isDelegatedFailOpen: id => failOpenIds().has(id),
            hasLiveControlRequests: id => liveReqIds().has(id),
          })
          addTestTab({ type: TabType.AGENT, id: 'root-a', tileId: harness.rootTileId, position: 'a', workerId: 'wkr-1' })
          addTestTab({ type: TabType.AGENT, id: 'normal-child-done', tileId: harness.rootTileId, position: 'b', workerId: 'wkr-1', parentTabId: 'root-a', attentionMode: TabAttentionMode.NORMAL })
          addTestTab({ type: TabType.AGENT, id: 'delegated-done', tileId: harness.rootTileId, position: 'c', workerId: 'wkr-1', parentTabId: 'root-a', attentionMode: TabAttentionMode.DELEGATED })
          addTestTab({ type: TabType.AGENT, id: 'delegated-err', tileId: harness.rootTileId, position: 'd', workerId: 'wkr-1', parentTabId: 'root-a', attentionMode: TabAttentionMode.DELEGATED })
          addTestTab({ type: TabType.AGENT, id: 'delegated-input', tileId: harness.rootTileId, position: 'e', workerId: 'wkr-1', parentTabId: 'root-a', attentionMode: TabAttentionMode.DELEGATED })
          addTestTab({ type: TabType.AGENT, id: 'muted-input', tileId: harness.rootTileId, position: 'f', workerId: 'wkr-1', attentionMode: TabAttentionMode.MUTED })
          addTestTab({ type: TabType.AGENT, id: 'native-parent-agent-only', tileId: harness.rootTileId, position: 'g', workerId: 'wkr-1' })
          addTestTab({ type: TabType.TERMINAL, id: 'normal-child-bell', tileId: harness.rootTileId, position: 'h', workerId: 'wkr-1', parentTabId: 'root-a', attentionMode: TabAttentionMode.NORMAL })
          addTestTab({ type: TabType.TERMINAL, id: 'delegated-term-exit', tileId: harness.rootTileId, position: 'i', workerId: 'wkr-1', parentTabId: 'root-a', attentionMode: TabAttentionMode.DELEGATED })

          metadata.patch('root-a', { attentionEvent: { kind: 'completed', at: 10 } })
          metadata.patch('normal-child-done', { attentionEvent: { kind: 'completed', at: 20 } })
          metadata.patch('delegated-done', { attentionEvent: { kind: 'completed', at: 25 } })
          metadata.patch('delegated-err', { attentionEvent: { kind: 'error', at: 30 } })
          metadata.patch('delegated-input', { attentionEvent: { kind: 'input', at: 35 } })
          metadata.patch('muted-input', { attentionEvent: { kind: 'input', at: 36 } })
          metadata.patch('native-parent-agent-only', { parentAgentId: 'root-a', attentionEvent: { kind: 'completed', at: 38 } })
          metadata.patch('normal-child-bell', { attentionEvent: { kind: 'activity', at: 40 } })
          metadata.patch('delegated-term-exit', { attentionEvent: { kind: 'exit', at: 50, exitCode: 1 } })

          expect(view.getAgentTab('root-a')?.hasNotification).toBe(true)
          expect(view.getAgentTab('root-a')?.attentionEvent).toEqual({ kind: 'completed', at: 10 })
          expect(view.getAgentTab('normal-child-done')?.hasNotification).toBe(true)
          expect(view.getAgentTab('normal-child-done')?.attentionEvent).toEqual({ kind: 'completed', at: 20 })
          expect(view.getTerminalTab('normal-child-bell')?.hasNotification).toBe(true)
          expect(view.getTerminalTab('normal-child-bell')?.attentionEvent).toEqual({ kind: 'activity', at: 40 })

          // DELEGATED suppresses all dots without fail-open; MUTED suppresses unconditionally.
          expect(view.getAgentTab('delegated-done')?.hasNotification).toBe(false)
          expect(view.getAgentTab('delegated-done')?.attentionEvent).toBeUndefined()
          expect(view.getAgentTab('delegated-err')?.hasNotification).toBe(false)
          expect(view.getAgentTab('delegated-err')?.attentionEvent).toBeUndefined()
          expect(view.getAgentTab('delegated-input')?.hasNotification).toBe(false)
          expect(view.getAgentTab('delegated-input')?.attentionEvent).toBeUndefined()
          expect(view.getAgentTab('muted-input')?.hasNotification).toBe(false)
          expect(view.getAgentTab('muted-input')?.attentionEvent).toBeUndefined()
          expect(view.getTerminalTab('delegated-term-exit')?.hasNotification).toBe(false)
          expect(view.getTerminalTab('delegated-term-exit')?.attentionEvent).toBeUndefined()

          // parentAgentId-only native subagent suppresses COMPLETED while preserving ERROR.
          expect(view.getAgentTab('native-parent-agent-only')?.hasNotification).toBe(false)
          expect(view.getAgentTab('native-parent-agent-only')?.attentionEvent).toBeUndefined()
          metadata.patch('native-parent-agent-only', { attentionEvent: { kind: 'error', at: 39 } })
          expect(view.getAgentTab('native-parent-agent-only')?.hasNotification).toBe(true)
          expect(view.getAgentTab('native-parent-agent-only')?.attentionEvent).toEqual({ kind: 'error', at: 39 })

          // Activating fail-open surfaces dot ONLY for delegated-input (live control request), never delegated-err or muted-input.
          setFailOpenIds(new Set(['delegated-input', 'delegated-err', 'muted-input']))
          expect(view.getAgentTab('delegated-input')?.hasNotification).toBe(true)
          expect(view.getAgentTab('delegated-input')?.attentionEvent).toEqual({ kind: 'input', at: 35 })
          expect(view.getAgentTab('delegated-err')?.hasNotification).toBe(false)
          expect(view.getAgentTab('delegated-err')?.attentionEvent).toBeUndefined()
          expect(view.getAgentTab('muted-input')?.hasNotification).toBe(false)
          expect(view.getAgentTab('muted-input')?.attentionEvent).toBeUndefined()

          // Synced fail-open dot surfaces even when a non-blocking question's turn completion overwrote INPUT -> COMPLETED, and clears once acked (SCAN-7).
          metadata.patch('delegated-input', {
            attentionEvent: null,
            attentionKind: TabAttentionKind.COMPLETED,
            attentionSeq: 5n,
            ackSeq: 0n,
          })
          expect(view.getAgentTab('delegated-input')?.hasNotification).toBe(true)
          metadata.patch('delegated-input', { ackSeq: 5n })
          expect(view.getAgentTab('delegated-input')?.hasNotification).toBe(false)
          dispose()
        })
      })
    })

    it('suppresses historical badges during unconfirmed promotions, evaluates fail-open lazily, and exposes attentionPolicyFor', () => {
      withTestLayoutBridge((harness) => {
        createRoot((dispose) => {
          const isDelegatedFailOpen = vi.fn(() => false)
          const hasLiveControlRequests = vi.fn(() => false)
          const metadata = createTabMetadataStore()
          const statuses = createTabStatusStore()
          const { state, projection } = projectionMemo()
          const view = createTabView({
            projection,
            state,
            confirmedState: harness.bridge.confirmedState,
            metadata,
            statuses,
            isDelegatedFailOpen,
            hasLiveControlRequests,
          })

          addTestTab({ type: TabType.AGENT, id: 'normal-a', tileId: harness.rootTileId, position: 'a', workerId: 'w1', attentionMode: TabAttentionMode.NORMAL })
          addTestTab({ type: TabType.AGENT, id: 'muted-a', tileId: harness.rootTileId, position: 'b', workerId: 'w1', attentionMode: TabAttentionMode.MUTED })
          addTestTab({ type: TabType.AGENT, id: 'native-a', tileId: harness.rootTileId, position: 'c', workerId: 'w1', nativeRootAgentId: 'normal-a', attentionMode: TabAttentionMode.DELEGATED })
          addTestTab({ type: TabType.AGENT, id: 'del-a', tileId: harness.rootTileId, position: 'd', workerId: 'w1', parentTabId: 'normal-a', attentionMode: TabAttentionMode.DELEGATED })

          metadata.patch('del-a', { attentionKind: TabAttentionKind.COMPLETED, attentionSeq: 4n, ackSeq: 0n })
          expect(view.getAgentTab('normal-a')).toBeDefined()
          expect(view.getAgentTab('muted-a')).toBeDefined()
          expect(view.getAgentTab('native-a')).toBeDefined()
          expect(view.getAgentTab('del-a')?.hasNotification).toBe(false)

          // Lazy evaluation: only the non-native DELEGATED agent queries control requests, and fail-open is skipped when no live requests exist.
          expect(hasLiveControlRequests).toHaveBeenCalledWith('del-a')
          expect(hasLiveControlRequests).not.toHaveBeenCalledWith('normal-a')
          expect(hasLiveControlRequests).not.toHaveBeenCalledWith('muted-a')
          expect(hasLiveControlRequests).not.toHaveBeenCalledWith('native-a')
          expect(isDelegatedFailOpen).not.toHaveBeenCalled()

          // Policy selector exposes allowUserNotification accurately.
          expect(view.attentionPolicyFor(view.getAgentTab('muted-a')!).allowUserNotification).toBe(false)
          expect(view.attentionPolicyFor(view.getAgentTab('del-a')!).allowUserNotification).toBe(true)

          // Optimistic DELEGATED -> NORMAL does not flash historical seq 4 before Hub confirms.
          harness.bridge.enqueue(create(LayoutCommandSchema, {
            kind: {
              case: 'setTabAttentionMode',
              value: create(SetTabAttentionModeCommandSchema, {
                tab: { tabType: TabType.AGENT, tabId: 'del-a' },
                attentionMode: TabAttentionMode.NORMAL,
              }),
            },
          }))
          expect(view.getAgentTab('del-a')?.attentionMode).toBe(TabAttentionMode.NORMAL)
          expect(view.getAgentTab('del-a')?.hasNotification).toBe(false)

          // Once Hub confirms, new events surface normally.
          harness.ackPending()
          expect(view.getAgentTab('del-a')?.hasNotification).toBe(true)
          dispose()
        })
      })
    })
  })

  it('exposes cachedTitle on unhydrated and empty-hydrated tabs while tabDisplayLabel prefers live titles', () => {
    setStorageAccountForTests('user-tabview-cache')
    localStorageSet(KEY_TAB_TITLES, { 't-cached': 'Cached Shell' })
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        const { view, metadata } = mountView()
        addTestTab({
          type: TabType.TERMINAL,
          id: 't-cached',
          tileId: harness.rootTileId,
          position: 'a',
          workerId: 'wkr-1',
        })

        expect(view.getTerminalTab('t-cached')?.cachedTitle).toBe('Cached Shell')

        // Hydrating without a live title keeps cachedTitle available for background/exited tabs.
        metadata.patch('t-cached', { hydrated: true })
        expect(view.getTerminalTab('t-cached')?.cachedTitle).toBe('Cached Shell')

        metadata.patch('t-cached', { ptyTitle: 'Live Shell' })
        expect(view.getTerminalTab('t-cached')?.ptyTitle).toBe('Live Shell')
        dispose()
      })
    })
  })

  it('projects shell onto assembled terminal tabs', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        const { view, metadata } = mountView()
        addTestTab({
          type: TabType.TERMINAL,
          id: 't-shell',
          tileId: harness.rootTileId,
          position: 'a',
          workerId: 'wkr-1',
        })
        metadata.patch('t-shell', { shell: '/bin/zsh' })
        expect(view.getTerminalTab('t-shell')?.shell).toBe('/bin/zsh')
        dispose()
      })
    })
  })

  it('projects synced Worker tab_attention fields, hides hasNotification at 0 ms via pendingAckSeq, and applies native/delegated dot suppression', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        const metadata = createTabMetadataStore()
        const { state, projection } = projectionMemo()
        const [pendingAck, setPendingAck] = createSignal(0)
        const view = createTabView({
          projection,
          state,
          metadata,
          statuses: createTabStatusStore(),
          pendingAckSeq: (_workerId, _tabType, tabId) => (tabId === 'root-att'
            ? pendingAck()
            : 0),
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'root-att',
          tileId: harness.rootTileId,
          position: 'a',
          workerId: 'wkr-1',
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'native-att',
          tileId: harness.rootTileId,
          position: 'b',
          workerId: 'wkr-1',
          nativeRootAgentId: 'root-att',
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'delegated-att',
          tileId: harness.rootTileId,
          position: 'c',
          workerId: 'wkr-1',
          parentTabId: 'root-att',
          attentionMode: TabAttentionMode.DELEGATED,
        })

        metadata.applyTabAttentionState('wkr-1', create(TabAttentionStateSchema, {
          tab: { tabType: TabType.AGENT, tabId: 'root-att' },
          attentionSeq: 3n,
          ackSeq: 1n,
          kind: TabAttentionKind.COMPLETED,
          occurredAtMs: 5000n,
        }))
        metadata.applyTabAttentionState('wkr-1', create(TabAttentionStateSchema, {
          tab: { tabType: TabType.AGENT, tabId: 'native-att' },
          attentionSeq: 2n,
          ackSeq: 0n,
          kind: TabAttentionKind.COMPLETED,
          occurredAtMs: 5000n,
        }))
        metadata.applyTabAttentionState('wkr-1', create(TabAttentionStateSchema, {
          tab: { tabType: TabType.AGENT, tabId: 'delegated-att' },
          attentionSeq: 2n,
          ackSeq: 0n,
          kind: TabAttentionKind.COMPLETED,
          occurredAtMs: 5000n,
        }))

        const root = view.getAgentTab('root-att')!
        expect(root.attentionSeq).toBe(3n)
        expect(root.ackSeq).toBe(1n)
        expect(root.attentionKind).toBe(TabAttentionKind.COMPLETED)
        expect(root.attentionOccurredAtMs).toBe(5000n)
        expect(root.hasNotification).toBe(true)

        // A snooze lasts until the Worker sends a state without one.
        const snoozed = { tab: { tabType: TabType.AGENT, tabId: 'root-att' }, attentionSeq: 3n, ackSeq: 1n, kind: TabAttentionKind.COMPLETED }
        expect(root.attentionSnoozedUntilMs).toBeUndefined()
        metadata.applyTabAttentionState('wkr-1', create(TabAttentionStateSchema, { ...snoozed, snoozedUntilMs: 9000n }))
        expect(view.getAgentTab('root-att')?.attentionSnoozedUntilMs).toBe(9000n)
        expect(view.getAgentTab('root-att')?.attentionSnoozedByAgent).toBeUndefined()
        metadata.applyTabAttentionState('wkr-1', create(TabAttentionStateSchema, { ...snoozed, snoozedUntilMs: 9000n, snoozedByAgent: true }))
        expect(view.getAgentTab('root-att')?.attentionSnoozedByAgent).toBe(true)
        metadata.applyTabAttentionState('wkr-1', create(TabAttentionStateSchema, snoozed))
        expect(view.getAgentTab('root-att')?.attentionSnoozedUntilMs).toBeUndefined()
        expect(view.getAgentTab('root-att')?.attentionSnoozedByAgent).toBeUndefined()

        // Native subagent and delegated child Tier-3 COMPLETED stay suppressed for dot badges.
        expect(view.getAgentTab('native-att')?.hasNotification).toBe(false)
        expect(view.getAgentTab('delegated-att')?.hasNotification).toBe(false)

        // A native subagent that asks the reader for an answer shows its dot.
        metadata.applyTabAttentionState('wkr-1', create(TabAttentionStateSchema, {
          tab: { tabType: TabType.AGENT, tabId: 'native-att' },
          attentionSeq: 3n,
          ackSeq: 2n,
          kind: TabAttentionKind.INPUT,
          occurredAtMs: 6000n,
        }))
        expect(view.getAgentTab('native-att')?.hasNotification).toBe(true)

        // Optimistic pendingAckSeq hides notification at 0 ms before ackSeq catches up.
        setPendingAck(3)
        expect(view.getAgentTab('root-att')?.hasNotification).toBe(false)

        dispose()
      })
    })
  })

  it('joins live AgentActivityState onto AgentTab reactively per agent', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        const { state, projection } = projectionMemo()
        const metadata = createTabMetadataStore()
        const statuses = createTabStatusStore()
        const agentActivity = createAgentActivityStore()
        const view = createTabView({
          projection,
          state,
          metadata,
          statuses,
          agentActivity,
        })

        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'a',
          workerId: 'wkr-1',
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'a2',
          tileId: harness.rootTileId,
          position: 'b',
          workerId: 'wkr-1',
        })

        const beforeA2 = view.getAgentTab('a2')
        expect(view.getAgentTab('a1')?.agentActivityState).toBeUndefined()
        expect(beforeA2?.agentActivityState).toBeUndefined()

        agentActivity.apply('a1', AgentActivityState.WORKING)
        expect(view.getAgentTab('a1')?.agentActivityState).toBe(AgentActivityState.WORKING)
        expect(view.getAgentTab('a2')).toBe(beforeA2)

        agentActivity.apply('a1', AgentActivityState.WAITING_FOR_USER)
        expect(view.getAgentTab('a1')?.agentActivityState).toBe(AgentActivityState.WAITING_FOR_USER)

        agentActivity.forget('a1')
        expect(view.getAgentTab('a1')?.agentActivityState).toBeUndefined()

        dispose()
      })
    })
  })

  it('orders pinned tabs before unpinned tabs in forWorkspace and forTile and updates held pinned state', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        const { view } = mountView()
        addTestTab({
          type: TabType.AGENT,
          id: 'unpinned-early',
          tileId: harness.rootTileId,
          position: 'a',
          pinned: false,
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'pinned-late',
          tileId: harness.rootTileId,
          position: 'z',
          pinned: true,
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'pinned-early',
          tileId: harness.rootTileId,
          position: 'm',
          pinned: true,
        })

        expect(view.forWorkspace(harness.workspaceId).map(t => [t.id, t.pinned])).toEqual([
          ['pinned-early', true],
          ['pinned-late', true],
          ['unpinned-early', false],
        ])
        expect(view.forTile(harness.rootTileId).map(t => t.id)).toEqual([
          'pinned-early',
          'pinned-late',
          'unpinned-early',
        ])

        // Held tab reflects pinned state updates via takeCandidate.
        patchTab(harness, 'unpinned-early', { tileId: 'unknown-tile' })
        expect(view.getById(TabType.AGENT, 'unpinned-early')?.pinned).toBe(false)
        patchTab(harness, 'unpinned-early', { pinned: true })
        expect(view.getById(TabType.AGENT, 'unpinned-early')?.pinned).toBe(true)

        dispose()
      })
    })
  })

  it('does not recompute forWorkspace, byKey, or forTile when touchMru updates while mruOrder stays reactive', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        const { view, metadata } = mountView()
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'a',
          workerId: 'wkr-1',
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'a2',
          tileId: harness.rootTileId,
          position: 'b',
          workerId: 'wkr-1',
        })

        let workspaceRuns = 0
        let tileRuns = 0
        let keyRuns = 0
        let mruRuns = 0
        let latestMruIds: string[] = []

        const initialA1 = view.getAgentTab('a1')
        createComputed(() => {
          void view.forWorkspace(harness.workspaceId)
          workspaceRuns++
        })
        createComputed(() => {
          void view.forTile(harness.rootTileId)
          tileRuns++
        })
        createComputed(() => {
          void view.getAgentTab('a1')
          keyRuns++
        })
        createComputed(() => {
          latestMruIds = view.mruOrder(harness.workspaceId).map(t => t.id)
          mruRuns++
        })

        expect(workspaceRuns).toBe(1)
        expect(tileRuns).toBe(1)
        expect(keyRuns).toBe(1)
        expect(mruRuns).toBe(1)

        const initialMruVersion = view.mruVersion()
        metadata.touchMru('a2')
        metadata.touchMru('a1')

        // Tab activation changes neither assembled tab identity nor workspace/tile maps.
        expect(view.getAgentTab('a1')).toBe(initialA1)
        expect(workspaceRuns).toBe(1)
        expect(tileRuns).toBe(1)
        expect(keyRuns).toBe(1)
        // Explicit mruOrder and MRU version subscribers still track the new ordering.
        expect(mruRuns).toBe(3)
        expect(latestMruIds).toEqual(['a1', 'a2'])
        expect(view.getMru('a1')).toBe(metadata.getMru('a1'))
        expect(view.getMru('a2')).toBe(metadata.getMru('a2'))
        expect(view.getMru('a1')).toBeGreaterThan(view.getMru('a2')!)
        expect(view.mruVersion()).toBe(initialMruVersion + 2)

        dispose()
      })
    })
  })
})
