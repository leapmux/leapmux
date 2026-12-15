import { createComputed, createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { resetStorageAccountForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { resetTabInstanceIdForTest } from '~/lib/sync/clientId'
import { runTestResetHooks } from './testResetHooks'
import { createWorkerMetaSyncRegistry, workerMetaSync } from './workerMetaSync'

describe('createWorkerMetaSyncRegistry', () => {
  it('suppresses stale echo flicker during in-flight renames and requeues on workerBootId change', async () => {
    const sent: Array<{ workerId: string, clientSeq: number, cmd: unknown }> = []
    let releaseFirst!: () => void
    let callIndex = 0
    const registry = createWorkerMetaSyncRegistry({
      send: async (workerId, entries) => {
        for (const e of entries)
          sent.push({ workerId, clientSeq: e.clientSeq, cmd: e.cmd })
        callIndex++
        if (callIndex === 1) {
          await new Promise<void>((resolve) => {
            releaseFirst = resolve
          })
        }
        return entries.map(() => ({ kind: 'committed' as const, value: 'New Title' }))
      },
    })

    // Seed initial confirmed state + bootId.
    registry.applyAuthoritative('w1', {
      agentTitle: { agentId: 'a1', title: 'Old Title' },
    }, 0n, { bootId: 'boot-1' })

    // Queue optimistic rename (clientSeq 1).
    const commitPromise = registry.engineFor('w1').commit({ kind: 'renameAgent', agentId: 'a1', title: 'New Title' })
    expect(registry.speculativeAgentTitle('w1', 'a1')).toBe('New Title')

    // Stale server frame with ackedClientSeq 0 still keeps optimistic title.
    const specBeforeAck = registry.applyAuthoritative('w1', {
      agentTitle: { agentId: 'a1', title: 'Old Title' },
    }, 0n)
    expect(specBeforeAck.agentTitles.a1).toBe('New Title')

    // Worker restarts with a new bootId while command 1 is still unsettled -> re-queued with clientSeq 2.
    registry.applyAuthoritative('w1', {
      agentTitle: { agentId: 'a1', title: 'Old Title' },
    }, 0n, { bootId: 'boot-2' })
    expect(registry.speculativeAgentTitle('w1', 'a1')).toBe('New Title')
    await vi.waitFor(() => expect(sent).toHaveLength(2))
    expect(sent[1]!.clientSeq).toBe(2)

    // Confirmed echo with ackedClientSeq 2 settles the overlay.
    const specAfterAck = registry.applyAuthoritative('w1', {
      agentTitle: { agentId: 'a1', title: 'New Title' },
    }, 2n)
    expect(specAfterAck.agentTitles.a1).toBe('New Title')
    expect(registry.engineFor('w1').pendingCount()).toBe(0)

    releaseFirst()
    await commitPromise
    registry.resetAll()
  })

  it('does not bake committed_awaiting_ack overlays into authoritative confirmed state on concurrent updates or advanceAck', async () => {
    const registry = createWorkerMetaSyncRegistry({
      send: async (_workerId, entries) => entries.map(() => ({ kind: 'committed' as const, value: 'Title A' })),
    })
    registry.applyAuthoritative('w1', {
      agentTitle: { agentId: 'a1', title: 'Initial' },
    }, 0n, { bootId: 'boot-1' })

    // Commit rename a1 -> 'Title A' (status becomes committed_awaiting_ack, ackedClientSeq still 0).
    await registry.engineFor('w1').commit({ kind: 'renameAgent', agentId: 'a1', title: 'Title A' })
    expect(registry.speculativeAgentTitle('w1', 'a1')).toBe('Title A')

    // Unrelated update arrives before ackedClientSeq catches up, then Worker reboots without applying Title A.
    registry.applyAuthoritative('w1', {
      agentTitle: { agentId: 'a2', title: 'Other' },
    }, 0n)
    registry.advanceAck('w1', 0n)
    registry.applyAuthoritative('w1', {
      agentTitle: { agentId: 'a2', title: 'Other' },
    }, 0n, { bootId: 'boot-2' })

    // On boot-2, committed_awaiting_ack is dropped and a1 must revert to true authoritative 'Initial', not baked 'Title A'.
    expect(registry.speculativeAgentTitle('w1', 'a1')).toBe('Initial')
    registry.resetAll()
  })

  it('isolates monotonic clientSeq sequences per Worker so renames on w2 start at 1', async () => {
    resetTabInstanceIdForTest()
    const sent: Array<{ workerId: string, clientSeq: number }> = []
    const registry = createWorkerMetaSyncRegistry({
      send: async (workerId, entries) => {
        for (const e of entries)
          sent.push({ workerId, clientSeq: e.clientSeq })
        return entries.map(() => ({ kind: 'committed' as const, value: 'ok' }))
      },
    })
    await registry.engineFor('w1').commit({ kind: 'renameWorker', name: 'One' })
    await registry.engineFor('w2').commit({ kind: 'renameWorker', name: 'Two' })

    expect(sent).toEqual([
      { workerId: 'w1', clientSeq: 1 },
      { workerId: 'w2', clientSeq: 1 },
    ])
    registry.resetAll()
  })

  it('reactively updates speculative accessors subscribed before engineFor(workerId) is created', () => {
    const registry = createWorkerMetaSyncRegistry({
      send: () => new Promise(() => {}),
    })
    const observed: Array<string | undefined> = []
    createRoot((dispose) => {
      createComputed(() => {
        observed.push(registry.speculativeAgentTitle('w-late', 'a1'))
      })
      expect(observed).toEqual([undefined])
      void registry.engineFor('w-late').commit({ kind: 'renameAgent', agentId: 'a1', title: 'Late' })
      expect(observed.at(-1)).toBe('Late')
      dispose()
    })
    registry.resetAll()
  })

  it('clears the global workerMetaSync singleton when runTestResetHooks executes', () => {
    workerMetaSync.applyAuthoritative('w-leak', { workerName: 'Leaked' }, 0n)
    expect(workerMetaSync.getEngine('w-leak')).toBeDefined()
    runTestResetHooks('afterWorkers')
    expect(workerMetaSync.getEngine('w-leak')).toBeUndefined()
  })

  it('notifies only the renamed key in fine-grained pending stores without invalidating sibling tabs or workers', async () => {
    resetTabInstanceIdForTest()
    let resolveRpc!: () => void
    const registry = createWorkerMetaSyncRegistry({
      send: async (_workerId, entries) => {
        await new Promise<void>((resolve) => {
          resolveRpc = resolve
        })
        return entries.map(() => ({ kind: 'committed' as const, value: 'Renamed A1' }))
      },
    })
    let a1Runs = 0
    let a2Runs = 0
    let w2Runs = 0
    const a1Values: Array<string | undefined> = []

    createRoot((dispose) => {
      createComputed(() => {
        a1Runs++
        a1Values.push(registry.pendingAgentTitle('w1', 'a1'))
      })
      createComputed(() => {
        a2Runs++
        void registry.pendingAgentTitle('w1', 'a2')
      })
      createComputed(() => {
        w2Runs++
        void registry.pendingWorkerName('w2')
      })

      expect(a1Runs).toBe(1)
      expect(a2Runs).toBe(1)
      expect(w2Runs).toBe(1)

      const p = registry.engineFor('w1').commit({ kind: 'renameAgent', agentId: 'a1', title: 'Renamed A1' })
      expect(a1Values).toEqual([undefined, 'Renamed A1'])
      expect(a1Runs).toBe(2)
      expect(a2Runs).toBe(1)
      expect(w2Runs).toBe(1)

      // Creating an unrelated worker engine must not wake any observer.
      registry.engineFor('w3')
      expect(a1Runs).toBe(2)
      expect(a2Runs).toBe(1)
      expect(w2Runs).toBe(1)

      // Authoritative ack clears only a1's pending overlay.
      resolveRpc()
      void p.then(() => {
        registry.advanceAck('w1', 1n)
      })
      dispose()
    })

    await vi.waitFor(() => expect(registry.pendingAgentTitle('w1', 'a1')).toBeUndefined())
    registry.resetAll()
  })

  it('clears pending overlays on the global workerMetaSync singleton across storage account switches', () => {
    setStorageAccountForTests('acct-a')
    void workerMetaSync.engineFor('w1').commit({ kind: 'renameWorker', name: 'Account A Box' })
    expect(workerMetaSync.pendingWorkerName('w1')).toBe('Account A Box')

    setStorageAccountForTests('acct-b')
    expect(workerMetaSync.pendingWorkerName('w1')).toBeUndefined()
    expect(workerMetaSync.getEngine('w1')).toBeUndefined()
    resetStorageAccountForTests()
  })
})
