import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  FloatingWindowRecordSchema,
  HLCSchema,
  LWWStringSchema,
  NodeKind,
  NodeRecordSchema,
  TabRecordSchema,
  UserCrdtStateSchema,
  WorkspaceContentsRecordSchema,
} from '~/generated/proto/leapmux/v1/user_crdt_pb'
import { project } from './project'
import { planTabClose, tabParentEligibility, tabWorkspaces } from './tabHierarchy'

function tab(tabId: string, parentTabId: string, tileId = 'root') {
  return create(TabRecordSchema, {
    tabId,
    tabType: TabType.AGENT,
    tileId: { value: tileId },
    parentTabId: { value: parentTabId },
  })
}

function leaf(nodeId: string) {
  return create(NodeRecordSchema, {
    nodeId,
    kind: { value: NodeKind.LEAF },
  })
}

function workspaceState() {
  return create(UserCrdtStateSchema, {
    userId: 'user-1',
    workspaces: {
      workspace: create(WorkspaceContentsRecordSchema, {
        workspaceId: 'workspace',
        rootNodeId: 'root',
      }),
    },
  })
}

describe('tabParentEligibility', () => {
  it('classifies a shared parent chain once per state revision', () => {
    const state = workspaceState()
    state.tabs.source = tab('source', '')
    const candidates: string[] = []
    for (let i = 0; i < 99; i++) {
      const id = `candidate-${i}`
      candidates.push(id)
      state.tabs[id] = tab(id, i === 0
        ? ''
        : candidates[i - 1]!)
    }

    let tabReads = 0
    let workspaceScans = 0
    let windowScans = 0
    state.tabs = new Proxy(state.tabs, {
      get(target, property, receiver) {
        if (typeof property === 'string')
          tabReads += 1
        return Reflect.get(target, property, receiver)
      },
    })
    state.workspaces = new Proxy(state.workspaces, {
      ownKeys(target) {
        workspaceScans += 1
        return Reflect.ownKeys(target)
      },
    })
    state.floatingWindows = new Proxy(state.floatingWindows, {
      ownKeys(target) {
        windowScans += 1
        return Reflect.ownKeys(target)
      },
    })

    const eligible = tabParentEligibility(state, 'source')
    expect(eligible('')).toBe(true)
    expect(eligible('source')).toBe(false)
    expect(workspaceScans).toBe(0)
    expect(windowScans).toBe(0)

    expect(candidates.toReversed().filter(eligible)).toHaveLength(99)
    expect(workspaceScans).toBe(1)
    expect(windowScans).toBe(1)
    expect(tabReads).toBe(100)
  })

  it('caches invalid ancestry without accepting malformed records', () => {
    const state = workspaceState()
    state.workspaces.other = create(WorkspaceContentsRecordSchema, {
      workspaceId: 'other',
      rootNodeId: 'other-root',
    })
    state.tabs.source = tab('source', '')
    state.tabs.descendant = tab('descendant', 'source')
    state.tabs.broken = tab('broken', 'missing')
    state.tabs.tombstoned = tab('tombstoned', '')
    state.tabs.tombstoned.tombstoneAt = create(HLCSchema, { physical: 1n, logical: 0n, clientId: 'hub' })
    state.tabs.throughTombstone = tab('through-tombstone', 'tombstoned')
    state.tabs.native = tab('native', '')
    state.tabs.native.nativeRootAgentId = create(LWWStringSchema, { value: 'source' })
    state.tabs.throughNative = tab('through-native', 'native')
    state.tabs.crossWorkspace = tab('cross-workspace', '', 'other-root')
    state.tabs.throughCross = tab('through-cross', 'cross-workspace')
    state.tabs.cycleA = tab('cycle-a', 'cycle-b')
    state.tabs.cycleB = tab('cycle-b', 'cycle-a')

    const eligible = tabParentEligibility(state, 'source')
    expect(eligible('descendant')).toBe(false)
    expect(eligible('broken')).toBe(false)
    expect(eligible('through-tombstone')).toBe(false)
    expect(eligible('through-native')).toBe(false)
    expect(eligible('cross-workspace')).toBe(false)
    expect(eligible('through-cross')).toBe(false)
    expect(eligible('cycle-a')).toBe(false)
    expect(eligible('cycle-a')).toBe(false)
  })
})

