import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { HLCSchema, NodeKind } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import { CrdtOpSchema, CreateWorkspaceOpSchema, SetNodeRegisterOpSchema, SetTabRegisterOpSchema, TombstoneNodeOpSchema } from '~/generated/proto/leapmux/v1/user_ops_pb'
import { applyOp, HLCClock, hlcCmp, hlcIsZero, newState, project } from '~/lib/crdt'

import { addCheckoutPin, generateId, removeCheckoutPin } from './ops'

describe('checkout pin membership', () => {
  it('keeps a concurrent addition, ignores a replay and drops pins on workspace deletion', () => {
    const state = newState('u')
    const ctx = {
      clock: new HLCClock('client'),
      originClientId: 'client',
    }
    const workspaceId = generateId()
    const workerId = generateId()
    const a = generateId()
    const b = generateId()
    applyOp(state, createWorkspace(workspaceId, 'root', hlc(1n, 0n, 'hub')))
    const first = addCheckoutPin(ctx, workspaceId, workerId, a)
    applyOp(state, first, hlc(2n, 0n, 'hub'))
    applyOp(state, addCheckoutPin(ctx, workspaceId, workerId, b), hlc(3n, 0n, 'hub'))
    applyOp(state, removeCheckoutPin(ctx, workspaceId, a), hlc(4n, 0n, 'hub'))
    applyOp(state, first, hlc(2n, 0n, 'hub'))
    const pins = state.workspaces[workspaceId]!.pins
    expect(pins[a]?.removedAt?.physical).toBe(4n)
    expect(pins[b]?.workerId).toBe(workerId)
    expect(pins[b]?.removedAt).toBeUndefined()
    applyOp(state, create(CrdtOpSchema, {
      body: {
        case: 'tombstoneWorkspace',
        value: { workspaceId },
      },
    }), hlc(5n, 0n, 'hub'))
    applyOp(state, first, hlc(2n, 0n, 'hub'))
    expect(state.workspaces).toEqual({})
    expect(state.tabs).toEqual({})
  })
})

function hlc(physical: bigint, logical: bigint, clientId: string) {
  return create(HLCSchema, { physical, logical, clientId })
}

function setNodeKind(nodeId: string, kind: NodeKind, atHlc: ReturnType<typeof hlc>) {
  return create(CrdtOpSchema, {
    opId: `set-${nodeId}-kind`,
    canonicalHlc: atHlc,
    body: {
      case: 'setNodeRegister',
      value: create(SetNodeRegisterOpSchema, {
        nodeId,
        field: { case: 'kind', value: kind },
      }),
    },
  })
}

function setNodePosition(nodeId: string, position: string, atHlc: ReturnType<typeof hlc>) {
  return create(CrdtOpSchema, {
    opId: `set-${nodeId}-pos-${position}`,
    canonicalHlc: atHlc,
    body: {
      case: 'setNodeRegister',
      value: create(SetNodeRegisterOpSchema, {
        nodeId,
        field: { case: 'position', value: position },
      }),
    },
  })
}

function setNodeParentId(nodeId: string, parentId: string, atHlc: ReturnType<typeof hlc>) {
  return create(CrdtOpSchema, {
    opId: `set-${nodeId}-parent`,
    canonicalHlc: atHlc,
    body: {
      case: 'setNodeRegister',
      value: create(SetNodeRegisterOpSchema, {
        nodeId,
        field: { case: 'parentId', value: parentId },
      }),
    },
  })
}

function tombstoneNode(nodeId: string, atHlc: ReturnType<typeof hlc>) {
  return create(CrdtOpSchema, {
    opId: `tomb-${nodeId}`,
    canonicalHlc: atHlc,
    body: {
      case: 'tombstoneNode',
      value: create(TombstoneNodeOpSchema, { nodeId }),
    },
  })
}

function setTabTileId(tabId: string, tileId: string, atHlc: ReturnType<typeof hlc>) {
  return create(CrdtOpSchema, {
    opId: `set-${tabId}-tile`,
    canonicalHlc: atHlc,
    body: {
      case: 'setTabRegister',
      value: create(SetTabRegisterOpSchema, {
        tab: { tabType: TabType.AGENT, tabId },
        field: { case: 'tileId', value: tileId },
      }),
    },
  })
}

function createWorkspace(workspaceId: string, rootNodeId: string, atHlc: ReturnType<typeof hlc>) {
  return create(CrdtOpSchema, {
    opId: `create-ws-${workspaceId}`,
    canonicalHlc: atHlc,
    body: {
      case: 'createWorkspace',
      value: create(CreateWorkspaceOpSchema, { workspaceId, rootNodeId }),
    },
  })
}

