import type { MemoryTarget } from './memoryShell'
import { create } from '@bufbuild/protobuf'
import { timestampDate, timestampFromDate } from '@bufbuild/protobuf/wkt'
import { Code } from '@connectrpc/connect'
import { cleanup, fireEvent, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { ContextSelectionComposer } from '~/components/common/ContextSelectionActions'
import { HIDE_DELAY_MS, SHOW_DELAY_MS } from '~/components/common/Tooltip'
import { AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { AutomationNews, AutomationPauseReason, AutomationSchema, AutomationSpecSchema } from '~/generated/proto/leapmux/v1/automation_pb'
import { MemoryBranchState } from '~/generated/proto/leapmux/v1/memory_pb'
import { MemoryHitTargetSchema, SearchDomain, SearchHitsBatchSchema, SearchHitSchema, SearchStreamEndSchema, SearchStreamEventSchema } from '~/generated/proto/leapmux/v1/search_pb'
import { KEY_BROWSER_PREFS, localStorageRemove, localStorageSet, setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { automationsStore } from '~/stores/automations.store'
import { deferred } from '~/test-support/async'
import { levels, memoryMachine, memoryMachines, memoryWorkerRpc, refused } from '~/test-support/fakeMemoryWorker'
import { card, cards, idle, openLevel, pick, press, renderMemoryView, type } from '~/test-support/memoryView'

interface Action { label: string, run: () => void }
const { showInfoToast, showWarnToast, showWarnToastWithLoggedCause, showWarningNotificationToast, saveBytesFile, copyTextToClipboard, mockSearchMemory } = vi.hoisted(() => ({
  showInfoToast: vi.fn<(message: string, action?: Action) => void>(),
  showWarnToast: vi.fn<(message: string, err?: unknown) => void>(),
  showWarnToastWithLoggedCause: vi.fn<(message: string, err: unknown) => void>(),
  showWarningNotificationToast: vi.fn<(content: { title: string, body: string, destination?: Action }, err?: unknown) => void>(),
  saveBytesFile: vi.fn(async (_bytes: Uint8Array, _name: string) => null),
  copyTextToClipboard: vi.fn(async (_text: string) => true),
  mockSearchMemory: vi.fn<(...args: unknown[]) => Promise<unknown>>(),
}))
vi.mock('~/components/common/Toast', async importOriginal => ({ ...await importOriginal<object>(), showInfoToast, showWarnToast, showWarnToastWithLoggedCause, showWarningNotificationToast }))
vi.mock('~/lib/fileDownload', () => ({ saveBytesFile }))
vi.mock('~/lib/clipboard', () => ({ copyTextToClipboard }))
vi.mock('~/stores/workerInfo.store', () => ({ workerInfoStore: { getName: (id: string) => id } }))
vi.mock('~/api/workerRpc', () => memoryWorkerRpc())
vi.mock('~/api/workerSearch', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/workerSearch')>()
  return {
    ...actual,
    streamSearchMemory: (...args: unknown[]) => mockSearchMemory(...args),
  }
})
const { exportFileName, MemoryDialog } = await import('./MemoryDialog')
const { createMemoryStore } = await import('~/stores/memory.store')
const parts = { MemoryDialog, createMemoryStore }

const REPO = 'github.com/acme/payments-api'
function byAgent(provider = AgentProvider.CODEX, workspaceId = 'w1', title = 'Fix the retry') {
  return { changedBy: { actor: { case: 'agent' as const, value: { agentId: 'agent-1', provider, workspaceId, title } } } }
}
const NO_ANSWER = () => new ChannelError('transport', 'The machine did not answer within 10 seconds.')

const lastToast = () => showInfoToast.mock.calls.at(-1)!
/** The last warning that has a button. */
const lastWarning = () => showWarningNotificationToast.mock.calls.at(-1)![0]
/** The search field of the view. */
const search = (text: string) => type(screen.getByLabelText('Search the memory'), text)
const levelRows = () => [...within(screen.getByTestId('memory-levels')).getAllByRole('button')].map(row => row.textContent)

beforeEach(() => setStorageAccountForTests('user-1'))
afterEach(() => {
  cleanup()
  memoryMachines.clear()
  localStorageRemove(KEY_BROWSER_PREFS)
  mockSearchMemory.mockReset()
  vi.clearAllMocks()
})

describe('the levels', () => {
  it('lists the user, and then every level that holds something, with its number', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { level: levels.repository(REPO) })
    machine.give('b', { level: levels.repository(REPO) })
    machine.give('c', { level: levels.workspace('w2') })
    machine.give('d', { level: levels.user() }, { deleted: true })
    machine.giveInstructions(levels.repository('github.com/acme/telemetry'), 'Never push.')
    machine.giveRole('r1', { name: 'On call' })
    await renderMemoryView(parts)
    expect(levelRows()).toEqual(['You0', 'acme/payments-api2', 'acme/telemetry', 'Checkout retry backoff1', 'On call', 'New Role…', 'Tidy Up Regularly…', 'Deleted1'])
  })

  it('says so where nothing has entries', async () => {
    memoryMachine('mac-mini')
    await renderMemoryView(parts)
    expect(screen.getAllByText('None with entries')).toHaveLength(2)
    expect(screen.getByText('No entries yet')).toBeVisible()
  })

  it('shows the host of two repositories with one name, and the folder of a repository without a remote', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { level: levels.repository('github.com/acme/app') })
    machine.give('b', { level: levels.repository('git.example.com/acme/app') })
    machine.give('c', { level: levels.repository('local/123') })
    machine.give('d', { level: levels.repository('local/456') })
    await renderMemoryView(parts, {}, { repositories: () => [{ key: 'local/123', label: 'scratchpad' }] })
    expect(levelRows()).toEqual(['You0', 'git.example.com/acme/app1', 'github.com/acme/app1', 'Repository without a remote1', 'scratchpad1', 'New Role…', 'Tidy Up Regularly…', 'Deleted0'])
  })

  it('goes through the levels with the arrow keys', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { level: levels.repository(REPO) })
    await renderMemoryView(parts)
    fireEvent.keyDown(screen.getByTestId('memory-levels'), { key: 'ArrowDown' })
    await idle()
    expect(screen.getByRole('heading', { name: 'acme/payments-api' })).toBeVisible()
    fireEvent.keyDown(screen.getByTestId('memory-levels'), { key: 'End' })
    await idle()
    expect(screen.getByRole('heading', { name: 'Deleted' })).toBeVisible()
    expect(document.activeElement?.textContent).toBe('Deleted0')
  })

  it('keeps the present level when another device deletes it', async () => {
    const machine = memoryMachine('mac-mini')
    machine.giveRole('r1', { name: 'On call' })
    machine.give('a', { level: levels.role('r1') })
    const { push } = await renderMemoryView(parts, { level: 'role:r1' })
    machine.roles.delete('r1')
    machine.give('a', { level: levels.role('r1') }, { deleted: true })
    machine.goneLevels = [{ level: levels.role('r1'), name: 'On call' }]
    await push()
    expect(screen.getByRole('heading', { name: 'On call' })).toBeVisible()
    expect(screen.getByText(/^This role does not exist any more\./)).toBeVisible()
    expect(screen.getByRole('button', { name: 'Add Entry' })).toBeDisabled()
  })
})

describe('an entry', () => {
  it('shows its source, its marks, and its inline code', async () => {
    const machine = memoryMachine('mac-mini')
    machine.seenUntil = new Date(0)
    machine.give('codex', { title: 'Docker', text: 'Run `task test` without it. <b>x</b>' }, byAgent())
    machine.give('unknown', { title: 'Elsewhere', text: 'x' }, byAgent(AgentProvider.CLAUDE_CODE, 'gone'))
    machine.give('import', { title: 'Imported', text: 'x', importedFrom: { program: AgentProvider.CLAUDE_CODE } })
    machine.give('edited', { title: 'Edited', text: 'x', importedFrom: { program: AgentProvider.CLAUDE_CODE } })
    machine.give('edited', { title: 'Edited', text: 'y', importedFrom: { program: AgentProvider.CLAUDE_CODE } })
    machine.give('mine', { title: 'Mine', text: 'x', confirmed: true })
    machine.give('waits', { title: 'Waits', text: 'x', confirmed: true }, { waiting: true })
    await renderMemoryView(parts)
    const codex = card('Docker')
    expect(within(codex).getByText('Codex in Token store')).toBeVisible()
    expect(within(codex).getByText('New')).toBeVisible()
    expect(within(codex).getByText('task test').tagName).toBe('CODE')
    expect(codex.querySelector('b')).toBeNull()
    expect(codex).toHaveTextContent('<b>x</b>')
    expect(within(card('Elsewhere')).getByText('Claude Code (Fix the retry)')).toBeVisible()
    expect(within(card('Imported')).getByText('Claude Code, imported by you')).toBeVisible()
    expect(within(card('Edited')).getByText('You')).toBeVisible()
    const mine = card('Mine')
    expect(within(mine).getByText('You')).toBeVisible()
    expect(within(mine).getByText('Confirmed')).toBeVisible()
    expect(within(mine).queryByText('New')).toBeNull()
    expect(within(mine).queryByRole('button', { name: 'Undo' })).toBeNull()
    expect(within(card('Waits')).getByText('Not sent yet')).toBeVisible()
    expect(within(card('Waits')).queryByText('Confirmed')).toBeNull()
  })

  it('shows the day of the text, and its branch while that is not merged', async () => {
    const machine = memoryMachine('mac-mini')
    const statedAt = timestampFromDate(new Date(2026, 11, 18, 9))
    const give = (id: string, origin: { branch?: string, commit?: string, defaultBranch?: boolean } | undefined, view: { originState?: MemoryBranchState, originMissingSince?: Date } = {}) => machine.give(id, {
      title: id,
      text: 'x',
      statedAt,
      ...(origin && { origin: { repositoryKey: REPO, ...origin } }),
    }, { ...byAgent(), originState: view.originState ?? MemoryBranchState.UNSPECIFIED, ...(view.originMissingSince && { originMissingSince: timestampFromDate(view.originMissingSince) }) })
    give('open', { branch: 'feat/token-store', commit: '77b01fd3aa' })
    give('merged', { branch: 'feat/oven', commit: '0d9c3e1bbb' }, { originState: MemoryBranchState.MERGED })
    give('default', { branch: 'main', commit: '1c9e0abccc', defaultBranch: true }, { originState: MemoryBranchState.MERGED })
    give('gone', { branch: 'feat/fast', commit: '2222222ddd' }, { originState: MemoryBranchState.GONE, originMissingSince: new Date(new Date().getFullYear(), 10, 2) })
    give('detached', { commit: '3f2a1bceee' })
    give('unknown', {})
    give('none', undefined)
    await renderMemoryView(parts)

    vi.useFakeTimers({ shouldAdvanceTime: true })
    onTestFinished(() => {
      vi.useRealTimers()
    })
    const tooltip = (over: Element) => {
      fireEvent.mouseEnter(over)
      vi.advanceTimersByTime(SHOW_DELAY_MS)
      const text = screen.queryByRole('tooltip', { hidden: true })?.textContent
      fireEvent.mouseLeave(over)
      vi.advanceTimersByTime(HIDE_DELAY_MS)
      return text
    }
    for (const [id, mark, written] of [
      ['open', 'from feat/token-store', ', on feat/token-store at 77b01fd, not merged yet.'],
      ['merged', undefined, ', on feat/oven at 0d9c3e1, merged since.'],
      ['default', undefined, ', on main at 1c9e0ab.'],
      ['gone', 'from feat/fast', ', on feat/fast at 2222222. None of your machines has the branch since November 2. LeapMux did not find its changes on the default branch.'],
      ['detached', 'from commit 3f2a1bc', ', at commit 3f2a1bc, not merged yet.'],
      ['unknown', undefined, '.'],
      ['none', undefined, '.'],
    ] as const) {
      const row = card(id)
      const shown = within(row).queryByText(/^from /)
      expect(shown?.textContent, id).toBe(mark)
      const age = within(row).getByText(/^\s*\d+(?:s|m|h|d|mo|y)$/)
      for (const over of [age, ...(shown ? [shown] : [])])
        expect(tooltip(over), id).toBe(`Written on December 18, 2026${written}`)
    }
  })

  it('does not mark a seen entry as new again after the merge of its branch', async () => {
    const machine = memoryMachine('mac-mini')
    machine.seenUntil = new Date(0)
    const view = machine.give('a', { title: 'A', text: 'x', origin: { repositoryKey: REPO, branch: 'feat/token-store', commit: '77b01fd3aa' } }, byAgent())
    const { push } = await renderMemoryView(parts)
    const marks = () => ({
      branch: within(card('A')).queryByText('from feat/token-store') !== null,
      isNew: within(card('A')).queryByText('New') !== null,
      undo: within(card('A')).queryByRole('button', { name: 'Undo' }) !== null,
    })
    expect(marks()).toEqual({ branch: true, isNew: true, undo: true })
    machine.seenUntil = new Date(timestampDate(view.changedAt!).getTime() + 1000)
    machine.position++
    await push()
    expect(marks(), 'the user saw it').toEqual({ branch: true, isNew: false, undo: false })
    // A merge changes no version. The Worker only says something else about its branch.
    machine.versions.set('a', [{ ...view, originState: MemoryBranchState.MERGED }])
    machine.position++
    await push()
    expect(marks()).toEqual({ branch: false, isNew: false, undo: false })
  })

  it('shows the time of the text, and not the one of a later move', async () => {
    const machine = memoryMachine('mac-mini')
    const statedAt = timestampFromDate(new Date(Date.now() - 12 * 24 * 3600 * 1000 - 1000))
    machine.give('a', { title: 'A', text: 'x', statedAt }, { changedAt: timestampFromDate(new Date()) })
    await renderMemoryView(parts)
    expect(within(card('A')).getByText(/^\s*12d$/)).toBeVisible()
  })

  it('mentions a memory entry in chat using a canonical leapmux:memory link', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('mem_42', { title: 'Port number', text: 'Use 5433.' })
    const insert = vi.fn()
    const destination = { title: 'Agent 1', insert, formatSourcePath: (path: string) => path }
    await renderMemoryView({
      ...parts,
      MemoryDialog: (dialogProps: Parameters<typeof MemoryDialog>[0]) => (
        <ContextSelectionComposer.Provider value={() => destination}>
          <MemoryDialog {...dialogProps} />
        </ContextSelectionComposer.Provider>
      ),
    })

    fireEvent.click(within(card('Port number')).getByTestId('memory-entry-more'))
    await idle()
    fireEvent.click(screen.getByTestId('memory-entry-mention-button'))
    expect(insert).toHaveBeenCalledWith('[Port number](leapmux:memory/mem_42)', 'inline')
  })

  it('lets the user only copy an entry that did not reach the Hub', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('waits', { title: 'Waits', text: 'The text.' }, { waiting: true })
    await renderMemoryView(parts)
    expect(within(card('Waits')).queryByRole('button', { name: /^Edit/ })).toBeNull()
    expect(within(card('Waits')).queryByRole('checkbox')).toBeNull()
    fireEvent.click(within(card('Waits')).getByTestId('memory-entry-more'))
    await idle()
    expect(screen.getAllByRole('menuitem').filter(item => card('Waits').contains(item)).map(item => item.textContent)).toEqual(['Copy'])
    fireEvent.click(screen.getByRole('menuitem', { name: 'Copy' }))
    await idle()
    expect(copyTextToClipboard).toHaveBeenCalledWith('Waits\n\nThe text.')
  })

  it.each([
    [{ branch: 'feat/docs', defaultBranch: 'main' }, 'In AGENTS.md on feat/docs, not on main yet'],
    [{ branch: 'feat/docs', defaultBranch: '' }, 'In AGENTS.md on feat/docs'],
    [{ branch: 'main', defaultBranch: 'main' }, 'In AGENTS.md on main'],
    [{ branch: 'feat/docs', defaultBranch: 'main', fileChanged: true }, 'AGENTS.md changed on main without this passage'],
    [{ branch: 'feat/docs', defaultBranch: '', fileChanged: true }, 'AGENTS.md changed on the default branch without this passage'],
  ])('says where the file has it: %o', async (passage, text) => {
    memoryMachine('mac-mini').give('a', { title: 'A', text: 'x', level: levels.repository(REPO), passage: { path: 'docs/AGENTS.md', ...passage } })
    await renderMemoryView(parts, { level: `repository:${REPO}` })
    expect(within(card('A')).getByText(text)).toBeVisible()
  })

  it('collapses a long text', async () => {
    memoryMachine('mac-mini').give('a', { title: 'A', text: 'line\n'.repeat(20) })
    await renderMemoryView(parts)
    const toggle = within(card('A')).getByRole('button', { name: 'Show More' })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    fireEvent.click(toggle)
    expect(within(card('A')).getByRole('button', { name: 'Show Less' })).toHaveAttribute('aria-expanded', 'true')
  })

  it('undoes the change of an agent', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'first' })
    machine.give('a', { title: 'A', text: 'second' }, byAgent())
    await renderMemoryView(parts)
    await press('Undo', card('A'))
    expect(card('A')).toHaveTextContent('first')
    expect(machine.requestsOf('changeMemoryEntries')[0].changes).toMatchObject([{ entryId: 'a', expectedChangeId: 'a-2', change: { case: 'undo' } }])
  })
})