describe('tabWorkspaces', () => {
  it('agrees with the projection on root precedence, root liveness and workspace existence', () => {
    const state = workspaceState()
    state.workspaces.other = create(WorkspaceContentsRecordSchema, {
      workspaceId: 'other',
      rootNodeId: 'other-root',
    })
    state.workspaces.dead = create(WorkspaceContentsRecordSchema, {
      workspaceId: 'dead',
      rootNodeId: 'dead-root',
    })
    // A live window of another workspace claims the root of `workspace`. The
    // workspace registered that root first, so its claim wins.
    state.floatingWindows.contested = create(FloatingWindowRecordSchema, {
      windowId: 'contested',
      rootNodeId: 'root',
      workspaceId: { value: 'other' },
    })
    // A live window of a workspace that no longer exists keeps its root.
    state.floatingWindows.orphan = create(FloatingWindowRecordSchema, {
      windowId: 'orphan',
      rootNodeId: 'gone-root',
      workspaceId: { value: 'gone' },
    })
    state.nodes.root = leaf('root')
    state.nodes['dead-root'] = leaf('dead-root')
    state.nodes['dead-root'].tombstoneAt = create(HLCSchema, { physical: 1n, logical: 0n, clientId: 'hub' })
    state.nodes['gone-root'] = leaf('gone-root')
    state.tabs.source = tab('source', '')
    state.tabs.contested = tab('contested', '')
    state.tabs.underDeadRoot = tab('under-dead-root', 'source', 'dead-root')
    state.tabs.underGoneWindow = tab('under-gone-window', 'source', 'gone-root')

    const workspaceOf = tabWorkspaces(state)
    expect(workspaceOf('root')).toBe('workspace')
    expect(workspaceOf('dead-root')).toBeUndefined()
    expect(workspaceOf('gone-root')).toBeUndefined()
    expect([
      ...project(state).ownedTabs,
    ].map(row => [row.tabId, row.workspaceId]).sort())
      .toEqual([
        ['contested', 'workspace'],
        ['source', 'workspace'],
      ])

    const eligible = tabParentEligibility(state, 'source')
    expect(eligible('contested')).toBe(true)
    expect(eligible('under-dead-root')).toBe(false)
    expect(eligible('under-gone-window')).toBe(false)
  })

  it('carries the live root claim of each ordinary member in the close proof', () => {
    const state = workspaceState()
    state.nodes.root = leaf('root')
    state.nodes['dead-root'] = leaf('dead-root')
    state.nodes['dead-root'].tombstoneAt = create(HLCSchema, { physical: 1n, logical: 0n, clientId: 'hub' })
    state.nodes['gone-root'] = leaf('gone-root')
    state.floatingWindows.orphan = create(FloatingWindowRecordSchema, {
      windowId: 'orphan',
      rootNodeId: 'gone-root',
      workspaceId: { value: 'gone' },
    })
    state.tabs.source = tab('source', '')
    state.tabs.underDeadRoot = tab('under-dead-root', 'source', 'dead-root')
    state.tabs.underGoneWindow = tab('under-gone-window', 'source', 'gone-root')

    // The Hub computes the claim of a live chain even when the workspace is
    // gone, and the empty workspace ID for a dead chain. The proof must send
    // the same values or the Hub refuses the batch.
    const { plans, ordinary } = planTabClose(state, ['source'], true)
    expect(ordinary.map(tab => tab.tabId)).toEqual(['source', 'under-dead-root', 'under-gone-window'])
    expect(plans).toHaveLength(1)
    const plan = plans[0]!
    expect(plan.root?.workspaceId).toBe('workspace')
    expect(Object.fromEntries(plan.descendants.map(target => [target.tab?.tabId, target.workspaceId])))
      .toEqual({ 'under-dead-root': '', 'under-gone-window': 'gone' })
  })
})

