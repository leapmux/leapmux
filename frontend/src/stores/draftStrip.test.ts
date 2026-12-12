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
})