describe('add and edit', () => {
  it('adds an entry with $mod+Enter, and gives it the focus', async () => {
    const machine = memoryMachine('mac-mini')
    await renderMemoryView(parts, { level: `repository:${REPO}` })
    await press('Add Entry')
    const form = screen.getByTestId('memory-new-entry')
    expect(within(form).getByLabelText('Title')).toHaveFocus()
    expect(within(form).getByRole('button', { name: 'Save' })).toBeDisabled()
    await type(within(form).getByLabelText('Title'), '  Port ')
    fireEvent.keyDown(within(form).getByLabelText('Title'), { key: 'Enter' })
    expect(within(form).getByLabelText('Text')).toHaveFocus()
    await type(within(form).getByLabelText('Text'), 'It is 5433.')
    expect(within(form).getByText('11 of 4,096 bytes')).toBeVisible()
    // Enter alone is a line of the text.
    fireEvent.keyDown(within(form).getByLabelText('Text'), { key: 'Enter' })
    await idle()
    expect(within(form).getByLabelText('Text').querySelectorAll('p')).toHaveLength(2)
    expect(machine.requestsOf('changeMemoryEntries')).toHaveLength(0)
    fireEvent.keyDown(within(form).getByLabelText('Text'), { key: 'Enter', metaKey: true })
    await idle()
    expect(screen.queryByTestId('memory-new-entry')).toBeNull()
    expect(machine.requestsOf('changeMemoryEntries')[0].changes[0].change).toMatchObject({ case: 'add', value: { title: 'Port', text: 'It is 5433.', level: levels.repository(REPO) } })
    expect(card('Port')).toHaveFocus()
  })

  it('counts bytes, and does not save a text or a title that is too long', async () => {
    memoryMachine('mac-mini')
    await renderMemoryView(parts)
    await press('Add Entry')
    const form = screen.getByTestId('memory-new-entry')
    await type(within(form).getByLabelText('Title'), 'A')
    await type(within(form).getByLabelText('Text'), '한'.repeat(1366))
    expect(within(form).getByText('4,098 of 4,096 bytes')).toBeVisible()
    expect(within(form).getByRole('button', { name: 'Save' })).toBeDisabled()
    await type(within(form).getByLabelText('Text'), 'x')
    expect(within(form).getByRole('button', { name: 'Save' })).toBeEnabled()
    await type(within(form).getByLabelText('Title'), 'a'.repeat(201))
    expect(within(form).getByText('The title is longer than 200 bytes.')).toBeVisible()
    expect(within(form).getByRole('button', { name: 'Save' })).toBeDisabled()
  })

  it('cancels the edit with Escape, and not the dialog', async () => {
    memoryMachine('mac-mini').give('a', { title: 'A', text: 'first' })
    const { onClose } = await renderMemoryView(parts)
    await press('Edit “A”')
    const text = screen.getByLabelText('Text')
    expect(text).toHaveTextContent('first')
    // A text that the user typed back is no change.
    await type(text, 'second')
    await type(text, 'first')
    // ProseMirror cancels a key by its code, and a browser always sends one.
    expect(fireEvent.keyDown(text, { key: 'Escape', keyCode: 27 })).toBe(false)
    await idle()
    expect(screen.queryByLabelText('Text')).toBeNull()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('says how many running agents have read the old text', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'first' }, { runningReaders: 2 })
    await renderMemoryView(parts)
    await press('Edit “A”')
    await type(screen.getByLabelText('Text'), 'second')
    await press('Save')
    expect(card('A')).toHaveTextContent('second')
    expect(lastToast()[0]).toBe('Saved. 2 running agents have read the old text. They get the change with their next input.')
    expect(machine.requestsOf('changeMemoryEntries')[0].changes).toMatchObject([{ expectedChangeId: 'a-1', change: { value: { title: 'A', text: { case: 'fullText', value: 'second' } } } }])
  })

  it('shows what the machine refuses, and keeps the text', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'first' })
    machine.before = (method) => {
      if (method === 'changeMemoryEntries')
        throw refused(Code.InvalidArgument, 'This text contains a GitHub token. LeapMux does not save secrets in the memory. Remove it, and save again.')
    }
    await renderMemoryView(parts)
    await press('Edit “A”')
    await type(screen.getByLabelText('Text'), 'a token')
    await press('Save')
    expect(screen.getByText(/^This text contains a GitHub token\./)).toBeVisible()
    expect(screen.getByLabelText('Text')).toHaveTextContent('a token')
    machine.before = undefined
    await type(screen.getByLabelText('Text'), 'no token')
    expect(screen.queryByText(/^This text contains a GitHub token\./)).toBeNull()
    await press('Save')
    expect(card('A')).toHaveTextContent('no token')
  })

  it('sends the same change again after a missing answer', async () => {
    const machine = memoryMachine('mac-mini')
    await renderMemoryView(parts)
    await press('Add Entry')
    await type(screen.getByLabelText('Title'), 'Port')
    await type(screen.getByLabelText('Text'), 'It is 5433.')
    // The machine saves the entry, and its answer is lost.
    machine.after = (method) => {
      if (method === 'changeMemoryEntries')
        throw NO_ANSWER()
    }
    await press('Save')
    expect(screen.getByText('mac-mini did not answer, so LeapMux does not know whether the entry is saved. Your text is still here.')).toBeVisible()
    expect(screen.getByLabelText('Text')).toHaveTextContent('It is 5433.')
    expect(screen.getByLabelText('Text')).toHaveAttribute('contenteditable', 'false')
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
    machine.after = undefined
    await press('Retry')
    const [first, second] = machine.requestsOf('changeMemoryEntries')
    expect(second.changeId).toBe(first.changeId)
    expect(second.changes).toEqual(first.changes)
    expect(cards()).toEqual(['Port'])
    expect(machine.versions.size).toBe(1)
  })

  it('keeps the name of the machine that did not answer when another one takes over', async () => {
    const machine = memoryMachine('mac-mini')
    machine.position = 9n
    const laptop = memoryMachine('laptop')
    const { offline } = await renderMemoryView(parts)
    await press('Add Entry')
    await type(screen.getByLabelText('Title'), 'Port')
    await type(screen.getByLabelText('Text'), 'It is 5433.')
    machine.before = (method) => {
      if (method === 'changeMemoryEntries')
        throw NO_ANSWER()
    }
    await press('Save')
    await offline('mac-mini')
    expect(screen.getByText('mac-mini did not answer, so LeapMux does not know whether the entry is saved. Your text is still here.')).toBeVisible()
    // The next machine can also give no answer, and then the text says so.
    laptop.before = machine.before
    await press('Retry')
    expect(screen.getByText(/^laptop did not answer/)).toBeVisible()
    laptop.before = undefined
    await press('Retry')
    expect(cards()).toEqual(['Port'])
  })

  it('asks before it drops a text that is not saved', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'first' })
    machine.give('b', { title: 'B', level: levels.repository(REPO) })
    await renderMemoryView(parts)
    await press('Edit “A”')
    await type(screen.getByLabelText('Text'), 'typed')
    await openLevel('acme/payments-api')
    expect(screen.getByRole('dialog', { name: 'Discard Your Text' })).toBeVisible()
    await press('Keep Editing')
    expect(screen.getByLabelText('Text')).toHaveTextContent('typed')
    await openLevel('acme/payments-api')
    await press('Discard')
    expect(cards()).toEqual(['B'])
  })

  it('asks before Cancel and Escape drop a changed text', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'first' })
    machine.giveInstructions(levels.user(), 'Answer in English.')
    const { onClose } = await renderMemoryView(parts)
    const question = () => screen.queryByRole('dialog', { name: 'Discard Your Text' })
    for (const [open, text] of [['Edit “A”', 'first'], ['Add Entry', undefined], ['Edit Instructions', 'Answer in English.']] as const) {
      for (const leave of [
        () => press('Cancel'),
        async () => {
          expect(fireEvent.keyDown(screen.getByLabelText('Text'), { key: 'Escape', keyCode: 27 })).toBe(false)
          await idle()
        },
      ]) {
        await press(open)
        await type(screen.getByLabelText('Text'), 'typed')
        await leave()
        expect(question(), open).toBeVisible()
        expect(within(question()!).getByText('You did not save your text yet.')).toBeVisible()
        await press('Keep Editing')
        expect(screen.getByLabelText('Text')).toHaveTextContent('typed')
        await leave()
        await press('Discard')
        expect(question()).toBeNull()
        expect(screen.queryByLabelText('Text'), open).toBeNull()

        // Without a change, nothing asks.
        await press(open)
        if (text)
          expect(screen.getByLabelText('Text')).toHaveTextContent(text)
        await leave()
        expect(question()).toBeNull()
        expect(screen.queryByLabelText('Text'), open).toBeNull()
      }
    }
    expect(onClose).not.toHaveBeenCalled()
    expect(machine.requestsOf('changeMemoryEntries')).toEqual([])
    expect(machine.requestsOf('setMemoryInstructions')).toEqual([])
  })

  it('does not close with a text that is not saved', async () => {
    memoryMachine('mac-mini')
    const { onClose } = await renderMemoryView(parts)
    await press('Add Entry')
    await type(screen.getByLabelText('Text'), 'typed')
    fireEvent.click(screen.getAllByRole('button', { name: 'Close' })[0]!)
    await waitFor(() => expect(screen.getByRole('dialog', { name: 'Discard Your Text' })).toBeVisible())
    expect(onClose).not.toHaveBeenCalled()
    await press('Discard')
    expect(onClose).toHaveBeenCalledOnce()
  })
})

