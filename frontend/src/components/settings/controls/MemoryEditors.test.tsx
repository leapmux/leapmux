import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Component } from 'solid-js'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { Code } from '@connectrpc/connect'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { closeMemory, memoryTarget } from '~/components/memory/memoryShell'
import { AccountStoreMachineSchema, AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import { MemoryMode } from '~/generated/proto/leapmux/v1/memory_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { createAccountStoreStore } from '~/stores/accountStore.store'
import { deferred } from '~/test-support/async'
import { memoryMachine, memoryMachines, memoryWorkerRpc, refused } from '~/test-support/fakeMemoryWorker'
import { idle, press } from '~/test-support/memoryView'

const closePreferences = vi.hoisted(() => vi.fn())
vi.mock('~/components/shell/UserMenuState', () => ({ closePreferences }))
vi.mock('~/stores/workerInfo.store', () => ({ workerInfoStore: { getName: (id: string) => id, workerInfo: () => null } }))
vi.mock('~/api/workerRpc', () => memoryWorkerRpc())
const { machineStateText, MemoryEntriesEditor, MemoryImportEditor, MemoryMachinesEditor, MemoryModeEditor, MemorySwitchEditor } = await import('./MemoryEditors')
const { createMemoryStore, provideMemory } = await import('~/stores/memory.store')

async function show(Editor: Component, offlineWorkers: string[] = []) {
  const accounts = createAccountStoreStore()
  const [workers, setWorkers] = createSignal<Worker[]>([
    ...[...memoryMachines.keys()].map(id => create(WorkerSchema, { id, online: true })),
    ...offlineWorkers.map(id => create(WorkerSchema, { id, online: false })),
  ])
  render(() => {
    provideMemory(createMemoryStore({ workers, workersLoaded: () => true, accounts }))
    return <Editor />
  })
  const push = async () => {
    for (const [id, machine] of memoryMachines)
      accounts.applyLevel(id, machine.level())
    await idle()
  }
  await push()
  return {
    push,
    offline: async () => {
      setWorkers(prev => prev.map(({ id }) => create(WorkerSchema, { id, online: false })))
      for (const id of memoryMachines.keys())
        accounts.forgetWorker(id)
      await idle()
    },
  }
}

const toggle = () => screen.getByRole<HTMLInputElement>('switch', { name: 'Shared memory' })
const pill = (name: string) => screen.getByRole('radio', { name })

beforeEach(() => setStorageAccountForTests('user-1'))
afterEach(() => {
  cleanup()
  memoryMachines.clear()
  vi.clearAllMocks()
})

describe('the switch', () => {
  it('waits for the answer, and says what changes at the next start', async () => {
    const machine = memoryMachine('mac-mini')
    machine.enabled = false
    const answer = deferred<void>()
    machine.before = method => (method === 'setMemorySettings' ? answer.promise : undefined)
    await show(MemorySwitchEditor)
    expect(toggle().checked).toBe(false)
    expect(screen.queryByText(/next start/)).toBeNull()
    machine.agentsAtNextStart = 1
    fireEvent.click(toggle())
    await idle()
    expect(toggle().checked).toBe(true)
    expect(toggle()).toBeDisabled()
    expect(machine.enabled).toBe(false)
    answer.resolve()
    await idle()
    expect(toggle().checked).toBe(true)
    expect(toggle()).toBeEnabled()
    expect(machine.requestsOf('setMemorySettings')[0]).toMatchObject({ enabled: true })
    expect(machine.requestsOf('setMemorySettings')[0].mode).toBeUndefined()
    expect(screen.getByText('The own memory of 1 running agent changes at its next start.')).toBeVisible()
  })

  it('goes back when the machine refuses', async () => {
    const machine = memoryMachine('mac-mini')
    machine.before = (method) => {
      if (method === 'setMemorySettings')
        throw refused(Code.Unavailable, 'This machine does not reach the Hub, so it can only save new entries.')
    }
    await show(MemorySwitchEditor)
    expect(toggle().checked).toBe(true)
    fireEvent.click(toggle())
    await idle()
    expect(toggle().checked).toBe(true)
    expect(screen.getByRole('alert')).toHaveTextContent('This machine does not reach the Hub, so it can only save new entries.')
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
  })

  it('sends the same change again after a missing answer', async () => {
    const machine = memoryMachine('mac-mini')
    machine.after = (method) => {
      if (method === 'setMemorySettings')
        throw new ChannelError('transport', 'The machine did not answer within 10 seconds.')
    }
    await show(MemorySwitchEditor)
    fireEvent.click(toggle())
    await idle()
    expect(screen.getByRole('alert')).toHaveTextContent('mac-mini did not answer, so LeapMux does not know whether the setting is saved.')
    machine.after = undefined
    await press('Retry')
    const [first, second] = machine.requestsOf('setMemorySettings')
    expect(second).toEqual(first)
    expect(toggle().checked).toBe(false)
    expect(screen.queryByRole('alert')).toBeNull()
  })
})

describe('the mode', () => {
  it('changes only the mode', async () => {
    const machine = memoryMachine('mac-mini')
    await show(MemoryModeEditor)
    expect(pill('Smart')).toBeChecked()
    fireEvent.click(pill('Bypass'))
    await idle()
    expect(pill('Bypass')).toBeChecked()
    expect(machine.mode).toBe(MemoryMode.BYPASS)
    expect(machine.requestsOf('setMemorySettings')[0].enabled).toBeUndefined()
    // The words also stand for permissions of an agent.
    expect(screen.getByText(/This does not change what they may run\./)).toBeVisible()
    expect(document.body.textContent).not.toMatch(/automatic/i)
  })
})

describe('the states of both', () => {
  it('shows no position while nobody knows it', async () => {
    const { offline } = await show(MemorySwitchEditor)
    await offline()
    expect(toggle().indeterminate).toBe(true)
    expect(toggle()).toBeDisabled()
    expect(screen.getByText('No machine is online.')).toBeVisible()
  })

  it('shows no position at a machine without a copy', async () => {
    memoryMachine('laptop').status = AccountStoreStatus.WAITS_FOR_FIRST_COPY
    await show(MemoryModeEditor)
    expect(pill('Smart')).not.toBeChecked()
    expect(pill('Bypass')).not.toBeChecked()
    expect(pill('Smart')).toBeDisabled()
    expect(screen.getByText('laptop waits for its first copy.')).toBeVisible()
  })

  it('shows the last known position at a machine with an old copy', async () => {
    memoryMachine('laptop').status = AccountStoreStatus.WAITS_FOR_COPY
    await show(MemorySwitchEditor)
    expect(toggle().checked).toBe(true)
    expect(toggle().indeterminate).toBe(false)
    expect(toggle()).toBeDisabled()
    expect(screen.getByText('laptop waits for the last changes.')).toBeVisible()
  })
})

describe('the machines', () => {
  const NOW = new Date(Date.UTC(2026, 11, 26, 12))
  const ago = (hours: number) => timestampFromDate(new Date(NOW.getTime() - hours * 3600 * 1000))
  const state = (machine: MessageInitShape<typeof AccountStoreMachineSchema>, status?: AccountStoreStatus) => machineStateText(create(AccountStoreMachineSchema, { workerId: 'a', ...machine } as never), status, NOW)
  const { READY, WAITS_FOR_FIRST_COPY, WAITS_FOR_COPY } = AccountStoreStatus

  it.each([
    ['Up to date', { hasCopy: true, upToDate: true }, READY],
    ['Gets the last changes…', { hasCopy: true }, READY],
    ['Waits for its first copy', {}, WAITS_FOR_FIRST_COPY],
    ['Gets the last changes…', {}, WAITS_FOR_COPY],
    ['Its key changed, so it gets nothing', { hasCopy: true, upToDate: true, keyChanged: true }, READY],
    // Nobody can say whether an offline machine without a copy has an old one. A full copy comes in both cases.
    ['Offline for 4 days. It gets a full copy when it is back.', { lastContactAt: ago(100) }, undefined],
    ['Offline. It gets a full copy when it is back.', {}, undefined],
    ['Offline. It gets the changes when it is back.', { hasCopy: true, lastContactAt: ago(0.5) }, undefined],
    ['Offline. It gets the changes when it is back.', { hasCopy: true }, undefined],
    ['Offline for 1 hour. It gets the changes when it is back.', { hasCopy: true, lastContactAt: ago(1) }, undefined],
    ['Offline for 23 hours. It gets the changes when it is back.', { hasCopy: true, lastContactAt: ago(23.9) }, undefined],
    ['Offline for 3 days. It gets the changes when it is back.', { hasCopy: true, upToDate: true, lastContactAt: ago(75) }, undefined],
    ['Offline for 29 days. It gets the changes when it is back.', { hasCopy: true, lastContactAt: ago(30 * 24 - 1) }, undefined],
    ['Offline for 30 days. It gets a full copy when it is back.', { hasCopy: true, lastContactAt: ago(30 * 24) }, undefined],
  ])('says "%s"', (text, machine, status) => {
    expect(state(machine as never, status)).toBe(text)
  })

  it('lists every machine, the online ones first, and asks again at a new level', async () => {
    const machine = memoryMachine('mac-mini')
    machine.machines = [{ workerId: 'build-box', hasCopy: true }, { workerId: 'mac-mini', hasCopy: true, upToDate: true }]
    const { push } = await show(MemoryMachinesEditor, ['build-box'])
    const rows = () => screen.getAllByRole('listitem').map(item => item.textContent)
    expect(rows()).toEqual(['mac-miniUp to date', 'build-boxOffline. It gets the changes when it is back.'])
    // Another machine reports something, and the source did not change.
    machine.machines = [...machine.machines, { workerId: 'laptop' }]
    memoryMachine('laptop').status = AccountStoreStatus.WAITS_FOR_FIRST_COPY
    await push()
    expect(rows()).toEqual(['mac-miniUp to date', 'build-boxOffline. It gets the changes when it is back.', 'laptopWaits for its first copy'])
    // The laptop has its copy, and the Hub did not say so yet.
    Object.assign(memoryMachine('laptop'), { status: AccountStoreStatus.READY, machines: machine.machines })
    await push()
    expect(rows()[2]).toBe('laptopUp to date')
  })

  it('lists only the names while no machine is online', async () => {
    const machine = memoryMachine('mac-mini')
    machine.machines = [{ workerId: 'mac-mini', hasCopy: true, upToDate: true }]
    const { offline } = await show(MemoryMachinesEditor, ['laptop'])
    await offline()
    expect(screen.getByText('No machine is online, so LeapMux cannot say which ones are up to date.')).toBeVisible()
    expect(screen.getAllByRole('listitem').map(item => item.textContent)).toEqual(['laptop', 'mac-mini'])
  })
})

describe('the other rows', () => {
  it('opens the memory view in the place of Preferences', async () => {
    await show(MemoryEntriesEditor)
    await press('Open Memory…')
    expect(closePreferences).toHaveBeenCalledOnce()
    expect(memoryTarget()).toEqual({})
    closeMemory()
  })

  it('opens the import', async () => {
    memoryMachine('mac-mini')
    await show(MemoryImportEditor)
    await press('Import Their Memories…')
    expect(screen.getByRole('dialog', { name: 'Import Their Memories' })).toBeVisible()
    await press('Cancel')
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('shows nothing without a shell', () => {
    const { container } = render(() => <MemorySwitchEditor />)
    expect(container).toBeEmptyDOMElement()
  })
})
