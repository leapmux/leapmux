import type { FakeMemoryWorker } from '~/test-support/fakeMemoryWorker'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MemoryRequestState } from '~/generated/proto/leapmux/v1/memory_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { createAccountStoreStore } from '~/stores/accountStore.store'
import { deferred } from '~/test-support/async'
import { levels, memoryMachine, memoryMachines, memoryWorkerRpc } from '~/test-support/fakeMemoryWorker'
import { idle, press, type } from '~/test-support/memoryView'
import { provideMemoryShell } from './memoryShell'

const toast = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn(), showWarnToastWithLoggedCause: vi.fn() }))
vi.mock('~/components/common/Toast', () => toast)
vi.mock('~/api/workerRpc', () => memoryWorkerRpc())
const { createMemoryStore } = await import('~/stores/memory.store')
const { workerInfoStore } = await import('~/stores/workerInfo.store')
const { MemoryQuestionDialog } = await import('./MemoryQuestionDialog')

const APP = levels.repository('github.com/acme/payments-api')
let machine: FakeMemoryWorker

async function open(edit = false) {
  const accounts = createAccountStoreStore()
  const [workers, setWorkers] = createSignal([create(WorkerSchema, { id: 'a', online: true })])
  const onClose = vi.fn()
  const { unmount } = render(() => {
    const store = createMemoryStore({ workers, workersLoaded: () => true, accounts })
    provideMemoryShell({
      activeWorkspaces: () => [{ id: 'w1', title: 'Token store' }],
      workspaceTitle: id => id === 'w1' ? 'Token store' : undefined,
      workspacesLoaded: () => true,
      repositories: () => [],
      incorporate: () => {},
    })
    return <MemoryQuestionDialog store={store} target={{ requestId: 'q1', edit }} onClose={onClose} />
  })
  const push = async () => {
    accounts.applyLevel('a', machine.level())
    await idle()
  }
  await push()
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
const footer = () => [...screen.getByTestId('memory-question').querySelectorAll('footer button')].map(button => button.getAttribute('aria-label') ?? button.textContent)
/** Each text of the question with its label. */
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
})