describe('a save whose answer comes late', () => {
  /** Hold each change of an entry and of the instructions until the test ends it. */
  function hold(machine: ReturnType<typeof memoryMachine>) {
    const answer = deferred<void>()
    machine.before = method => method === 'changeMemoryEntries' || method === 'setMemoryInstructions'
      ? answer.promise
      : undefined
    return async (end: { refusal?: Error } = {}) => {
      machine.before = undefined
      if (end.refusal)
        answer.reject(end.refusal)
      else
        answer.resolve()
      await idle()
    }
  }
  const SECRET = () => refused(Code.InvalidArgument, 'This text contains a GitHub token.')
  const question = () => screen.queryByRole('dialog', { name: 'Discard Your Text' })

  it('opens the next form only after it, and closes no other form', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('b', { title: 'B', text: 'x' })
    machine.give('a', { title: 'A', text: 'first' })
    await renderMemoryView(parts)
    await press('Edit “A”')
    await type(screen.getByLabelText('Text'), 'second')
    const end = hold(machine)
    await press('Save')
    await press('Edit “B”')
    // The text is on its way, so there is nothing to discard.
    expect(question()).toBeNull()
    expect(screen.getByLabelText('Title')).toHaveValue('A')
    await end()
    expect(question()).toBeNull()
    expect(card('A')).toHaveTextContent('second')
    expect(screen.getByLabelText('Title')).toHaveValue('B')
    await type(screen.getByLabelText('Text'), 'A long text.')
    expect(screen.getByLabelText('Text')).toHaveTextContent('A long text.')
  })

  it('shows the level that the user selected meanwhile, for the instructions also', async () => {
    const machine = memoryMachine('mac-mini')
    machine.giveInstructions(levels.user(), 'First.')
    machine.give('b', { title: 'B', level: levels.repository(REPO) })
    await renderMemoryView(parts)
    await press('Edit Instructions')
    await type(screen.getByLabelText('Text'), 'Second.')
    const end = hold(machine)
    await press('Save')
    await openLevel('acme/payments-api')
    expect(question()).toBeNull()
    expect(screen.getByRole('heading', { name: 'You' })).toBeVisible()
    await end()
    expect(screen.getByRole('heading', { name: 'acme/payments-api' })).toBeVisible()
    expect(cards()).toEqual(['B'])
    expect(machine.instructions[0]?.instructions?.text).toBe('Second.')
  })

  it('closes the dialog after it', async () => {
    const machine = memoryMachine('mac-mini')
    const { onClose } = await renderMemoryView(parts)
    await press('Add Entry')
    await type(screen.getByLabelText('Title'), 'Port')
    await type(screen.getByLabelText('Text'), 'It is 5433.')
    const end = hold(machine)
    await press('Save')
    fireEvent.click(screen.getAllByRole('button', { name: 'Close' })[0]!)
    await waitFor(() => expect(screen.getByTestId('memory-dialog')).toHaveAttribute('data-closing'))
    await waitFor(() => expect(screen.getByTestId('memory-dialog')).not.toHaveAttribute('data-closing'))
    expect(onClose).not.toHaveBeenCalled()
    await end()
    expect(onClose).toHaveBeenCalledOnce()
    expect(machine.present([...machine.versions.keys()][0]!)?.entry?.title).toBe('Port')
  })

  it('keeps the form after a refusal, and asks then about the text', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('b', { title: 'B', text: 'x' })
    machine.give('a', { title: 'A', text: 'first' })
    await renderMemoryView(parts)
    await press('Edit “A”')
    await type(screen.getByLabelText('Text'), 'a token')
    const end = hold(machine)
    await press('Save')
    await press('Edit “B”')
    await end({ refusal: SECRET() })
    expect(question()).toBeVisible()
    await press('Keep Editing')
    expect(screen.getByLabelText('Title')).toHaveValue('A')
    expect(screen.getByLabelText('Text')).toHaveTextContent('a token')
    expect(screen.getByText('This text contains a GitHub token.')).toBeVisible()
    // Nothing waits any more, so the next save opens no other form.
    await type(screen.getByLabelText('Text'), 'no token')
    await press('Save')
    expect(screen.queryByLabelText('Text')).toBeNull()
  })

  it('does not cancel with Escape, as Cancel does not', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'first' })
    await renderMemoryView(parts)
    await press('Edit “A”')
    await type(screen.getByLabelText('Text'), 'a token')
    const end = hold(machine)
    fireEvent.keyDown(screen.getByLabelText('Title'), { key: 'Enter', metaKey: true })
    await idle()
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
    expect(fireEvent.keyDown(screen.getByLabelText('Title'), { key: 'Escape' }), 'the dialog gets no key').toBe(false)
    await end({ refusal: SECRET() })
    expect(screen.getByText('This text contains a GitHub token.')).toBeVisible()
    expect(screen.getByLabelText('Text')).toHaveTextContent('a token')
    fireEvent.keyDown(screen.getByLabelText('Title'), { key: 'Escape' })
    await idle()
    await press('Discard')
    expect(screen.queryByLabelText('Text')).toBeNull()
  })

  it('does not close two versions with Escape', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'first' })
    await renderMemoryView(parts)
    await press('Edit “A”')
    await type(screen.getByLabelText('Text'), 'mine')
    machine.give('a', { title: 'A', text: 'theirs' })
    await press('Save')
    const end = hold(machine)
    await press('Save Mine')
    expect(fireEvent.keyDown(screen.getByLabelText('Yours'), { key: 'Escape' })).toBe(false)
    await end({ refusal: SECRET() })
    expect(screen.getByLabelText('Yours')).toHaveValue('mine')
    expect(screen.getByText('This text contains a GitHub token.')).toBeVisible()
  })

  describe('after the view closed', () => {
    async function closedDuringSave(open: string) {
      const machine = memoryMachine('mac-mini')
      machine.giveInstructions(levels.user(), 'First.')
      machine.give('a', { title: 'A', text: 'first' })
      const { unmount, onClose } = await renderMemoryView(parts)
      await press(open)
      await type(screen.getByLabelText('Text'), 'mine')
      const end = hold(machine)
      await press('Save')
      unmount()
      return { machine, end, onClose }
    }

    it('says a refusal in a toast', async () => {
      const { end } = await closedDuringSave('Edit “A”')
      await end({ refusal: SECRET() })
      expect(showWarnToastWithLoggedCause.mock.calls.map(([text]) => text)).toEqual(['LeapMux did not save the entry. This text contains a GitHub token.'])
    })

    it('says a conflict in a toast', async () => {
      const { machine, end } = await closedDuringSave('Edit “A”')
      machine.give('a', { title: 'A', text: 'theirs' })
      await end()
      expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('LeapMux did not save the entry, because somebody changed it meanwhile.')
    })

    it('says a conflict of the instructions in a toast', async () => {
      const { end } = await closedDuringSave('Edit Instructions')
      await end({ refusal: refused(Code.Aborted, 'Somebody changed this meanwhile. Look at it again.') })
      expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('LeapMux did not save the text, because somebody changed it meanwhile.')
    })

    it('says that nobody knows the result, and sends the same change again', async () => {
      const { machine, end } = await closedDuringSave('Edit “A”')
      await end({ refusal: NO_ANSWER() })
      expect(lastWarning()).toMatchObject({ title: 'mac-mini did not answer, so LeapMux does not know whether the entry is saved.', destination: { label: 'Retry' } })
      expect(showInfoToast).not.toHaveBeenCalled()
      lastWarning().destination!.run()
      await idle()
      const [first, second] = machine.requestsOf('changeMemoryEntries')
      expect(second).toEqual(first)
      expect(machine.present('a')?.entry?.text).toBe('mine')
      expect(showInfoToast.mock.calls.map(([text]) => text)).toEqual(['LeapMux saved the entry.'])
    })

    it('says a success once', async () => {
      const { machine, end, onClose } = await closedDuringSave('Edit “A”')
      machine.present('a')!.runningReaders = 2
      await end()
      expect(showInfoToast.mock.calls.map(([text]) => text)).toEqual(['LeapMux saved the entry.'])
      expect(onClose).not.toHaveBeenCalled()
    })
  })
})

describe('the text field', () => {
  // The editor reads several of these forms as one, and would write another one.
  const TEXT = '\n규칙\n====\n- a\n    - b\n\n* [a.md](a.md)\n\n\nlast_line of arr[0]\n'
  const texts = (machine: ReturnType<typeof memoryMachine>) => machine.requestsOf('changeMemoryEntries')
    .map(request => (request as { changes: { change: { value: { text: { value: string } } } }[] }).changes[0]!.change.value.text.value)

  it('writes nothing without an edit, and closes', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: TEXT })
    await renderMemoryView(parts)
    await press('Edit “A”')
    await press('Save')
    expect(screen.queryByLabelText('Text')).toBeNull()
    expect(machine.requestsOf('changeMemoryEntries')).toHaveLength(0)
    // The same after an edit that the user took back.
    await press('Edit “A”')
    await type(screen.getByLabelText('Title'), 'B')
    await type(screen.getByLabelText('Title'), 'A')
    fireEvent.keyDown(screen.getByLabelText('Text'), { key: 'Enter', ctrlKey: true })
    await idle()
    expect(screen.queryByLabelText('Text')).toBeNull()
    expect(machine.requestsOf('changeMemoryEntries')).toHaveLength(0)
  })

  it('keeps the text of the entry when only the title changes', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: TEXT })
    await renderMemoryView(parts)
    await press('Edit “A”')
    await type(screen.getByLabelText('Title'), 'B')
    await press('Save')
    expect(texts(machine)).toEqual([TEXT])
  })

  it('changes only the edited part, at once, and counts the bytes that it saves', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: TEXT })
    await renderMemoryView(parts)
    await press('Edit “A”')
    const field = screen.getByLabelText('Text')
    const count = (text: string) => `${new TextEncoder().encode(text).length} of 4,096 bytes`
    expect(field).toHaveAccessibleDescription(count(TEXT))
    // The caret is at the end of the text.
    fireEvent.paste(field, { clipboardData: { getData: (kind: string) => kind === 'text/plain' ? ', b_c' : '', files: [], items: [], types: ['text/plain'] } })
    const edited = TEXT.replace('arr[0]', 'arr[0], b_c')
    expect(field).toHaveAccessibleDescription(count(edited))
    fireEvent.keyDown(field, { key: 'Enter', metaKey: true })
    await idle()
    expect(texts(machine)).toEqual([edited])
  })

  it('has a name, a description, and a mark for a text that is too long', async () => {
    memoryMachine('mac-mini')
    await renderMemoryView(parts)
    await press('Add Entry')
    const field = screen.getByRole('textbox', { name: 'Text' })
    expect(field).toHaveAttribute('aria-multiline', 'true')
    expect(field).toHaveAccessibleDescription('0 of 4,096 bytes')
    expect(field).not.toHaveAttribute('aria-invalid')
    await type(field, 'a'.repeat(4097))
    expect(field).toHaveAccessibleDescription('4,097 of 4,096 bytes')
    expect(field).toHaveAttribute('aria-invalid', 'true')
    await type(field, 'a')
    expect(field).not.toHaveAttribute('aria-invalid')
  })

  it('starts a new line with Enter, also when Enter sends in the chat, and leaves Shift+Tab to the browser', async () => {
    localStorageSet(KEY_BROWSER_PREFS, { enterKeyMode: 'enter-sends' })
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'first' })
    await renderMemoryView(parts)
    await press('Edit “A”')
    const field = screen.getByLabelText('Text')
    expect(fireEvent.keyDown(field, { key: 'Tab', shiftKey: true })).toBe(true)
    fireEvent.keyDown(field, { key: 'Enter' })
    await idle()
    expect(field.querySelectorAll('p')).toHaveLength(2)
    expect(machine.requestsOf('changeMemoryEntries')).toHaveLength(0)
  })

  it('closes a menu of the editor with Escape before the form', async () => {
    memoryMachine('mac-mini').give('a', { title: 'A', text: 'see [docs](http://x.test)' })
    await renderMemoryView(parts)
    await press('Edit “A”')
    fireEvent.click(within(screen.getByLabelText('Text')).getByText('docs'))
    await waitFor(() => expect(screen.getByTestId('link-popover').matches(':popover-open')).toBe(true))
    // Without the cancel, the browser gives the key to the dialog also, because the menu is closed then.
    expect(fireEvent.keyDown(screen.getByTestId('link-url-input'), { key: 'Escape' })).toBe(false)
    await idle()
    expect(screen.getByLabelText('Text')).toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('link-popover').matches(':popover-open')).toBe(false))
    fireEvent.keyDown(screen.getByLabelText('Text'), { key: 'Escape', keyCode: 27 })
    await idle()
    expect(screen.queryByLabelText('Text')).toBeNull()
  })

  it('is no text that waits after Cancel and after Save', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'first' })
    machine.give('b', { title: 'B', level: levels.repository(REPO) })
    await renderMemoryView(parts)
    for (const end of ['Cancel', 'Save']) {
      await openLevel('You')
      await press('Edit “A”')
      await type(screen.getByLabelText('Text'), `second ${end}`)
      await press(end)
      if (end === 'Cancel')
        await press('Discard')
      await openLevel('acme/payments-api')
      expect(screen.queryByRole('dialog', { name: 'Discard Your Text' })).toBeNull()
      expect(cards()).toEqual(['B'])
    }
    expect(texts(machine)).toEqual(['second Save'])
  })

  it('starts an editor only for the open entry', async () => {
    const machine = memoryMachine('mac-mini')
    for (let i = 0; i < 500; i++)
      machine.give(`e${i}`, { title: `Entry ${i}`, text: 'text' })
    await renderMemoryView(parts)
    expect(cards()).toHaveLength(500)
    expect(document.querySelectorAll('.ProseMirror')).toHaveLength(0)
    await press('Edit “Entry 7”')
    expect(document.querySelectorAll('.ProseMirror')).toHaveLength(1)
  }, 30_000)

  it('shows an entry as plain text, and the instructions of the user as Markdown', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'see [docs](http://x.test)' })
    machine.giveInstructions(levels.user(), 'Read the [guide](http://x.test).')
    await renderMemoryView(parts)
    expect(card('A')).toHaveTextContent('see [docs](http://x.test)')
    expect(within(card('A')).queryByRole('link')).toBeNull()
    const link = await within(screen.getByTestId('memory-instructions')).findByRole('link', { name: 'guide' })
    expect(link).toHaveAttribute('href', 'http://x.test')
  })
})

