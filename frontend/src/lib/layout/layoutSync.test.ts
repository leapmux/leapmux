import { zstdCompressSync } from 'node:zlib'
import { create, toBinary } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import { DEFAULT_MAX_MESSAGE_SIZE } from '~/generated/contracts/wire'
import { ContentCompression } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { LayoutStateSnapshotSchema, NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { LayoutRecordsSchema, LayoutSyncSchema } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { after } from '~/lib/lexorank'
import { orderedLayoutRecords } from '~/test-support/orderedLayoutRecords'
import { applyLayoutRecords, decodeLayoutRecords } from './layoutSync'
import { equalRatios, MAX_GRID_DIMENSION } from './reducer'
import * as layoutState from './state'

const a = 'A'.repeat(48)
const b = 'B'.repeat(48)
const ids = ['f59f924e-2a5d-469a-8ba8-d14aa0349a73-1', 'x'.repeat(128), a]

function baseRecords() {
  return create(LayoutRecordsSchema, {
    workspaces: [{ workspaceId: 'ws', rootNodeId: 'tile' }],
    nodes: [{ workspaceId: 'ws', nodeId: 'tile', kind: NodeKind.LEAF }],
    groups: [{
      workspaceId: 'ws',
      tileId: 'tile',
      workerId: 'worker',
      tabs: ids.map((tabId, i) => ({
        tab: { tabId, tabType: TabType.FILE },
        position: i ? 'b' : 'n',
        createdRev: BigInt(i + 1),
        displayMode: 0,
      })),
      sharedPrefixLengths: [0, 1, 2],
    }],
  })
}

function full() {
  return create(LayoutSyncSchema, { snapshotId: a, rev: 1n, userId: 'u', body: { case: 'records', value: baseRecords() } })
}

describe('applyLayoutRecords', () => {
  it('validates opaque ranks by value and keeps arranged empty summaries', () => {
    const sync = full()
    const base = applyLayoutRecords(sync, baseRecords(), 'u')
    const rank = { workerId: 'worker', locationId: new Uint8Array(32) }
    const patch = { ...sync, baseId: a, snapshotId: b, rev: 2n }
    const changes = (locationRanks: typeof rank[], locationsArranged = true) => create(LayoutRecordsSchema, {
      workspaces: [{ workspaceId: 'ws', rootNodeId: 'tile', locationsArranged, locationRanks }],
    })
    for (const records of [
      changes([rank], false),
      changes([rank, { ...rank, locationId: rank.locationId.slice() }]),
      changes([{ ...rank, workerId: '' }]),
      changes([{ ...rank, locationId: new Uint8Array(31) }]),
    ]) {
      expect(() => applyLayoutRecords(patch, records, 'u', base)).toThrow('Invalid layout update')
      expect(base.state.workspaces.ws?.locationsArranged).toBe(false)
    }
    const arranged = applyLayoutRecords(patch, changes([rank]), 'u', base)
    expect(arranged.state.tabs).toBe(base.state.tabs)
    expect(arranged.state.tabs[a]?.createdRev).toBe(3n)
    expect(arranged.state.workspaces.ws?.locationRanks).toEqual([rank])
    const cleared = applyLayoutRecords({ ...sync, baseId: b, rev: 3n }, changes([]), 'u', arranged)
    expect(cleared.state.workspaces.ws).toMatchObject({ locationsArranged: true, locationRanks: [] })
  })

  it('advances a revision without walking an unchanged graph', () => {
    const sync = full()
    const original = applyLayoutRecords(sync, baseRecords(), 'u')
    const ownKeys = vi.fn(Reflect.ownKeys)
    const tabs = new Proxy<typeof original.state.tabs>(original.state.tabs, { ownKeys })
    const baseline = { ...original, state: { ...original.state, tabs } }
    const patch = { ...sync, baseId: a, snapshotId: b, rev: 2n }
    const records = create(LayoutRecordsSchema)
    const next = applyLayoutRecords(patch, records, 'u', baseline)
    expect(next.id).toBe(b)
    expect(next.state.rev).toBe(2n)
    expect(next.state.tabs).toBe(tabs)
    expect(ownKeys).not.toHaveBeenCalled()
    expect(() => applyLayoutRecords({ ...patch, rev: 0n }, records, 'u', baseline)).toThrow('Invalid layout update')
    expect(() => applyLayoutRecords(patch, records, 'other', baseline)).toThrow('Invalid layout update')
  })

  it('reconstructs portable identifiers, exact ranks and optional zero and shares unchanged records', async () => {
    const sync = full()
    const original = applyLayoutRecords(sync, await decodeLayoutRecords(sync), 'u')
    expect(Object.values(original.state.tabs).map(t => [t.tabId, t.position, t.displayMode]))
      .toEqual(ids.map((id, i) => [id, `n${'b'.repeat(i)}`, 0]))
    const records = create(LayoutRecordsSchema, { removedTabIds: [a] })
    const patch = { ...sync, baseId: a, snapshotId: b, rev: 2n }
    const next = applyLayoutRecords(patch, records, 'u', original)
    expect(next.state.nodes).toBe(original.state.nodes)
    expect(next.state.tabs[ids[0]!]).toBe(original.state.tabs[ids[0]!])
    expect(next.state.tabs[a]).toBeUndefined()
    expect(original.state.tabs[a]).toBeDefined()
    expect(() => applyLayoutRecords(patch, records, 'u', next)).toThrow('Invalid layout update')
    expect(() => applyLayoutRecords(patch, records, 'other', original)).toThrow('Invalid layout update')
    expect(() => applyLayoutRecords(patch, records, 'u')).toThrow('Invalid layout update')
    expect(Object.keys(applyLayoutRecords(sync, create(LayoutRecordsSchema), 'u', original).state.tabs)).toEqual([])
  })

  it('rejects duplicate and contradictory operations, malformed groups and invalid owners', () => {
    const sync = full()
    const base = applyLayoutRecords(sync, baseRecords(), 'u')
    for (const corrupt of [
      (r: ReturnType<typeof baseRecords>) => r.groups[0]!.sharedPrefixLengths.pop(),
      (r: ReturnType<typeof baseRecords>) => { r.groups[0]!.sharedPrefixLengths[1] = 2 },
      (r: ReturnType<typeof baseRecords>) => { r.groups[0]!.tabs[0]!.position = 'a' },
      (r: ReturnType<typeof baseRecords>) => { r.groups[0]!.tabs[0]!.tab!.tabId = 'COn' },
      (r: ReturnType<typeof baseRecords>) => { r.groups[0]!.tabs[0]!.tab!.tabId = 'x'.repeat(129) },
      (r: ReturnType<typeof baseRecords>) => { r.nodes[0]!.workspaceId = 'wrong' },
      (r: ReturnType<typeof baseRecords>) => { r.nodes[0]!.parentId = 'tile' },
      (r: ReturnType<typeof baseRecords>) => r.workspaces.push(r.workspaces[0]!),
      (r: ReturnType<typeof baseRecords>) => r.removedTabIds.push(a),
    ]) {
      const records = baseRecords()
      corrupt(records)
      expect(() => applyLayoutRecords({ ...sync, baseId: a, snapshotId: b }, records, 'u', base)).toThrow('Invalid layout update')
      expect(base.state.tabs[a]?.position).toBe('nbb')
    }
    expect(() => applyLayoutRecords({ ...sync, snapshotId: 'bad' }, baseRecords(), 'u')).toThrow('Invalid layout update')
  })

  it.each(['rows', 'columns'])('rejects a grid with too many %s even without children', (axis) => {
    const gridRows = axis === 'rows' ? MAX_GRID_DIMENSION + 1 : 1
    const gridCols = axis === 'columns' ? MAX_GRID_DIMENSION + 1 : 1
    const records = create(LayoutRecordsSchema, {
      workspaces: [{ workspaceId: 'ws', rootNodeId: 'grid' }],
      nodes: [{
        workspaceId: 'ws',
        nodeId: 'grid',
        kind: NodeKind.GRID,
        gridRows,
        gridCols,
        rowRatios: equalRatios(gridRows),
        colRatios: equalRatios(gridCols),
      }],
    })
    expect(() => applyLayoutRecords(full(), records, 'u')).toThrow('Invalid layout update')
  })

  it('preserves sparse grids and rejects a patch that repeats a grid cell', () => {
    const dimension = MAX_GRID_DIMENSION
    const lastCell = `${dimension - 1},${dimension - 1}`
    const records = create(LayoutRecordsSchema, {
      workspaces: [{ workspaceId: 'ws', rootNodeId: 'grid' }],
      nodes: [
        {
          workspaceId: 'ws',
          nodeId: 'grid',
          kind: NodeKind.GRID,
          gridRows: dimension,
          gridCols: dimension,
          rowRatios: equalRatios(dimension),
          colRatios: equalRatios(dimension),
        },
        { workspaceId: 'ws', nodeId: 'first', parentId: 'grid', kind: NodeKind.LEAF, position: '0,0' },
        { workspaceId: 'ws', nodeId: 'last', parentId: 'grid', kind: NodeKind.LEAF, position: lastCell },
      ],
    })
    const baseline = applyLayoutRecords(full(), records, 'u')
    expect(baseline.state.nodes.last?.position).toBe(lastCell)
    const patch = create(LayoutRecordsSchema, {
      nodes: [{ ...records.nodes[2]!, position: '0,0' }],
    })
    expect(() => applyLayoutRecords({ ...full(), baseId: a, snapshotId: b }, patch, 'u', baseline))
      .toThrow('Invalid layout update')
    expect(baseline.state.nodes.last?.position).toBe(lastCell)
  })

  it.each(['file transcript', 'ordinary parent', 'self root', 'different Worker', 'file root', 'native root'] as const)(
    'rejects invalid native lineage with a %s',
    (failure) => {
      const records = baseRecords()
      const group = records.groups[0]!
      const [root, intermediate, transcript] = group.tabs
      root!.tab!.tabType = failure === 'file root' ? TabType.FILE : TabType.AGENT
      transcript!.tab!.tabType = failure === 'file transcript' ? TabType.FILE : TabType.AGENT
      transcript!.nativeRootAgentId = failure === 'self root' ? ids[2]! : ids[0]!
      if (failure === 'ordinary parent')
        transcript!.parentTabId = ids[0]!
      if (failure === 'different Worker') {
        group.tabs.pop()
        group.sharedPrefixLengths.pop()
        records.groups.push({
          ...group,
          workerId: 'other-worker',
          tabs: [{ ...transcript!, position: 'nbb' }],
          sharedPrefixLengths: [0],
        })
      }
      if (failure === 'native root') {
        intermediate!.tab!.tabType = TabType.AGENT
        intermediate!.nativeRootAgentId = ids[0]!
        transcript!.nativeRootAgentId = ids[1]!
      }
      expect(() => applyLayoutRecords(full(), records, 'u')).toThrow('Invalid layout update')
    },
  )

  it.each(['self', 'cycle', 'other workspace', 'file', 'native transcript'])('rejects %s in an ordinary tab parent relationship', (invalidParent) => {
    const prior = baseRecords()
    const group = prior.groups[0]!
    const first = group.tabs[0]!
    const second = group.tabs[1]!
    first.tab!.tabType = TabType.AGENT
    second.tab!.tabType = invalidParent === 'file' ? TabType.FILE : TabType.TERMINAL
    if (invalidParent === 'cycle')
      second.parentTabId = ids[0]!
    if (invalidParent === 'native transcript') {
      second.tab!.tabType = TabType.AGENT
      second.nativeRootAgentId = ids[0]!
    }
    if (invalidParent === 'other workspace') {
      prior.workspaces.push({ ...prior.workspaces[0]!, workspaceId: 'other', rootNodeId: 'other-tile' })
      prior.nodes.push({ ...prior.nodes[0]!, workspaceId: 'other', nodeId: 'other-tile' })
      group.tabs.splice(1, 1)
      group.sharedPrefixLengths.pop()
      prior.groups.push({
        ...group,
        workspaceId: 'other',
        tileId: 'other-tile',
        tabs: [{ ...second, position: 'nb' }],
        sharedPrefixLengths: [0],
      })
    }
    const sync = full()
    const baseline = applyLayoutRecords(sync, prior, 'u')
    const update = {
      ...first,
      parentTabId: invalidParent === 'self' ? ids[0]! : ids[1]!,
    }
    const patch = create(LayoutRecordsSchema, {
      groups: [{
        ...group,
        tabs: [update],
        sharedPrefixLengths: [0],
      }],
    })
    expect(() => applyLayoutRecords({ ...sync, baseId: a, snapshotId: b }, patch, 'u', baseline)).toThrow('Invalid layout update')
    expect(baseline.state.tabs[ids[0]!]!.parentTabId).toBe('')
    expect(baseline.state.tabs[ids[1]!]!.parentTabId).toBe(second.parentTabId)
  })

  it('preserves unresolved ordinary parents and native lineage across workspaces', () => {
    const records = baseRecords()
    const group = records.groups[0]!
    const root = group.tabs[0]!
    const child = group.tabs[1]!
    const transcript = group.tabs[2]!
    root.tab!.tabType = TabType.AGENT
    root.parentTabId = 'unresolved-parent'
    child.parentTabId = root.tab!.tabId
    transcript.tab!.tabType = TabType.AGENT
    transcript.nativeRootAgentId = root.tab!.tabId
    records.workspaces.push({ ...records.workspaces[0]!, workspaceId: 'other', rootNodeId: 'other-tile' })
    records.nodes.push({ ...records.nodes[0]!, workspaceId: 'other', nodeId: 'other-tile' })
    group.tabs = [root]
    group.sharedPrefixLengths = [0]
    records.groups.push({
      ...group,
      workerId: 'other-worker',
      tabs: [{ ...child, position: 'nb' }],
    }, {
      ...group,
      workspaceId: 'other',
      tileId: 'unresolved-tile',
      tabs: [{ ...transcript, position: 'n' }],
    })
    const initial = applyLayoutRecords(full(), records, 'u')
    expect(initial.state.tabs[ids[0]!]!.parentTabId).toBe('unresolved-parent')
    expect(initial.state.tabs[ids[1]!]!.parentTabId).toBe(ids[0])
    expect(initial.state.tabs[a]).toMatchObject({ nativeRootAgentId: ids[0], tileId: 'unresolved-tile' })

    const patch = create(LayoutRecordsSchema, { removedTabIds: [ids[0]!] })
    const next = applyLayoutRecords({ ...full(), baseId: a, snapshotId: b }, patch, 'u', initial)
    expect(next.state.tabs[ids[1]!]!.parentTabId).toBe(ids[0])
    expect(next.state.tabs[a]!.nativeRootAgentId).toBe(ids[0])
  })

  it('limits the expanded rank sum even across several groups and patches', () => {
    const records = baseRecords()
    const group = records.groups[0]!
    const length = DEFAULT_MAX_MESSAGE_SIZE / 256
    group.tabs = Array.from({ length: 256 }, (_, i) => ({
      ...group.tabs[0]!,
      tab: { ...group.tabs[0]!.tab!, tabId: String(i) },
      position: i === 0 ? 'n'.repeat(length) : '',
    }))
    group.sharedPrefixLengths = group.tabs.map((_, i) => i === 0 ? 0 : length)
    const base = applyLayoutRecords(full(), records, 'u')
    expect(base.state.tabs['255']?.position.length).toBe(length)
    group.tabs.at(-1)!.position = 'b'
    expect(() => applyLayoutRecords(full(), records, 'u')).toThrow('Invalid layout update')
    const patch = { ...full(), baseId: a, snapshotId: b }
    const convert = vi.spyOn(layoutState, 'tabFromProto')
    try {
      expect(() => applyLayoutRecords(patch, baseRecords(), 'u', base)).toThrow('Invalid layout update')
      expect(convert).not.toHaveBeenCalled()
    }
    finally {
      convert.mockRestore()
    }

    const reclaimed = baseRecords()
    reclaimed.removedTabIds.push('255')
    reclaimed.groups[0]!.tabs[0]!.tab!.tabId = '254'
    const next = applyLayoutRecords(patch, reclaimed, 'u', base)
    expect(next.state.tabs['255']).toBeUndefined()
    expect(next.state.tabs['254']?.position).toBe('n')
    expect(next.state.tabs[ids[1]!]?.position).toBe('nb')
    expect(Object.keys(next.state.tabs)).toHaveLength(257)
  })

  it('matches a fresh graph after moving a pinned tab to a floating window and closing it', () => {
    const initial = baseRecords()
    const group = initial.groups[0]!
    const moving = group.tabs.at(-1)!
    moving.tab!.tabType = TabType.AGENT
    const before = applyLayoutRecords(full(), initial, 'u')
    const add = create(LayoutRecordsSchema, {
      nodes: [{ workspaceId: 'ws', nodeId: 'floating', kind: NodeKind.LEAF }],
      floatingWindows: [{ workspaceId: 'ws', windowId: 'window', rootNodeId: 'floating', width: 400, height: 300, opacity: 1 }],
      groups: [{
        workspaceId: 'ws',
        tileId: 'floating',
        workerId: 'worker',
        tabs: [{ ...moving, position: 'n', pinned: true, parentRev: 2n, nativeRootAgentId: 'root' }],
        sharedPrefixLengths: [0],
      }],
    })
    const moved = applyLayoutRecords({ ...full(), baseId: a, snapshotId: b, rev: 2n }, add, 'u', before)
    group.tabs.pop()
    group.sharedPrefixLengths.pop()
    const complete = create(LayoutRecordsSchema, {
      ...initial,
      nodes: [...initial.nodes, ...add.nodes],
      floatingWindows: add.floatingWindows,
      groups: [...initial.groups, ...add.groups],
    })
    expect(moved.state).toEqual(applyLayoutRecords({ ...full(), rev: 2n }, complete, 'u').state)
    const resized = create(LayoutRecordsSchema, { floatingWindows: [{ ...add.floatingWindows[0]!, width: 500 }] })
    const middle = applyLayoutRecords({ ...full(), baseId: b, rev: 3n }, resized, 'u', moved)
    expect(middle.state.floatingWindows.window?.width).toBe(500)
    expect(middle.state.tabs).toBe(moved.state.tabs)
    const close = create(LayoutRecordsSchema, { removedNodeIds: ['floating'], removedWindowIds: ['window'], removedTabIds: [a] })
    const last = applyLayoutRecords({ ...full(), baseId: a, snapshotId: b, rev: 4n }, close, 'u', middle)
    expect(last.state).toEqual(applyLayoutRecords({ ...full(), rev: 4n }, initial, 'u').state)
  })

  it('matches replacements for repeated pin and rank edits', () => {
    const sync = full()
    const records = baseRecords()
    const group = records.groups[0]!
    group.sharedPrefixLengths = [0, 0, 0]
    let base = applyLayoutRecords(sync, records, 'u')
    let seed = 3
    for (let index = 0; index < 100; index++) {
      seed = (seed * 16807) % 2147483647
      const tab = group.tabs[seed % 3]!
      tab.position = after(tab.position)
      tab.pinned = !tab.pinned
      const patch = create(LayoutRecordsSchema, { groups: [{ ...group, tabs: [tab], sharedPrefixLengths: [0] }] })
      base = applyLayoutRecords({ ...sync, baseId: base.id, snapshotId: base.id === a ? b : a }, patch, 'u', base)
      expect(base.state).toEqual(applyLayoutRecords(sync, records, 'u').state)
    }
  })
})

describe('decodeLayoutRecords', () => {
  const raw = toBinary(LayoutRecordsSchema, baseRecords())
  const compressed = zstdCompressSync(raw)
  function decode(data: Uint8Array, compression = ContentCompression.ZSTD) {
    return decodeLayoutRecords(create(LayoutSyncSchema, { body: { case: 'compressedRecords', value: { compression, data } } }))
  }

  it('decodes the same reordered graph from a snapshot, compact full records, zstd and patches', async () => {
    const records = orderedLayoutRecords([3, 1, 2], true)
    const header = { userId: 'u', snapshotId: b, rev: 2n }
    const plain = layoutState.layoutStateFromSnapshot(create(LayoutStateSnapshotSchema, {
      userId: header.userId,
      rev: header.rev,
      workspaces: records.workspaces,
      nodes: records.nodes,
      tabs: records.groups.flatMap(group => group.tabs.map(tab => ({
        ...tab,
        workspaceId: group.workspaceId,
        tileId: group.tileId,
        workerId: group.workerId,
      }))),
    }))
    for (const body of [
      { case: 'records', value: records },
      { case: 'compressedRecords', value: { compression: ContentCompression.ZSTD, data: zstdCompressSync(toBinary(LayoutRecordsSchema, records)) } },
    ] as const) {
      const sync = create(LayoutSyncSchema, { ...header, body })
      expect(applyLayoutRecords(sync, await decodeLayoutRecords(sync), 'u').state).toEqual(plain)
    }
    const previous = applyLayoutRecords(create(LayoutSyncSchema, { ...header, snapshotId: a, rev: 1n }), orderedLayoutRecords([1, 2, 3], true), 'u')
    const patch = create(LayoutSyncSchema, { ...header, baseId: a })
    const locationOnly = create(LayoutRecordsSchema, { workspaces: records.workspaces })
    expect(applyLayoutRecords(patch, locationOnly, 'u', previous).state).toEqual(plain)
    const beforeTransfer = applyLayoutRecords(create(LayoutSyncSchema, { ...header, snapshotId: a, rev: 1n }), orderedLayoutRecords([1, 2, 3]), 'u')
    const transfer = create(LayoutRecordsSchema, { workspaces: records.workspaces, groups: [records.groups[1]!] })
    expect(applyLayoutRecords(patch, transfer, 'u', beforeTransfer).state).toEqual(plain)
    expect(plain.workspaces.workspace?.locationRanks.map(rank => rank.locationId[0])).toEqual([3, 1, 2])
    expect(plain.tabs.y).toMatchObject({ createdRev: 9007199254740995n, tileId: 'right', position: 'nc' })
  })

  it('reconstructs zstd records byte for byte', async () => {
    expect(toBinary(LayoutRecordsSchema, await decode(compressed))).toEqual(raw)
  })

  it('rejects an absent body and missing or unsupported compression', async () => {
    await expect(decodeLayoutRecords(create(LayoutSyncSchema))).rejects.toThrow('Invalid layout update')
    for (const compression of [ContentCompression.UNSPECIFIED, ContentCompression.NONE, 999])
      await expect(decode(compressed, compression)).rejects.toThrow('Unsupported layout compression')
  })

  it('rejects empty, truncated, concatenated and oversized frames', async () => {
    await expect(decode(new Uint8Array())).rejects.toThrow('Invalid zstd frame header')
    await expect(decode(compressed.subarray(0, -2))).rejects.toThrow('Invalid zstd frame length')
    await expect(decode(new Uint8Array([...compressed, ...compressed]))).rejects.toThrow('Invalid zstd frame length')
    await expect(decode(zstdCompressSync(new Uint8Array(DEFAULT_MAX_MESSAGE_SIZE + 1)))).rejects.toThrow('Invalid decompressed message size')
  })
})
