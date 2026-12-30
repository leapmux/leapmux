import type { FakeMemoryWorker } from '~/test-support/fakeMemoryWorker'
import { create } from '@bufbuild/protobuf'
import { render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { userClient } from '~/api/clients'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { MemoryRequestState } from '~/generated/proto/leapmux/v1/memory_pb'
import { ListUserSettingsResponseSchema } from '~/generated/proto/leapmux/v1/user_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { SETTLE_MS } from '~/lib/settling'
import { createAccountStoreStore } from '~/stores/accountStore.store'
import { deferred } from '~/test-support/async'
import { levels, memoryMachine, memoryMachines, memoryWorkerRpc } from '~/test-support/fakeMemoryWorker'
import { idle, press } from '~/test-support/memoryView'
import { withPreferences } from '~/test-support/preferencesProvider'
import { provideMemoryShell } from './memoryShell'

const toast = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn(), showWarnToastWithLoggedCause: vi.fn() }))
vi.mock('~/components/common/Toast', () => toast)
vi.mock('~/api/workerRpc', () => memoryWorkerRpc())
const { createMemoryStore } = await import('~/stores/memory.store')
const { workerInfoStore } = await import('~/stores/workerInfo.store')
const { MemoryQuestionDialog } = await import('./MemoryQuestionDialog')

const APP = levels.repository('github.com/acme/payments-api')
let machine: FakeMemoryWorker

async function open(settled = true) {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'], shouldAdvanceTime: true })
  const accounts = createAccountStoreStore()
  const [workers, setWorkers] = createSignal([create(WorkerSchema, { id: 'a', online: true })])
  const onClose = vi.fn()
  vi.spyOn(userClient, 'listUserSettings').mockResolvedValue(create(ListUserSettingsResponseSchema))
  const { unmount } = render(withPreferences(() => {
    const store = createMemoryStore({ workers, workersLoaded: () => true, accounts })
    provideMemoryShell({
      activeWorkspaces: () => [{ id: 'w1', title: 'Token store' }],
      workspaceTitle: id => id === 'w1' ? 'Token store' : undefined,
      workspacesLoaded: () => true,
      repositories: () => [],
      incorporate: () => {},
    })
    return <MemoryQuestionDialog store={store} target={{ requestId: 'q1' }} onClose={onClose} />
  }))
  const push = async () => {
    accounts.applyLevel('a', machine.level())
    await idle()
  }
  await push()
  if (settled) {
    vi.advanceTimersByTime(SETTLE_MS)
    vi.useRealTimers()
  }
  return {
    onClose,
    unmount,
    push,
    offline: async () => {
      setWorkers([])
      accounts.forgetWorker('a')
      await idle()
    },
  }
}

const dialog = () => within(screen.getByTestId('memory-question'))
const boxes = () => dialog().getAllByRole('group').filter(group => group.hasAttribute('aria-labelledby')).map(group => [document.getElementById(group.getAttribute('aria-labelledby')!)!.textContent, group.textContent])
const answers = () => machine.requestsOf('decideMemoryRequest')

beforeEach(() => {
  setStorageAccountForTests('user-1')
  machine = memoryMachine('a')
  machine.give('e1', { title: 'Tests', text: 'Run task test before each push.', level: APP })
  vi.spyOn(workerInfoStore, 'getName').mockReturnValue('mac-mini')
  vi.clearAllMocks()
})
afterEach(() => {
  memoryMachines.clear()
  vi.useRealTimers()
})