describe('a conflict', () => {
  async function conflict(change: (machine: ReturnType<typeof memoryMachine>) => void) {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'first' })
    const view = await renderMemoryView(parts)
    await press('Edit “A”')
    await type(screen.getByLabelText('Text'), 'mine')
    change(machine)
    await press('Save')
    return { machine, ...view }
  }

  it('shows both texts, and keeps the one of the agent', async () => {
    const { machine } = await conflict(machine => machine.give('a', { title: 'A', text: 'theirs' }, byAgent()))
    expect(screen.getByText('Codex in Token store changed this entry while you edited it.')).toBeVisible()
    expect(screen.getByRole('group', { name: 'Now' })).toHaveTextContent('theirs')
    expect(screen.getByLabelText('Yours')).toHaveValue('mine')
    await press('Keep Theirs')
    expect(card('A')).toHaveTextContent('theirs')
    expect(machine.versions.get('a')).toHaveLength(2)
  })

  it('asks before Escape drops the text beside another version', async () => {
    const { machine } = await conflict(machine => machine.give('a', { title: 'A', text: 'theirs' }, byAgent()))
    const escape = async () => {
      expect(fireEvent.keyDown(screen.getByLabelText('Yours'), { key: 'Escape' })).toBe(false)
      await idle()
    }
    await escape()
    expect(screen.getByRole('dialog', { name: 'Discard Your Text' })).toBeVisible()
    await press('Keep Editing')
    expect(screen.getByLabelText('Yours')).toHaveValue('mine')
    await escape()
    await press('Discard')
    expect(card('A')).toHaveTextContent('theirs')
    expect(machine.versions.get('a')).toHaveLength(2)
  })

  it('saves the text of the user over the present one', async () => {
    const { machine } = await conflict(machine => machine.give('a', { title: 'A', text: 'theirs' }, byAgent()))
    await type(screen.getByLabelText('Yours'), 'both')
    await press('Save Mine')
    expect(card('A')).toHaveTextContent('both')
    expect(machine.requestsOf('changeMemoryEntries')[1].changes).toMatchObject([{ expectedChangeId: 'a-2' }])
  })

  it('shows a second change of another device before it replaces that one', async () => {
    const { machine } = await conflict(machine => machine.give('a', { title: 'A', text: 'theirs' }, byAgent()))
    machine.give('a', { title: 'New title', text: 'once more' })
    await press('Save Mine')
    expect(screen.getByText('Another device changed this entry while you edited it.')).toBeVisible()
    expect(screen.getByRole('group', { name: 'Now' })).toHaveTextContent('once more')
    expect(screen.getByRole('group', { name: 'Now' })).toHaveTextContent('New title')
    expect(screen.getByLabelText('Your title')).toHaveValue('A')
    await press('Save Mine')
    expect(card('A')).toHaveTextContent('mine')
  })

  it('can save again when somebody changed the entry before the second try of a save without an answer', async () => {
    const { machine } = await conflict(machine => machine.give('a', { title: 'A', text: 'theirs' }, byAgent()))
    machine.before = (method) => {
      if (method === 'changeMemoryEntries')
        throw NO_ANSWER()
    }
    await press('Save Mine')
    machine.before = undefined
    machine.give('a', { title: 'A', text: 'once more' })
    await press('Retry')
    expect(screen.getByRole('group', { name: 'Now' })).toHaveTextContent('once more')
    await press('Save Mine')
    expect(card('A')).toHaveTextContent('mine')
  })

  it('brings back an entry that an agent deleted meanwhile', async () => {
    const { machine } = await conflict(machine => machine.give('a', { title: 'A', text: 'first' }, { ...byAgent(), deleted: true }))
    expect(screen.getByText('Codex in Token store deleted this entry while you edited it.')).toBeVisible()
    expect(screen.getByRole('group', { name: 'Now' })).toHaveTextContent('Deleted')
    await press('Save Mine')
    expect(machine.requestsOf('changeMemoryEntries')[1].changes).toMatchObject([{ change: { case: 'restoreChangeId', value: '' } }, { expectedChangeId: 'a-2', change: { case: 'edit' } }])
    expect(card('A')).toHaveTextContent('mine')
  })

  it('keeps the open form in its place and its focus when other entries and this one change', async () => {
    const machine = memoryMachine('mac-mini')
    for (const [id, title] of [['c', 'C'], ['b', 'B'], ['a', 'A']] as const)
      machine.give(id, { title, text: 'first' })
    const { push } = await renderMemoryView(parts)
    expect(cards()).toEqual(['A', 'B', 'C'])
    await press('Edit “B”')
    const field = screen.getByLabelText('Text')
    await type(field, 'mine')
    expect(field).toHaveFocus()
    // The newest change comes first in the list.
    machine.give('b', { title: 'B', text: 'theirs' }, byAgent())
    await push()
    expect(cards()).toEqual(['A', 'B', 'C'])
    machine.give('c', { title: 'C', text: 'second' })
    machine.give('d', { title: 'D' })
    await push()
    expect(cards()).toEqual(['D', 'A', 'B', 'C'])
    expect(screen.getByLabelText('Text')).toBe(field)
    expect(field).toHaveFocus()
    await press('Cancel')
    await press('Discard')
    expect(cards()).toEqual(['D', 'C', 'B', 'A'])
  })

  it('keeps the open form when another device moves the entry away', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'first' })
    machine.give('b', { title: 'B', text: 'x' })
    const { push } = await renderMemoryView(parts)
    await press('Edit “A”')
    await type(screen.getByLabelText('Text'), 'mine')
    machine.give('a', { title: 'A', text: 'first', level: levels.repository(REPO) })
    await push()
    expect(screen.getByLabelText('Text')).toHaveTextContent('mine')
    await press('Cancel')
    await press('Discard')
    expect(cards()).toEqual(['B'])
  })
})

