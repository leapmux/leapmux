import type { HistoryEntry, HistoryTarget } from './navigationHistory.types'
import { createComputed, createMemo, createRoot } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { createNavigationHistoryStore, isSameHistoryLocation, isSameHistoryTarget } from './navigationHistory.store'
import { MAX_HISTORY_ENTRIES } from './navigationHistory.types'

function tabTarget(id: string, tabType: TabType = TabType.AGENT, workspaceHintId = 'ws-1'): HistoryTarget {
  return { kind: 'tab', tabType, tabId: id, workspaceHintId }
}

function draftTarget(draftId: string, workspaceHintId = 'ws-1'): HistoryTarget {
  return { kind: 'draft', draftId, workspaceHintId }
}

const alwaysReachable = () => true

describe('createNavigationHistoryStore', () => {
  it('pushes visits, steps back and forward, and truncates forward reactively on a new visit', () => {
    createRoot((dispose) => {
      const store = createNavigationHistoryStore()
      const canGoBack = createMemo(() => store.peekReachable(-1, alwaysReachable) !== undefined)
      const canGoForward = createMemo(() => store.peekReachable(1, alwaysReachable) !== undefined)
      const observedBack: boolean[] = []
      createComputed(() => {
        observedBack.push(canGoBack())
      })

      store.arrive({ target: tabTarget('a'), cause: 'visit' })
      store.arrive({ target: tabTarget('b'), cause: 'visit' })
      store.arrive({ target: tabTarget('c'), cause: 'visit' })

      expect(store.entries().map(e => e.target)).toEqual([tabTarget('a'), tabTarget('b'), tabTarget('c')])
      expect(canGoBack()).toBe(true)
      expect(canGoForward()).toBe(false)

      const stepBack = store.beginStep({ direction: -1 }, alwaysReachable)
      expect(stepBack?.entry.target).toEqual(tabTarget('b'))
      expect(store.commitStep(stepBack!.epoch)).toBe(true)
      expect(canGoForward()).toBe(true)

      store.arrive({ target: tabTarget('d'), cause: 'visit' })
      expect(store.entries().map(e => e.target)).toEqual([tabTarget('a'), tabTarget('b'), tabTarget('d')])
      expect(canGoBack()).toBe(true)
      expect(store.peekReachable(-1, alwaysReachable)?.target).toEqual(tabTarget('b'))
      expect(canGoForward()).toBe(false)
      expect(observedBack.at(-1)).toBe(true)
      dispose()
    })
  })

  it('caps the stack at MAX_HISTORY_ENTRIES and handles empty and boundary steps without mutation', () => {
    const store = createNavigationHistoryStore()
    expect(store.beginStep({ direction: -1 }, alwaysReachable)).toBeNull()
    expect(store.beginStep({ direction: 1 }, alwaysReachable)).toBeNull()
    expect(store.committedIndex()).toBe(-1)

    for (let i = 0; i < 120; i++)
      store.arrive({ target: tabTarget(`t-${i}`), cause: 'visit' })

    expect(store.entries()).toHaveLength(MAX_HISTORY_ENTRIES)
    expect(store.entries()[0]?.target).toEqual(tabTarget('t-20'))
    expect(store.currentEntry()?.target).toEqual(tabTarget('t-119'))

    // Stepping forward at tip returns null without mutating cursor.
    expect(store.beginStep({ direction: 1 }, alwaysReachable)).toBeNull()
    expect(store.committedIndex()).toBe(MAX_HISTORY_ENTRIES - 1)

    // Jump to index 0, then verify stepping back at 0 returns null.
    const oldest = store.entries()[0]!
    const jump = store.beginStep({ visitId: oldest.visitId }, alwaysReachable)
    expect(jump?.entry.visitId).toBe(oldest.visitId)
    expect(store.commitStep(jump!.epoch)).toBe(true)
    expect(store.beginStep({ direction: -1 }, alwaysReachable)).toBeNull()
    expect(store.committedIndex()).toBe(0)
  })

  it('supports direct jump by visitId and orders listReachable with cap', () => {
    const store = createNavigationHistoryStore()
    for (let i = 0; i < 30; i++)
      store.arrive({ target: tabTarget(`t-${i}`), cause: 'visit' })

    // Step back 3 times so we have forward + current + back entries.
    for (let i = 0; i < 3; i++) {
      const step = store.beginStep({ direction: -1 }, alwaysReachable)!
      store.commitStep(step.epoch)
    }

    const current = store.currentEntry()!
    expect(store.beginStep({ visitId: current.visitId }, alwaysReachable)).toBeNull()
    expect(store.beginStep({ visitId: 'missing-id' }, alwaysReachable)).toBeNull()

    const unreachable = (entry: HistoryEntry) =>
      !(entry.target.kind === 'tab' && entry.target.tabId === 't-25')
    const target25 = store.entries().find(e => e.target.kind === 'tab' && e.target.tabId === 't-25')!
    expect(store.beginStep({ visitId: target25.visitId }, unreachable)).toBeNull()

    const listed = store.listReachable(alwaysReachable, 20)
    expect(listed.forward.map(e => (e.target as Extract<HistoryTarget, { kind: 'tab' }>).tabId)).toEqual(['t-29', 't-28', 't-27'])
    expect((listed.current?.target as Extract<HistoryTarget, { kind: 'tab' }> | undefined)?.tabId).toBe('t-26')
    expect(listed.back[0]?.target).toEqual(tabTarget('t-25'))
    expect(listed.forward.length + (listed.current ? 1 : 0) + listed.back.length).toBeLessThanOrEqual(20)

    const target10 = store.entries().find(e => e.target.kind === 'tab' && e.target.tabId === 't-10')!
    const direct = store.beginStep({ visitId: target10.visitId }, alwaysReachable)
    expect(direct?.direction).toBe(-1)
    expect(store.commitStep(direct!.epoch)).toBe(true)
    expect(store.currentEntry()?.visitId).toBe(target10.visitId)
  })

  it('coalesces provisional cycling and preserves forward history on round-trip return', () => {
    const store = createNavigationHistoryStore()
    store.arrive({ target: tabTarget('a'), cause: 'visit' })
    store.arrive({ target: tabTarget('b'), cause: 'visit' })

    const back = store.beginStep({ direction: -1 }, alwaysReachable)!
    store.commitStep(back.epoch)
    expect(store.currentEntry()?.target).toEqual(tabTarget('a'))
    expect(store.peekReachable(1, alwaysReachable)?.target).toEqual(tabTarget('b'))

    // Cycle A -> C -> D provisionally: replaces in place without permanently losing Forward [B].
    store.arrive({ target: tabTarget('c'), cause: 'cycle' })
    expect(store.provisional()).not.toBeNull()
    expect(store.currentEntry()?.target).toEqual(tabTarget('c'))

    store.arrive({ target: tabTarget('d'), cause: 'cycle' })
    expect(store.entries().map(e => e.target)).toEqual([tabTarget('a'), tabTarget('d')])

    // Cycle back to A: discards provisional and restores Forward [B].
    store.arrive({ target: tabTarget('a'), cause: 'cycle' })
    expect(store.provisional()).toBeNull()
    expect(store.currentEntry()?.target).toEqual(tabTarget('a'))
    expect(store.peekReachable(1, alwaysReachable)?.target).toEqual(tabTarget('b'))
  })

  it('finalizes a provisional entry before stepping back so forward returns to it', () => {
    const store = createNavigationHistoryStore()
    store.arrive({ target: tabTarget('a'), cause: 'visit' })
    store.arrive({ target: tabTarget('e'), cause: 'cycle' })
    expect(store.provisional()).not.toBeNull()

    const step = store.beginStep({ direction: -1 }, alwaysReachable)
    expect(step?.entry.target).toEqual(tabTarget('a'))
    expect(store.provisional()).toBeNull()
    expect(store.commitStep(step!.epoch)).toBe(true)
    expect(store.peekReachable(1, alwaysReachable)?.target).toEqual(tabTarget('e'))
  })

  it('promotes a draft entry to a live tab in place without truncating forward history', () => {
    const store = createNavigationHistoryStore()
    store.arrive({ target: tabTarget('a'), cause: 'visit' })
    store.arrive({ target: draftTarget('d1', 'ws-1'), cause: 'visit' })
    store.arrive({ target: tabTarget('b'), cause: 'visit' })

    const back = store.beginStep({ direction: -1 }, alwaysReachable)!
    store.commitStep(back.epoch)

    store.promoteDraftToTab('d1', { type: TabType.AGENT, id: 'agent-1', workerId: 'w-1', workspaceId: 'ws-1' })

    expect(store.currentEntry()?.target).toEqual({
      kind: 'tab',
      tabType: TabType.AGENT,
      tabId: 'agent-1',
      workerId: 'w-1',
      workspaceHintId: 'ws-1',
    })
    expect(store.peekReachable(1, alwaysReachable)?.target).toEqual(tabTarget('b'))
  })

  it('repairs active-tab close in place preserving forward and skips closed tabs collapsing duplicates', () => {
    const store = createNavigationHistoryStore()
    store.arrive({ target: tabTarget('a'), cause: 'visit' })
    store.arrive({ target: tabTarget('x'), cause: 'visit' })
    store.arrive({ target: tabTarget('a'), cause: 'visit' })
    store.arrive({ target: tabTarget('b'), cause: 'visit' })

    const withoutX = (entry: HistoryEntry) =>
      !(entry.target.kind === 'tab' && entry.target.tabId === 'x')

    // Stepping back from B skips unreachable X and collapses duplicate A.
    const back1 = store.beginStep({ direction: -1 }, withoutX)!
    expect(back1.entry.target).toEqual(tabTarget('a'))
    store.commitStep(back1.epoch)
    expect(store.peekReachable(-1, withoutX)).toBeUndefined()
    expect(store.peekReachable(1, withoutX)?.target).toEqual(tabTarget('b'))

    // Repair active tab A -> S in place while preserving Forward [B].
    store.arrive({ target: tabTarget('s'), cause: 'repair' })
    expect(store.currentEntry()?.target).toEqual(tabTarget('s'))
    expect(store.peekReachable(1, withoutX)?.target).toEqual(tabTarget('b'))
  })

  it('applies sub-location deduplication tolerances and departure updates', () => {
    const store = createNavigationHistoryStore()
    const chat = tabTarget('agent-1', TabType.AGENT)
    store.arrive({
      target: chat,
      subLocation: { kind: 'chat', position: { kind: 'anchor', seq: '10', offsetWithinRow: 20 } },
      cause: 'visit',
    })
    // Within 1px tolerance: deduped.
    store.arrive({
      target: chat,
      subLocation: { kind: 'chat', position: { kind: 'anchor', seq: '10', offsetWithinRow: 20.8 } },
      cause: 'visit',
    })
    expect(store.entries()).toHaveLength(1)

    // Outside 1px tolerance: pushed.
    store.arrive({
      target: chat,
      subLocation: { kind: 'chat', position: { kind: 'anchor', seq: '10', offsetWithinRow: 25 } },
      cause: 'visit',
    })
    expect(store.entries()).toHaveLength(2)

    const file = tabTarget('file-1', TabType.FILE)
    store.arrive({
      target: file,
      subLocation: { kind: 'file', filePath: 'a.ts', lineRange: { startLine: 10, endLine: 10 } },
      cause: 'visit',
    })
    // Within 5 lines: deduped.
    store.arrive({
      target: file,
      subLocation: { kind: 'file', filePath: 'a.ts', lineRange: { startLine: 14, endLine: 14 } },
      cause: 'visit',
    })
    expect(store.entries()).toHaveLength(3)

    // Outside 5 lines: pushed.
    store.arrive({
      target: file,
      subLocation: { kind: 'file', filePath: 'a.ts', lineRange: { startLine: 30, endLine: 30 } },
      cause: 'visit',
    })
    expect(store.entries()).toHaveLength(4)

    // Departure update mutates only the outgoing entry.
    store.updateCurrentSubLocation(file, { kind: 'file', filePath: 'a.ts', lineRange: { startLine: 35, endLine: 35 } })
    expect(store.currentEntry()?.subLocation).toEqual({
      kind: 'file',
      filePath: 'a.ts',
      lineRange: { startLine: 35, endLine: 35 },
    })
    expect(store.entries()[2]?.subLocation).toEqual({
      kind: 'file',
      filePath: 'a.ts',
      lineRange: { startLine: 10, endLine: 10 },
    })
  })

  it('tracks requested and committed cursors separately and ignores stale traversal epochs', () => {
    const store = createNavigationHistoryStore()
    store.arrive({ target: tabTarget('a'), cause: 'visit' })
    store.arrive({ target: tabTarget('b'), cause: 'visit' })
    store.arrive({ target: tabTarget('c'), cause: 'visit' })

    const step1 = store.beginStep({ direction: -1 }, alwaysReachable)!
    expect(step1.entry.target).toEqual(tabTarget('b'))
    expect(store.committedIndex()).toBe(2)
    expect(store.requestedIndex()).toBe(1)

    const step2 = store.beginStep({ direction: -1 }, alwaysReachable)!
    expect(step2.entry.target).toEqual(tabTarget('a'))
    expect(store.requestedIndex()).toBe(0)

    // Stale epoch 1 commit is ignored.
    expect(store.commitStep(step1.epoch)).toBe(false)
    expect(store.committedIndex()).toBe(2)

    // Epoch 2 commit advances committedIndex cleanly.
    expect(store.commitStep(step2.epoch)).toBe(true)
    expect(store.committedIndex()).toBe(0)
    expect(store.activeTraversal()).toBeNull()
  })

  it('maintains invariants across 200 seeded random operation sequences', () => {
    let seed = 0x5EED1234
    const nextRand = () => {
      seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0
      return seed / 0x100000000
    }
    const targets: HistoryTarget[] = [
      tabTarget('a'),
      tabTarget('b'),
      tabTarget('c'),
      tabTarget('d'),
      draftTarget('draft-1'),
      { kind: 'workspace', workspaceId: 'ws-empty' },
    ]

    for (let seq = 0; seq < 200; seq++) {
      const store = createNavigationHistoryStore()
      let lastEpoch: number | null = null

      for (let op = 0; op < 25; op++) {
        const roll = Math.floor(nextRand() * 8)
        const target = targets[Math.floor(nextRand() * targets.length)]!
        if (roll === 0) {
          store.arrive({ target, cause: 'visit' })
        }
        else if (roll === 1) {
          store.arrive({ target, cause: 'cycle' })
        }
        else if (roll === 2) {
          store.arrive({ target, cause: 'repair' })
        }
        else if (roll === 3) {
          store.promoteDraftToTab('draft-1', { type: TabType.AGENT, id: 'promoted', workspaceId: 'ws-1' })
        }
        else if (roll === 4) {
          const res = store.beginStep({ direction: nextRand() < 0.5 ? -1 : 1 }, alwaysReachable)
          if (res)
            lastEpoch = res.epoch
        }
        else if (roll === 5 && lastEpoch !== null) {
          store.commitStep(lastEpoch)
        }
        else if (roll === 6 && lastEpoch !== null) {
          store.abortStep(lastEpoch, { prune: nextRand() < 0.3 })
        }
        else {
          store.settleProvisional()
        }

        const entries = store.entries()
        expect(entries.length).toBeLessThanOrEqual(MAX_HISTORY_ENTRIES)
        expect(store.committedIndex()).toBeGreaterThanOrEqual(-1)
        expect(store.committedIndex()).toBeLessThan(entries.length)
        expect(store.requestedIndex()).toBeGreaterThanOrEqual(-1)
        expect(store.requestedIndex()).toBeLessThan(entries.length)

        const ids = new Set(entries.map(e => e.visitId))
        expect(ids.size).toBe(entries.length)

        if (store.provisional() === null) {
          for (let i = 1; i < entries.length; i++)
            expect(isSameHistoryLocation(entries[i - 1]!, entries[i]!)).toBe(false)
        }
      }
    }
  })

  it('persists layered chat origin linkage independently of mounted panes', () => {
    const store = createNavigationHistoryStore()
    store.arrive({ target: tabTarget('agent-1'), cause: 'visit' })
    const originId = store.currentEntry()!.visitId

    store.recordChatOrigin('agent-1', {
      originVisitId: originId,
      fallbackPosition: { kind: 'anchor', seq: '20', offsetWithinRow: 0 },
    })

    expect(store.hasVisit(originId)).toBe(true)
    expect(store.getChatOrigin('agent-1')).toEqual({
      originVisitId: originId,
      fallbackPosition: { kind: 'anchor', seq: '20', offsetWithinRow: 0 },
    })
    expect(isSameHistoryTarget(tabTarget('agent-1'), tabTarget('agent-1'))).toBe(true)
    expect(isSameHistoryTarget(tabTarget('agent-1'), tabTarget('agent-2'))).toBe(false)

    store.clearChatOrigin('agent-1')
    expect(store.getChatOrigin('agent-1')).toBeUndefined()
  })
})
