import type { HistoryEntry, HistoryTarget } from './navigationHistory.types'
import { createComputed, createMemo, createRoot } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { createNavigationHistoryStore, isSameHistoryLocation, isSameHistoryTarget, isSameSubLocation } from './navigationHistory.store'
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

  it('prunes unreachable entries only inside the walked segment during beginStep', () => {
    const tabIds = (store: ReturnType<typeof createNavigationHistoryStore>) =>
      store.entries().map(e => (e.target as Extract<HistoryTarget, { kind: 'tab' }>).tabId)

    // Direction stepping preserves unreachable entries behind the landed target and in the opposite direction.
    const store = createNavigationHistoryStore()
    for (const id of ['u1', 'a', 'u2', 'b', 'u3', 'c', 'u4', 'd'])
      store.arrive({ target: tabTarget(id), cause: 'visit' })

    const withoutU = (entry: HistoryEntry) =>
      !(entry.target.kind === 'tab' && entry.target.tabId.startsWith('u'))

    const backToC = store.beginStep({ direction: -1 }, withoutU)!
    expect(backToC.entry.target).toEqual(tabTarget('c'))
    expect(tabIds(store)).toEqual(['u1', 'a', 'u2', 'b', 'u3', 'c', 'd'])
    store.commitStep(backToC.epoch)

    const backToB = store.beginStep({ direction: -1 }, withoutU)!
    expect(backToB.entry.target).toEqual(tabTarget('b'))
    expect(tabIds(store)).toEqual(['u1', 'a', 'u2', 'b', 'c', 'd'])
    store.commitStep(backToB.epoch)

    const withoutUAndC = (entry: HistoryEntry) =>
      withoutU(entry) && !(entry.target.kind === 'tab' && entry.target.tabId === 'c')

    const backToA = store.beginStep({ direction: -1 }, withoutUAndC)!
    expect(backToA.entry.target).toEqual(tabTarget('a'))
    // `u2` in the walked segment is pruned; `u1` (behind target) and `c` (opposite direction) stay.
    expect(tabIds(store)).toEqual(['u1', 'a', 'b', 'c', 'd'])
    store.commitStep(backToA.epoch)

    const fwdToB = store.beginStep({ direction: 1 }, withoutUAndC)!
    expect(fwdToB.entry.target).toEqual(tabTarget('b'))
    expect(tabIds(store)).toEqual(['u1', 'a', 'b', 'c', 'd'])
    store.commitStep(fwdToB.epoch)

    const fwdToD = store.beginStep({ direction: 1 }, withoutUAndC)!
    expect(fwdToD.entry.target).toEqual(tabTarget('d'))
    // `c` in the walked segment is pruned; `u1` (opposite direction) stays.
    expect(tabIds(store)).toEqual(['u1', 'a', 'b', 'd'])
    store.commitStep(fwdToD.epoch)

    // Newly adjacent duplicates exposed inside the walked segment collapse while outside unreachable entries stay.
    const dupStore = createNavigationHistoryStore()
    for (const id of ['u0', 'z', 'u1', 'a', 'u2', 'a', 'u3', 'b', 'u4'])
      dupStore.arrive({ target: tabTarget(id), cause: 'visit' })

    const stepToB = dupStore.beginStep({ direction: -1 }, withoutU)!
    expect(stepToB.entry.target).toEqual(tabTarget('b'))
    dupStore.commitStep(stepToB.epoch)

    const stepToA = dupStore.beginStep({ direction: -1 }, withoutU)!
    expect(stepToA.entry.target).toEqual(tabTarget('a'))
    dupStore.commitStep(stepToA.epoch)
    expect(tabIds(dupStore)).toEqual(['u0', 'z', 'u1', 'a', 'u2', 'a', 'b', 'u4'])

    const stepToZ = dupStore.beginStep({ direction: -1 }, withoutU)!
    expect(stepToZ.entry.target).toEqual(tabTarget('z'))
    // Walked segment [u1, a, u2] prunes u1/u2 and collapses duplicate `a` into the pivot `a`, keeping u0 and u4.
    expect(tabIds(dupStore)).toEqual(['u0', 'z', 'a', 'b', 'u4'])
    dupStore.commitStep(stepToZ.epoch)

    // Direct jump by visitId prunes and collapses only inside the walked segment between pivot and target.
    const jumpStore = createNavigationHistoryStore()
    for (const id of ['u0', 'a', 'u1', 'b', 'u2', 'b', 'u3', 'c', 'u4'])
      jumpStore.arrive({ target: tabTarget(id), cause: 'visit' })

    const backToTargetC = jumpStore.beginStep({ direction: -1 }, withoutU)!
    expect(backToTargetC.entry.target).toEqual(tabTarget('c'))
    jumpStore.commitStep(backToTargetC.epoch)

    const entryA = jumpStore.entries().find(e => e.target.kind === 'tab' && e.target.tabId === 'a')!
    const jumpToA = jumpStore.beginStep({ visitId: entryA.visitId }, withoutU)!
    expect(jumpToA.direction).toBe(-1)
    expect(jumpToA.entry.visitId).toBe(entryA.visitId)
    expect(tabIds(jumpStore)).toEqual(['u0', 'a', 'b', 'c', 'u4'])
    jumpStore.commitStep(jumpToA.epoch)

    // Direct jump to an equivalent location separated only by unreachable entries returns null without mutating.
    const sameLocStore = createNavigationHistoryStore()
    for (const id of ['u0', 'a', 'u1', 'a', 'u2'])
      sameLocStore.arrive({ target: tabTarget(id), cause: 'visit' })
    const toSecondA = sameLocStore.beginStep({ direction: -1 }, withoutU)!
    sameLocStore.commitStep(toSecondA.epoch)
    const firstA = sameLocStore.entries().find(e => e.target.kind === 'tab' && e.target.tabId === 'a')!
    expect(sameLocStore.beginStep({ visitId: firstA.visitId }, withoutU)).toBeNull()
    expect(tabIds(sameLocStore)).toEqual(['u0', 'a', 'u1', 'a', 'u2'])

    // Chained rapid beginStep calls before commit relocate committedIndex and preserve outside unreachable entries.
    const rapidStore = createNavigationHistoryStore()
    for (const id of ['u0', 'a', 'u1', 'b', 'u2', 'c', 'u3'])
      rapidStore.arrive({ target: tabTarget(id), cause: 'visit' })
    const landC = rapidStore.beginStep({ direction: -1 }, withoutU)!
    rapidStore.commitStep(landC.epoch)

    const rapid1 = rapidStore.beginStep({ direction: -1 }, withoutU)!
    expect(rapid1.entry.target).toEqual(tabTarget('b'))
    expect(tabIds(rapidStore)).toEqual(['u0', 'a', 'u1', 'b', 'c', 'u3'])
    expect(rapidStore.entries()[rapidStore.committedIndex()]?.target).toEqual(tabTarget('c'))

    const rapid2 = rapidStore.beginStep({ direction: -1 }, withoutU)!
    expect(rapid2.entry.target).toEqual(tabTarget('a'))
    expect(tabIds(rapidStore)).toEqual(['u0', 'a', 'b', 'c', 'u3'])
    expect(rapidStore.entries()[rapidStore.committedIndex()]?.target).toEqual(tabTarget('c'))
    expect(rapidStore.commitStep(rapid2.epoch)).toBe(true)
    expect(rapidStore.currentEntry()?.target).toEqual(tabTarget('a'))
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

  it('tells two side chats apart by their Worker and their ID', () => {
    const chat = (workerId: string, chatId: string) => ({ kind: 'side-chats' as const, chat: { workerId, chatId } })
    expect(isSameSubLocation(chat('w-1', 'c-1'), chat('w-1', 'c-1'))).toBe(true)
    expect(isSameSubLocation(chat('w-1', 'c-1'), chat('w-2', 'c-1'))).toBe(false)
    expect(isSameSubLocation(chat('w-1', 'c-1'), chat('w-1', 'c-2'))).toBe(false)
    expect(isSameSubLocation({ kind: 'side-chats' }, chat('w-1', 'c-1'))).toBe(false)
    expect(isSameSubLocation({ kind: 'side-chats' }, { kind: 'side-chats' })).toBe(true)
  })

  it('goes back and forward between two side chats of one tab', () => {
    const store = createNavigationHistoryStore()
    const sideChats = tabTarget('side-chats', TabType.SIDE_CHATS)
    const chat = (chatId: string) => ({ kind: 'side-chats' as const, chat: { workerId: 'w-1', chatId } })
    store.arrive({ target: tabTarget('agent'), cause: 'visit' })
    store.arrive({ target: sideChats, subLocation: chat('a'), cause: 'visit' })
    store.arrive({ target: sideChats, subLocation: chat('b'), cause: 'visit' })

    const back = store.beginStep({ direction: -1 }, alwaysReachable)!
    expect(back.entry).toMatchObject({ target: sideChats, subLocation: chat('a') })
    store.commitStep(back.epoch)
    expect(store.currentEntry()?.subLocation).toEqual(chat('a'))

    const forward = store.beginStep({ direction: 1 }, alwaysReachable)!
    expect(forward.entry).toMatchObject({ target: sideChats, subLocation: chat('b') })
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

  it('keeps committedIndex on the collapsed location when boundary duplicate collapse drops the committed visitId during a chained step', () => {
    const store = createNavigationHistoryStore()
    for (const id of ['z', 'a', 'b', 'a', 'd', 'e'])
      store.arrive({ target: tabTarget(id), cause: 'visit' })

    // Move committed cursor back from 'e' to the second 'a' (index 3: [z, a1, b, a2, d, e]).
    const backToD = store.beginStep({ direction: -1 }, alwaysReachable)!
    expect(store.commitStep(backToD.epoch)).toBe(true)
    const backToA2 = store.beginStep({ direction: -1 }, alwaysReachable)!
    expect(store.commitStep(backToA2.epoch)).toBe(true)
    expect(store.committedIndex()).toBe(3)
    expect((store.currentEntry()!.target as { tabId: string }).tabId).toBe('a')

    // Chain two uncommitted Back steps: requested lands on a1 (index 1), committed stays on a2 (index 3).
    const stepB = store.beginStep({ direction: -1 }, alwaysReachable)!
    expect((stepB.entry.target as { tabId: string }).tabId).toBe('b')
    const stepA1 = store.beginStep({ direction: -1 }, alwaysReachable)!
    expect((stepA1.entry.target as { tabId: string }).tabId).toBe('a')
    expect(store.committedIndex()).toBe(3)

    // Now 'b' closes; stepping Forward to 'd' prunes 'b' and collapses 'a2' into 'a1'.
    const liveWithoutB = (entry: HistoryEntry) =>
      entry.target.kind === 'tab' && entry.target.tabId !== 'b'
    const stepD = store.beginStep({ direction: 1 }, liveWithoutB)!
    expect((stepD.entry.target as { tabId: string }).tabId).toBe('d')
    expect(store.entries().map(e => (e.target as { tabId: string }).tabId)).toEqual(['z', 'a', 'd', 'e'])

    // committedIndex must remain on 'a' (index 1), never jumping onto uncommitted 'd' or 'e'.
    expect(store.committedIndex()).toBe(1)
    expect((store.currentEntry()!.target as { tabId: string }).tabId).toBe('a')

    // Aborting the step to 'd' leaves the cursor safely on 'a'.
    expect(store.abortStep(stepD.epoch)).toBe(true)
    expect(store.committedIndex()).toBe(1)
    expect(store.requestedIndex()).toBe(1)
    expect((store.currentEntry()!.target as { tabId: string }).tabId).toBe('a')

    // Left boundary collapse on a direct { visitId } jump where collapsedPreferIndex !== pivotIndex:
    // committed is on a2, uncommitted pivot is on 'e', 'b' closes, jump to a1 -> a2 collapses into a1 (loIndex),
    // so committedIndex must land on 'a' (not uncommitted pivot 'e').
    const leftStore = createNavigationHistoryStore()
    for (const id of ['z', 'a', 'b', 'a', 'd', 'e'])
      leftStore.arrive({ target: tabTarget(id), cause: 'visit' })
    const a1VisitId = leftStore.entries()[1]!.visitId
    expect(leftStore.commitStep(leftStore.beginStep({ direction: -1 }, alwaysReachable)!.epoch)).toBe(true)
    expect(leftStore.commitStep(leftStore.beginStep({ direction: -1 }, alwaysReachable)!.epoch)).toBe(true)
    expect(leftStore.committedIndex()).toBe(3)
    // Uncommitted Forward twice to 'e' (index 5).
    expect(leftStore.beginStep({ direction: 1 }, alwaysReachable)).not.toBeNull()
    expect(leftStore.beginStep({ direction: 1 }, alwaysReachable)).not.toBeNull()
    expect(leftStore.committedIndex()).toBe(3)
    expect(leftStore.requestedIndex()).toBe(5)
    // Close 'b' and jump by visitId to a1 (index 1); a2 collapses into a1 at loIndex (1) while pivot stays at 'e'.
    const leftJump = leftStore.beginStep({ visitId: a1VisitId }, liveWithoutB)!
    expect(leftJump.entry.visitId).toBe(a1VisitId)
    expect(leftStore.committedIndex()).toBe(1)
    expect((leftStore.currentEntry()!.target as { tabId: string }).tabId).toBe('a')
    expect(leftStore.abortStep(leftJump.epoch)).toBe(true)
    expect(leftStore.committedIndex()).toBe(1)
    expect((leftStore.currentEntry()!.target as { tabId: string }).tabId).toBe('a')

    // Right boundary collapse on a direct { visitId } jump where collapsedPreferIndex !== pivotIndex:
    // committed is on a2, uncommitted pivot is on 'x', 'd' closes, jump to a3 -> a2 collapses into a3 (hiIndex),
    // so committedIndex must land on 'a' (not uncommitted pivot 'x').
    const rightStore = createNavigationHistoryStore()
    for (const id of ['z', 'x', 'b', 'a', 'd', 'a'])
      rightStore.arrive({ target: tabTarget(id), cause: 'visit' })
    const a3VisitId = rightStore.entries()[5]!.visitId
    expect(rightStore.commitStep(rightStore.beginStep({ direction: -1 }, alwaysReachable)!.epoch)).toBe(true)
    expect(rightStore.commitStep(rightStore.beginStep({ direction: -1 }, alwaysReachable)!.epoch)).toBe(true)
    expect(rightStore.committedIndex()).toBe(3)
    // Uncommitted Back twice to 'x' (index 1).
    expect(rightStore.beginStep({ direction: -1 }, alwaysReachable)).not.toBeNull()
    expect(rightStore.beginStep({ direction: -1 }, alwaysReachable)).not.toBeNull()
    expect(rightStore.committedIndex()).toBe(3)
    expect(rightStore.requestedIndex()).toBe(1)
    const liveWithoutD = (entry: HistoryEntry) =>
      entry.target.kind === 'tab' && entry.target.tabId !== 'd'
    const rightJump = rightStore.beginStep({ visitId: a3VisitId }, liveWithoutD)!
    expect(rightJump.entry.visitId).toBe(a3VisitId)
    expect(rightStore.committedIndex()).toBe(3)
    expect((rightStore.currentEntry()!.target as { tabId: string }).tabId).toBe('a')
    expect(rightStore.abortStep(rightJump.epoch)).toBe(true)
    expect(rightStore.committedIndex()).toBe(3)
    expect((rightStore.currentEntry()!.target as { tabId: string }).tabId).toBe('a')
  })

  it('rewrites retired agent tab IDs via replaceTabId while preserving committed, provisional, activeTraversal, and chat origin indices', () => {
    const readTabIds = (s: ReturnType<typeof createNavigationHistoryStore>) =>
      s.entries().map(e => (e.target.kind === 'tab' ? e.target.tabId : e.target.kind))
    const store = createNavigationHistoryStore()
    store.arrive({ target: tabTarget('old-a', TabType.AGENT), cause: 'visit' })
    store.arrive({ target: tabTarget('new-a', TabType.AGENT), cause: 'visit' })
    store.arrive({ target: tabTarget('b', TabType.TERMINAL), cause: 'visit' })
    store.recordChatOrigin('old-a', {
      originVisitId: store.entries()[0]!.visitId,
      fallbackPosition: { kind: 'tail' },
    })

    // Step back onto 'new-a' (uncommitted activeTraversal at index 1, committed at index 2).
    const step = store.beginStep({ direction: -1 }, alwaysReachable)!
    expect(store.committedIndex()).toBe(2)
    expect(store.requestedIndex()).toBe(1)

    // Rewriting 'old-a' -> 'new-a' collapses adjacent [new-a, new-a] -> [new-a] and shifts indices cleanly,
    // preserving the activeTraversal entry at requestedIndex.
    store.replaceTabId('old-a', 'new-a', 'ws-next', 'w-next')
    expect(readTabIds(store)).toEqual(['new-a', 'b'])
    expect(store.committedIndex()).toBe(1)
    expect(store.requestedIndex()).toBe(0)
    expect(store.activeTraversal()?.entry.target).toEqual({
      kind: 'tab',
      tabType: TabType.AGENT,
      tabId: 'new-a',
      workspaceHintId: 'ws-1',
    })
    expect(store.commitStep(step.epoch)).toBe(true)
    expect(store.committedIndex()).toBe(0)
    expect(store.getChatOrigin('old-a')).toBeUndefined()
    expect(store.getChatOrigin('new-a')?.fallbackPosition).toEqual({ kind: 'tail' })

    // Rewriting a standalone retired agent updates tabId, workspaceHintId, and workerId in place.
    const soloStore = createNavigationHistoryStore()
    soloStore.arrive({ target: tabTarget('old-solo', TabType.AGENT, 'ws-1'), cause: 'visit' })
    soloStore.replaceTabId('old-solo', 'new-solo', 'ws-next', 'w-next')
    expect(soloStore.currentEntry()?.target).toEqual({
      kind: 'tab',
      tabType: TabType.AGENT,
      tabId: 'new-solo',
      workerId: 'w-next',
      workspaceHintId: 'ws-next',
    })

    // Provisional cycle + savedForward rewrite: collapsing provisional into origin clears provisional cleanly.
    const provStore = createNavigationHistoryStore()
    provStore.arrive({ target: tabTarget('old-a', TabType.AGENT), cause: 'visit' })
    provStore.arrive({ target: tabTarget('old-a', TabType.AGENT), cause: 'visit' })
    provStore.arrive({ target: tabTarget('c', TabType.AGENT), cause: 'visit' })
    const backToOld = provStore.beginStep({ direction: -1 }, alwaysReachable)!
    provStore.commitStep(backToOld.epoch)
    provStore.arrive({ target: tabTarget('new-a', TabType.AGENT), cause: 'cycle' })
    expect(provStore.provisional()).not.toBeNull()
    provStore.replaceTabId('old-a', 'new-a', 'ws-1')
    expect(readTabIds(provStore)).toEqual(['new-a'])
    expect(provStore.committedIndex()).toBe(0)
    expect(provStore.provisional()).toBeNull()

    // Non-matching provisional savedForward entries are rewritten and deduplicated without dropping Forward.
    const fwdStore = createNavigationHistoryStore()
    fwdStore.arrive({ target: tabTarget('x', TabType.AGENT), cause: 'visit' })
    fwdStore.arrive({ target: tabTarget('old-f', TabType.AGENT), cause: 'visit' })
    const backToX = fwdStore.beginStep({ direction: -1 }, alwaysReachable)!
    fwdStore.commitStep(backToX.epoch)
    fwdStore.arrive({ target: tabTarget('y', TabType.AGENT), cause: 'cycle' })
    fwdStore.replaceTabId('old-f', 'new-f', 'ws-2')
    // Cycling back to 'x' restores savedForward containing rewritten 'new-f'.
    fwdStore.arrive({ target: tabTarget('x', TabType.AGENT), cause: 'cycle' })
    expect(readTabIds(fwdStore)).toEqual(['x', 'new-f'])
  })

  it('adjusts committedIndex when hydratePersisted trims >50 entries and collapses adjacent duplicates', () => {
    const store = createNavigationHistoryStore()
    const oversizedEntries = Array.from({ length: 60 }, (_, i) => ({
      visitId: `v-${i}`,
      recordedAt: 1000 + i,
      target: tabTarget(`tab-${i}`, TabType.AGENT),
    }))
    expect(store.hydratePersisted({
      version: 1,
      browserTabId: 'bt-1',
      committedIndex: 55,
      entries: oversizedEntries,
    }, 'bt-1')).toBe(true)
    expect(store.entries()).toHaveLength(50)
    expect(store.currentEntry()?.visitId).toBe('v-55')

    const dupStore = createNavigationHistoryStore()
    expect(dupStore.hydratePersisted({
      version: 1,
      browserTabId: 'bt-1',
      committedIndex: 1,
      entries: [
        { visitId: 'v-1', recordedAt: 1000, target: tabTarget('a', TabType.AGENT) },
        { visitId: 'v-2', recordedAt: 1001, target: tabTarget('a', TabType.AGENT) },
        { visitId: 'v-3', recordedAt: 1002, target: tabTarget('b', TabType.AGENT) },
      ],
    }, 'bt-1')).toBe(true)
    expect(dupStore.entries().map(e => (e.target.kind === 'tab' ? e.target.tabId : ''))).toEqual(['a', 'b'])
    expect(dupStore.currentEntry()?.visitId).toBe('v-2')
  })

  it('collapses adjacent duplicate locations when settleProvisional finalizes an updated provisional entry', () => {
    const store = createNavigationHistoryStore()
    const file = tabTarget('file-1', TabType.FILE)
    store.arrive({
      target: file,
      subLocation: { kind: 'file', filePath: 'a.ts', lineRange: { startLine: 10, endLine: 10 } },
      cause: 'visit',
    })
    store.arrive({
      target: file,
      subLocation: { kind: 'file', filePath: 'a.ts', lineRange: { startLine: 80, endLine: 80 } },
      cause: 'cycle',
    })
    expect(store.provisional()).not.toBeNull()
    expect(store.entries()).toHaveLength(2)

    store.updateCurrentSubLocation(file, {
      kind: 'file',
      filePath: 'a.ts',
      lineRange: { startLine: 10, endLine: 10 },
    })
    store.settleProvisional()
    expect(store.provisional()).toBeNull()
    expect(store.entries()).toHaveLength(1)
    expect(store.committedIndex()).toBe(0)
  })

  it('deduplicates a chat message jump that lands on the same sequence as the current top-aligned anchor', () => {
    const store = createNavigationHistoryStore()
    const agent = tabTarget('agent-1', TabType.AGENT)
    store.arrive({
      target: agent,
      subLocation: { kind: 'chat', position: { kind: 'anchor', seq: '42', offsetWithinRow: 0 } },
      cause: 'visit',
    })
    store.arrive({
      target: agent,
      subLocation: { kind: 'chat', position: { kind: 'message', seq: '42', messageId: 'm-42' } },
      cause: 'visit',
    })
    expect(store.entries()).toHaveLength(1)
    // A message jump to a different seq still records a distinct entry.
    store.arrive({
      target: agent,
      subLocation: { kind: 'chat', position: { kind: 'message', seq: '99', messageId: 'm-99' } },
      cause: 'visit',
    })
    expect(store.entries()).toHaveLength(2)
  })
})