describe('delete, move, and undo', () => {
  it('deletes an entry, gives the next one the focus, and undoes it from the toast', async () => {
    const machine = memoryMachine('mac-mini')
    for (const id of ['c', 'b', 'a'])
      machine.give(id, { title: id.toUpperCase(), text: 'x' }, { runningReaders: 1 })
    await renderMemoryView(parts)
    expect(cards()).toEqual(['A', 'B', 'C'])
    await pick('B', 'Delete')
    expect(cards()).toEqual(['A', 'C'])
    expect(card('C')).toHaveFocus()
    const [text, action] = lastToast()
    expect(text).toBe('Deleted. LeapMux keeps it for 30 days. 1 running agent has read the old text. It gets the change with its next input.')
    expect(action?.label).toBe('Undo')
    action!.run()
    await idle()
    expect(cards().toSorted()).toEqual(['A', 'B', 'C'])
    await pick('C', 'Delete')
    expect(document.activeElement).toHaveAttribute('data-memory-entry', 'a')
  })

  it.each([
    ['at the first try', false],
    ['at the second try, after a missing answer', true],
  ])('undoes only the entries that a move changed, %s', async (_, loses) => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'retry' })
    machine.give('b', { title: 'B', text: 'retry', level: levels.repository(REPO) })
    await renderMemoryView(parts)
    await search('retry')
    fireEvent.keyDown(screen.getByLabelText('Search the memory'), { key: 'Enter' })
    await idle()
    fireEvent.click(screen.getByLabelText('Select “A”'))
    fireEvent.click(screen.getByLabelText('Select “B”'))
    await idle()
    if (loses) {
      machine.after = (method) => {
        if (method === 'changeMemoryEntries')
          throw NO_ANSWER()
      }
    }
    await press('Move To', screen.getByRole('region', { name: 'Selection Actions' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'You' }))
    await idle()
    if (loses) {
      machine.after = undefined
      await press('Retry')
    }
    expect(lastToast()[0]).toBe('Moved 1 entry to You.')
    lastToast()[1]!.run()
    await idle()
    expect(machine.requestsOf('changeMemoryEntries').at(-1)!.changes).toMatchObject([{ entryId: 'b', change: { case: 'undo' } }])
    expect(machine.present('a')?.deleted, 'A stood on this level before').toBe(false)
    expect(machine.present('b')?.entry?.level).toEqual(levels.repository(REPO))
  })

  it('does not undo what somebody else did meanwhile', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'first' })
    await renderMemoryView(parts)
    await pick('A', 'Move To')
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Token store' }))
    await idle()
    machine.give('a', { title: 'A', text: 'second', level: levels.workspace('w1') }, byAgent())
    lastToast()[1]!.run()
    await idle()
    expect(showWarnToast).toHaveBeenCalledWith('Somebody changed this meanwhile. Look at it again.')
    expect(machine.present('a')?.entry?.text).toBe('second')
  })

  it('does not delete an entry that somebody changed meanwhile', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'first' })
    await renderMemoryView(parts)
    machine.give('a', { title: 'A', text: 'second' }, byAgent())
    await pick('A', 'Delete')
    expect(showWarnToast).toHaveBeenCalledWith('Somebody changed this meanwhile. Look at it again.')
    expect(card('A')).toHaveTextContent('second')
  })

  it('offers a retry when nobody knows whether an entry is deleted', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'first' })
    machine.before = (method) => {
      if (method === 'changeMemoryEntries')
        throw NO_ANSWER()
    }
    await renderMemoryView(parts)
    await pick('A', 'Delete')
    expect(screen.getByText('mac-mini did not answer, so LeapMux does not know whether the change is saved.')).toBeVisible()
    machine.before = undefined
    await press('Retry')
    const [first, second] = machine.requestsOf('changeMemoryEntries')
    expect(second.changeId).toBe(first.changeId)
    expect(cards()).toEqual([])
    expect(screen.queryByText(/did not answer/)).toBeNull()
  })

  it('says which machine did not answer when it went away before the error arrived', async () => {
    const machine = memoryMachine('mac-mini')
    machine.position = 9n
    machine.give('a', { title: 'A' })
    memoryMachine('laptop').give('a', { title: 'A' })
    const { offline } = await renderMemoryView(parts)
    const lost = deferred<void>()
    machine.before = method => method === 'changeMemoryEntries'
      ? lost.promise
      : undefined
    await pick('A', 'Delete')
    await offline('mac-mini')
    lost.reject(NO_ANSWER())
    await idle()
    expect(screen.getByText('mac-mini did not answer, so LeapMux does not know whether the change is saved.')).toBeVisible()
  })

  it('undoes from the toast after the view closed, and says when nobody knows the result', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A' })
    const { unmount } = await renderMemoryView(parts)
    await pick('A', 'Delete')
    unmount()
    machine.before = (method) => {
      if (method === 'changeMemoryEntries')
        throw NO_ANSWER()
    }
    lastToast()[1]!.run()
    await idle()
    expect(showWarningNotificationToast).toHaveBeenCalledOnce()
    expect(lastWarning()).toMatchObject({ title: 'mac-mini did not answer, so LeapMux does not know whether the change is saved.', destination: { label: 'Retry' } })
    machine.before = undefined
    lastWarning().destination!.run()
    await idle()
    const [, first, second] = machine.requestsOf('changeMemoryEntries')
    expect(second).toEqual(first)
    expect(machine.present('a')?.deleted).toBe(false)
    expect(showWarningNotificationToast).toHaveBeenCalledOnce()
    expect(showWarnToast).not.toHaveBeenCalled()
  })

  it('says that nobody knows the result of a change also when the view closed meanwhile', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A' })
    const { unmount } = await renderMemoryView(parts)
    const lost = deferred<void>()
    machine.before = method => method === 'changeMemoryEntries'
      ? lost.promise
      : undefined
    await pick('A', 'Delete')
    unmount()
    lost.reject(NO_ANSWER())
    await idle()
    expect(lastWarning()).toMatchObject({ title: 'mac-mini did not answer, so LeapMux does not know whether the change is saved.', destination: { label: 'Retry' } })
    machine.before = undefined
    lastWarning().destination!.run()
    await idle()
    expect(machine.present('a')?.deleted).toBe(true)
    expect(lastToast()[0]).toBe('Deleted. LeapMux keeps it for 30 days.')
  })

  it('undoes after the change that runs at the time of the click', async () => {
    const machine = memoryMachine('mac-mini')
    for (const id of ['c', 'b', 'a'])
      machine.give(id, { title: id.toUpperCase() })
    await renderMemoryView(parts)
    await pick('A', 'Delete')
    const undoA = lastToast()[1]!.run
    await pick('B', 'Delete')
    const undoB = lastToast()[1]!.run
    const answer = deferred<void>()
    machine.after = method => method === 'changeMemoryEntries'
      ? answer.promise
      : undefined
    await pick('C', 'Delete')
    undoA()
    undoB()
    await idle()
    expect(machine.requestsOf('changeMemoryEntries')).toHaveLength(3)
    machine.after = undefined
    answer.resolve()
    await idle()
    expect(machine.requestsOf('changeMemoryEntries').slice(3).map(request => request.changes[0].entryId)).toEqual(['a', 'b'])
    expect(cards().toSorted()).toEqual(['A', 'B'])
    // The buttons of the view work again.
    expect(screen.getByRole('button', { name: 'Edit “A”' })).toBeEnabled()
    await pick('A', 'Delete')
    expect(cards()).toEqual(['B'])
  })

  describe('with more entries than one batch holds', () => {
    /** Selects 150 entries. The first 100 are one batch. */
    async function selectMany() {
      const machine = memoryMachine('mac-mini')
      for (let i = 149; i >= 0; i--)
        machine.give(`e${i}`, { title: `E${i}`, text: 'x' })
      machine.give('r', { title: 'R', level: levels.repository(REPO) })
      await renderMemoryView(parts)
      fireEvent.click(screen.getByLabelText('Select “E0”'))
      fireEvent.click(screen.getByLabelText('Select “E149”'), { shiftKey: true })
      await idle()
      expect(screen.getByText('150 selected')).toBeVisible()
      return { machine, bar: screen.getByRole('region', { name: 'Selection Actions' }) }
    }

    it('stops a deletion at the first conflict, and takes back what it deleted', async () => {
      const { machine, bar } = await selectMany()
      machine.give('e120', { title: 'E120', text: 'theirs' }, byAgent())
      await press('Delete', bar)
      expect(cards()).toHaveLength(50)
      expect(showWarnToast).not.toHaveBeenCalled()
      expect(showInfoToast).not.toHaveBeenCalled()
      expect(lastWarning()).toMatchObject({ title: 'Deleted 100 of 150 entries.', body: 'Somebody changed one of the others meanwhile.', destination: { label: 'Undo' } })
      // The rest stays selected for a second try.
      expect(screen.getByText('50 selected')).toBeVisible()
      lastWarning().destination!.run()
      await idle()
      expect(cards()).toHaveLength(150)
      expect(card('E120')).toHaveTextContent('theirs')
    })

    it('says why a machine refused the rest of a move', async () => {
      const { machine, bar } = await selectMany()
      let calls = 0
      machine.before = (method) => {
        if (method === 'changeMemoryEntries' && ++calls === 2)
          throw refused(Code.FailedPrecondition, 'This level holds 500 entries, the most that it can hold.')
      }
      await press('Move To', bar)
      fireEvent.click(screen.getByRole('menuitemradio', { name: 'acme/payments-api' }))
      await idle()
      expect(cards()).toHaveLength(50)
      expect(lastWarning()).toMatchObject({ title: 'Moved 100 of 150 entries to acme/payments-api.', body: 'This level holds 500 entries, the most that it can hold.', destination: { label: 'Undo' } })
    })

    it('says how many entries an undo brought back', async () => {
      const { machine, bar } = await selectMany()
      await press('Delete', bar)
      expect(lastToast()[0]).toBe('Deleted 150 entries. LeapMux keeps them for 30 days.')
      machine.give('e120', { title: 'E120', text: 'theirs' }, byAgent())
      lastToast()[1]!.run()
      await idle()
      expect(cards()).toHaveLength(101)
      expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('LeapMux took back the change of 100 of 150 entries. Somebody changed one of the others meanwhile.')
    })
  })

  it('moves two selected entries', async () => {
    const machine = memoryMachine('mac-mini')
    for (const id of ['c', 'b', 'a'])
      machine.give(id, { title: id.toUpperCase(), text: 'x' })
    machine.give('r', { title: 'R', level: levels.repository(REPO) })
    await renderMemoryView(parts)
    fireEvent.click(screen.getByLabelText('Select “A”'))
    fireEvent.click(screen.getByLabelText('Select “C”'))
    await idle()
    const bar = screen.getByRole('region', { name: 'Selection Actions' })
    expect(within(bar).getByText('2 selected')).toBeVisible()
    expect(within(bar).getAllByRole('button').slice(0, 3).map(button => button.textContent)).toEqual(['Clear Selection', 'Delete', 'Move To'])
    await press('Move To', bar)
    expect(screen.getByText('Move 2 Entries To')).toBeVisible()
    const targets = screen.getAllByRole('menuitemradio').map(option => option.textContent)
    // The present level is no target, and an open workspace is one before it holds something.
    expect(targets).toEqual(['acme/payments-api', 'Checkout retry backoff', 'Token store'])
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'acme/payments-api' }))
    await idle()
    expect(cards()).toEqual(['B'])
    expect(screen.queryByRole('region', { name: 'Selection Actions' })).toBeNull()
    expect(lastToast()[0]).toBe('Moved 2 entries to acme/payments-api.')
    lastToast()[1]!.run()
    await idle()
    expect(cards().toSorted()).toEqual(['A', 'B', 'C'])
  })

  it('deletes and clears a selection, and selects a range with Shift', async () => {
    const machine = memoryMachine('mac-mini')
    for (const id of ['d', 'c', 'b', 'a'])
      machine.give(id, { title: id.toUpperCase(), text: 'x' })
    await renderMemoryView(parts)
    fireEvent.click(screen.getByLabelText('Select “A”'))
    fireEvent.click(screen.getByLabelText('Select “C”'), { shiftKey: true })
    await idle()
    expect(screen.getByText('3 selected')).toBeVisible()
    await press('Clear Selection')
    expect(screen.queryByText('3 selected')).toBeNull()
    fireEvent.click(screen.getByLabelText('Select “A”'))
    fireEvent.click(screen.getByLabelText('Select “C”'), { shiftKey: true })
    await idle()
    await press('Delete', screen.getByRole('region', { name: 'Selection Actions' }))
    expect(cards()).toEqual(['D'])
    expect(lastToast()[0]).toBe('Deleted 3 entries. LeapMux keeps them for 30 days.')
    expect(card('D')).toHaveFocus()
  })
})

describe('the deleted entries', () => {
  it('restores one, and asks for a level when its own one is gone', async () => {
    vi.useFakeTimers({ toFake: ['Date'], now: new Date(Date.UTC(2026, 11, 29, 12)) })
    const machine = memoryMachine('mac-mini')
    machine.give('port', { title: 'The staging Hub runs on port 4327', level: levels.repository(REPO) }, { ...byAgent(AgentProvider.CLAUDE_CODE), deleted: true })
    machine.give('mine', { title: 'Mine', level: levels.user() }, { deleted: true })
    machine.give('pkce', { title: 'PKCE', level: levels.workspace('spike') }, { deleted: true })
    machine.give('old', { title: 'Old', level: levels.role('nobody') }, { deleted: true, changedAt: timestampFromDate(new Date(Date.UTC(2026, 10, 29, 18))) })
    machine.goneLevels = [{ level: levels.workspace('spike'), name: 'OAuth spike' }]
    await renderMemoryView(parts)
    await openLevel('Deleted')
    expect(card('The staging Hub runs on port 4327')).toHaveTextContent('acme/payments-api · deleted by Claude Code in Token store · 28 days left')
    expect(card('Mine')).toHaveTextContent('You · deleted by you')
    expect(card('PKCE')).toHaveTextContent('Its workspace “OAuth spike” is gone')
    expect(card('Old')).toHaveTextContent('Its role is gone · 1 day left')
    await press('Restore', card('Mine'))
    expect(lastToast()[0]).toBe('Restored to You.')
    expect(within(card('PKCE')).queryByRole('button', { name: 'Restore' })).toBeNull()
    await press('Move To', card('PKCE'))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'You' }))
    await idle()
    expect(machine.requestsOf('changeMemoryEntries')[1].changes).toMatchObject([
      { entryId: 'pkce', expectedChangeId: 'pkce-1', change: { case: 'restoreChangeId', value: '' } },
      { entryId: 'pkce', change: { case: 'moveTo', value: levels.user() } },
    ])
    // The two changes are one version, so one undo puts the entry back.
    lastToast()[1]!.run()
    await idle()
    expect(machine.requestsOf('changeMemoryEntries')[2].changes).toHaveLength(1)
    vi.useRealTimers()
  })

  it('says that nothing is deleted', async () => {
    memoryMachine('mac-mini')
    await renderMemoryView(parts)
    await openLevel('Deleted')
    expect(screen.getByText('Nothing is deleted')).toBeVisible()
    expect(screen.getByText('LeapMux deletes these entries for good after 30 days')).toBeVisible()
  })
})

describe('the search', () => {
  it('covers the present level, and every level after Enter', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'Clock', text: 'x' })
    machine.give('b', { title: 'B', text: 'Use the fake CLOCK here' })
    machine.give('c', { title: 'Clock of the server', text: 'x', level: levels.repository(REPO) })
    const { onClose } = await renderMemoryView(parts)
    await search('clock')
    expect(cards().toSorted()).toEqual(['B', 'Clock'])
    await search('fake clock')
    expect(cards()).toEqual(['B'])
    await search('clock')
    fireEvent.keyDown(screen.getByLabelText('Search the memory'), { key: 'Enter' })
    await idle()
    expect(cards()).toHaveLength(3)
    expect(card('Clock of the server')).toHaveTextContent('acme/payments-api')
    expect(screen.getByRole('heading', { name: 'All Levels' })).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Add Entry' })).toBeNull()
    fireEvent.keyDown(screen.getByLabelText('Search the memory'), { key: 'Escape' })
    await idle()
    expect(screen.getByLabelText('Search the memory')).toHaveValue('')
    expect(screen.getByRole('heading', { name: 'You' })).toBeVisible()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('says that nothing matches, and offers every level', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'kubernetes', level: levels.repository(REPO) })
    await renderMemoryView(parts)
    await search('kubernetes')
    expect(screen.getByText('No entry contains “kubernetes”.')).toBeVisible()
    await press('Search All Levels')
    expect(cards()).toEqual(['kubernetes'])
    await search('nothing')
    expect(screen.queryByRole('button', { name: 'Search All Levels' })).toBeNull()
  })
})

