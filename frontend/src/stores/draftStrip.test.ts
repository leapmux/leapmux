import type { Tab } from './tab.types'
import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { draftStrip } from './draftStrip'

describe('draftStrip', () => {
  it('uses the surviving neighbor and coalesces only the matching Worker and tab type', () => {
    const real = (id: string): Tab => ({
      id,
      workspaceId: 'w',
      type: TabType.TERMINAL,
      workerId: 'host',
    })
    const tabs = Object.freeze([
      real('x'),
      real('y'),
    ])
    const draft = {
      id: 'draft',
      leftId: 'x',
      rightId: 'y',
      preparedTabId: 'new',
      preparedType: TabType.TERMINAL,
      preparedWorker: 'host',
    }
    const ids = (rows: readonly Tab[]) => draftStrip(rows, [draft]).map(row => row.kind === 'draft'
      ? row.draft.id
      : row.tab.id)
    expect(ids(tabs)).toEqual(['x', 'draft', 'y'])
    expect(ids(tabs.slice(1))).toEqual(['draft', 'y'])
    expect(ids([])).toEqual(['draft'])
    expect(ids([
      real('new'),
    ])).toEqual(['new'])
    expect(ids([
      {
        ...real('new'),
        workerId: 'other',
      },
    ])).toEqual(['new', 'draft'])
    expect(ids([
      {
        id: 'new',
        type: TabType.AGENT,
        workerId: 'host',
        workspaceId: 'w',
      },
    ])).toEqual(['new', 'draft'])
  })

  it('clamps drafts after pinned tabs so drafts never render before or between pinned tabs', () => {
    const tab = (id: string, pinned: boolean): Tab => ({
      id,
      workspaceId: 'w',
      type: TabType.TERMINAL,
      workerId: 'host',
      pinned,
    })
    const tabs = [tab('p1', true), tab('p2', true), tab('u1', false)]
    const ids = (draft: { id: string, leftId?: string, rightId?: string }) =>
      draftStrip(tabs, [draft]).map(row => row.kind === 'draft' ? row.draft.id : row.tab.id)

    // Gap 0 (before first pinned tab) clamps after p2.
    expect(ids({ id: 'd0', rightId: 'p1' })).toEqual(['p1', 'p2', 'd0', 'u1'])
    // Gap 1 (between p1 and p2) clamps after p2.
    expect(ids({ id: 'd1', leftId: 'p1', rightId: 'p2' })).toEqual(['p1', 'p2', 'd1', 'u1'])
    // Gap inside unpinned partition stays untouched.
    expect(ids({ id: 'd2', leftId: 'u1' })).toEqual(['p1', 'p2', 'u1', 'd2'])
    // All tabs pinned clamps to the end.
    expect(draftStrip([tab('p1', true), tab('p2', true)], [{ id: 'd3', rightId: 'p1' }]).map(
      row => row.kind === 'draft' ? row.draft.id : row.tab.id,
    )).toEqual(['p1', 'p2', 'd3'])
  })
})
