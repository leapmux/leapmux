import type { WorkerTabTunnel } from '~/lib/workerPrivateEvents'
import { createMemo, createRoot } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { createTabTunnelStore } from './tabTunnel.store'

function session(sessionId: string, targetWorkerId: string, overrides: Partial<WorkerTabTunnel> = {}): WorkerTabTunnel {
  return {
    sessionId,
    tabId: 'term-1',
    tabType: TabType.TERMINAL,
    targetWorkerId,
    targetAddr: '127.0.0.1',
    targetPort: 5432,
    ...overrides,
  }
}

describe('createTabTunnelStore', () => {
  it('returns the sessions that reach a worker', () => {
    const store = createTabTunnelStore()
    store.apply('w1', [
      session('s1', 'w2'),
      session('s2', 'w1'),
    ])

    expect(store.sessionsForTarget('w2')).toEqual([
      {
        ...session('s1', 'w2'),
        hostWorkerId: 'w1',
      },
    ])
    expect(store.sessionsForTarget('w1')).toEqual([
      {
        ...session('s2', 'w1'),
        hostWorkerId: 'w1',
      },
    ])
  })

  it('merges the sessions of two hosts for one target', () => {
    const store = createTabTunnelStore()
    store.apply('w3', [
      session('s2', 'w2'),
    ])
    store.apply('w1', [
      session('s3', 'w2'),
      session('s1', 'w2'),
    ])

    const sessions = store.sessionsForTarget('w2')
    expect(sessions.map(s => s.sessionId)).toEqual(['s1', 's2', 's3'])
    expect(sessions.map(s => s.hostWorkerId)).toEqual(['w1', 'w3', 'w1'])
  })

  it('replaces the whole list of a host', () => {
    const store = createTabTunnelStore()
    store.apply('w1', [
      session('s1', 'w2'),
      session('s2', 'w2'),
    ])
    store.apply('w1', [
      session('s2', 'w2'),
    ])

    expect(store.sessionsForTarget('w2').map(s => s.sessionId)).toEqual(['s2'])
  })

  it('drops the list of a host on an empty list', () => {
    const store = createTabTunnelStore()
    store.apply('w1', [
      session('s1', 'w2'),
    ])
    store.apply('w1', [])

    expect(store.sessionsForTarget('w2')).toEqual([])
    // An empty list for a host that holds nothing changes nothing.
    store.apply('w1', [])
    expect(store.sessionsForTarget('w2')).toEqual([])
  })

  it('forgets one worker only', () => {
    const store = createTabTunnelStore()
    store.apply('w1', [
      session('s1', 'w2'),
    ])
    store.apply('w3', [
      session('s2', 'w2'),
    ])
    store.forgetWorker('w1')

    expect(store.sessionsForTarget('w2').map(s => s.sessionId)).toEqual(['s2'])
    // A worker that reported nothing has nothing to forget.
    store.forgetWorker('unknown')
    expect(store.sessionsForTarget('w2').map(s => s.sessionId)).toEqual(['s2'])
  })

  it('keeps the identity of an unchanged row', () => {
    const store = createTabTunnelStore()
    store.apply('w1', [
      session('s1', 'w2'),
      session('s2', 'w2'),
    ])
    const [first, second] = store.sessionsForTarget('w2')

    store.apply('w1', [
      session('s1', 'w2'),
      session('s2', 'w2'),
    ])
    const again = store.sessionsForTarget('w2')
    expect(again[0]).toBe(first)
    expect(again[1]).toBe(second)

    // A list that keeps one session and drops the other keeps the row that
    // stayed.
    store.apply('w1', [
      session('s2', 'w2'),
    ])
    expect(store.sessionsForTarget('w2')[0]).toBe(second)
  })

  it('returns nothing for an unknown worker', () => {
    const store = createTabTunnelStore()
    expect(store.sessionsForTarget('w9')).toEqual([])
    store.apply('w1', [
      session('s1', 'w2'),
    ])
    expect(store.sessionsForTarget('w9')).toEqual([])
  })

  it('reports a change to a reader that tracks a target', () => {
    createRoot((dispose) => {
      const store = createTabTunnelStore()
      let runs = 0
      const ids = createMemo(() => {
        runs++
        return store.sessionsForTarget('w2').map(s => s.sessionId)
      })
      expect(ids()).toEqual([])

      store.apply('w1', [
        session('s1', 'w2'),
      ])
      expect(ids()).toEqual(['s1'])
      store.forgetWorker('w1')
      expect(ids()).toEqual([])
      // One run for the first read, and one for each change. A store that did
      // not track the read would leave the memo at its first result.
      expect(runs).toBe(3)
      dispose()
    })
  })
})