describe('planTabClose', () => {
  /**
   * Selected leaves that share one unselected ancestor chain are each their own
   * root. The chain decides the same answer for all of them, so it is read for
   * the first leaf alone. Without that, every leaf walks the whole chain again.
   */
  it('reads a shared ancestor chain once for a batch of selected siblings', () => {
    const state = workspaceState()
    state.nodes.root = leaf('root')
    state.nodes.kept = leaf('kept')
    const depth = 64
    const width = 64
    // The chain stays in its tile. Only the leaves under its end are selected.
    state.tabs['link-0'] = tab('link-0', '', 'kept')
    for (let i = 1; i < depth; i++)
      state.tabs[`link-${i}`] = tab(`link-${i}`, `link-${i - 1}`)
    state.tabs['chain-end'] = tab('chain-end', `link-${depth - 1}`, 'kept')
    const leaves: string[] = []
    for (let i = 0; i < width; i++) {
      const id = `leaf-${i}`
      leaves.push(id)
      state.tabs[id] = tab(id, 'chain-end')
    }
    const reads = new Map<string, number>()
    state.tabs = new Proxy(state.tabs, {
      get(target, property, receiver) {
        if (typeof property === 'string' && (property.startsWith('link-') || property === 'chain-end'))
          reads.set(property, (reads.get(property) ?? 0) + 1)
        return Reflect.get(target, property, receiver)
      },
    })

    const { plans, ordinary } = planTabClose(state, leaves, true)

    // Each selected leaf is its own root, in the order the selection named them.
    expect(plans.map(plan => plan.root?.tab?.tabId)).toEqual(leaves)
    expect(ordinary.map(tab => tab.tabId)).toEqual(leaves)
    // Two full scans and the first walk read each shared record once. Every
    // other leaf stops at its cached parent, however many leaves are selected.
    expect(Object.fromEntries(reads)).toEqual(Object.fromEntries([
      ...Array.from({ length: depth }, (_, i) => [`link-${i}`, 3]),
      ['chain-end', 3],
    ]))
  })

  it('keeps the treatment of an overlapping selection, a missing link and a cycle', () => {
    const state = workspaceState()
    state.nodes.root = leaf('root')
    state.tabs.source = tab('source', '')
    state.tabs.child = tab('child', 'source')
    state.tabs.grandchild = tab('grandchild', 'child')
    // A selected ancestor absorbs the leaves under it into its own plan.
    const overlap = planTabClose(state, ['child', 'grandchild', 'source'], true)
    expect(overlap.plans.map(plan => plan.root?.tab?.tabId)).toEqual(['source'])
    expect(overlap.ordinary.map(tab => tab.tabId)).toEqual(['source', 'child', 'grandchild'])

    // A parent record that is missing ends the chain, so the tab is a root.
    state.tabs.orphan = tab('orphan', 'missing')
    expect(planTabClose(state, ['orphan'], true).plans.map(plan => plan.root?.tab?.tabId)).toEqual(['orphan'])

    // A cycle is a reason to skip the seed, in the cycle and below it.
    state.tabs.cycleA = tab('cycle-a', 'cycle-b')
    state.tabs.cycleB = tab('cycle-b', 'cycle-a')
    state.tabs.underCycle = tab('under-cycle', 'cycle-a')
    const cyclic = planTabClose(state, ['cycle-a', 'cycle-b', 'under-cycle'], true)
    expect(cyclic.plans).toEqual([])
    expect(cyclic.ordinary).toEqual([])
  })
})