describe('crdt apply', () => {
  it('lww: higher hlc wins', () => {
    const state = newState('user')
    applyOp(state, setNodePosition('n1', 'A', hlc(10n, 0n, 'a')))
    applyOp(state, setNodePosition('n1', 'B', hlc(20n, 0n, 'b')))
    expect(state.nodes.n1?.position?.value).toBe('B')
  })

  it('lww: lower hlc drops', () => {
    const state = newState('user')
    applyOp(state, setNodePosition('n1', 'B', hlc(20n, 0n, 'b')))
    applyOp(state, setNodePosition('n1', 'A', hlc(10n, 0n, 'a')))
    expect(state.nodes.n1?.position?.value).toBe('B')
  })

  it('tombstone clears non-tombstone registers', () => {
    const state = newState('user')
    applyOp(state, setNodePosition('n1', 'A', hlc(10n, 0n, 'a')))
    applyOp(state, tombstoneNode('n1', hlc(20n, 0n, 'a')))
    expect(state.nodes.n1?.position).toBeUndefined()
    expect(hlcIsZero(state.nodes.n1?.tombstoneAt)).toBe(false)
  })

  it('set after tombstone (later HLC) drops', () => {
    const state = newState('user')
    applyOp(state, tombstoneNode('n1', hlc(20n, 0n, 'a')))
    applyOp(state, setNodePosition('n1', 'X', hlc(30n, 0n, 'a')))
    expect(state.nodes.n1?.position).toBeUndefined()
  })

  it('parent_id is set-once', () => {
    const state = newState('user')
    applyOp(state, setNodeParentId('n1', 'P1', hlc(10n, 0n, 'a')))
    applyOp(state, setNodeParentId('n1', 'P2', hlc(20n, 0n, 'b')))
    expect(state.nodes.n1?.parentId).toBe('P1')
  })

  // Regression: the op that assigned a workspace's root once early-returned
  // when `state.workspaces[workspaceId]` was missing, which left
  // `state.workspaces[wsId]` undefined: the agent tab seed waited forever for
  // `rootNodeId != ''`, and the new workspace appeared tile-less. The create
  // op makes the record itself.
  it('creates the WorkspaceContentsRecord from createWorkspace', () => {
    const state = newState('user')
    expect(state.workspaces.w1).toBeUndefined()
    applyOp(state, createWorkspace('w1', 'root1', hlc(1n, 0n, 'a')))
    expect(state.workspaces.w1).toBeDefined()
    expect(state.workspaces.w1?.rootNodeId).toBe('root1')
  })

  // The op is set-once: re-applying with a different root id must not
  // overwrite an already-seeded record.
  it('is set-once on the rootNodeId slot for createWorkspace', () => {
    const state = newState('user')
    applyOp(state, createWorkspace('w1', 'root1', hlc(1n, 0n, 'a')))
    applyOp(state, createWorkspace('w1', 'root2', hlc(2n, 0n, 'a')))
    expect(state.workspaces.w1?.rootNodeId).toBe('root1')
  })

  it('-0.0 normalizes to +0.0 on double registers', () => {
    const state = newState('user')
    const op = create(CrdtOpSchema, {
      opId: 'fw-x',
      canonicalHlc: hlc(10n, 0n, 'a'),
      body: {
        case: 'setFloatingWindowRegister',
        value: {
          $typeName: 'leapmux.v1.SetFloatingWindowRegisterOp',
          windowId: 'w1',
          field: { case: 'x', value: -0 },
        } as never,
      },
    })
    applyOp(state, op)
    expect(Object.is(state.floatingWindows.w1?.x?.value, 0)).toBe(true)
    expect(Object.is(state.floatingWindows.w1?.x?.value, -0)).toBe(false)
  })
})

describe('crdt hlc', () => {
  it('cmp orders lex by (physical, logical, clientId)', () => {
    const a = hlc(10n, 0n, 'a')
    const b = hlc(10n, 1n, 'a')
    const c = hlc(11n, 0n, 'a')
    const d = hlc(10n, 0n, 'b')
    expect(hlcCmp(a, b)).toBe(-1)
    expect(hlcCmp(b, c)).toBe(-1)
    expect(hlcCmp(a, d)).toBe(-1)
    expect(hlcCmp(a, hlc(10n, 0n, 'a'))).toBe(0)
  })

  it('clock tick monotonic + observe seeds past', () => {
    const c = new HLCClock('client-1')
    const t1 = c.tick(100)
    const t2 = c.tick(100)
    const t3 = c.tick(200)
    expect(t1.logical).toBe(0n)
    expect(t2.logical).toBe(1n)
    expect(t3.physical).toBe(200n)

    c.observe(hlc(500n, 7n, 'other'))
    const t4 = c.tick(100)
    expect(t4.physical).toBe(500n)
    expect(t4.logical).toBe(8n)
  })
})