describe('the instructions', () => {
  it('adds, changes, and removes them', async () => {
    const machine = memoryMachine('mac-mini')
    await renderMemoryView(parts, { level: `repository:${REPO}` })
    expect(screen.queryByTestId('memory-instructions')).toBeNull()
    fireEvent.click(screen.getByTestId('memory-level-more'))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Add Instructions' }))
    await idle()
    const card = () => screen.getByTestId('memory-instructions')
    await type(within(card()).getByLabelText('Text'), 'Never push.')
    await press('Save', card())
    expect(await within(card()).findByText('Never push.')).toBeVisible()
    expect(card()).toHaveTextContent('Only you can change these. Every agent in the repository reads them at its start.')
    await press('Edit Instructions')
    await type(within(card()).getByLabelText('Text'), '')
    await press('Save', card())
    expect(machine.requestsOf('setMemoryInstructions').map(request => [request.text, request.expectedChangeId])).toEqual([['Never push.', ''], ['', 'instructions-1']])
    expect(screen.queryByTestId('memory-instructions')).toBeNull()
  })

  it('shows the saved text, also when the next read fails', async () => {
    const machine = memoryMachine('mac-mini')
    machine.giveInstructions(levels.user(), 'First.')
    await renderMemoryView(parts)
    await press('Edit Instructions')
    await type(screen.getByLabelText('Text'), 'Second.')
    machine.before = (method) => {
      if (method === 'listMemory')
        throw NO_ANSWER()
    }
    await press('Save')
    expect(await within(screen.getByTestId('memory-instructions')).findByText('Second.')).toBeVisible()
    await press('Edit Instructions')
    await type(screen.getByLabelText('Text'), 'Third.')
    await press('Save')
    expect(machine.requestsOf('setMemoryInstructions').map(request => request.expectedChangeId)).toEqual(['instructions-1', 'instructions-2'])
  })

  it('keeps the open form while the user searches', async () => {
    const machine = memoryMachine('mac-mini')
    machine.giveInstructions(levels.user(), 'First.')
    machine.give('a', { title: 'A', text: 'x' })
    await renderMemoryView(parts)
    await press('Edit Instructions')
    const field = screen.getByLabelText('Text')
    await type(field, 'My long unsaved text')
    await search('nothing')
    expect(cards()).toEqual([])
    expect(screen.getByLabelText('Text')).toBe(field)
    await search('')
    expect(screen.getByLabelText('Text')).toBe(field)
    expect(field).toHaveTextContent('My long unsaved text')
    // A search in every level leaves the form, so it asks.
    await search('a')
    fireEvent.keyDown(screen.getByLabelText('Search the memory'), { key: 'Enter' })
    await idle()
    await press('Discard', screen.getByRole('dialog', { name: 'Discard Your Text' }))
    expect(screen.queryByTestId('memory-instructions')).toBeNull()
  })

  it('opens the form of new instructions also during a search', async () => {
    memoryMachine('mac-mini').give('a', { title: 'A', text: 'x' })
    await renderMemoryView(parts)
    await search('a')
    fireEvent.click(screen.getByTestId('memory-level-more'))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Add Instructions' }))
    await idle()
    expect(within(screen.getByTestId('memory-instructions')).getByLabelText('Text')).toBeVisible()
    await press('Cancel')
    expect(screen.queryByTestId('memory-instructions')).toBeNull()
    expect(cards()).toEqual(['A'])
  })

  it('shows the present text after a conflict, and asks before Escape drops the other one', async () => {
    const machine = memoryMachine('mac-mini')
    machine.giveInstructions(levels.user(), 'First.')
    await renderMemoryView(parts)
    await press('Edit Instructions')
    await type(screen.getByLabelText('Text'), 'Mine.')
    machine.giveInstructions(levels.user(), 'Theirs.')
    machine.before = (method, request) => {
      if (method === 'setMemoryInstructions' && (request as { expectedChangeId: string }).expectedChangeId !== 'instructions-2')
        throw refused(Code.Aborted, 'Somebody changed this meanwhile. Look at it again.')
    }
    await press('Save')
    expect(screen.getByText('Another device changed the instructions while you edited them.')).toBeVisible()
    expect(screen.getByRole('group', { name: 'Now' })).toHaveTextContent('Theirs.')
    expect(fireEvent.keyDown(screen.getByLabelText('Yours'), { key: 'Escape' })).toBe(false)
    await idle()
    expect(screen.getByRole('dialog', { name: 'Discard Your Text' }), 'Escape asks before it drops the text').toBeVisible()
    await press('Keep Editing')
    await press('Save Mine')
    expect(await within(screen.getByTestId('memory-instructions')).findByText('Mine.')).toBeVisible()
  })
})

describe('an entry of an archived workspace', () => {
  /** The account has the workspace and its title, and the workspace is not active. */
  const archive = { activeWorkspaces: () => [{ id: 'w1', title: 'Token store' }], workspaceTitle: (id: string) => ({ w1: 'Token store', w9: 'Old release' })[id] }
  const changesOf = (machine: ReturnType<typeof memoryMachine>) => machine.requestsOf('changeMemoryEntries')

  it('returns from Deleted only to another level', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', level: levels.workspace('w9') }, { deleted: true })
    await renderMemoryView(parts, {}, archive)
    await openLevel('Deleted')
    expect(within(card('A')).queryByRole('button', { name: 'Restore' })).toBeNull()
    await press('Move To', card('A'))
    expect(screen.queryByRole('menuitemradio', { name: 'Old release' })).toBeNull()
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'You' }))
    await idle()
    expect(changesOf(machine)[0].changes).toMatchObject([{ change: { case: 'restoreChangeId' } }, { change: { case: 'moveTo', value: levels.user() } }])
  })

  it('does not return to an earlier version there', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'one', level: levels.workspace('w9') })
    machine.give('a', { title: 'A', text: 'two' })
    machine.give('a', { title: 'A', text: 'three' })
    await renderMemoryView(parts, {}, archive)
    await pick('A', 'History…')
    const [, second, first] = within(screen.getByTestId('memory-history')).getAllByRole('listitem')
    expect(within(second!).getByRole('button', { name: 'Restore' })).toBeEnabled()
    expect(within(first!).getByRole('button', { name: 'Restore' })).toBeDisabled()
  })

  it('does not go back there with an undo', async () => {
    const machine = memoryMachine('mac-mini')
    machine.seenUntil = new Date(0)
    machine.give('a', { title: 'A', level: levels.workspace('w9') })
    machine.give('a', { title: 'A', level: levels.user() }, byAgent())
    await renderMemoryView(parts, {}, archive)
    await press('Undo', card('A'))
    expect(showWarnToast).toHaveBeenLastCalledWith('This workspace is archived.')
    expect(changesOf(machine)).toHaveLength(0)

    // The same for the button of a toast.
    machine.give('b', { title: 'B', level: levels.workspace('w9') })
    cleanup()
    await renderMemoryView(parts, { level: 'workspace:w9' }, archive)
    await pick('B', 'Move To')
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'You' }))
    await idle()
    expect(changesOf(machine)).toHaveLength(1)
    lastToast()[1]!.run()
    await idle()
    expect(changesOf(machine)).toHaveLength(1)
    expect(showWarnToast).toHaveBeenCalledTimes(2)
  })

  it('goes back to Deleted with an undo', async () => {
    const machine = memoryMachine('mac-mini')
    machine.seenUntil = new Date(0)
    machine.give('a', { title: 'A', level: levels.workspace('w9') }, { deleted: true })
    // An agent brought this one back on another level.
    machine.give('b', { title: 'B', level: levels.workspace('w9') }, { deleted: true })
    machine.give('b', { title: 'B', level: levels.user() }, byAgent())
    await renderMemoryView(parts, {}, archive)
    await press('Undo', card('B'))
    expect(machine.present('b')?.deleted).toBe(true)

    await openLevel('Deleted')
    await press('Move To', card('A'))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'You' }))
    await idle()
    lastToast()[1]!.run()
    await idle()
    expect(machine.present('a')?.deleted).toBe(true)
    expect(showWarnToast).not.toHaveBeenCalled()
  })

  it('can change while it stands there', async () => {
    const machine = memoryMachine('mac-mini')
    machine.seenUntil = new Date(0)
    machine.give('a', { title: 'A', text: 'one', level: levels.workspace('w9') })
    machine.give('a', { title: 'A', text: 'two', level: levels.workspace('w9') }, byAgent())
    await renderMemoryView(parts, { level: 'workspace:w9' }, archive)
    await press('Undo', card('A'))
    expect(card('A')).toHaveTextContent('one')
  })
})

describe('the history', () => {
  it('lists the versions, and restores one', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'one', level: levels.repository(REPO) }, byAgent())
    machine.give('a', { title: 'A', text: 'two' })
    machine.give('a', { title: 'A', text: 'three' }, byAgent())
    await renderMemoryView(parts)
    await pick('A', 'History…')
    const dialog = screen.getByRole('dialog', { name: 'History of “A”' })
    const versions = within(dialog).getAllByRole('listitem')
    expect(versions.map(version => version.textContent)).toEqual([
      expect.stringMatching(/^NowCodex in Token store.*three$/),
      expect.stringMatching(/^Version 2YouMoved to You.*Restore.*two$/),
      expect.stringMatching(/^Version 1Codex in Token store.*Restore.*one$/),
    ])
    expect(within(dialog).getByText('LeapMux keeps each version for 30 days.')).toBeVisible()
    await press('Restore', versions[1])
    expect(screen.queryByRole('dialog', { name: /^History/ })).toBeNull()
    expect(card('A')).toHaveTextContent('two')
    expect(machine.requestsOf('changeMemoryEntries')[0].changes).toMatchObject([{ expectedChangeId: 'a-3', change: { case: 'restoreChangeId', value: 'a-2' } }])
  })

  it('shows the branch of each version, also of a merged one', async () => {
    const machine = memoryMachine('mac-mini')
    const at = (branch: string, commit: string, defaultBranch = false) => ({ origin: { repositoryKey: REPO, branch, commit, defaultBranch } })
    machine.give('a', { title: 'A', text: 'zero' }, byAgent())
    machine.give('a', { title: 'A', text: 'one', ...at('feat/night', '0d9c3e1bbb') }, { ...byAgent(), originState: MemoryBranchState.MERGED })
    machine.give('a', { title: 'A', text: 'two', ...at('feat/fast', '2222222ddd') }, { ...byAgent(), originState: MemoryBranchState.GONE, originMissingSince: timestampFromDate(new Date(2025, 10, 2)) })
    machine.give('a', { title: 'A', text: 'three', ...at('feat/x', '77b01fd3aa') }, byAgent())
    machine.give('a', { title: 'A', text: 'four', ...at('main', '9b1f0aaccc', true) }, { ...byAgent(), originState: MemoryBranchState.MERGED })
    await renderMemoryView(parts)
    await pick('A', 'History…')
    expect(within(screen.getByTestId('memory-history')).getAllByRole('listitem').map(version => version.textContent)).toEqual([
      expect.stringMatching(/^NowCodex in Token store · on main at 9b1f0aa \d/),
      expect.stringMatching(/^Version 4Codex in Token store · on feat\/x at 77b01fd, not merged yet \d/),
      expect.stringMatching(/^Version 3Codex in Token store · on feat\/fast at 2222222, gone since November 2, 2025 \d/),
      expect.stringMatching(/^Version 2Codex in Token store · on feat\/night at 0d9c3e1, merged since \d/),
      expect.stringMatching(/^Version 1Codex in Token store \d/),
    ])
  })

  it('offers no undo for a version with the present text, because the undo would take back an earlier change', async () => {
    const machine = memoryMachine('mac-mini')
    const { entry } = machine.give('a', { title: 'A', text: 'one' }, { runningReaders: 1 })
    machine.give('a', { title: 'A', text: 'two' }, { runningReaders: 1 })
    // An undo brought the first text back, with its day.
    machine.give('a', { ...entry! }, { runningReaders: 1 })
    await renderMemoryView(parts)
    await pick('A', 'History…')
    await press('Restore', within(screen.getByTestId('memory-history')).getAllByRole('listitem')[2])
    expect(machine.versions.get('a')).toHaveLength(3)
    expect(showInfoToast).toHaveBeenCalledExactlyOnceWith('Restored version 1.', undefined)
  })

  it('stays open when the change of another entry ends', async () => {
    const machine = memoryMachine('mac-mini')
    for (const id of ['b', 'a']) {
      machine.give(id, { title: id.toUpperCase(), text: 'one' })
      machine.give(id, { title: id.toUpperCase(), text: 'two' })
    }
    await renderMemoryView(parts)
    await pick('A', 'History…')
    const answer = deferred<void>()
    machine.before = method => method === 'changeMemoryEntries'
      ? answer.promise
      : undefined
    await press('Restore', screen.getByTestId('memory-history'))
    fireEvent.click(within(screen.getByTestId('memory-history')).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByTestId('memory-history')).toBeNull())
    await pick('B', 'History…')
    answer.resolve()
    await idle()
    expect(lastToast()[0]).toBe('Restored version 1.')
    expect(screen.getByRole('dialog', { name: 'History of “B”' })).toBeVisible()
  })

  it('says in the dialog that nobody knows whether a version is restored, and tries again', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'one' })
    machine.give('a', { title: 'A', text: 'two' })
    await renderMemoryView(parts)
    await pick('A', 'History…')
    const dialog = screen.getByTestId('memory-history')
    expect(within(dialog).queryByRole('alert')).toBeNull()
    machine.before = (method) => {
      if (method === 'changeMemoryEntries')
        throw NO_ANSWER()
    }
    await press('Restore', dialog)
    expect(within(dialog).getByRole('alert')).toHaveTextContent('mac-mini did not answer, so LeapMux does not know whether the change is saved.')
    machine.before = undefined
    await press('Retry', dialog)
    const [first, second] = machine.requestsOf('changeMemoryEntries')
    expect(second).toEqual(first)
    expect(screen.queryByTestId('memory-history')).toBeNull()
    expect(card('A')).toHaveTextContent('one')
  })

  it('offers a retry when the versions do not load', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'one' })
    machine.before = (method) => {
      if (method === 'getMemoryEntry')
        throw refused(Code.Internal, 'The disk is full.')
    }
    await renderMemoryView(parts)
    await pick('A', 'History…')
    expect(screen.getByText('LeapMux could not load the versions. The disk is full.')).toBeVisible()
    machine.before = undefined
    await press('Retry', screen.getByTestId('memory-history'))
    expect(within(screen.getByTestId('memory-history')).getByText('Now')).toBeVisible()
  })
})

