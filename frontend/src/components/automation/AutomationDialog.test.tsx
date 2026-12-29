import { create, toBinary } from '@bufbuild/protobuf'
import { cleanup, fireEvent, screen, waitFor, within } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentProvider, ListAvailableProvidersResponseSchema, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { AutomationSpecSchema } from '~/generated/proto/leapmux/v1/automation_pb'
import { GetMemoryTidyStatusResponseSchema } from '~/generated/proto/leapmux/v1/memory_pb'
import { GitMode } from '~/hooks/useGitModeState'
import { KEY_MRU_AGENT_PROVIDERS, KEY_MRU_LAUNCHER_MODELS, localStorageGet, setStorageAccountForTests } from '~/lib/browserStorage'
import { deferred } from '~/test-support/async'
import { addEvent, automationSpec, checkEvent, form, idle, pickGitMode, press, renderAutomationForm, saveButton, timeEvent, type } from '~/test-support/automationForm'
import { automationWorkerRpc, REPOSITORY } from '~/test-support/automationWorker'
import { menuTriggerText, pickMenuValue } from '~/test-support/menu'
import { catalogWith } from '~/test-support/roles'
import { reasonOf } from '~/test-support/tooltipReason'
import '~/components/chat/providers'

const { showInfoToast } = vi.hoisted(() => ({ showInfoToast: vi.fn((..._args: unknown[]) => () => {}) }))
vi.mock('~/components/common/Toast', async importOriginal => ({ ...await importOriginal<object>(), showInfoToast }))
vi.mock('~/api/workerRpc', async () => (await import('~/test-support/automationWorker')).automationWorkerRpc)
const { AutomationDialog } = await import('./AutomationDialog')
const open = (setup?: Parameters<typeof renderAutomationForm>[1]) => renderAutomationForm(AutomationDialog, setup)

/** Longer than the exit animation of a dialog. */
async function exit() {
  await new Promise(resolve => setTimeout(resolve, 400))
  await idle()
}
async function escape(dialog: HTMLElement) {
  fireEvent(dialog, new Event('cancel', { cancelable: true }))
  await exit()
}
const question = () => screen.queryByRole('dialog', { name: 'Discard Your Changes' })
const name = () => within(form()).getByLabelText('Name')
const instruction = () => form().querySelector<HTMLElement>('[data-testid="automation-text-editor"] .ProseMirror')!
async function write(text: string) {
  const paragraph = instruction().querySelector('p')!
  paragraph.textContent = text
  await idle()
}

beforeEach(() => setStorageAccountForTests('user-1'))
afterEach(() => {
  cleanup()
  vi.clearAllMocks()
})

