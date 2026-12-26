import type { FakeMemoryWorker } from '~/test-support/fakeMemoryWorker'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { createAccountStoreStore } from '~/stores/accountStore.store'
import { levels, memoryMachine, memoryMachines, memoryWorkerRpc, refused } from '~/test-support/fakeMemoryWorker'
import { idle } from '~/test-support/memoryView'

vi.mock('~/api/workerRpc', () => memoryWorkerRpc())
const { createMemoryStore } = await import('~/stores/memory.store')
const { workerInfoStore } = await import('~/stores/workerInfo.store')
const { createMemoryNames } = await import('./memoryNames')
const { createWorkspaceMemory } = await import('./workspaceMemory')

const APP = 'github.com/acme/app'
let machine: FakeMemoryWorker
let dispose: () => void

async function harness(keys: string[] = [APP]) {
  const parts = createRoot((end) => {
    dispose = end
    const accounts = createAccountStoreStore()
    const [workers] = createSignal([create(WorkerSchema, { id: 'a', online: true })])
    const store = createMemoryStore({ workers, workersLoaded: () => true, accounts })
    return { store, accounts, memory: createWorkspaceMemory(store, createMemoryNames(store), 'w1', () => keys) }
  })
  parts.accounts.applyLevel('a', machine.level())
  await idle()
  return parts
}

beforeEach(() => {
  setStorageAccountForTests('user-1')
  machine = memoryMachine('a')
  vi.spyOn(workerInfoStore, 'getName').mockReturnValue('mac-mini')
})
afterEach(() => {
  dispose()
  memoryMachines.clear()
})

/** The level of each entry on the machine. */
const levelsOnMachine = () => Object.fromEntries([...machine.versions].map(([id, [view]]) => [id, view!.entry!.level!.level.value]))

describe('createWorkspaceMemory', () => {
  it('counts only what belongs to the workspace, without deleted entries', async () => {
    machine.give('mine', { level: levels.workspace('w1') })
    machine.give('gone', { level: levels.workspace('w1') }, { deleted: true })
    machine.give('other', { level: levels.workspace('w2') })
    machine.give('user', {})
    machine.giveInstructions(levels.workspace('w2'), 'Not mine.')
    const { memory } = await harness()
    expect(memory.entries()).toBe(1)
    expect(memory.hasInstructions()).toBe(false)
    expect(memory.block()).toBeUndefined()
  })

  it('knows the instructions, and none after the user removed their text', async () => {
    machine.giveInstructions(levels.workspace('w1'), 'Mine.')
    expect((await harness()).memory.hasInstructions()).toBe(true)
    dispose()
    machine.giveInstructions(levels.workspace('w1'), '')
    expect((await harness()).memory.hasInstructions()).toBe(false)
  })

  it('has each repository once, and only one of two linked ones', async () => {
    machine.repositoryGroups = [['github.com/acme/web', 'gitlab.com/acme/web']]
    const { memory } = await harness(['', 'github.com/acme/web', APP, APP, 'gitlab.com/acme/web', ''])
    expect(memory.repositories()).toEqual([{ key: APP, name: 'acme/app' }, { key: 'github.com/acme/web', name: 'github.com/acme/web' }])
  })

  it('moves every entry, also more than one batch holds', async () => {
    for (let i = 0; i < 101; i++)
      machine.give(`e${i}`, { level: levels.workspace('w1') })
    machine.give('other', { level: levels.workspace('w2') })
    const { memory } = await harness()
    await expect(memory.move(APP)).resolves.toBeUndefined()
    expect(machine.requestsOf('changeMemoryEntries').map(request => request.changes.length)).toEqual([100, 1])
    const { other, ...moved } = levelsOnMachine()
    expect(other).toBe('w2')
    expect(new Set(Object.values(moved))).toEqual(new Set([APP]))
    expect(memory.entries()).toBe(0)
  })

  it('tries only the rest again, with a new change ID', async () => {
    for (let i = 0; i < 101; i++)
      machine.give(`e${i}`, { level: levels.workspace('w1') })
    const { memory } = await harness()
    let calls = 0
    machine.before = method => method === 'changeMemoryEntries' && ++calls === 2
      ? Promise.reject(new ChannelError('transport', 'The machine did not answer within 10 seconds.'))
      : undefined
    await expect(memory.move(APP)).resolves.toBe('mac-mini did not answer, so LeapMux does not know whether the move is saved. Try again.')
    await idle()
    expect(memory.entries()).toBe(1)
    await expect(memory.move(APP)).resolves.toBeUndefined()
    const requests = machine.requestsOf('changeMemoryEntries')
    expect(requests.map(request => request.changes.length)).toEqual([100, 1, 1])
    expect(requests[2].changeId).not.toBe(requests[1].changeId)
    expect(memory.entries()).toBe(0)
  })

  it('says that somebody else was faster', async () => {
    machine.give('mine', { level: levels.workspace('w1') })
    const { memory } = await harness()
    // Another device deleted the entry, and this browser does not know it yet.
    machine.give('mine', { level: levels.workspace('w1') }, { deleted: true })
    await expect(memory.move(APP)).resolves.toBe('Somebody changed the memory of this workspace meanwhile. Try again.')
  })

  it('stops at the first batch that somebody changed or that the machine refuses, and says how many entries moved', async () => {
    for (let i = 0; i < 250; i++)
      machine.give(`e${i}`, { level: levels.workspace('w1') })
    const { memory } = await harness()
    let calls = 0
    // The newest entry is the first one, so this one stands in the second batch.
    machine.give('e100', { level: levels.workspace('w1') }, { deleted: true })
    await expect(memory.move(APP)).resolves.toBe('LeapMux moved 100 of 250 entries. Somebody changed one of the others meanwhile. Try again.')
    expect(machine.requestsOf('changeMemoryEntries')).toHaveLength(2)
    await idle()
    expect(memory.entries()).toBe(149)
    machine.before = method => method === 'changeMemoryEntries' && ++calls === 2
      ? Promise.reject(refused(Code.FailedPrecondition, 'This level holds 500 entries, the most that it can hold.'))
      : undefined
    await expect(memory.move(APP)).resolves.toBe('LeapMux moved 100 of 149 entries. This level holds 500 entries, the most that it can hold.')
  })

  it('gives the reason of the machine', async () => {
    machine.give('mine', { level: levels.workspace('w1') })
    const { memory } = await harness()
    machine.before = method => method === 'changeMemoryEntries'
      ? Promise.reject(refused(Code.ResourceExhausted, 'This level has 500 entries already.'))
      : undefined
    await expect(memory.move(APP)).resolves.toContain('This level has 500 entries already.')
  })
})