describe('the repositories', () => {
  it('links two repositories, and separates them again', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { level: levels.repository(REPO) })
    machine.give('b', { level: levels.repository('git.example.com/acme-labs/payments-api') })
    await renderMemoryView(parts, { level: `repository:${REPO}` })
    fireEvent.click(screen.getByTestId('memory-level-more'))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Same Repository As…' }))
    await idle()
    const dialog = screen.getByTestId('memory-same-repository')
    expect(within(dialog).getByRole('button', { name: 'Link' })).toBeDisabled()
    fireEvent.click(within(dialog).getByTestId('memory-same-repository-choice-trigger'))
    await idle()
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'git.example.com/acme-labs/payments-api' }))
    await press('Link', dialog)
    expect(machine.repositoryGroups).toEqual([[REPO, 'git.example.com/acme-labs/payments-api']])
    expect(screen.getByText(`${REPO} · the same repository as acme-labs/payments-api · every agent in this repository`)).toBeVisible()
    fireEvent.click(screen.getByTestId('memory-level-more'))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Separate Again' }))
    await idle()
    expect(machine.repositoryGroups).toEqual([])
    lastToast()[1]!.run()
    await idle()
    expect(machine.repositoryGroups).toEqual([[REPO, 'git.example.com/acme-labs/payments-api']])
  })

  it('says in a toast how a link ended after the view closed', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { level: levels.repository(REPO) })
    machine.give('b', { level: levels.repository('b.example/x') })
    const { unmount } = await renderMemoryView(parts, { level: `repository:${REPO}` })
    fireEvent.click(screen.getByTestId('memory-level-more'))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Same Repository As…' }))
    await idle()
    fireEvent.click(screen.getByTestId('memory-same-repository-choice-trigger'))
    await idle()
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'b.example/x' }))
    const lost = deferred<void>()
    machine.before = method => method === 'linkMemoryRepositories'
      ? lost.promise
      : undefined
    await press('Link', screen.getByTestId('memory-same-repository'))
    unmount()
    lost.reject(NO_ANSWER())
    await idle()
    expect(lastWarning()).toMatchObject({ title: 'mac-mini did not answer, so LeapMux does not know whether the link is saved.', destination: { label: 'Retry' } })
    machine.before = undefined
    lastWarning().destination!.run()
    await idle()
    expect(machine.repositoryGroups).toEqual([[REPO, 'b.example/x']])
    expect(lastToast()[0]).toBe('LeapMux saved the link.')
  })

  it('opens the launcher with the task for AGENTS.md, and not while the memory is off', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { level: levels.repository(REPO) })
    machine.repositoryGroups = [[REPO, 'b.example/x']]
    const { incorporate, onClose, push } = await renderMemoryView(parts, { level: `repository:${REPO}` })
    await press('Incorporate into AGENTS.md…')
    expect(incorporate).toHaveBeenCalledWith(REPO, [REPO, 'b.example/x'])
    expect(onClose).toHaveBeenCalledOnce()
    machine.enabled = false
    machine.position++
    await push()
    expect(screen.getByRole('button', { name: 'Incorporate into AGENTS.md…' })).toBeDisabled()
  })

  it('exports a level and everything', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { level: levels.repository(REPO) })
    machine.markdown = '# Memory\n'
    await renderMemoryView(parts, { level: `repository:${REPO}` })
    for (const item of ['Export…', 'Export All…']) {
      fireEvent.click(screen.getByTestId('memory-level-more'))
      fireEvent.click(screen.getByRole('menuitem', { name: item }))
      await idle()
    }
    expect(machine.requestsOf('exportMemory').map(request => request.levels)).toEqual([[levels.repository(REPO)], []])
    expect(new TextDecoder().decode(saveBytesFile.mock.calls[0]![0])).toBe('# Memory\n')
    expect(saveBytesFile.mock.calls.map(([, name]) => name)).toEqual([expect.stringMatching(/^leapmux-memory-payments-api-\d{4}-\d\d-\d\d\.md$/), expect.stringMatching(/^leapmux-memory-\d{4}-\d\d-\d\d\.md$/)])
  })
})

describe('exportFileName', () => {
  it.each([
    [undefined, 'leapmux-memory-2026-01-05.md'],
    ['acme/Payments API', 'leapmux-memory-payments-api-2026-01-05.md'],
    ['../..', 'leapmux-memory-2026-01-05.md'],
    ['결제 서비스', 'leapmux-memory-결제-서비스-2026-01-05.md'],
  ])('names the file of %s', (level, name) => {
    expect(exportFileName(level, new Date(2026, 0, 5))).toBe(name)
  })
})

describe('the states', () => {
  const notice = () => screen.queryByTestId('memory-notice')?.textContent

  it('loads', async () => {
    const machine = memoryMachine('mac-mini')
    machine.before = () => new Promise(() => {})
    await renderMemoryView(parts)
    expect(screen.getByText('Loading the memory…')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Add Entry' })).toBeDisabled()
    expect(screen.queryByText('No entries yet')).toBeNull()
  })

  it('did not load, and reads again', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A' })
    machine.before = () => {
      throw NO_ANSWER()
    }
    await renderMemoryView(parts)
    expect(notice()).toBe('LeapMux could not load the memory from mac-mini. The machine did not answer within 10 seconds.Retry')
    // Nobody read the memory yet, so the view does not say that it is empty.
    expect(screen.queryByText('No entries yet')).toBeNull()
    await openLevel('Deleted')
    expect(screen.queryByText('Nothing is deleted')).toBeNull()
    await openLevel('You')
    machine.before = undefined
    await press('Retry')
    expect(notice()).toBeUndefined()
    expect(cards()).toEqual(['A'])
  })

  it('says that a level is empty when it knows so from an earlier read', async () => {
    const machine = memoryMachine('mac-mini')
    const { push } = await renderMemoryView(parts)
    machine.before = () => {
      throw NO_ANSWER()
    }
    machine.position++
    await push()
    expect(notice()).toMatch(/^LeapMux could not load the memory from mac-mini\./)
    expect(screen.getByText('No entries yet')).toBeVisible()
    await openLevel('Deleted')
    expect(screen.getByText('Nothing is deleted')).toBeVisible()
  })

  it('can only read while no machine is online', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', text: 'x' })
    const { offline } = await renderMemoryView(parts)
    await offline('mac-mini')
    expect(notice()).toMatch(/^No machine is online, so you can only read\. The entries below are from \d\d:\d\d\. Start one of your machines to change them\.$/)
    expect(cards()).toEqual(['A'])
    expect(screen.getByRole('button', { name: 'Add Entry' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Edit “A”' })).toBeDisabled()
    fireEvent.click(within(card('A')).getByTestId('memory-entry-more'))
    await idle()
    expect(screen.getByRole('menuitem', { name: 'Delete' })).toBeDisabled()
    expect(screen.getByRole('menuitem', { name: 'Move To' })).toBeDisabled()
    expect(screen.getByRole('menuitem', { name: 'Copy' })).toBeEnabled()
  })

  it('says where the memory is when nothing is known', async () => {
    const { offline } = await renderMemoryView(parts)
    await offline()
    expect(notice()).toBe('No machine is online. Your machines keep the memory, so start one of them to read it.')
    // The list makes no claim about what nobody read.
    expect(screen.queryByText('No entries yet')).toBeNull()
    expect(screen.queryByText('None with entries')).toBeNull()
    expect(levelRows()).toEqual(['You', 'New Role…', 'Tidy Up Regularly…', 'Deleted'])
  })

  it('lets a new machine only add', async () => {
    const machine = memoryMachine('laptop')
    machine.status = AccountStoreStatus.WAITS_FOR_FIRST_COPY
    machine.machines = [{ workerId: 'laptop' }, { workerId: 'mac-mini', hasCopy: true }, { workerId: 'build-box', hasCopy: true }, { workerId: 'stranger', hasCopy: true, keyChanged: true }]
    await renderMemoryView(parts)
    expect(notice()).toBe('laptop waits for its first copy. It comes from mac-mini or build-box as soon as one of them is online. What you add now is saved on laptop until then.')
    await press('Add Entry')
    await type(screen.getByLabelText('Title'), 'Port')
    await type(screen.getByLabelText('Text'), 'It is 4327.')
    await press('Save')
    expect(within(card('Port')).getByText('Not sent yet')).toBeVisible()
    expect(levelRows()).toEqual(['You', 'New Role…', 'Tidy Up Regularly…', 'Deleted'])
    expect(screen.queryByText('None with entries')).toBeNull()
    expect(screen.getByText('New Role…').closest('button')).toBeDisabled()
  })

  it('says that a machine has an old copy', async () => {
    const machine = memoryMachine('laptop')
    machine.give('a', { title: 'A' })
    machine.status = AccountStoreStatus.WAITS_FOR_COPY
    machine.machines = [{ workerId: 'laptop', hasCopy: true }, { workerId: 'mac-mini', hasCopy: true }]
    await renderMemoryView(parts)
    expect(notice()).toBe('laptop gets the last changes as soon as mac-mini is online. The entries below can be out of date.')
    expect(cards()).toEqual(['A'])
    expect(screen.getByRole('button', { name: 'Add Entry' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Edit “A”' })).toBeDisabled()
  })

  it('says that only one machine keeps the memory, unless nothing is there', async () => {
    const machine = memoryMachine('mac-mini')
    machine.machines = [{ workerId: 'mac-mini', hasCopy: true, onlyCopy: true }, { workerId: 'laptop' }]
    const { push } = await renderMemoryView(parts)
    expect(screen.queryByTestId('memory-only-copy')).toBeNull()
    machine.give('a', { title: 'A' })
    await push()
    expect(screen.getByTestId('memory-only-copy')).toHaveTextContent('Only mac-mini keeps this memory. Add a second machine, or save a file from time to time. LeapMux can import this file again.')
    // The laptop answers alone now, and what it has is not the whole memory.
    machine.status = AccountStoreStatus.WAITS_FOR_COPY
    await push()
    expect(screen.queryByTestId('memory-only-copy')).toBeNull()
    machine.status = AccountStoreStatus.READY
    machine.machines = machine.machines.map(entry => ({ ...entry, hasCopy: true }))
    machine.give('b', { title: 'B' })
    await push()
    expect(screen.queryByTestId('memory-only-copy')).toBeNull()
  })

  it('says that a level is full', async () => {
    const machine = memoryMachine('mac-mini')
    for (let i = 0; i < 500; i++)
      machine.give(`e${i}`, { title: `E${i}`, level: levels.repository(REPO) })
    await renderMemoryView(parts, { level: `repository:${REPO}` })
    expect(screen.getByText('This level holds 500 entries, the most that it can hold. Delete entries, or move them to another level.')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Add Entry' })).toBeDisabled()
  })

  it('turns the memory on, and works before that', async () => {
    const machine = memoryMachine('mac-mini')
    machine.enabled = false
    machine.agentsAtNextStart = 2
    machine.give('a', { title: 'A' })
    await renderMemoryView(parts)
    expect(screen.getByTestId('memory-switch-card')).toHaveTextContent('The shared memory is off')
    expect(screen.getByTestId('memory-switch-card')).toHaveTextContent('Claude Code, Codex, and Muse Code start without their own memories in LeapMux')
    expect(screen.getByRole('button', { name: 'Edit “A”' })).toBeEnabled()
    const importButton = screen.getByRole('button', { name: 'Import Memories…' })
    expect(importButton).toBeEnabled()
    await press('Turn On')
    expect(machine.enabled).toBe(true)
    expect(screen.queryByTestId('memory-switch-card')).toBeNull()
    expect(lastToast()[0]).toBe('The shared memory is on. The memory setting takes effect for 2 running agents when they restart.')
    expect(screen.getByRole('button', { name: 'Import Memories…' })).toBe(importButton)
    expect(importButton).toBeEnabled()
  })
})

describe('what the caller asks for', () => {
  it('keeps the filter and draft when the user declines a link to another level', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'Alpha', text: 'first' })
    machine.give('b', { title: 'Beta', level: levels.repository(REPO) })
    const [target, setTarget] = createSignal<MemoryTarget>({})
    await renderMemoryView({
      ...parts,
      MemoryDialog: props => <MemoryDialog {...props} target={target()} />,
    })
    await search('Alpha')
    await press('Edit “Alpha”')
    await type(screen.getByLabelText('Title'), 'Draft')
    setTarget({ entryId: 'b' })
    await press('Keep Editing')
    expect(screen.getByLabelText('Search the memory')).toHaveValue('Alpha')
    expect(screen.getByLabelText('Title')).toHaveValue('Draft')
    setTarget({ entryId: 'b' })
    await press('Discard')
    expect(card('Beta')).toHaveFocus()
  })

  it('opens at an entry once it is here', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('b', { title: 'B', level: levels.repository(REPO) })
    const { push } = await renderMemoryView(parts, { entryId: 'a' })
    expect(screen.getByRole('heading', { name: 'You' })).toBeVisible()
    machine.give('a', { title: 'A', level: levels.repository(REPO) })
    await push()
    expect(screen.getByRole('heading', { name: 'acme/payments-api' })).toBeVisible()
    expect(card('A')).toHaveFocus()
    // Later changes do not take the page from the user.
    await openLevel('You')
    machine.give('a', { title: 'A', text: 'changed', level: levels.repository(REPO) })
    await push()
    expect(screen.getByRole('heading', { name: 'You' })).toBeVisible()
  })

  it('opens the deleted entries for a deleted one', async () => {
    memoryMachine('mac-mini').give('a', { title: 'A' }, { deleted: true })
    await renderMemoryView(parts, { entryId: 'a' })
    expect(screen.getByRole('heading', { name: 'Deleted' })).toBeVisible()
  })

  it('shows what one agent has', async () => {
    memoryMachine('mac-mini').give('x', { title: 'X' })
    const other = memoryMachine('laptop')
    other.give('has', { title: 'Has' }, { heldChangeId: 'has-1' })
    other.give('old', { title: 'Old' }, { heldChangeId: 'old-0' })
    other.give('waits', { title: 'Waits' }, {})
    other.give('lost', { title: 'Lost' }, { heldChangeId: 'lost-1', lost: true })
    await renderMemoryView(parts, { agent: { workerId: 'laptop', agentId: 'agent-1', title: 'Fix the retry' } })
    expect(screen.getByRole('heading', { name: 'Fix the retry' })).toBeVisible()
    expect(other.requestsOf('listMemory').at(-1)).toMatchObject({ agentId: 'agent-1' })
    expect(card('Has')).not.toHaveTextContent('version')
    expect(card('Old')).toHaveTextContent('Has an older version')
    expect(card('Waits')).toHaveTextContent('Comes with its next input')
    expect(card('Lost')).toHaveTextContent('Gets no changes any more')
    expect(screen.queryByRole('button', { name: 'Add Entry' })).toBeNull()
  })
})

describe('the end', () => {
  it('marks everything up to the newest change as seen', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A' }, byAgent())
    machine.give('b', { title: 'B' }, { ...byAgent(), deleted: true })
    const { unmount } = await renderMemoryView(parts)
    expect(machine.requestsOf('markMemorySeen')).toHaveLength(0)
    unmount()
    await idle()
    expect(machine.requestsOf('markMemorySeen')).toHaveLength(1)
    expect(machine.requestsOf('markMemorySeen')[0].seenUntil).toEqual(machine.present('b')!.changedAt)
  })

  it('marks nothing without a change', async () => {
    const machine = memoryMachine('mac-mini')
    const { unmount } = await renderMemoryView(parts)
    unmount()
    await idle()
    expect(machine.requestsOf('markMemorySeen')).toHaveLength(0)
  })
})

describe('a phone', () => {
  const width = window.innerWidth
  beforeEach(() => {
    window.innerWidth = 390
  })
  afterEach(() => {
    window.innerWidth = width
  })

  it('has a menu for the levels, and the other actions in one menu', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'A', level: levels.repository(REPO), passage: { path: 'AGENTS.md', branch: 'x', defaultBranch: 'main' } })
    machine.giveRole('r1', { name: 'On call' })
    await renderMemoryView(parts)
    expect(screen.queryByTestId('memory-levels')).toBeNull()
    fireEvent.click(screen.getByTestId('memory-level-trigger'))
    await idle()
    expect(screen.getAllByRole('menuitemradio').map(option => option.textContent)).toEqual(['You0', 'acme/payments-api1', 'On call', 'New Role…', 'Tidy Up Regularly…', 'Deleted0'])
    fireEvent.click(screen.getByRole('menuitemradio', { name: /^acme\/payments-api/ }))
    await idle()
    expect(cards()).toEqual(['A'])
    expect(card('A')).toHaveTextContent('In AGENTS.md on x, not on main yet')
    expect(screen.queryByRole('button', { name: 'Incorporate into AGENTS.md…' })).toBeNull()
    fireEvent.click(screen.getByTestId('memory-level-more'))
    expect(screen.getByRole('menuitem', { name: 'Incorporate into AGENTS.md…' })).toBeEnabled()
  })
})