describe('crdt project', () => {
  it('skips tombstoned nodes from main tree', () => {
    const state = newState('user')
    state.workspaces.w1 = {
      $typeName: 'leapmux.v1.WorkspaceContentsRecord',
      workspaceId: 'w1',
      rootNodeId: 'root1',
      pins: {},
    }
    applyOp(state, setNodeKind('root1', NodeKind.LEAF, hlc(1n, 0n, 'a')))
    applyOp(state, setNodeKind('child', NodeKind.LEAF, hlc(2n, 0n, 'a')))
    applyOp(state, setNodeParentId('child', 'root1', hlc(2n, 1n, 'a')))
    applyOp(state, tombstoneNode('child', hlc(3n, 0n, 'a')))

    const proj = project(state)
    const ws = proj.workspaces.get('w1')!
    expect(ws.mainTree.children).toHaveLength(0)
  })

  it('drops tabs whose tile_id resolves to nothing', () => {
    const state = newState('user')
    state.workspaces.w1 = {
      $typeName: 'leapmux.v1.WorkspaceContentsRecord',
      workspaceId: 'w1',
      rootNodeId: 'root1',
      pins: {},
    }
    applyOp(state, setNodeKind('root1', NodeKind.LEAF, hlc(1n, 0n, 'a')))
    // Tab points at a non-existent tile.
    applyOp(state, setTabTileId('t1', 'ghost', hlc(2n, 0n, 'a')))
    const proj = project(state)
    expect(proj.renderedTabs.find(t => t.tabId === 't1')).toBeUndefined()
    expect(proj.ownedTabs.find(t => t.tabId === 't1')).toBeUndefined()
  })

  it('renders single-child SPLIT as the surviving child, under the child own id', () => {
    const state = newState('user')
    state.workspaces.w1 = {
      $typeName: 'leapmux.v1.WorkspaceContentsRecord',
      workspaceId: 'w1',
      rootNodeId: 'root1',
      pins: {},
    }
    applyOp(state, setNodeKind('root1', NodeKind.SPLIT, hlc(1n, 0n, 'a')))
    applyOp(state, setNodeKind('child', NodeKind.LEAF, hlc(2n, 0n, 'a')))
    applyOp(state, setNodeParentId('child', 'root1', hlc(2n, 1n, 'a')))
    applyOp(state, setNodePosition('child', 'N', hlc(2n, 2n, 'a')))
    const proj = project(state)
    const ws = proj.workspaces.get('w1')!
    // The rendered surface is the CHILD, under the child's own node id.
    // Re-keying it to the SPLIT's id used to give one surface two identities --
    // the leaf's real, writable CRDT id and the ancestor's -- which left tabs
    // anchored to a tile the tree no longer advertised.
    expect(ws.mainTree.nodeId).toBe('child')
    expect(ws.mainTree.kind).toBe(NodeKind.LEAF)
  })

  // Regression: `registeredRoots` had an inverted `!hlcIsZero` guard
  // that excluded LIVE floating windows from the root set instead of
  // tombstoned ones. As a result the projection couldn't resolve any
  // tab whose tile lived inside a floating window — `resolveTileWorkspace`
  // walked up to the floating-window root and didn't find it in the
  // root set, so the tab was dropped from `renderedTabs`/`ownedTabs`.
  // `reconcileFromProjection` then deleted the tab from the local tab
  // store, and a popped-out tab vanished immediately.
  //
  // The backend equivalent `backend/internal/hub/crdt/project.go`
  // skips tombstoned windows with `if !HLCIsZero(fw.GetTombstoneAt()) continue`;
  // the two implementations must agree on this guard.
  it('renders a tab whose tile is a LIVE floating window root', () => {
    const state = newState('user')
    state.workspaces.w1 = {
      $typeName: 'leapmux.v1.WorkspaceContentsRecord',
      workspaceId: 'w1',
      rootNodeId: 'mainRoot',
      pins: {},
    }
    applyOp(state, setNodeKind('mainRoot', NodeKind.LEAF, hlc(1n, 0n, 'a')))
    // Floating window with its own LEAF root, both live.
    applyOp(state, setNodeKind('fwRoot', NodeKind.LEAF, hlc(2n, 0n, 'a')))
    state.floatingWindows.fw1 = {
      $typeName: 'leapmux.v1.FloatingWindowRecord',
      windowId: 'fw1',
      rootNodeId: 'fwRoot',
      workspaceId: { $typeName: 'leapmux.v1.StringRegister', value: 'w1' },
    } as never
    // Tab sits on the floating window's root tile.
    applyOp(state, setTabTileId('tab1', 'fwRoot', hlc(3n, 0n, 'a')))

    const proj = project(state)
    const rendered = proj.renderedTabs.find(t => t.tabId === 'tab1')
    expect(rendered).toBeDefined()
    expect(rendered!.workspaceId).toBe('w1')
    expect(rendered!.tileId).toBe('fwRoot')
    const owned = proj.ownedTabs.find(t => t.tabId === 'tab1')
    expect(owned).toBeDefined()
    expect(owned!.workspaceId).toBe('w1')
  })

  // Mirror regression: tabs whose tile lives in a TOMBSTONED floating
  // window must NOT render. (The fix mustn't simply flip the guard
  // without the !== '' check; this test covers the negative case too.)
  it('drops tabs whose tile is a TOMBSTONED floating window root', () => {
    const state = newState('user')
    state.workspaces.w1 = {
      $typeName: 'leapmux.v1.WorkspaceContentsRecord',
      workspaceId: 'w1',
      rootNodeId: 'mainRoot',
      pins: {},
    }
    applyOp(state, setNodeKind('mainRoot', NodeKind.LEAF, hlc(1n, 0n, 'a')))
    applyOp(state, setNodeKind('fwRoot', NodeKind.LEAF, hlc(2n, 0n, 'a')))
    state.floatingWindows.fw1 = {
      $typeName: 'leapmux.v1.FloatingWindowRecord',
      windowId: 'fw1',
      rootNodeId: 'fwRoot',
      workspaceId: { $typeName: 'leapmux.v1.StringRegister', value: 'w1' },
      tombstoneAt: hlc(5n, 0n, 'a'),
    } as never
    applyOp(state, setTabTileId('tab1', 'fwRoot', hlc(3n, 0n, 'a')))

    const proj = project(state)
    expect(proj.renderedTabs.find(t => t.tabId === 'tab1')).toBeUndefined()
    expect(proj.ownedTabs.find(t => t.tabId === 'tab1')).toBeUndefined()
  })

  // Regression: covers tabs that land on a descendant of a live
  // floating window's root (e.g. an inner-tree split inside a popped-
  // out window). resolveTileWorkspace must walk parent_id up to the
  // floating-window root and find it registered.
  it('renders a tab whose tile descends from a live floating window root', () => {
    const state = newState('user')
    state.workspaces.w1 = {
      $typeName: 'leapmux.v1.WorkspaceContentsRecord',
      workspaceId: 'w1',
      rootNodeId: 'mainRoot',
      pins: {},
    }
    applyOp(state, setNodeKind('mainRoot', NodeKind.LEAF, hlc(1n, 0n, 'a')))
    // Floating window with a SPLIT root and a LEAF child.
    applyOp(state, setNodeKind('fwRoot', NodeKind.SPLIT, hlc(2n, 0n, 'a')))
    applyOp(state, setNodeKind('fwLeaf', NodeKind.LEAF, hlc(2n, 1n, 'a')))
    applyOp(state, setNodeParentId('fwLeaf', 'fwRoot', hlc(2n, 2n, 'a')))
    applyOp(state, setNodePosition('fwLeaf', 'N', hlc(2n, 3n, 'a')))
    state.floatingWindows.fw1 = {
      $typeName: 'leapmux.v1.FloatingWindowRecord',
      windowId: 'fw1',
      rootNodeId: 'fwRoot',
      workspaceId: { $typeName: 'leapmux.v1.StringRegister', value: 'w1' },
    } as never
    applyOp(state, setTabTileId('tab1', 'fwLeaf', hlc(3n, 0n, 'a')))

    const proj = project(state)
    const rendered = proj.renderedTabs.find(t => t.tabId === 'tab1')
    // Single-child SPLIT collapses, so fwLeaf's tile_id stays valid
    // (resolveTileWorkspace walks to fwRoot). The tab is rendered.
    expect(rendered).toBeDefined()
    expect(rendered!.workspaceId).toBe('w1')
  })
})
