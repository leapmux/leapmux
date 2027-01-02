import type { MemoryShell, MemoryTarget } from './memoryShell'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, screen, waitFor, within } from '@solidjs/testing-library'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { AutomationSpecSchema } from '~/generated/proto/leapmux/v1/automation_pb'
import { MemoryImportState, MemoryNoticeKind, MemoryRoleViewSchema } from '~/generated/proto/leapmux/v1/memory_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { deferred } from '~/test-support/async'
import { levels, memoryMachine, memoryMachines, memoryWorkerRpc } from '~/test-support/fakeMemoryWorker'
import { card, idle, openLevel, pick, press, renderMemoryView, type } from '~/test-support/memoryView'
import { closeMemory, memoryTarget, openMemory, provideMemoryTabOpener } from './memoryShell'

vi.mock('~/api/workerRpc', () => memoryWorkerRpc())
const { MemoryTabView } = await import('./MemoryTabView')
const { createMemoryStore } = await import('~/stores/memory.store')

beforeEach(() => setStorageAccountForTests('user-1'))
afterEach(() => {
  cleanup()
  closeMemory()
  memoryMachines.clear()
})

async function mount(initial: MemoryTarget = {}, shell: Partial<MemoryShell> = {}) {
  const [target, setTarget] = createSignal(initial)
  const [visible, setVisible] = createSignal(true)
  let close!: () => Promise<boolean>
  const unregister = vi.fn()
  const result = await renderMemoryView({
    createMemoryStore,
    MemoryDialog: props => (
      <div hidden={!visible()}>
        <MemoryTabView
          store={props.store}
          target={target()}
          visible={visible()}
          registerCloseGuard={(guard) => {
            close = guard
            return unregister
          }}
        />
      </div>
    ),
  }, initial, shell)
  return { ...result, close, unregister, setTarget, setVisible }
}