describe('MemoryQuestionDialog', () => {
  it('shows the entry and matching file passage for fileMatch and answers Delete or Keep', async () => {
    const present = machine.present('e1')!
    machine.ask('q1', {
      question: {
        case: 'fileMatch',
        value: {
          entryId: 'e1',
          passage: { repositoryKey: 'github.com/acme/payments-api', path: 'AGENTS.md', passage: '- Run task test before each push.', defaultBranch: 'main' },
        },
      },
    }, { present })
    const { onClose } = await open()
    expect(dialog().getByRole('heading')).toHaveTextContent('Delete an Entry That a File Holds Now')
    expect(boxes()).toEqual([
      ['The entry, in acme/payments-api', 'TestsRun task test before each push.'],
      ['In AGENTS.md on main', '- Run task test before each push.'],
    ])
    await press('Delete')
    expect(answers()).toEqual([expect.objectContaining({ requestId: 'q1', expectedChangeId: 'q1-1', allow: true })])
    expect(answers()[0]?.seenTargetChangeId).toBeUndefined()
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('shows before and now repositories for remoteChange and answers Start Empty', async () => {
    machine.ask('q1', {
      question: {
        case: 'remoteChange',
        value: {
          workerId: 'a',
          folder: '/work/payments-api',
          previousKey: 'github.com/acme/old-api',
          presentKey: 'github.com/acme/new-api',
        },
      },
    })
    const { onClose } = await open()
    expect(dialog().getByRole('heading')).toHaveTextContent('The Remote of payments-api Changed')
    expect(dialog().getByText('/work/payments-api on mac-mini')).toBeInTheDocument()
    expect(dialog().getByText('github.com/acme/old-api')).toBeInTheDocument()
    expect(dialog().getByText('github.com/acme/new-api')).toBeInTheDocument()
    await press('Start Empty')
    expect(answers()).toEqual([expect.objectContaining({ requestId: 'q1', allow: false })])
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('disables Allow when refusal is set and shows ended state when withdrawn while open', async () => {
    machine.ask('q1', { question: { case: 'fileMatch', value: { entryId: 'e1' } } }, { refusal: 'The entry changed, so you can only keep it.' })
    const { push } = await open()
    expect(screen.getByTestId('memory-question-problem')).toHaveTextContent('The entry changed, so you can only keep it.')
    expect(dialog().getByRole('button', { name: 'Delete' })).toBeDisabled()
    expect(dialog().getByRole('button', { name: 'Keep' })).toBeEnabled()

    machine.endQuestion('q1', 'The entry was deleted.')
    await push()
    expect(dialog().getByText('This question does not wait any more. The entry was deleted.')).toBeVisible()
  })

  it('shows agent source fallback and escapes hidden Unicode in fileMatch entry, passage, and tab title', async () => {
    machine.give('e1', { title: 'Tests\u3164', text: 'Run task test.\u{E0053}', level: APP })
    const present = machine.present('e1')!
    machine.ask('q1', {
      askedBy: { actor: { case: 'agent', value: { agentId: 'ag-1', provider: AgentProvider.CODEX, title: 'Token\u200B rotation', workspaceId: 'w1' } } },
      question: {
        case: 'fileMatch',
        value: {
          entryId: 'e1',
          passage: { repositoryKey: 'github.com/acme/payments-api', path: 'AGENTS.md\u200B', passage: '- Run\u3164 task test.', defaultBranch: 'main' },
        },
      },
    }, { present })
    await open()
    expect(dialog().getByText('Token\\u{200b} rotation, in Token store')).toBeInTheDocument()
    expect(boxes()).toEqual([
      ['The entry, in acme/payments-api', 'Tests\\u{3164}Run task test.\\u{e0053}'],
      ['In AGENTS.md\\u{200b} on main', '- Run\\u{3164} task test.'],
    ])
  })

  it('shows busy state, stays open on unconfirmed transport error, and reuses changeId on retry', async () => {
    const present = machine.present('e1')!
    machine.ask('q1', { question: { case: 'fileMatch', value: { entryId: 'e1' } } }, { present })
    const { onClose } = await open()
    const lost = deferred<void>()
    machine.before = method => method === 'decideMemoryRequest' ? lost.promise : undefined
    const click = press('Delete')
    await idle()
    expect(dialog().getByRole('button', { name: 'Delete' })).toBeDisabled()
    lost.reject(new ChannelError('transport', 'The machine did not answer within 10 seconds.'))
    await click
    await idle()
    expect(toast.showWarnToastWithLoggedCause.mock.lastCall?.[0]).toBe('mac-mini did not answer, so LeapMux does not know whether your answer is saved. Try again.')
    expect(onClose).not.toHaveBeenCalled()

    machine.before = undefined
    await press('Delete')
    const ids = answers().map(a => a.changeId)
    expect(ids).toHaveLength(2)
    expect(ids[1]).toBe(ids[0])
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('closes no other dialog when a late answer finishes after unmount', async () => {
    const present = machine.present('e1')!
    machine.ask('q1', { question: { case: 'fileMatch', value: { entryId: 'e1' } } }, { present })
    const { onClose, unmount } = await open()
    const pending = deferred<void>()
    machine.after = method => method === 'decideMemoryRequest' ? pending.promise : undefined
    await press('Delete')
    unmount()
    pending.resolve()
    await idle()
    expect(machine.requests.get('q1')?.request?.state).toBe(MemoryRequestState.ALLOWED)
    expect(onClose).not.toHaveBeenCalled()
  })

  it('recovers answers when a machine comes back online, auto-closes for gone questions, and honors settling', async () => {
    // Auto-closes immediately when question is already absent.
    const gone = await open()
    expect(screen.queryByTestId('memory-question')).toBeNull()
    expect(gone.onClose).toHaveBeenCalledOnce()
    gone.unmount()

    // Settling blocks clicks until SETTLE_MS passes, and offline -> online restores action buttons.
    const present = machine.present('e1')!
    machine.ask('q1', { question: { case: 'fileMatch', value: { entryId: 'e1' } } }, { present })
    const { push, offline } = await open(false)
    expect(dialog().getByRole('button', { name: 'Delete' })).toHaveAttribute('aria-disabled', 'true')
    await press('Delete')
    expect(answers()).toEqual([])
    vi.advanceTimersByTime(SETTLE_MS)
    vi.useRealTimers()
    expect(dialog().getByRole('button', { name: 'Delete' })).not.toHaveAttribute('aria-disabled')

    await offline()
    expect(dialog().getByRole('alert')).toHaveTextContent('This question does not wait any more.')
    await push()
    expect(dialog().getByRole('button', { name: 'Delete' })).toBeEnabled()
  })
})
