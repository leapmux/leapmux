import type { Tab } from '~/stores/tab.types'
import { describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { WatchRejectionReason, WatchReplayMode } from '~/generated/proto/leapmux/v1/watch_pb'
import { setLayoutBridge } from '~/lib/layout'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { createTilePlacement } from '~/stores/tilePlacement'
import {
  agentWatchEntry,
  buildWatchPlans,
  createVisibleTileSelection,
  isTabOnScreen,
  resolveDisplayedTileItem,
  shouldRetryRejection,
  watchPlanKey,
} from './watchPlan'

describe('agentWatchEntry', () => {
  it('uses AFTER_CURSOR_OR_NONE and declares the loaded window tail for a positive resume sequence', () => {
    expect(agentWatchEntry('a1', 42n, 30n)).toMatchObject({
      agentId: 'a1',
      replay: WatchReplayMode.AFTER_CURSOR_OR_NONE,
      cursorSeq: 42n,
      windowTailSeq: 30n,
    })
  })

  it('declares window tail zero on resume: an empty window re-anchors past the limit', () => {
    expect(agentWatchEntry('a1', 42n, 0n)).toMatchObject({
      replay: WatchReplayMode.AFTER_CURSOR_OR_NONE,
      cursorSeq: 42n,
      windowTailSeq: 0n,
    })
  })

  it('uses LATEST with cursor zero and no window tail for a cold entry', () => {
    expect(agentWatchEntry('a1', 0n, 30n)).toMatchObject({
      agentId: 'a1',
      replay: WatchReplayMode.LATEST,
      cursorSeq: 0n,
    })
    expect(agentWatchEntry('a1', 0n, 30n)).not.toHaveProperty('windowTailSeq')
  })
})

/**
 * An explicit undefined override clears a defaulted optional field. An absent override retains the default.
 * The fixture type accepts that clear where the tab type does not.
 */
type TabOverrides<T> = { [K in keyof T]?: T[K] | undefined }

function agent(overrides: TabOverrides<Extract<Tab, { type: TabType.AGENT }>> = {}): Tab {
  const { type, id, workspaceId, ...rest } = overrides
  return {
    type: type ?? TabType.AGENT,
    id: id ?? 'a1',
    workspaceId: workspaceId ?? 'ws-1',
    tileId: 'tile-1',
    workerId: 'w1',
    ...rest,
  }
}

function terminal(overrides: TabOverrides<Extract<Tab, { type: TabType.TERMINAL }>> = {}): Tab {
  const { type, id, workspaceId, ...rest } = overrides
  return {
    type: type ?? TabType.TERMINAL,
    id: id ?? 't1',
    workspaceId: workspaceId ?? 'ws-1',
    tileId: 'tile-1',
    workerId: 'w1',
    ...rest,
  }
}

function file(overrides: TabOverrides<Extract<Tab, { type: TabType.FILE }>> = {}): Tab {
  const { type, id, workspaceId, ...rest } = overrides
  return {
    type: type ?? TabType.FILE,
    id: id ?? 'f1',
    workspaceId: workspaceId ?? 'ws-1',
    tileId: 'tile-1',
    workerId: 'w1',
    ...rest,
  }
}

describe('isTabOnScreen', () => {
  // activeKey matches the production `${tab.type}:${tab.id}` shape (TabType.AGENT = 1).
  const activeKey = (tileId: string) => (tileId === 'tile-1'
    ? '1:a1'
    : null)

  it('is true for active workspace + tile-active tab', () => {
    expect(isTabOnScreen(agent(), 'ws-1', activeKey)).toBe(true)
  })

  it('is false when the workspace differs', () => {
    expect(isTabOnScreen(agent(), 'ws-other', activeKey)).toBe(false)
  })

  it('is false when the tab is not the tile active tab', () => {
    expect(isTabOnScreen(agent({ id: 'a2' }), 'ws-1', activeKey)).toBe(false)
  })

  it('is false when there is no tile placement', () => {
    expect(isTabOnScreen(agent({ tileId: undefined }), 'ws-1', activeKey)).toBe(false)
  })

  it('is false when activeWorkspaceId is null', () => {
    expect(isTabOnScreen(agent(), null, activeKey)).toBe(false)
  })
})

describe('buildWatchPlans', () => {
  it('omits off-screen tabs and does not inject a root entry for a visible child tab', () => {
    const child = agent({
      id: 'child-1',
      parentAgentId: 'root-1',
      rootAgentId: 'root-1',
    })
    const hiddenRoot = agent({ id: 'root-1', workspaceId: 'ws-root' })
    const hiddenSibling = agent({ id: 'a2', tileId: 'tile-1' })
    const identity = vi.fn(() => 'root-1')
    const plans = buildWatchPlans([child, hiddenRoot, hiddenSibling], 'ws-1', () => `${TabType.AGENT}:child-1`, {
      agentReplayIdentity: identity,
    })
    const plan = plans.get('w1')
    expect(plan?.agents.map(entry => entry.agentId)).toEqual(['child-1'])
    expect(plan?.agentReplayIdentities).toEqual(new Map([
      ['child-1', 'root-1'],
    ]))
    expect(identity).toHaveBeenCalledExactlyOnceWith('child-1')
  })

  it('returns an empty map when no tabs are on screen', () => {
    const tabs = [
      agent({ id: 'a1', workspaceId: 'ws-other' }),
      terminal({ id: 't1', tileId: 'tile-1' }),
    ]
    const plans = buildWatchPlans(tabs, 'ws-1', () => null)
    expect(plans.size).toBe(0)
  })

  it('feeds every on-screen tile in a split layout', () => {
    const tabs = [
      agent({ id: 'a1', tileId: 'tile-1' }),
      agent({ id: 'a2', tileId: 'tile-2', workerId: 'w1' }),
      agent({ id: 'a3', tileId: 'tile-2', workerId: 'w1' }),
    ]
    const activeKey = (tileId: string) => {
      if (tileId === 'tile-1')
        return `${TabType.AGENT}:a1`
      if (tileId === 'tile-2')
        return `${TabType.AGENT}:a2`
      return null
    }
    const plans = buildWatchPlans(tabs, 'ws-1', activeKey)
    const plan = plans.get('w1')!
    expect(plan.agents.map(a => a.agentId)).toEqual(['a1', 'a2'])
  })

  it('includes both visible root and visible child tabs with their exact cursors', () => {
    const root = agent({ id: 'root-1', tileId: 'root-tile' })
    const child = agent({ id: 'child-1', tileId: 'child-tile', parentAgentId: 'root-1' })
    const shell = terminal({ id: 'terminal-1', tileId: 'terminal-tile' })
    const tabs = [child, root, shell]
    const active = new Map([
      ['root-tile', `${TabType.AGENT}:root-1`],
      ['child-tile', `${TabType.AGENT}:child-1`],
      ['terminal-tile', `${TabType.TERMINAL}:terminal-1`],
    ])
    const plan = buildWatchPlans(tabs, 'ws-1', tileId => active.get(tileId) ?? null, {
      agentResumeSeq: id => id === 'root-1'
        ? 9007199254740993n
        : 0n,
      agentWindowTailSeq: id => id === 'root-1'
        ? 9007199254740991n
        : 0n,
      terminalAfterOffset: () => 17n,
    }).get('w1')
    expect(plan?.agents).toHaveLength(2)
    expect(plan?.agents.filter(entry => entry.agentId === 'root-1')).toEqual([
      {
        agentId: 'root-1',
        replay: WatchReplayMode.AFTER_CURSOR_OR_NONE,
        cursorSeq: 9007199254740993n,
        windowTailSeq: 9007199254740991n,
      },
    ])
    expect(plan?.agents.filter(entry => entry.agentId === 'child-1')).toHaveLength(1)
    expect(plan?.terminals).toEqual([
      { terminalId: 'terminal-1', afterOffset: 17n, resyncId: 0n },
    ])
  })

  // A quake shell has no tab placement. Supply it separately when open so its panel receives output.
  describe('detached terminals', () => {
    const detached = [
      { terminalId: 'q1', workerId: 'w1' },
    ]

    it('folds an active detached terminal into its worker plan', () => {
      const plans = buildWatchPlans([], 'ws-1', () => null, {
        detachedTerminals: detached,
      })
      expect(plans.get('w1')?.terminals.map(t => t.terminalId)).toEqual(['q1'])
    })

    it('shares a worker plan with on-screen placed tabs', () => {
      const plans = buildWatchPlans([
        terminal(),
      ], 'ws-1', () => `${TabType.TERMINAL}:t1`, {
        detachedTerminals: detached,
      })
      expect(plans.get('w1')?.terminals.map(t => t.terminalId).toSorted()).toEqual(['q1', 't1'])
      expect(plans.size).toBe(1)
    })

    it('subscribes cold and flags a resync when the client lost bytes', () => {
      const plans = buildWatchPlans(
        [],
        'ws-1',
        () => null,
        {
          terminalAfterOffset: () => 500,
          terminalResyncId: (id: string) => id === 'q1' ? 1n : 0n,
          detachedTerminals: detached,
        },
      )
      expect(plans.get('w1')?.terminals[0]?.afterOffset).toBe(BigInt(0))
      expect(plans.get('w1')?.terminals[0]?.resyncId).toBe(1n)
    })

    it('resumes from the cursor when there is no hole', () => {
      const plans = buildWatchPlans(
        [],
        'ws-1',
        () => null,
        {
          terminalAfterOffset: () => 500,
          terminalResyncId: () => 0n,
          detachedTerminals: detached,
        },
      )
      expect(plans.get('w1')?.terminals[0]?.afterOffset).toBe(BigInt(500))
    })

    it('skips an entry with no worker or no terminal id', () => {
      const plans = buildWatchPlans([], 'ws-1', () => null, {
        detachedTerminals: [
          { terminalId: 'q1', workerId: '' },
          { terminalId: '', workerId: 'w1' },
        ],
      })
      expect(plans.size).toBe(0)
    })

    // The cursor handlers share one type. Separate option fields prevent an accidental positional exchange.
    it('routes each named cursor input to its own field', () => {
      const plans = buildWatchPlans([
        agent({ id: 'a1' }),
      ], 'ws-1', () => `${TabType.AGENT}:a1`, {
        agentResumeSeq: () => 7n,
        agentWindowTailSeq: () => 9n,
      })
      const entry = plans.get('w1')!.agents[0]
      expect(entry?.cursorSeq).toBe(7n)
      expect(entry?.windowTailSeq).toBe(9n)
    })

    it('stays stable across detached terminal reordering', () => {
      const two = [
        { terminalId: 'q1', workerId: 'w1' },
        { terminalId: 'q2', workerId: 'w1' },
      ]
      const a = buildWatchPlans([], 'ws-1', () => null, { detachedTerminals: two })
      const b = buildWatchPlans([], 'ws-1', () => null, {
        detachedTerminals: two.toReversed(),
      })
      expect(watchPlanKey(a.get('w1')!)).toBe(watchPlanKey(b.get('w1')!))
    })
  })

  it('excludes FILE tabs and tabs missing tileId or workerId', () => {
    const tabs = [
      file(),
      agent({ tileId: undefined }),
      agent({ id: 'a3', workerId: undefined }),
      agent({ id: 'a4' }),
    ]
    const activeKey = () => `${TabType.AGENT}:a4`
    const plans = buildWatchPlans(tabs, 'ws-1', activeKey)
    expect(plans.get('w1')?.agents.map(a => a.agentId)).toEqual(['a4'])
  })

  it('includes visible terminal tabs in watch plans', () => {
    const tabs = [
      terminal(),
    ]
    const activeKey = () => `${TabType.TERMINAL}:t1`
    const plans = buildWatchPlans(tabs, 'ws-1', activeKey)
    expect(plans.get('w1')?.terminals.map(t => t.terminalId)).toEqual(['t1'])
  })
})

describe('watchPlanKey', () => {
  it('renews FULL context without reacting to equal identities or cursors', () => {
    const plan = {
      agents: [
        agentWatchEntry('child', 1n, 1n),
        agentWatchEntry('other', 0n, 0n),
      ],
      terminals: [],
      agentReplayIdentities: new Map([
        ['child', 'root-a'],
        ['other', 'other-root'],
      ]),
    }
    const equal = {
      ...plan,
      agents: [
        agentWatchEntry('other', 0n, 0n),
        agentWatchEntry('child', 99n, 98n),
      ],
      agentReplayIdentities: new Map([
        ['other', 'other-root'],
        ['child', 'root-a'],
      ]),
    }
    expect(watchPlanKey(equal)).toBe(watchPlanKey(plan))
    expect(watchPlanKey({
      ...plan,
      agentReplayIdentities: new Map([
        ['child', 'root-b'],
        ['other', 'other-root'],
      ]),
    })).not.toBe(watchPlanKey(plan))
  })

  it('distinguishes unresolved, absent, and punctuation-bearing FULL identities', () => {
    const plan = {
      agents: [
        agentWatchEntry('child', 0n, 0n),
      ],
      terminals: [],
    }
    expect(watchPlanKey(plan)).toBe('a:child|t:')
    const keys = [
      watchPlanKey(plan),
      ...[
        '',
        'root',
        'root:"other",agent:1',
        'root\\other',
      ].map(identity =>
        watchPlanKey({
          ...plan,
          agentReplayIdentities: new Map([
            ['child', identity],
          ]),
        })),
    ]
    expect(new Set(keys).size).toBe(5)
  })

  it('is stable when only cursors change and moves when membership changes', () => {
    const a = {
      agents: [
        {
          agentId: 'a1',
          cursorSeq: BigInt(1),
        } as never,
      ],
      terminals: [] as never[],
    }
    const b = {
      agents: [
        {
          agentId: 'a1',
          cursorSeq: BigInt(99),
        } as never,
      ],
      terminals: [] as never[],
    }
    const c = {
      agents: [] as never[],
      terminals: [] as never[],
    }
    expect(watchPlanKey(a)).toBe(watchPlanKey(b))
    expect(watchPlanKey(a)).not.toBe(watchPlanKey(c))
  })

  it('moves when a terminal is flagged for resync, so the cold plan goes out', () => {
    const clean = {
      agents: [] as never[],
      terminals: [
        {
          terminalId: 't1',
          afterOffset: BigInt(400),
        } as never,
      ],
    }
    const flagged = {
      agents: [] as never[],
      terminals: [
        {
          terminalId: 't1',
          afterOffset: BigInt(0),
          resyncId: 1n,
        } as never,
      ],
    }
    expect(watchPlanKey(clean)).not.toBe(watchPlanKey(flagged))
  })
})

describe('terminal resync plans', () => {
  it('subscribes a flagged visible terminal cold and records it in the plan', () => {
    const tab = terminal()
    const plans = buildWatchPlans([tab], 'ws-1', () => `${TabType.TERMINAL}:t1`, {
      terminalAfterOffset: () => 400,
      terminalResyncId: () => 1n,
    })
    const plan = plans.get('w1')!
    expect(plan.terminals).toHaveLength(1)
    expect(plan.terminals[0]?.afterOffset).toBe(BigInt(0))
    expect(plan.terminals[0]?.resyncId).toBe(1n)
  })
})

describe('shouldRetryRejection', () => {
  it('retries LOOKUP_FAILED only when the tab still exists', () => {
    expect(shouldRetryRejection({ entityId: 'a1', reason: WatchRejectionReason.LOOKUP_FAILED } as never, true)).toBe(true)
    expect(shouldRetryRejection({ entityId: 'a1', reason: WatchRejectionReason.LOOKUP_FAILED } as never, false)).toBe(false)
  })

  it('settles NOT_FOUND and unrecognized reasons', () => {
    expect(shouldRetryRejection({ entityId: 'a1', reason: WatchRejectionReason.NOT_FOUND } as never, true)).toBe(false)
    expect(shouldRetryRejection({ entityId: 'a1', reason: WatchRejectionReason.UNSPECIFIED } as never, true)).toBe(false)
    expect(shouldRetryRejection({ entityId: 'a1', reason: 999 as WatchRejectionReason } as never, true)).toBe(false)
  })
})

describe('createVisibleTileSelection', () => {
  it.each([TabType.AGENT, TabType.TERMINAL])('excludes the tab of type %i behind a promoted draft', (type) => {
    setLayoutBridge(null)
    const placement = createTilePlacement()
    const drafts = createDraftTabStore({ placement })
    const draft = drafts.openDraft({ workspaceId: 'ws', tileId: 'right' })
    const active = type === TabType.AGENT ? agent({ tileId: 'root' }) : terminal({ tileId: 'root' })
    const transfer = placement.bind(new Map([['right', 'root']]), () => {})
    transfer.onAllocated!(1, 'close-left')
    const display = {
      drafts,
      selection: { activeTabForTile: () => active },
      view: { forTile: () => [active] },
      isMobileLayout: () => true,
      layoutStore: { focusedTileId: () => 'root', getAllTileIds: () => ['root'] },
      floatingTileIds: () => [],
    }
    const selection = createVisibleTileSelection(display)
    expect(resolveDisplayedTileItem('root', display)).toEqual({ kind: 'draft', draft })
    expect(selection.visibleKeyForTile('root')).toBeNull()
    expect(selection.visibleAgentIds().size).toBe(0)
    transfer.onSettled!({ kind: 'rejected', reason: 'changed' })
    expect(selection.visibleKeyForTile('root')).toBe(`${type}:${active.id}`)
  })

  it('resolves the focused tile once and excludes covered, hidden and empty tiles', () => {
    const active = agent()
    const selected = vi.fn((tileId: string) => tileId === 'empty' ? undefined : active)
    const display = {
      selection: { activeTabForTile: selected },
      view: { forTile: () => [active] },
      isMobileLayout: () => true,
      layoutStore: { focusedTileId: () => 'tile-1', getAllTileIds: () => ['tile-1', 'empty'] },
      floatingTileIds: () => ['floating'],
    }
    const { visibleKeyForTile: visible, visibleAgentIds } = createVisibleTileSelection(display)
    expect(visible('tile-1')).toBe('1:a1')
    expect(visible('floating')).toBeNull()
    expect(visible('tile-1')).toBe('1:a1')
    expect(visibleAgentIds()).toEqual(new Set(['a1']))
    expect(selected).toHaveBeenCalledTimes(1)
    expect(resolveDisplayedTileItem('empty', display)).toBeUndefined()
    const published = agent({ id: 'published' })
    const drafts = { displayedItem: () => ({ kind: 'crdt' as const, tab: published }) }
    expect(createVisibleTileSelection({ ...display, drafts }).visibleKeyForTile('tile-1')).toBe('1:published')
  })
})