describe('MemoryTabView', () => {
  it('keeps edits while hidden and asks outside the hidden tab before closing', async () => {
    const machine = memoryMachine('a')
    machine.give('a', { title: 'Alpha', text: 'first' })
    const tab = await mount()
    await press('Edit “Alpha”')
    await type(screen.getByLabelText('Title'), 'Draft')
    tab.setVisible(false)
    const pending = tab.close()
    expect(screen.getByRole('dialog', { name: 'Discard Your Text' })).toBeVisible()
    expect(await tab.close()).toBe(false)
    await press('Keep Editing')
    expect(await pending).toBe(false)
    tab.setVisible(true)
    tab.setTarget({})
    expect(screen.getByLabelText('Title')).toHaveValue('Draft')
    const confirmed = tab.close()
    await press('Discard')
    expect(await confirmed).toBe(true)
    tab.unmount()
    expect(tab.unregister).toHaveBeenCalledOnce()
  })

  it('marks changes seen only after a visible visit', async () => {
    const machine = memoryMachine('a')
    machine.give('a', { title: 'Alpha' })
    const tab = await mount()
    tab.setVisible(false)
    await idle()
    expect(machine.requestsOf('markMemorySeen')).toHaveLength(1)
    machine.give('b', { title: 'Beta' })
    await tab.push()
    tab.unmount()
    await idle()
    expect(machine.requestsOf('markMemorySeen')).toHaveLength(1)
  })

  it('waits for a save before closing and resolves a pending decision on unmount', async () => {
    const machine = memoryMachine('a')
    const tab = await mount()
    await press('Add Entry')
    await type(screen.getByLabelText('Title'), 'Title')
    await type(screen.getByLabelText('Text'), 'Text')
    const save = deferred<void>()
    machine.before = method => method === 'changeMemoryEntries' ? save.promise : undefined
    await press('Save')
    const pending = tab.close()
    expect(screen.queryByRole('dialog')).toBeNull()
    save.resolve()
    expect(await pending).toBe(true)
    await idle()
    expect(card('Title')).toHaveTextContent('Text')
    await press('Edit “Title”')
    await type(screen.getByRole('textbox', { name: 'Title' }), 'Revised')
    const canceled = tab.close()
    tab.unmount()
    expect(await canceled).toBe(false)
  })

  it('protects an inline role from a target change and saves to the selected level', async () => {
    const machine = memoryMachine('a')
    machine.give('a', { title: 'Alpha' })
    const tab = await mount()
    await press('New Role…')
    const form = screen.getByRole('region', { name: 'New Role' })
    await type(within(form).getByLabelText('Name'), 'Reviewer')
    tab.setTarget({ entryId: 'a' })
    await press('Keep Editing')
    expect(within(form).getByLabelText('Name')).toHaveValue('Reviewer')
    await press('Create Role')
    expect(screen.getByRole('heading', { name: 'Reviewer' })).toBeVisible()
    await press('Edit Role…')
    await type(screen.getByLabelText('Name'), 'Draft')
    await openLevel('You')
    await press('Discard')
    expect(card('Alpha')).toBeVisible()
    expect(await tab.close()).toBe(true)
  })

  it('asks before losing import choices and returns to the list after import', async () => {
    const machine = memoryMachine('a')
    machine.programs = [{ program: AgentProvider.CLAUDE_CODE, notes: 1 }]
    machine.items = [{ itemId: 'first', title: 'First', text: 'Note', parts: 1, state: MemoryImportState.NEW, suggestedLevel: levels.user() }]
    const tab = await mount()
    await press('Import Memories…', screen.getByTestId('memory-levels'))
    const importer = screen.getByRole('region', { name: 'Import Memories' })
    const box = within(importer).getByRole('checkbox', { name: 'Import “First”' })
    fireEvent.click(box)
    const pending = tab.close()
    await press('Keep Editing')
    expect(await pending).toBe(false)
    expect(box).toBeChecked()
    await press('Import 1 Entry')
    expect(importer).not.toBeInTheDocument()
    expect(machine.requestsOf('importMemories')).toHaveLength(1)
    expect(await tab.close()).toBe(true)
  })

  it('guards the edited text before switching import programs', async () => {
    const machine = memoryMachine('a')
    machine.programs = [{ program: AgentProvider.CLAUDE_CODE, notes: 1 }, { program: AgentProvider.CODEX, notes: 1 }]
    machine.items = [{ itemId: 'a', title: 'Note', text: 'Before', parts: 1, state: MemoryImportState.NEW, suggestedLevel: levels.user() }]
    await mount()
    await press('Import Memories…')
    await press('Note')
    await type(screen.getByLabelText('Text of “Note”'), 'After')
    const choose = async () => {
      fireEvent.click(screen.getByTestId('memory-import-program-trigger'))
      await idle()
      fireEvent.click(screen.getByRole('menuitemradio', { name: /^Codex/ }))
      await idle()
    }
    await choose()
    await press('Keep Editing')
    expect(screen.getByLabelText('Text of “Note”')).toHaveValue('After')
    await choose()
    await press('Discard')
    expect(screen.getByTestId('memory-import-program-trigger')).toHaveTextContent('Codex')
    expect(machine.requestsOf('listImportableMemories')).toHaveLength(2)
  })

  it('restores history inside an entry and follows another entry in the same level', async () => {
    const machine = memoryMachine('a')
    machine.give('a', { title: 'Alpha', text: 'one' })
    machine.give('a', { title: 'Alpha', text: 'two' })
    machine.give('b', { title: 'Beta' })
    const tab = await mount({ entryId: 'a' })
    await pick('Alpha', 'History…')
    const history = within(card('Alpha')).getByRole('region', { name: 'History of “Alpha”' })
    expect(screen.queryByRole('dialog')).toBeNull()
    await press('Restore', history)
    expect(card('Alpha')).toHaveTextContent('one')
    expect(history).not.toBeInTheDocument()
    tab.setTarget({ entryId: 'b' })
    await idle()
    expect(card('Beta')).toHaveFocus()
  })

  it('focuses the same link again and can reveal a deleted entry', async () => {
    const machine = memoryMachine('a')
    machine.give('a', { title: 'Alpha' })
    machine.give('b', { title: 'Beta' }, { deleted: true })
    const tab = await mount({ entryId: 'a' })
    screen.getByLabelText('Search the memory').focus()
    tab.setTarget({ entryId: 'a' })
    await idle()
    expect(card('Alpha')).toHaveFocus()
    tab.setTarget({ entryId: 'b' })
    await idle()
    expect(card('Beta')).toHaveFocus()
  })

  it('shows versions without acknowledging the notice and restores a previous version', async () => {
    const machine = memoryMachine('a')
    machine.giveNotice('settings', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'settings', value: {} } },
    }, {
      presentTarget: { case: 'presentSettings', value: { changeId: 's2', settings: { enabled: true } } },
    }, {
      earlierVersions: [{ number: 1, restoreChangeId: 's1', differences: [{ label: 'Shared memory', oldValue: 'Off', newValue: 'On' }] }],
    })
    await mount()
    const versions = async () => {
      await press('Versions', screen.getByTestId('memory-levels'))
      fireEvent.click(screen.getByRole('menuitem', { name: 'Changed Memory Settings' }))
      await idle()
      return screen.getByRole('region', { name: 'Changed Memory Settings' })
    }
    await press('Close', await versions())
    expect(machine.notices.has('settings')).toBe(true)
    const panel = await versions()
    const restore = within(panel).getByRole('button', { name: 'Restore Version 1' })
    await waitFor(() => expect(restore).not.toHaveAttribute('aria-disabled', 'true'))
    fireEvent.click(restore)
    await idle()
    expect(machine.requestsOf('restoreMemoryNoticeTarget')).toMatchObject([{ noticeId: 'settings', version: 1 }])
    expect(panel).not.toBeInTheDocument()
  })

  it('opens a review from the level menu in compact Memory without changing the selected level', async () => {
    const machine = memoryMachine('a')
    const repo = 'github.com/acme/payments-api'
    machine.give('a', { title: 'Alpha', level: levels.repository(repo) })
    machine.giveNotice('defaults', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'launchDefaults', value: {} } },
    })
    machine.giveNotice('settings', {
      kind: MemoryNoticeKind.CHANGED,
      target: { target: { case: 'settings', value: {} } },
    }, {
      presentTarget: { case: 'presentSettings', value: { changeId: 's2', settings: { enabled: true } } },
    })
    const width = window.innerWidth
    try {
      window.innerWidth = 390
      const tab = await mount({ level: `repository:${repo}` })
      const trigger = screen.getByTestId('memory-level-trigger')
      fireEvent.click(trigger)
      await idle()
      expect(screen.getByRole('menuitemradio', { name: 'Changed Launch Defaults' })).toBeVisible()
      fireEvent.click(screen.getByRole('menuitemradio', { name: 'Changed Memory Settings' }))
      await idle()
      await press('Close', screen.getByRole('region', { name: 'Changed Memory Settings' }))
      expect(trigger).toHaveTextContent('acme/payments-api')
      expect(card('Alpha')).toBeVisible()
      expect(machine.notices.has('settings')).toBe(true)

      // Another client reviews one notice while the tab stays open.
      machine.notices.delete('settings')
      machine.position++
      await tab.push()
      fireEvent.click(trigger)
      await idle()
      expect(screen.queryByRole('menuitemradio', { name: 'Changed Memory Settings' })).toBeNull()
      expect(screen.getByRole('menuitemradio', { name: 'Changed Launch Defaults' })).toBeVisible()
    }
    finally {
      window.innerWidth = width
    }
  })

  it('opens the captured repository file and the tidying Automation without losing the selection or draft', async () => {
    const machine = memoryMachine('a')
    const directory = '/repo'
    const path = '/repo/.leapmux/conf/roles.yaml'
    machine.giveRepositoryRoles(directory, { path, repository: 'github.com/example/repo' }, [
      create(MemoryRoleViewSchema, { roleId: 'repository:Release', role: { name: 'Release', instructions: 'Write notes.' } }),
    ])
    const spec = create(AutomationSpecSchema, { name: 'Tidy', tidiesMemory: true })
    machine.tidyStatus = { spec }
    const openFile = vi.fn()
    const tidyMemory = vi.fn()
    await mount({ folder: { workerId: 'a', directory } }, { openFile, tidyMemory })
    await openLevel('Release')
    await press('Open File')
    expect(openFile).toHaveBeenCalledWith('a', path, directory)
    expect(screen.getByRole('heading', { name: 'Release' })).toBeVisible()
    await openLevel('You')
    await press('Add Entry')
    await type(screen.getByLabelText('Title'), 'Draft')
    await press('Tidy Up Regularly…')
    expect(tidyMemory).toHaveBeenCalledWith('a', spec)
    expect(screen.getByLabelText('Title')).toHaveValue('Draft')
    expect(screen.queryByRole('dialog')).toBeNull()
  })
})

describe('provideMemoryTabOpener', () => {
  it('falls back without an opener or when the shell cannot open a tab', async () => {
    const dispose = createRoot((dispose) => {
      provideMemoryTabOpener(async target => Boolean(target.entryId))
      return dispose
    })
    openMemory({ entryId: 'a' })
    await idle()
    expect(memoryTarget()).toBeUndefined()
    openMemory({ level: 'role:reviewer' })
    await idle()
    expect(memoryTarget()).toEqual({ level: 'role:reviewer' })
    closeMemory()
    dispose()
    openMemory({ entryId: 'b' })
    expect(memoryTarget()).toEqual({ entryId: 'b' })
  })

  it('ignores a late refusal when a newer request opened a tab', async () => {
    const first = deferred<boolean>()
    const dispose = createRoot((dispose) => {
      provideMemoryTabOpener(target => target.entryId === 'a' ? first.promise : Promise.resolve(true))
      return dispose
    })
    openMemory({ entryId: 'a' })
    openMemory({ entryId: 'b' })
    first.resolve(false)
    await idle()
    expect(memoryTarget()).toBeUndefined()
    dispose()
  })
})
