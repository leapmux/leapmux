import type { AgentInfo } from '~/generated/proto/leapmux/v1/agent_pb'
import type { MemoryEntryView } from '~/generated/proto/leapmux/v1/memory_pb'
import type { FakeMemoryWorker } from '~/test-support/fakeMemoryWorker'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { closeMemory, memoryTarget } from '~/components/memory/memoryShell'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { createAccountStoreStore } from '~/stores/accountStore.store'
import { deferred } from '~/test-support/async'
import { memoryMachine, memoryMachines, memoryWorkerRpc } from '~/test-support/fakeMemoryWorker'
import { idle } from '~/test-support/memoryView'

vi.mock('~/api/workerRpc', () => memoryWorkerRpc())
const { createMemoryStore, provideMemory } = await import('~/stores/memory.store')
const { AgentMemoryRows, heldText } = await import('./AgentMemoryRows')

let machine: FakeMemoryWorker

const agent = (init: Partial<AgentInfo> = {}) => ({ id: 'agent-1', workerId: 'a', title: 'Token rotation', roleId: '', agentSessionId: 's1', ...init }) as AgentInfo
const entry = (heldChangeId: string, init: Partial<MemoryEntryView> = {}) => ({ heldChangeId, changeId: 'now', lost: false, deleted: false, ...init }) as MemoryEntryView

/** The card, in a popover that keeps its content mounted, as `DropdownMenu` does. */
async function renderRows(first: AgentInfo) {
  const [shown, setShown] = createSignal(first)
  const accounts = createAccountStoreStore()
  render(() => {
    const store = createMemoryStore({ workers: () => [create(WorkerSchema, { id: 'a', online: true })], workersLoaded: () => true, accounts })
    provideMemory(store)
    return <div popover="auto" data-testid="card"><AgentMemoryRows agent={shown()} /></div>
  })
  const push = async () => {
    accounts.applyLevel('a', machine.level())
    await idle()
  }
  await push()
  const card = screen.getByTestId('card')
  return {
    push,
    setShown,
    toggle: async (open: boolean) => {
      if (open)
        card.showPopover()
      else
        card.hidePopover()
      card.dispatchEvent(new Event('toggle'))
      await idle()
    },
  }
}
const row = () => screen.queryByTestId('info-row-memory')
const reads = () => machine.requestsOf('listMemory').filter(request => request.agentId !== '' && request.agentId !== undefined).length

beforeEach(() => {
  setStorageAccountForTests('user-1')
  machine = memoryMachine('a')
})
afterEach(() => {
  closeMemory()
  memoryMachines.clear()
})

describe('heldText', () => {
  it.each<[string, MemoryEntryView[], boolean, string]>([
    ['nothing', [], true, 'No entries'],
    ['one entry', [entry('now')], true, '1 entry'],
    ['a new and an old version', [entry('now'), entry('old'), entry('')], true, '2 entries · 2 changes wait'],
    ['one change', [entry('now'), entry('')], true, '1 entry · 1 change waits'],
    ['an entry that it does not get any more', [entry('old', { lost: true })], true, '1 entry'],
    ['a deleted entry', [entry('old', { lost: true, deleted: true })], true, '1 entry · 1 change waits'],
    ['no text yet', [entry(''), entry('')], true, 'Comes with the next input'],
    ['no session yet', [entry('')], false, 'Comes with the first input'],
  ])('says it for %s', (_, entries, hasSession, text) => {
    expect(heldText(entries, hasSession)).toBe(text)
  })
})

describe('the rows of the card', () => {
  it('read what the agent has when the card opens, and again after a change', async () => {
    machine.give('e1', {}, { heldChangeId: 'e1-1' })
    machine.give('e2', {})
    const { toggle, push } = await renderRows(agent())
    expect(row()).toHaveTextContent('Loading…')
    expect(reads(), 'a closed card asks nothing').toBe(0)
    await toggle(true)
    expect(row()).toHaveTextContent('Memory1 entry · 1 change waits')
    expect(reads()).toBe(1)
    machine.give('e3', {})
    await push()
    expect(row()).toHaveTextContent('1 entry · 2 changes wait')
    await toggle(false)
    const before = reads()
    machine.give('e4', {})
    await push()
    expect(reads()).toBe(before)
  })

  it('open the memory of this agent', async () => {
    const { toggle } = await renderRows(agent())
    await toggle(true)
    fireEvent.click(screen.getByRole('button', { name: 'Memory No entries' }))
    expect(memoryTarget()).toEqual({ agent: { workerId: 'a', agentId: 'agent-1', title: 'Token rotation' } })
  })

  it('forget the numbers of the last agent, also when its answer comes late', async () => {
    machine.give('e1', {}, { heldChangeId: 'e1-1' })
    const { toggle, setShown } = await renderRows(agent({ id: 'agent-0' }))
    await toggle(true)
    expect(row()).toHaveTextContent('1 entry')
    await toggle(false)
    setShown(agent())
    expect(row()).toHaveTextContent('Loading…')
    const late = deferred<void>()
    machine.before = (method, r) => method === 'listMemory' && (r as { agentId?: string }).agentId === 'agent-1'
      ? late.promise
      : undefined
    await toggle(true)
    setShown(agent({ id: 'agent-2', agentSessionId: '' }))
    expect(row()).toHaveTextContent('Loading…')
    machine.present('e1')!.heldChangeId = ''
    await idle()
    expect(row()).toHaveTextContent('Comes with the first input')
    late.resolve()
    await idle()
    expect(row()).toHaveTextContent('Comes with the first input')
  })

  it('say that the machine did not answer', async () => {
    const { toggle } = await renderRows(agent())
    machine.before = (method, r) => method === 'listMemory' && (r as { agentId?: string }).agentId
      ? Promise.reject(new Error('offline'))
      : undefined
    await toggle(true)
    expect(row()).toHaveTextContent('Its machine did not answer')
  })

  it('show no memory while it is off, and a role only for an agent that has one', async () => {
    machine.giveRole('r1', { name: 'On call' })
    machine.enabled = false
    const { setShown } = await renderRows(agent())
    expect(row()).toBeNull()
    expect(screen.queryByTestId('info-row-role')).toBeNull()
    setShown(agent({ roleId: 'r1' }))
    expect(screen.getByTestId('info-row-role')).toHaveTextContent('RoleOn call')
    setShown(agent({ roleId: 'gone' }))
    expect(screen.queryByTestId('info-row-role')).toBeNull()
    setShown(agent({ roleId: 'repository:Release notes' }))
    expect(screen.getByTestId('info-row-role')).toHaveTextContent('RoleRelease notes')
  })
})