describe('the dialog of a change', () => {
  it('shows who asks, why, and both texts', async () => {
    machine.askChange('q1', 'e1', { text: 'Run task test-backend before each push.' }, { reason: 'You told me to use task test-backend.' })
    await open()
    expect(dialog().getByRole('heading')).toHaveTextContent('Codex Wants to Change an Entry')
    expect(dialog().getByText('Token rotation, in Token store')).toBeInTheDocument()
    expect(screen.getByTestId('memory-question-reason')).toHaveTextContent('Why it asks: You told me to use task test-backend.')
    expect(boxes()).toEqual([
      ['Now, in acme/payments-api', 'Run task test before each push.'],
      ['Proposed', 'Run task test-backend before each push.'],
    ])
    // The main button is the last one, and only its menu follows it.
    expect(footer()).toEqual(['Edit Before Allowing…', 'Deny', 'Allow', 'More Ways to Allow', 'Allow for This Workspace Only'])
    const here = dialog().getByText('Allow for This Workspace Only').closest('button')!
    expect(here).toHaveTextContent('The entry in acme/payments-api stays as it is.')
    expect(here).toHaveAccessibleDescription('The entry in acme/payments-api stays as it is.')
  })

  it.each<[string, () => void, string, string[][]]>([
    ['a new entry', () => machine.askChange('q1', 'e2', { title: 'Language', text: 'Answer in English.' }), 'Codex Wants to Add an Entry', [['Proposed, in You', 'LanguageAnswer in English.']]],
    ['a move', () => machine.askChange('q1', 'e1', { level: levels.user() }), 'Codex Wants to Move an Entry', [['Now, in acme/payments-api', 'Run task test before each push.'], ['Proposed, in You', 'Run task test before each push.']]],
    ['a deletion', () => machine.askChange('q1', 'e1', undefined), 'Codex Wants to Delete an Entry', [['Now, in acme/payments-api', 'TestsRun task test before each push.']]],
    ['a new title', () => machine.askChange('q1', 'e1', { title: 'Checks' }), 'Codex Wants to Change an Entry', [['Now, in acme/payments-api', 'TestsRun task test before each push.'], ['Proposed', 'ChecksRun task test before each push.']]],
  ])('shows %s', async (_, ask, title, texts) => {
    ask()
    await open()
    expect(dialog().getByRole('heading')).toHaveTextContent(title)
    expect(boxes()).toEqual(texts)
    expect(screen.queryByTestId('memory-question-reason'), 'an agent can give no reason').toBeNull()
  })

  it('shows the present text too when the entry changed, and allows only another text then', async () => {
    machine.askChange('q1', 'e1', { text: 'Run A.' }, { seen: { title: 'Tests', text: 'Run B.', level: APP }, outdated: true })
    const { onClose } = await open()
    expect(boxes()).toEqual([
      ['When it asked, in acme/payments-api', 'Run B.'],
      ['Proposed', 'Run A.'],
      ['Now, in acme/payments-api', 'Run task test before each push.'],
    ])
    const allow = dialog().getByRole('button', { name: 'Allow' })
    expect(allow).toBeDisabled()
    expect(allow).toHaveAccessibleDescription('The entry changed since the agent asked. Edit the text, or deny.')
    await press('Edit Before Allowing…')
    const field = dialog().getByRole('textbox', { name: 'Proposed' })
    expect(field).toHaveValue('Run A.')
    expect(field).toHaveFocus()
    await type(field, 'Run A and B.')
    await press('Allow')
    expect(answers()).toEqual([expect.objectContaining({ requestId: 'q1', expectedChangeId: 'q1-1', allow: true, text: 'Run A and B.' })])
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('says that the entry is gone', async () => {
    machine.askChange('q1', 'e1', undefined, { outdated: true })
    machine.requests.get('q1')!.present!.deleted = true
    await open()
    expect(boxes().at(-1)).toEqual(['Now', 'Deleted'])
    expect(footer()).toEqual(['Deny', 'Allow'])
  })

  it('sends the reason of a denial, and no empty one', async () => {
    machine.askChange('q1', 'e1', { text: 'x' })
    const { onClose } = await open()
    await type(dialog().getByRole('textbox', { name: 'Reason for a denial (the agent reads it)' }), '  We still need it. ')
    await press('Deny')
    expect(answers()).toEqual([expect.objectContaining({ allow: false, note: 'We still need it.' })])
    expect(answers()[0]).not.toHaveProperty('text', expect.any(String))
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('refuses a reason and a text that are too long, and an empty text', async () => {
    machine.askChange('q1', 'e2', { text: 'x' })
    await open(true)
    const field = dialog().getByRole('textbox', { name: 'Proposed, in You' })
    for (const text of ['  ', 'x'.repeat(4097)]) {
      await type(field, text)
      expect(dialog().getByRole('button', { name: 'Allow' })).toBeDisabled()
      expect(dialog().getByRole('button', { name: 'Allow' })).toHaveAccessibleDescription('The text needs 1 to 4,096 bytes.')
      expect(dialog().getByRole('button', { name: 'More Ways to Allow' })).toBeDisabled()
    }
    await type(field, 'x'.repeat(4096))
    expect(dialog().getByRole('button', { name: 'Allow' })).toBeEnabled()
    await type(dialog().getByRole('textbox', { name: /Reason/ }), 'x'.repeat(501))
    expect(dialog().getByRole('alert')).toHaveTextContent('The reason is longer than 500 bytes.')
    expect(dialog().getByRole('button', { name: 'Deny' })).toBeDisabled()
  })

  it('starts with the text in a field, and allows it for the workspace only', async () => {
    machine.askChange('q1', 'e2', { text: 'Use the port 8100.' })
    await open(true)
    const field = dialog().getByRole('textbox', { name: 'Proposed, in You' })
    expect(field).toHaveFocus()
    expect(footer()).toEqual(['Deny', 'Allow', 'More Ways to Allow', 'Allow for This Workspace Only'])
    await type(field, 'Use the port 8200.')
    fireEvent.click(dialog().getByText('Allow for This Workspace Only'))
    await idle()
    expect(answers()).toEqual([expect.objectContaining({ allow: true, text: 'Use the port 8200.', level: levels.workspace('w1') })])
  })

  it('shows a circle in the pressed button, and stays open with every text when nobody answers', async () => {
    machine.askChange('q1', 'e1', { text: 'x' })
    const { onClose } = await open(true)
    await type(dialog().getByRole('textbox', { name: 'Proposed' }), 'Mine.')
    const lost = deferred<void>()
    machine.before = method => method === 'decideMemoryRequest'
      ? lost.promise
      : undefined
    fireEvent.click(dialog().getByRole('button', { name: 'Allow' }))
    expect(within(dialog().getByRole('button', { name: 'Allow' })).getByText('Allow')).toHaveStyle({ visibility: 'hidden' })
    expect(dialog().getByRole('button', { name: 'Deny' })).toBeDisabled()
    expect(dialog().getByRole('textbox', { name: 'Proposed' })).toHaveAttribute('readonly')
    lost.reject(new ChannelError('transport', 'The machine did not answer within 10 seconds.'))
    await idle()
    expect(toast.showWarnToastWithLoggedCause.mock.lastCall?.[0]).toBe('mac-mini did not answer, so LeapMux does not know whether your answer is saved. Try again.')
    expect(onClose).not.toHaveBeenCalled()
    expect(dialog().getByRole('textbox', { name: 'Proposed' })).toHaveValue('Mine.')
    machine.before = undefined
    await press('Allow')
    const ids = answers().map(answer => answer.changeId)
    expect(ids).toHaveLength(2)
    expect(ids[1]).toBe(ids[0])
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('closes no other dialog when the answer comes after its end', async () => {
    machine.askChange('q1', 'e1', { text: 'x' })
    const { onClose, unmount } = await open()
    const answer = deferred<void>()
    machine.after = method => method === 'decideMemoryRequest'
      ? answer.promise
      : undefined
    await press('Allow')
    // The host shows another question in its place.
    unmount()
    answer.resolve()
    await idle()
    expect(machine.requests.get('q1')?.request?.state).toBe(MemoryRequestState.ALLOWED)
    expect(onClose).not.toHaveBeenCalled()
  })

  it('keeps the text on the screen when the question goes away', async () => {
    machine.askChange('q1', 'e1', { text: 'x' })
    const { onClose, push } = await open(true)
    await type(dialog().getByRole('textbox', { name: 'Proposed' }), 'Mine.')
    machine.requests.get('q1')!.request!.state = MemoryRequestState.DENIED
    machine.position++
    await push()
    expect(dialog().getByRole('alert')).toHaveTextContent('This question does not wait any more.')
    expect(dialog().getByRole('textbox', { name: 'Proposed' })).toHaveValue('Mine.')
    expect(footer()).toEqual(['Close'])
    expect(onClose).not.toHaveBeenCalled()
    await press('Close', screen.getByTestId('memory-question').querySelector('footer')!)
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('returns to the answers when a machine is online again', async () => {
    machine.askChange('q1', 'e1', { text: 'x' })
    const { push, offline } = await open()
    await offline()
    expect(footer()).toEqual(['Close'])
    await push()
    expect(footer()).toContain('Allow')
  })

  it('closes for a question that is over already', async () => {
    const { onClose } = await open()
    expect(screen.queryByTestId('memory-question')).toBeNull()
    expect(onClose).toHaveBeenCalledOnce()
  })
})

describe('the dialog of a question of LeapMux', () => {
  it('compares an entry with the passage of a file', async () => {
    const passage = { repositoryKey: 'github.com/acme/payments-api', path: 'AGENTS.md', passage: '- Run task test before each push.', branch: 'main', defaultBranch: 'main' }
    machine.ask('q1', { question: { case: 'fileMatch', value: { entryId: 'e1', passage } } }, { present: machine.present('e1')! })
    await open()
    expect(dialog().getByRole('heading')).toHaveTextContent('Delete an Entry That a File Holds Now')
    expect(boxes()).toEqual([['The entry, in acme/payments-api', 'Run task test before each push.'], ['In AGENTS.md on main', '- Run task test before each push.']])
    expect(dialog().queryByRole('textbox')).toBeNull()
    expect(footer()).toEqual(['Keep', 'Delete'])
    await press('Keep')
    expect(answers()).toEqual([expect.objectContaining({ allow: false })])
  })

  it('compares both remotes of a clone, and says what each answer does', async () => {
    machine.ask('q1', { question: { case: 'remoteChange', value: { workerId: 'a', folder: '/src/payments-api', previousKey: 'github.com/acme/old', presentKey: 'gitlab.com/acme/new' } } })
    await open()
    expect(dialog().getByRole('heading')).toHaveTextContent('The Remote of payments-api Changed')
    expect(dialog().getByText('/src/payments-api on mac-mini')).toBeInTheDocument()
    expect([...screen.getByTestId('memory-question').querySelectorAll('dd')].map(value => value.textContent)).toEqual(['github.com/acme/old', 'gitlab.com/acme/new'])
    expect(dialog().getByRole('status')).toHaveTextContent('Start Empty: the entries stay with acme/old')
    expect(footer()).toEqual(['Start Empty', 'Keep'])
    await press('Keep')
    expect(answers()).toEqual([expect.objectContaining({ allow: true })])
  })
})
