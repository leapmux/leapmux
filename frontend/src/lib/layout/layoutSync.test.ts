import { gzipSync } from 'node:zlib'
import { create, toBinary } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { DEFAULT_MAX_MESSAGE_SIZE } from '~/generated/contracts/wire'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { LayoutRecordsSchema, LayoutSyncSchema } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { after } from '~/lib/lexorank'
import { applyLayoutRecords, decodeLayoutRecords } from './layoutSync'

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
    expect(() => applyLayoutRecords(patch, records, 'u', next)).toThrow()
    expect(() => applyLayoutRecords(patch, records, 'other', original)).toThrow()
    expect(() => applyLayoutRecords(patch, records, 'u')).toThrow()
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
      expect(() => applyLayoutRecords({ ...sync, baseId: a, snapshotId: b }, records, 'u', base)).toThrow()
      expect(base.state.tabs[a]?.position).toBe('nbb')
    }
    expect(() => applyLayoutRecords({ ...sync, snapshotId: 'bad' }, baseRecords(), 'u')).toThrow()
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
    expect(() => applyLayoutRecords(full(), records, 'u')).toThrow()
    expect(() => applyLayoutRecords({ ...full(), baseId: a, snapshotId: b }, baseRecords(), 'u', base)).toThrow()
  })

  it('matches a fresh graph after moving a pinned tab to a floating window and closing it', () => {
    const initial = baseRecords()
    const before = applyLayoutRecords(full(), initial, 'u')
    const group = initial.groups[0]!
    const moving = group.tabs.at(-1)!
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
  it('reconstructs compressed bytes and rejects truncation and excess output', async () => {
    const raw = toBinary(LayoutRecordsSchema, baseRecords())
    const gzip = gzipSync(raw)
    const decode = (value: Uint8Array) => decodeLayoutRecords(create(LayoutSyncSchema, { body: { case: 'gzipRecords', value } }))
    expect(toBinary(LayoutRecordsSchema, await decode(gzip))).toEqual(raw)
    await expect(decode(gzip.subarray(0, -2))).rejects.toThrow()
    await expect(decode(gzipSync(new Uint8Array(DEFAULT_MAX_MESSAGE_SIZE + 1)))).rejects.toThrow()
    await expect(decodeLayoutRecords(create(LayoutSyncSchema))).rejects.toThrow()
  })
})