describe('tidy up regularly', () => {
  afterEach(() => {
    automationsStore.keepWorkers(new Set())
  })

  it('opens the pre-filled Automation form, and is disabled while the memory is off', async () => {
    const machine = memoryMachine('mac-mini')
    const spec = create(AutomationSpecSchema, { name: 'Tidy up the memory', tidiesMemory: true })
    machine.tidyStatus = { changedEntries: 12, changedLevels: 3, runs: 1, minChanges: 10, spec }
    const tidyMemory = vi.fn()
    const { onClose, push } = await renderMemoryView(parts, {}, { tidyMemory })

    const button = screen.getByTestId('memory-tidy-button')
    expect(button).toHaveTextContent('Tidy Up Regularly…')
    expect(button).toBeEnabled()
    fireEvent.click(button)
    await idle()
    expect(tidyMemory).toHaveBeenCalledWith('mac-mini', spec)
    expect(onClose).toHaveBeenCalledOnce()

    machine.enabled = false
    machine.position++
    await push()
    expect(screen.getByTestId('memory-tidy-button')).toBeDisabled()
  })

  it('shows Tidying with the next time or Paused when an Automation exists, and opens its runs', async () => {
    memoryMachine('mac-mini')
    const openTidyRuns = vi.fn()
    const monday = new Date(2026, 11, 28, 9, 0, 0)
    automationsStore.applyLevel('mac-mini', create(AutomationSchema, {
      automationId: 'tidy-1',
      name: 'Tidy up the memory',
      workspaceId: 'ws-tidy',
      tidiesMemory: true,
      news: AutomationNews.UNSPECIFIED,
      events: [{ eventId: 't1', nextDueAt: timestampFromDate(monday), kind: { case: 'time', value: { expression: 'mon 09:00' } } }],
    }))
    const { onClose } = await renderMemoryView(parts, {}, { openTidyRuns })

    const button = screen.getByTestId('memory-tidy-button')
    expect(button).toHaveTextContent('Tidying')
    expect(button).toHaveTextContent('Mon 09:00')
    fireEvent.click(button)
    await idle()
    expect(openTidyRuns).toHaveBeenCalledWith({ automationId: 'tidy-1', name: 'Tidy up the memory', workerId: 'mac-mini', workspaceId: 'ws-tidy' })
    expect(onClose).toHaveBeenCalledOnce()

    automationsStore.applyLevel('mac-mini', create(AutomationSchema, {
      automationId: 'tidy-1',
      name: 'Tidy up the memory',
      workspaceId: 'ws-tidy',
      tidiesMemory: true,
      pauseReason: AutomationPauseReason.USER,
      news: AutomationNews.UNSPECIFIED,
    }))
    await idle()
    expect(screen.getByTestId('memory-tidy-button')).toHaveTextContent('Paused')
  })
})

describe('multilingual SearchMemory integration', () => {
  it('streams SearchMemory for non-empty queries to match and rank multilingual entries while keeping instant local fallback', async () => {
    mockSearchMemory.mockImplementation(async () => ({
      onEvent: (cb: (ev: unknown) => void) => {
        queueMicrotask(() => {
          cb(create(SearchStreamEventSchema, {
            event: {
              case: 'hits',
              value: create(SearchHitsBatchSchema, {
                hits: [
                  create(SearchHitSchema, {
                    domain: SearchDomain.MEMORY,
                    hitId: 'memory:zh-entry',
                    workerId: 'mac-mini',
                    title: '网络配置',
                    target: {
                      case: 'memory',
                      value: create(MemoryHitTargetSchema, { entryId: 'zh-entry', level: 'user' }),
                    },
                  }),
                ],
              }),
            },
          }))
          cb(create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }))
        })
      },
      onEnd: (cb: () => void) => {
        queueMicrotask(() => setTimeout(cb, 0))
      },
      onError: () => {},
      cancel: () => {},
    }))

    const machine = memoryMachine('mac-mini')
    machine.give('zh-entry', { title: '网络配置', text: '使用国内镜像源。' })
    machine.give('other', { title: 'Unrelated', text: 'Something else entirely.' })
    await renderMemoryView(parts)

    // Traditional Chinese query does not match Simplified Chinese via local substring `matchesWords`,
    // so SearchMemory streaming provides the multilingual match cleanly.
    await search('網路')
    await waitFor(() => {
      expect(mockSearchMemory).toHaveBeenCalled()
      expect(cards()).toEqual(['网络配置'])
    }, { timeout: 2000 })
  })

  it('orders matched entries by remote SearchMemory rank and falls back to local matchesWords on RPC failure', async () => {
    mockSearchMemory.mockImplementation(async () => ({
      onEvent: (cb: (ev: unknown) => void) => {
        queueMicrotask(() => {
          cb(create(SearchStreamEventSchema, {
            event: {
              case: 'hits',
              value: create(SearchHitsBatchSchema, {
                hits: [
                  create(SearchHitSchema, {
                    domain: SearchDomain.MEMORY,
                    hitId: 'memory:second',
                    workerId: 'mac-mini',
                    title: 'Second Entry',
                    target: { case: 'memory', value: create(MemoryHitTargetSchema, { entryId: 'second', level: 'user' }) },
                  }),
                  create(SearchHitSchema, {
                    domain: SearchDomain.MEMORY,
                    hitId: 'memory:first',
                    workerId: 'mac-mini',
                    title: 'First Entry',
                    target: { case: 'memory', value: create(MemoryHitTargetSchema, { entryId: 'first', level: 'user' }) },
                  }),
                ],
              }),
            },
          }))
          cb(create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }))
        })
      },
      onEnd: (cb: () => void) => {
        queueMicrotask(() => setTimeout(cb, 0))
      },
      onError: () => {},
      cancel: () => {},
    }))

    const machine = memoryMachine('mac-mini')
    machine.give('first', { title: 'First Entry', text: 'shared token alpha' })
    machine.give('second', { title: 'Second Entry', text: 'shared token beta' })
    await renderMemoryView(parts)

    await search('shared')
    await waitFor(() => {
      expect(cards()).toEqual(['Second Entry', 'First Entry'])
    }, { timeout: 2000 })

    // Error path: SearchMemory rejection keeps instant local matchesWords results intact.
    mockSearchMemory.mockClear()
    mockSearchMemory.mockRejectedValueOnce(new Error('worker offline'))
    await search('alpha')
    await waitFor(() => {
      expect(mockSearchMemory).toHaveBeenCalledTimes(1)
      expect(cards()).toEqual(['First Entry'])
    }, { timeout: 2000 })
  })

  it('excludes entries absent from resolved remote SearchMemory ranks instead of appending local matches (ALTITUDE-15)', async () => {
    mockSearchMemory.mockImplementation(async () => ({
      onEvent: (cb: (ev: unknown) => void) => {
        queueMicrotask(() => {
          cb(create(SearchStreamEventSchema, {
            event: {
              case: 'hits',
              value: create(SearchHitsBatchSchema, {
                hits: [
                  create(SearchHitSchema, {
                    domain: SearchDomain.MEMORY,
                    hitId: 'memory:keep',
                    workerId: 'mac-mini',
                    title: 'Keep Entry',
                    target: { case: 'memory', value: create(MemoryHitTargetSchema, { entryId: 'keep', level: 'user' }) },
                  }),
                ],
              }),
            },
          }))
          cb(create(SearchStreamEventSchema, { event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) } }))
        })
      },
      onEnd: (cb: () => void) => {
        queueMicrotask(() => setTimeout(cb, 0))
      },
      onError: () => {},
      cancel: () => {},
    }))

    const machine = memoryMachine('mac-mini')
    machine.give('keep', { title: 'Keep Entry', text: 'shared token allowed' })
    machine.give('drop', { title: 'Drop Entry', text: 'shared token excluded' })
    await renderMemoryView(parts)

    await search('shared')
    await waitFor(() => {
      expect(cards()).toEqual(['Keep Entry'])
    }, { timeout: 2000 })
  })
})