describe('AutomationDialog for a new Automation', () => {
  it('starts without an event, and says what is missing, one after the other', async () => {
    await open()
    expect(within(form()).getByRole('heading', { name: 'New Automation' })).toBeVisible()
    expect(saveButton()).toHaveTextContent('Create Automation')
    expect(reasonOf(saveButton())).toBe('Add an event first.')
    await addEvent('Check')
    expect(reasonOf(saveButton())).toBe('Give the Automation a name.')
    await type(name(), 'Disk space')
    expect(reasonOf(saveButton())).toBe('Give the check a title.')
    await type(within(form()).getByLabelText('Title'), 'The disk is full')
    expect(reasonOf(saveButton())).toBe('Write the command of the check.')
    await type(within(form()).getByLabelText('Command'), 'df -Pk /')
    expect(reasonOf(saveButton())).toBe('Write an instruction.')
    await write('Find out what fills the disk.')
    expect(saveButton()).toBeEnabled()
  })

  it('saves what the user chose, and leaves the rest open', async () => {
    const { onSave, onClose } = await open()
    await addEvent('Check')
    await type(name(), 'Disk space')
    await type(within(form()).getByLabelText('Title'), 'The disk is full')
    await type(within(form()).getByLabelText('Command'), 'df -Pk /')
    await write('Find out what fills the disk.')
    fireEvent.click(saveButton())
    await idle()
    expect(onSave).toHaveBeenCalledOnce()
    const [{ automationId, workerId, expectedRevision, spec }] = onSave.mock.calls[0]!
    expect({ workerId, expectedRevision }).toEqual({ workerId: 'w-1', expectedRevision: 0n })
    expect(automationId).not.toBe('')
    expect(spec).toMatchObject({
      name: 'Disk space',
      instruction: 'Find out what fills the disk.',
      runLimitMs: 7_200_000n,
      notifyWhenDone: false,
      events: [{ eventId: '', title: 'The disk is full', kind: { case: 'check', value: { command: 'df -Pk /', shell: '', intervalSeconds: 300 } } }],
      launch: {
        agentProvider: AgentProvider.CLAUDE_CODE,
        workingDir: REPOSITORY,
        options: {},
        permissionPreset: PermissionPresetKind.UNSPECIFIED,
        gitSetup: { mode: { case: 'createWorktree', value: { branch: 'automation/disk-space', baseBranch: 'refs/remotes/origin/main' } } },
      },
    })
    expect(spec.onlyIf).toBeUndefined()
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('changes no choice that the launcher remembers', async () => {
    const { onSave } = await open({ start: { workerId: 'w-1', workingDir: REPOSITORY, spec: automationSpec() } })
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    fireEvent.click(screen.getByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-haiku`))
    await idle()
    fireEvent.click(saveButton())
    await idle()
    expect(onSave.mock.calls[0]![0].spec.launch).toMatchObject({ options: { model: 'haiku' }, permissionPreset: PermissionPresetKind.SMART })
    expect(localStorageGet(KEY_MRU_LAUNCHER_MODELS)).toBeUndefined()
    expect(localStorageGet(KEY_MRU_AGENT_PROVIDERS)).toBeUndefined()
  })

  it('accepts prepared values, and does not ask before it drops them', async () => {
    const { onClose, onSave } = await open({ start: { workerId: 'w-1', spec: automationSpec({ launch: { scratch: true }, events: [timeEvent({ expression: 'mon 09:00' })] }) } })
    expect(name()).toHaveValue('Watch payments-api')
    expect(saveButton()).toBeEnabled()
    await press('Cancel')
    expect(question()).toBeNull()
    expect(onClose).toHaveBeenCalledOnce()
    fireEvent.click(saveButton())
    await idle()
    expect(onSave.mock.calls[0]![0].spec).toMatchObject({ launch: { scratch: true }, events: [{ kind: { value: { expression: 'mon 09:00' } } }] })
  })

  it('shows the machine only for an account with several ones', async () => {
    const { change } = await open()
    expect(screen.getByTestId('worker-select-menu-trigger')).toBeEnabled()
    await change({ machines: [{ id: 'w-1', name: 'mac-mini', online: true }] })
    expect(screen.queryByTestId('worker-select-menu-trigger')).toBeNull()
  })

  it('saves on the machine that the user selects', async () => {
    const { onSave } = await open({ start: { workerId: 'w-1', workingDir: REPOSITORY, spec: automationSpec() } })
    pickMenuValue('worker-select-menu', 'w-2')
    await idle()
    // The other machine starts with its own folder, which is no repository.
    expect(onSave).not.toHaveBeenCalled()
    fireEvent.click(saveButton())
    await idle()
    expect(onSave.mock.calls[0]![0]).toMatchObject({ workerId: 'w-2', spec: { launch: { workingDir: '/home/kim' } } })
    expect(onSave.mock.calls[0]![0].spec.launch!.gitSetup).toBeUndefined()
  })

  it('offers the setup of a machine while none is online', async () => {
    await open({ machines: [{ id: 'w-1', name: 'mac-mini', online: false }] })
    expect(screen.queryByTestId('launcher-context-bar')).toBeNull()
    expect(within(form()).getByRole('button', { name: /Register|Set Up|Refresh/ })).toBeInTheDocument()
    expect(saveButton()).toBeDisabled()
  })
})

describe('AutomationDialog for a stored Automation', () => {
  it('shows the stored values, and closes without a save when nothing changed', async () => {
    const { onSave, onClose } = await open({ spec: automationSpec() })
    expect(within(form()).getByRole('heading', { name: 'Edit Watch payments-api' })).toBeVisible()
    expect(name()).toHaveValue('Watch payments-api')
    expect(instruction()).toHaveTextContent('Find the cause.')
    expect(screen.getByLabelText('Branch prefix')).toHaveValue('automation/watch')
    expect(screen.getByTestId('worker-select-menu-trigger')).toBeDisabled()
    expect(reasonOf(screen.getByTestId('worker-select-menu-trigger'))).toBe('An Automation stays on its machine.')
    await press('Save')
    expect(onSave).not.toHaveBeenCalled()
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('keeps every byte beside the change of the user', async () => {
    const spec = automationSpec({
      launch: { agentProvider: AgentProvider.CLAUDE_CODE, workingDir: REPOSITORY, roleId: 'on-call', permissionPreset: PermissionPresetKind.SMART, options: { model: 'opus' }, gitSetup: { mode: { case: 'checkoutBranch', value: 'refs/heads/main' } } },
      events: [checkEvent(), timeEvent({ expression: 'fri,mon 08:05' })],
      onlyIf: { command: 'true', shell: 'bash' },
      instruction: 'Find the cause.\n',
    })
    const { onSave } = await open({ spec })
    await type(name(), 'Other')
    await press('Save')
    const saved = onSave.mock.calls[0]![0]
    expect(saved).toMatchObject({ automationId: 'a-1', workerId: 'w-1', expectedRevision: 3n })
    expect(toBinary(AutomationSpecSchema, saved.spec)).toEqual(toBinary(AutomationSpecSchema, { ...spec, name: 'Other' }))
  })

  it('keeps the values of a later version out of the open form', async () => {
    const spec = automationSpec()
    const { change } = await open({ spec })
    await type(name(), 'Mine')
    await change({ edited: { automationId: 'a-1', name: 'Theirs', workerId: 'w-1', workspaceId: 'ws-1', stored: { kind: 'loaded', spec: automationSpec({ name: 'Theirs' }), revision: 4n } } })
    expect(name()).toHaveValue('Mine')
  })

  it('shows the program that a spec without one starts', async () => {
    const { onSave } = await open({ spec: automationSpec({ launch: { workingDir: REPOSITORY } }) })
    expect(screen.getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Claude Code')
    await type(name(), 'Other')
    await press('Save')
    expect(onSave.mock.calls[0]![0].spec.launch!.agentProvider, 'the program is still the one of the machine').toBe(AgentProvider.UNSPECIFIED)
  })

  it('says that it reads the Automation, and then shows it', async () => {
    const edited = { automationId: 'a-1', name: 'Watch payments-api', workerId: 'w-1', workspaceId: 'ws-1' }
    const { change } = await open({ edited: { ...edited, stored: { kind: 'loading' } } })
    expect(within(form()).getByRole('status')).toHaveTextContent('Reading the Automation…')
    expect(within(form()).getByRole('button', { name: 'Save' })).toBeDisabled()
    await change({ edited: { ...edited, stored: { kind: 'loaded', spec: automationSpec(), revision: 3n } } })
    expect(name()).toHaveValue('Watch payments-api')
  })

  it('offers another try when the machine gives no answer', async () => {
    const onRetry = vi.fn()
    await open({ edited: { automationId: 'a-1', name: 'Watch', workerId: 'w-1', workspaceId: 'ws-1', stored: { kind: 'failed', reason: 'The machine did not answer.', onRetry } } })
    expect(within(form()).getByRole('alert')).toHaveTextContent('The machine did not answer.')
    await press('Retry')
    expect(onRetry).toHaveBeenCalledOnce()
  })

  it('turns every field off while the machine is offline, and keeps the values', async () => {
    const machine = (online: boolean) => [{ id: 'w-1', name: 'mac-mini', online }]
    const { change } = await open({ spec: automationSpec(), machines: machine(true) })
    await type(name(), 'Mine')
    await change({ machines: machine(false) })
    expect(screen.getByText('mac-mini is offline. You can change this Automation when it is back.')).toBeVisible()
    expect(name()).toBeDisabled()
    expect(within(form()).getByRole('button', { name: 'Change…' })).toBeDisabled()
    expect(within(form()).getByTestId('automation-add-event')).toBeDisabled()
    expect(instruction()).toHaveAttribute('contenteditable', 'false')
    expect(screen.getByTestId('git-mode-trigger'), 'the launcher stays').toBeInTheDocument()
    expect(saveButton()).toBeDisabled()
    await change({ machines: machine(true) })
    expect(name()).toHaveValue('Mine')
    expect(saveButton()).toBeEnabled()
  })

  it('says only that the machine is offline when nobody could read the Automation', async () => {
    await open({ edited: { automationId: 'a-1', name: 'Watch', workerId: 'w-1', workspaceId: 'ws-1', stored: { kind: 'loading' } }, machines: [{ id: 'w-1', name: 'mac-mini', online: false }] })
    expect(within(form()).getByRole('alert')).toHaveTextContent('mac-mini is offline.')
    expect(screen.queryByText(/Reading the Automation/)).toBeNull()
  })
})

describe('the keyboard of the form', () => {
  it.each(['enter-sends', 'cmd-enter-sends'] as const)('adds a line with Enter and saves with Cmd/Ctrl+Enter, with the preference %s', async (enterKeyMode) => {
    const { onSave } = await open({ spec: automationSpec(), enterKeyMode })
    await type(name(), 'Other')
    fireEvent.keyDown(instruction(), { key: 'Enter', keyCode: 13, bubbles: true, cancelable: true })
    await idle()
    expect(onSave).not.toHaveBeenCalled()
    expect(instruction().querySelectorAll('p').length, 'a new line').toBeGreaterThan(1)
    fireEvent.keyDown(instruction(), { key: 'Enter', keyCode: 13, ctrlKey: true, bubbles: true, cancelable: true })
    await idle()
    expect(onSave).toHaveBeenCalledOnce()
  })

  it.each(['Name', 'Command', 'Branch prefix'])('saves with Cmd/Ctrl+Enter in the field %s, and never with Enter', async (label) => {
    const { onSave } = await open({ spec: automationSpec() })
    await type(name(), 'Other')
    const field = within(form()).getByLabelText(label)
    const isStopped = !fireEvent.keyDown(field, { key: 'Enter', bubbles: true, cancelable: true })
    // A browser submits the form around a text field. In a command, Enter adds a line.
    expect(isStopped).toBe(label !== 'Command')
    await idle()
    expect(onSave).not.toHaveBeenCalled()
    fireEvent.keyDown(field, { key: 'Enter', metaKey: true, bubbles: true, cancelable: true })
    await idle()
    expect(onSave).toHaveBeenCalledOnce()
  })

  it('leaves Escape in the instruction to the dialog', async () => {
    await open()
    expect(fireEvent.keyDown(instruction(), { key: 'Escape', keyCode: 27, bubbles: true, cancelable: true }), 'the editor does not cancel the key').toBe(true)
  })

  it('does not save with the key while something is missing, or in a dialog above it', async () => {
    const { onSave } = await open({ spec: automationSpec() })
    await type(name(), '')
    fireEvent.keyDown(name(), { key: 'Enter', ctrlKey: true, bubbles: true, cancelable: true })
    await type(name(), 'Other')
    await press('Change…')
    const options = screen.getByTestId('automation-options-dialog')
    fireEvent.keyDown(within(options).getByLabelText('Only if'), { key: 'Enter', ctrlKey: true, bubbles: true, cancelable: true })
    await idle()
    expect(screen.queryByTestId('automation-options-dialog'), 'the key means Done there').toBeNull()
    expect(onSave).not.toHaveBeenCalled()
  })
})

describe('an instruction that starts with a slash', () => {
  const sentence = () => screen.queryByText('A slash command does not run here. The agent reads it as text, and it can use the skill by itself.')

  it.each(['/deep-review', '\n  /deep-review the last change'])('gets a sentence below the field: %j', async (text) => {
    await open({ spec: automationSpec({ instruction: text }) })
    expect(sentence()).toBeVisible()
    expect(instruction().getAttribute('aria-describedby')).toBe(sentence()!.parentElement!.id)
    expect(saveButton()).toBeEnabled()
    await write('Review the last change.')
    // The editor reports a text after a pause.
    await waitFor(() => expect(sentence()).toBeNull())
  })

  it('is only one that starts with it', async () => {
    await open({ spec: automationSpec({ instruction: 'Use /deep-review.' }) })
    expect(sentence()).toBeNull()
  })
})

describe('the end of the form', () => {
  const ways: [string, () => Promise<void>][] = [
    ['Cancel', () => press('Cancel')],
    ['the close button', async () => {
      await press('Close')
      await exit()
    }],
    ['Escape', () => escape(form())],
    ['a click beside the dialog', async () => {
      vi.spyOn(form(), 'getBoundingClientRect').mockReturnValue(new DOMRect(100, 100, 400, 400))
      fireEvent.pointerDown(form(), { clientX: 5, clientY: 5 })
      fireEvent.click(form(), { clientX: 5, clientY: 5 })
      await exit()
    }],
  ]

  it.each(ways)('asks before it drops a change: %s', async (_way, close) => {
    const { onClose } = await open({ spec: automationSpec() })
    await type(name(), 'Other')
    await close()
    expect(question()).toHaveTextContent('You did not save your changes yet.')
    expect(onClose).not.toHaveBeenCalled()
    fireEvent.click(within(question()!).getByRole('button', { name: 'Keep Editing' }))
    await exit()
    expect(name()).toHaveValue('Other')
    await close()
    fireEvent.click(within(question()!).getByRole('button', { name: 'Discard' }))
    await exit()
    expect(onClose).toHaveBeenCalledOnce()
  })

  it.each(ways)('closes at once without a change: %s', async (_way, close) => {
    const { onClose } = await open({ spec: automationSpec() })
    await close()
    expect(question()).toBeNull()
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('does not ask for a new form that the launcher filled by itself, or for a text that the user typed back', async () => {
    const { onClose } = await open()
    await type(name(), 'x')
    await type(name(), '')
    await press('Cancel')
    expect(question()).toBeNull()
    expect(onClose).toHaveBeenCalledOnce()
  })

  it.each([
    ['the instruction', () => write('Other')],
    ['the branch prefix', () => type(screen.getByLabelText('Branch prefix'), 'other')],
    ['the Git mode', () => pickGitMode(GitMode.Current)],
    ['the role', async () => pickMenuValue('launcher-role', 'on-call')],
    ['Scratch', async () => void fireEvent.click(screen.getByTestId('launcher-scratch'))],
    ['an event', () => press('Remove Event')],
  ])('asks after a change of %s', async (_what, change) => {
    const { onClose } = await open({ spec: automationSpec() })
    await change()
    await idle()
    await press('Cancel')
    expect(question()).toBeVisible()
    expect(onClose).not.toHaveBeenCalled()
  })
})

describe('the answer of a save', () => {
  it('keeps the form closed for changes while the save runs', async () => {
    const answer = deferred<{ kind: 'saved' }>()
    const { onClose } = await open({ spec: automationSpec(), onSave: () => answer.promise })
    await type(name(), 'Other')
    await press('Save')
    expect(name()).toBeDisabled()
    expect(saveButton()).toBeDisabled()
    expect(form()).toHaveAttribute('data-busy')
    await escape(form())
    expect(question(), 'a save that runs cannot be dropped').toBeNull()
    answer.resolve({ kind: 'saved' })
    await idle()
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('shows each fault below its control, until the user changes this control', async () => {
    const spec = automationSpec({ events: [checkEvent(), checkEvent({}, 'Other', 'e-2')] })
    const { onSave, onClose } = await open({ spec })
    onSave.mockResolvedValue({ kind: 'refused', faults: [
      { field: 'name', text: 'The name is taken.' },
      { field: 'events[1].every', text: 'The interval is 30 seconds.' },
      { field: 'events[1].shell', text: 'This machine has no zsh.' },
      { field: 'agent.working_dir', text: 'The folder does not exist.' },
      { field: 'agent.worktree', text: 'The prefix is not possible.' },
      { field: 'stop_after', text: 'The time limit is too long.' },
      { field: 'instruction', text: 'The instruction is not possible.' },
      { field: 'something_new', text: 'Something else is wrong.' },
    ] })
    await type(name(), 'Other')
    await press('Save')
    expect(onClose).not.toHaveBeenCalled()
    const [first, second] = screen.getAllByTestId('automation-event-check')
    expect(within(first!).queryByRole('alert')).toBeNull()
    expect(within(second!).getByLabelText('Command'), 'the event with the fault opens').toBeInTheDocument()
    const interval = within(second!).getByTestId('automation-check-interval-trigger')
    expect(document.getElementById(interval.getAttribute('aria-describedby')!)).toHaveTextContent('The interval is 30 seconds.')
    expect(within(second!).getByText('This machine has no zsh.')).toBeVisible()
    expect(document.getElementById(name().getAttribute('aria-describedby')!)).toHaveTextContent('The name is taken.')
    const prefix = screen.getByLabelText('Branch prefix')
    expect(document.getElementById(prefix.getAttribute('aria-describedby')!)).toHaveTextContent('The prefix is not possible.')
    for (const text of ['The folder does not exist.', 'The time limit is too long.', 'The instruction is not possible.', 'Something else is wrong.'])
      expect(screen.getByText(text)).toBeInTheDocument()
    expect(saveButton(), 'the machine can accept the same values later').toBeEnabled()

    await type(name(), 'Third')
    expect(screen.queryByText('The name is taken.')).toBeNull()
    pickMenuValue('automation-check-interval', '60')
    await idle()
    expect(screen.queryByText('The interval is 30 seconds.')).toBeNull()
    expect(screen.getByText('This machine has no zsh.')).toBeVisible()
    fireEvent.click(within(first!).getByRole('button', { name: 'Remove Event' }))
    await idle()
    expect(screen.getByText('This machine has no zsh.'), 'the fault stays at its event').toBeVisible()
    await type(prefix, 'automation/other')
    expect(screen.queryByText('The prefix is not possible.')).toBeNull()
    await write('Other text')
    // The editor reports a text after a pause.
    await waitFor(() => expect(screen.queryByText('The instruction is not possible.')).toBeNull())
  })

  it('gives the focus to the first field with a fault, in the order of the form', async () => {
    const spec = automationSpec({ events: [timeEvent(), checkEvent({}, 'Other', 'e-2')] })
    const { onSave } = await open({ spec })
    const refuse = async (...fields: string[]) => {
      onSave.mockResolvedValueOnce({ kind: 'refused', faults: fields.map(field => ({ field, text: 'It is wrong.' })) })
      await type(name(), `Try ${onSave.mock.calls.length}`)
      await press('Save')
      return document.activeElement
    }
    expect(await refuse('stop_after', 'name', 'something_new')).toBe(name())
    expect(screen.queryByTestId('automation-options-dialog')).toBeNull()
    expect(await refuse('agent.working_dir', 'events[1].shell')).toBe(within(form()).getByTestId('shell-select-menu-trigger'))
    expect(await refuse('events[0].time')).toBe(within(form()).getByLabelText('Time'))
    expect(await refuse('stop_after', 'instruction')).toBe(instruction())
    expect(await refuse('agent.worktree')).toBe(screen.getByLabelText('Branch prefix'))
    // The chips of the launcher cannot show a fault, so the text of the fault has the focus.
    expect(await refuse('agent.working_dir')).toHaveTextContent('It is wrong.')
  })

  it('opens the options of the runs for a fault that stands only there', async () => {
    const { onSave } = await open({ spec: automationSpec({ onlyIf: { command: 'true' } }) })
    onSave.mockResolvedValueOnce({ kind: 'refused', faults: [{ field: 'only_if', text: 'The condition is wrong.' }] })
    await type(name(), 'Other')
    await press('Save')
    const options = screen.getByTestId('automation-options-dialog')
    const field = within(options).getByLabelText('Only if')
    expect(field).toHaveFocus()
    expect(document.getElementById(field.getAttribute('aria-describedby')!)).toHaveTextContent('The condition is wrong.')
  })

  it('writes a fault of the Worker as a sentence', async () => {
    const { onSave } = await open({ spec: automationSpec({ events: [timeEvent({ expression: '0 99 * * *' })] }) })
    onSave.mockResolvedValueOnce({ kind: 'refused', faults: [{ field: 'events[0].time', text: '"99" is not a value for the hour: use 0 to 23' }, { field: '', text: 'nothing is possible' }] })
    await type(name(), 'Other')
    await press('Save')
    expect(screen.getByText('"99" is not a value for the hour: use 0 to 23.')).toBeInTheDocument()
    expect(screen.getByText('Nothing is possible.'), 'a fault without a field stands above the buttons').toBeInTheDocument()
  })

  it('shows an error and keeps the form, and the next save has the same ID', async () => {
    const { onSave, onClose } = await open({ start: { workerId: 'w-1', workingDir: REPOSITORY, spec: automationSpec() } })
    onSave.mockRejectedValueOnce(new Error('The machine did not answer.'))
    fireEvent.click(saveButton())
    await idle()
    expect(screen.getByText('The machine did not answer.')).toBeVisible()
    expect(onClose).not.toHaveBeenCalled()
    fireEvent.click(saveButton())
    await idle()
    expect(onSave.mock.calls[1]![0].automationId).toBe(onSave.mock.calls[0]![0].automationId)
    expect(onClose).toHaveBeenCalledOnce()
  })
})

describe('two devices that edit one Automation', () => {
  const theirs = automationSpec({ events: [checkEvent({ intervalSeconds: 60 })], launch: { ...automationSpec().launch!, permissionPreset: PermissionPresetKind.BYPASS } })

  async function conflict() {
    const view = await open({ spec: automationSpec() })
    view.onSave.mockResolvedValueOnce({ kind: 'conflict', present: { spec: theirs, revision: 9n } })
    await type(name(), 'Mine')
    await press('Save')
    return view
  }

  it('says what the other one changed', async () => {
    const { onClose } = await conflict()
    expect(screen.getByText('Somebody changed this Automation while you edited it.')).toBeVisible()
    expect(screen.getByText('Their version: every minute in place of every 5 minutes, and the mode Bypass.')).toBeVisible()
    const buttons = within(form()).getAllByRole('button').map(button => button.textContent).filter(Boolean)
    expect(buttons.slice(-3)).toEqual(['Cancel', 'Show Their Version', 'Save Mine'])
    await press('Cancel')
    expect(question(), 'the change of the user is not saved').toBeVisible()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('saves the own version over the other one', async () => {
    const { onSave, onClose } = await conflict()
    await press('Save Mine')
    expect(onSave.mock.calls[1]![0]).toMatchObject({ expectedRevision: 9n, spec: { name: 'Mine', events: [{ kind: { value: { intervalSeconds: 300 } } }] } })
    expect(onSave.mock.calls[1]![0].spec).toEqual(onSave.mock.calls[0]![0].spec)
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('shows the other version in the form, and an undo brings the own one back', async () => {
    const { onSave } = await conflict()
    await press('Show Their Version')
    expect(name()).toHaveValue('Watch payments-api')
    expect(menuTriggerText('automation-check-interval')).toBe('1 minute')
    expect(screen.getByTestId('launcher-mode-trigger')).toHaveTextContent('Bypass')
    const [text, action] = showInfoToast.mock.calls[0] as [string, { label: string, run: () => void }]
    expect({ text, label: action.label }).toEqual({ text: 'The form shows their version now.', label: 'Undo' })
    action.run()
    await idle()
    expect(name()).toHaveValue('Mine')
    expect(menuTriggerText('automation-check-interval')).toBe('5 minutes')
    await press('Save')
    expect(onSave.mock.calls[1]![0], 'the user did not accept their version, so the next save asks again').toMatchObject({ expectedRevision: 3n, spec: { name: 'Mine' } })
  })

  it('saves a change of the other version over this version', async () => {
    const { onSave } = await conflict()
    await press('Show Their Version')
    await type(name(), 'Both')
    await press('Save')
    expect(onSave.mock.calls[1]![0]).toMatchObject({ expectedRevision: 9n, spec: { name: 'Both', events: [{ kind: { value: { intervalSeconds: 60 } } }], launch: { permissionPreset: PermissionPresetKind.BYPASS } } })
  })
})

describe('the options of the runs', () => {
  it('stand in one line, and the condition in another one', async () => {
    const { onSave } = await open({ spec: automationSpec() })
    const line = () => screen.getByTestId('automation-run-options')
    expect(line()).toHaveTextContent('Stops after 2 hours · quiet at the end')
    expect(screen.queryByTestId('automation-condition')).toBeNull()
    await press('Change…')
    const options = screen.getByTestId('automation-options-dialog')
    await type(within(options).getByLabelText('Only if'), 'prs=$(gh pr list) || exit 2\n[ -n "$prs" ]')
    pickMenuValue('automation-run-limit', '1800000')
    fireEvent.click(within(options).getByRole('radio', { name: 'Tell Me' }))
    await press('Done', options)
    expect(line()).toHaveTextContent('Stops after 30 minutes · tells you at the end')
    expect(screen.getByTestId('automation-condition')).toHaveTextContent('Only ifprs=$(gh pr list) || exit 2 …')
    await press('Save')
    expect(onSave.mock.calls[0]![0].spec).toMatchObject({ onlyIf: { command: 'prs=$(gh pr list) || exit 2\n[ -n "$prs" ]', shell: '' }, runLimitMs: 1_800_000n, notifyWhenDone: true })
  })
})

describe('the shells of the machine', () => {
  it('load once for three checks and the condition', async () => {
    await open({ spec: automationSpec({ events: [checkEvent(), checkEvent({}, 'b', 'e-2'), checkEvent({}, 'c', 'e-3')] }) })
    for (const button of screen.getAllByRole('button', { name: 'Edit Event' }))
      fireEvent.click(button)
    await press('Change…')
    expect(automationWorkerRpc.workerTerminal.listAvailableShells).toHaveBeenCalledOnce()
  })

  it('do not load for a form without a command', async () => {
    await open({ spec: automationSpec({ events: [timeEvent()] }) })
    expect(automationWorkerRpc.workerTerminal.listAvailableShells).not.toHaveBeenCalled()
  })
})

describe('tidy up regularly form', () => {
  it('shows the minimum condition, live counts, and rights box without triggering Discard when closed unchanged', async () => {
    const tidySpec = automationSpec({
      name: 'Tidy up the memory',
      tidiesMemory: true,
      events: [timeEvent()],
      launch: { scratch: true, workingDir: '', agentProvider: AgentProvider.CLAUDE_CODE, permissionPreset: PermissionPresetKind.SMART },
    })
    const { onClose } = await open({
      start: { workerId: 'mac-mini', spec: tidySpec },
      machines: [{ id: 'mac-mini', name: 'mac-mini', online: true }, { id: 'win-box', name: 'win-box', online: true, os: 'windows' }],
    })
    expect(screen.getByTestId('automation-next-run')).toHaveTextContent('A run starts only when at least 10 entries changed since the last tidying.')
    expect(screen.getByTestId('automation-tidy-counts')).toHaveTextContent('Now: 23 changed entries in 6 levels, 1 run.')
    expect(screen.getByTestId('automation-tidy-rights')).toHaveTextContent(
      'Its agent can change the entries of every level except the workspaces, when the run looks at them. It can read the committed files of your repositories on this machine. mac-mini has a folder of 5 of your 7 repositories.',
    )

    // Closing unchanged does not ask to discard.
    await press('Cancel')
    expect(question()).toBeNull()
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('shows the Windows sentence when the selected machine runs Windows and stays usable when status fails', async () => {
    automationWorkerRpc.workerMemory.getMemoryTidyStatus.mockRejectedValueOnce(new Error('offline'))
    const tidySpec = automationSpec({
      name: 'Tidy up the memory',
      tidiesMemory: true,
      events: [timeEvent()],
      launch: { scratch: true, workingDir: '', agentProvider: AgentProvider.CLAUDE_CODE, permissionPreset: PermissionPresetKind.SMART },
    })
    await open({
      start: { workerId: 'win-box', spec: tidySpec },
      machines: [{ id: 'win-box', name: 'win-box', online: true, os: 'windows' }],
    })
    expect(screen.queryByTestId('automation-tidy-counts')).toBeNull()
    expect(screen.getByTestId('automation-tidy-rights')).toHaveTextContent('On Windows, the agent asks before each command, except with Bypass permissions.')
    expect(saveButton()).toBeEnabled()
  })

  it('reloads tidy status and updates counts and machine notes when switching machines', async () => {
    automationWorkerRpc.workerMemory.getMemoryTidyStatus
      .mockResolvedValueOnce(create(GetMemoryTidyStatusResponseSchema, {
        changedEntries: 23,
        changedLevels: 6,
        runs: 1,
        repositories: 7,
        repositoriesWithFolder: 5,
        minChanges: 10,
      }))
      .mockResolvedValueOnce(create(GetMemoryTidyStatusResponseSchema, {
        changedEntries: 14,
        changedLevels: 3,
        runs: 2,
        repositories: 7,
        repositoriesWithFolder: 2,
        minChanges: 10,
      }))
    const tidySpec = automationSpec({
      name: 'Tidy up the memory',
      tidiesMemory: true,
      events: [timeEvent()],
      launch: { scratch: true, workingDir: '', agentProvider: AgentProvider.CLAUDE_CODE, permissionPreset: PermissionPresetKind.SMART },
    })
    await open({
      start: { workerId: 'mac-mini', spec: tidySpec },
      machines: [
        { id: 'mac-mini', name: 'mac-mini', online: true },
        { id: 'win-box', name: 'win-box', online: true, os: 'windows' },
      ],
    })
    expect(screen.getByTestId('automation-tidy-counts')).toHaveTextContent('Now: 23 changed entries in 6 levels, 1 run.')
    expect(screen.getByTestId('automation-tidy-rights')).toHaveTextContent('mac-mini has a folder of 5 of your 7 repositories.')
    expect(screen.getByTestId('automation-tidy-rights')).not.toHaveTextContent('On Windows')

    pickMenuValue('worker-select-menu', 'win-box')
    await idle()

    expect(automationWorkerRpc.workerMemory.getMemoryTidyStatus).toHaveBeenLastCalledWith('win-box', {})
    expect(screen.getByTestId('automation-tidy-counts')).toHaveTextContent('Now: 14 changed entries in 3 levels, 2 runs.')
    expect(screen.getByTestId('automation-tidy-rights')).toHaveTextContent('win-box has a folder of 2 of your 7 repositories.')
    expect(screen.getByTestId('automation-tidy-rights')).toHaveTextContent('On Windows, the agent asks before each command, except with Bypass permissions.')
  })

  it('shows the Command Code warning when Command Code is selected', async () => {
    automationWorkerRpc.workerAgent.listAvailableProviders.mockResolvedValueOnce(
      create(ListAvailableProvidersResponseSchema, {
        providers: [
          catalogWith(AgentProvider.CLAUDE_CODE, { model: ['opus'], permissionMode: ['default', 'auto', 'bypass'] }),
          catalogWith(AgentProvider.COMMAND_CODE, { model: ['cmdc'], permissionMode: ['default', 'bypass'] }),
        ],
      }),
    )
    const tidySpec = automationSpec({
      name: 'Tidy up the memory',
      tidiesMemory: true,
      events: [timeEvent()],
      launch: { scratch: true, workingDir: '', agentProvider: AgentProvider.CLAUDE_CODE, permissionPreset: PermissionPresetKind.SMART },
    })
    await open({
      start: { workerId: 'mac-mini', spec: tidySpec },
      machines: [{ id: 'mac-mini', name: 'mac-mini', online: true }],
    })
    expect(screen.getByTestId('automation-tidy-rights')).not.toHaveTextContent('Command Code can change the memory only with Bypass permissions.')

    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    fireEvent.click(screen.getByTestId(`agent-provider-option-${AgentProvider.COMMAND_CODE}`))
    await idle()

    expect(screen.getByTestId('automation-tidy-rights')).toHaveTextContent('Command Code can change the memory only with Bypass permissions.')
  })

  it('preserves tidies_memory when editing and saving a stored tidy Automation', async () => {
    const tidySpec = automationSpec({
      name: 'Tidy up the memory',
      tidiesMemory: true,
      events: [timeEvent()],
      launch: { scratch: true, workingDir: '', agentProvider: AgentProvider.CLAUDE_CODE, permissionPreset: PermissionPresetKind.SMART },
    })
    const { onSave } = await open({ spec: tidySpec })
    await type(name(), 'Tidy up weekly')
    await press('Save')
    expect(onSave).toHaveBeenCalledOnce()
    expect(onSave.mock.calls[0]![0].spec).toMatchObject({
      name: 'Tidy up weekly',
      tidiesMemory: true,
    })
  })
})
