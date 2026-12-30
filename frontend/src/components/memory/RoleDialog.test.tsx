import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AvailableAgentProviderSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { Code } from '@connectrpc/connect'
import { cleanup, fireEvent, screen, within } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentProvider, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { KEY_MRU_AGENT_PROVIDERS, KEY_MRU_LAUNCHER_MODELS, localStorageGet, localStorageSet, setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { deferred } from '~/test-support/async'
import { levels, memoryMachine, memoryMachines, memoryWorkerRpc, refused } from '~/test-support/fakeMemoryWorker'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { idle, press, renderMemoryView, type } from '~/test-support/memoryView'
import { pointerEvent } from '~/test-support/pointer'

const { showInfoToast, showWarnToast, showWarnToastWithLoggedCause } = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn(), showWarnToastWithLoggedCause: vi.fn() }))
vi.mock('~/components/common/Toast', async importOriginal => ({ ...await importOriginal<object>(), showInfoToast, showWarnToast, showWarnToastWithLoggedCause }))
vi.mock('~/stores/workerInfo.store', () => ({ workerInfoStore: { getName: (id: string) => id } }))
// oxlint-disable-next-line eslint/no-use-before-define -- The dialog asks for the agents after the module ran.
vi.mock('~/api/workerRpc', () => memoryWorkerRpc(() => PROVIDERS))
const { MemoryDialog } = await import('./MemoryDialog')
const { createMemoryStore } = await import('~/stores/memory.store')
const parts = { MemoryDialog, createMemoryStore }

const EFFORT = (...ids: string[]) => ({ id: 'effort', label: 'Effort', mutable: true, options: ids.map(id => ({ id, name: id[0]!.toUpperCase() + id.slice(1) })) })
const CLAUDE: MessageInitShape<typeof AvailableAgentProviderSchema> = {
  provider: AgentProvider.CLAUDE_CODE,
  optionGroups: [
    { id: 'model', label: 'Model', mutable: true, currentValue: 'opus', options: [{ id: 'opus', name: 'Opus', subGroups: [EFFORT('low', 'high')] }, { id: 'haiku', name: 'Haiku', subGroups: [EFFORT('low')] }] },
    EFFORT('low', 'high'),
    { id: 'permissionMode', label: 'Permission Mode', mutable: true, options: [{ id: 'default', name: 'Default' }, { id: 'auto', name: 'Auto' }] },
  ],
  permissionPresets: [{ kind: PermissionPresetKind.SMART, options: { permissionMode: 'auto' } }],
}
const CODEX_PROVIDER: MessageInitShape<typeof AvailableAgentProviderSchema> = {
  provider: AgentProvider.CODEX,
  optionGroups: [
    { id: 'model', label: 'Model', mutable: true, options: [{ id: 'gpt-6.2', name: 'GPT-6.2' }] },
    { id: 'effort', label: 'Effort', mutable: true, options: [{ id: 'xhigh', name: 'Extra High' }] },
    { id: 'service_tier', label: 'Fast Mode', mutable: true, options: [{ id: 'fast', name: 'On' }] },
  ],
}
const PROVIDERS = [CLAUDE, CODEX_PROVIDER]

beforeEach(() => setStorageAccountForTests('user-1'))
afterEach(() => {
  cleanup()
  memoryMachines.clear()
  vi.clearAllMocks()
})

const dialog = () => screen.getByTestId('memory-role-dialog')

const TRIGGERS = { agent: 'launcher-model-picker-trigger', effort: 'agent-choice-effort-trigger', permissions: 'agent-choice-permissions-trigger' }
type Choice = keyof typeof TRIGGERS
const chip = (choice: Choice) => within(dialog()).getByTestId(TRIGGERS[choice])
/** What a screen reader reads for the three controls. */
const shown = () => (Object.keys(TRIGGERS) as Choice[]).map(choice => chip(choice).getAttribute('aria-label'))

async function choose(choice: Choice, option: string) {
  fireEvent.click(chip(choice))
  await idle()
  fireEvent.click(within(dialog()).getByRole('menuitemradio', { name: option }))
  await idle()
}

async function chooseModel(provider: AgentProvider, model: string) {
  fireEvent.click(chip('agent'))
  await idle()
  const toggle = within(dialog()).queryByTestId(`launcher-provider-toggle-${provider}`)
  if (toggle?.getAttribute('aria-expanded') === 'false')
    fireEvent.click(toggle)
  fireEvent.click(within(dialog()).getByTestId(`launcher-model-option-${provider}-${model}`))
  await idle()
}

describe('RoleDialog', () => {
  it('creates a role with its four choices, and shows it', async () => {
    const machine = memoryMachine('mac-mini')
    await renderMemoryView(parts)
    await press('New Role…')
    expect(within(dialog()).getByRole('button', { name: 'Create Role' })).toBeDisabled()
    await type(within(dialog()).getByLabelText('Name'), 'On call')
    await type(within(dialog()).getByLabelText('Instructions'), 'Find the cause first.')
    await chooseModel(AgentProvider.CLAUDE_CODE, 'opus')
    await choose('effort', 'High')
    await choose('permissions', 'Smart')
    await press('Create Role', dialog())
    expect(screen.queryByTestId('memory-role-dialog')).toBeNull()
    expect(machine.requestsOf('saveMemoryRole')[0]).toMatchObject({
      expectedChangeId: '',
      role: {
        name: 'On call',
        instructions: 'Find the cause first.',
        agents: [{
          provider: AgentProvider.CLAUDE_CODE,
          model: 'opus',
          effort: 'high',
          permissions: { case: 'permissionPreset', value: PermissionPresetKind.SMART },
        }],
      },
    })
    expect(screen.getByRole('heading', { name: 'On call' })).toBeVisible()
    expect(screen.getByText('A role. You or an agent gives it to an agent.')).toBeVisible()
    await settleWorkerReplies()
    expect(screen.getByText('Find the cause first.')).toBeVisible()
    expect(screen.getByText('Claude Code · Opus · High · Smart')).toBeVisible()
  })

  it('offers the effort and the modes only with an agent', async () => {
    memoryMachine('mac-mini')
    await renderMemoryView(parts)
    await press('New Role…')
    expect(shown()).toEqual(['Agent: Not set', 'Effort: Not set. Choose an agent first.', 'Permissions: Not set'])
    expect(chip('effort')).toBeDisabled()
    const offered = async () => {
      fireEvent.click(chip('permissions'))
      await idle()
      return within(within(dialog()).getByTestId('agent-choice-permissions')).getAllByRole('menuitemradio').map(option => option.textContent)
    }
    expect(await offered()).toEqual(['Not set', 'Smart', 'Bypass'])
    fireEvent.click(chip('permissions'))
    await choose('agent', 'Claude Code')
    expect(shown()).toEqual(['Claude Code · Model: Not set', 'Effort: Not set', 'Permissions: Not set'])
    expect(chip('effort')).toBeEnabled()
    expect(await offered()).toEqual(['Not set', 'Smart', 'Default', 'Auto'])
  })

  it('warns about Bypass', async () => {
    memoryMachine('mac-mini')
    await renderMemoryView(parts)
    await press('New Role…')
    await choose('permissions', 'Bypass')
    expect(within(dialog()).getByText('With Bypass, the agent runs commands and changes files without a question.')).toBeVisible()
    await choose('permissions', 'Smart')
    expect(within(dialog()).queryByText(/^With Bypass/)).toBeNull()
  })

  it('drops the choices that belong to the former agent or model', async () => {
    const machine = memoryMachine('mac-mini')
    machine.giveRole('r1', { name: 'On call', agents: [{ provider: AgentProvider.CLAUDE_CODE, model: 'opus', effort: 'high', permissions: { case: 'permissionMode', value: 'auto' } }] })
    await renderMemoryView(parts, { level: 'role:r1' })
    await press('Edit Role…')
    expect(shown()).toEqual(['Claude Code · Opus', 'Effort: High', 'Permissions: Auto'])
    await chooseModel(AgentProvider.CLAUDE_CODE, 'haiku')
    expect(shown()).toEqual(['Claude Code · Haiku', 'Effort: Not set', 'Permissions: Auto'])
    await choose('agent', 'Codex')
    expect(shown()).toEqual(['Codex · Model: Not set', 'Effort: Not set', 'Permissions: Not set'])
    await press('Save', dialog())
    expect(machine.roles.get('r1')?.role?.agents[0]).toMatchObject({ provider: AgentProvider.CODEX, model: '', effort: '', permissions: { case: undefined } })
  })

  it.each([
    ['choices that the machine offers', [{ provider: AgentProvider.CLAUDE_CODE, model: 'opus', effort: 'high', permissions: { case: 'permissionPreset' as const, value: PermissionPresetKind.SMART } }], ['Claude Code · Opus', 'Effort: High', 'Permissions: Smart']],
    ['the name of a model', [{ provider: AgentProvider.CLAUDE_CODE, model: 'OPUS', effort: '' }], ['Claude Code · Opus', 'Effort: Not set', 'Permissions: Not set']],
    ['another model, effort, and mode', [{ provider: AgentProvider.CLAUDE_CODE, model: 'opus-9', effort: 'max', permissions: { case: 'permissionMode' as const, value: 'strict' } }], ['Claude Code · opus-9 (unavailable)', 'Effort: max (unavailable)', 'Permissions: strict (unavailable)']],
    ['another agent', [{ provider: AgentProvider.GROK_BUILD, model: 'grok-9', effort: 'max', permissions: { case: 'permissionPreset' as const, value: PermissionPresetKind.BYPASS } }], ['Grok Build (unavailable) · grok-9', 'Effort: max', 'Permissions: Bypass']],
    ['no choice', [], ['Agent: Not set', 'Effort: Not set. Choose an agent first.', 'Permissions: Not set']],
  ])('keeps each choice that the user does not change, with %s', async (_, agents, labels) => {
    const machine = memoryMachine('mac-mini')
    machine.giveRole('r1', { name: 'On call', instructions: '* Find the cause first.\n    * Then fix it.\n', agents })
    const before = structuredClone({ ...machine.roles.get('r1')!.role })
    await renderMemoryView(parts, { level: 'role:r1' })
    await press('Edit Role…')
    expect(shown()).toEqual(labels)
    // An open menu and a closed one change nothing.
    for (const choice of ['agent', 'permissions'] as const) {
      fireEvent.click(chip(choice))
      await idle()
      fireEvent.click(chip(choice))
      await idle()
    }
    await press('Save', dialog())
    expect(screen.queryByTestId('memory-role-dialog')).toBeNull()
    expect(machine.requestsOf('saveMemoryRole')).toHaveLength(0)
    await press('Edit Role…')
    await type(within(dialog()).getByLabelText('Name'), 'Pager')
    await press('Save', dialog())
    expect({ ...machine.requestsOf('saveMemoryRole')[0]!.role }).toEqual({ ...before, name: 'Pager' })
  })

  it('changes nothing that the launcher remembers', async () => {
    const recent = [{ provider: AgentProvider.CODEX, modelId: 'gpt-6' }]
    localStorageSet(KEY_MRU_LAUNCHER_MODELS, recent)
    localStorageSet(KEY_MRU_AGENT_PROVIDERS, [AgentProvider.CODEX])
    memoryMachine('mac-mini')
    await renderMemoryView(parts)
    await press('New Role…')
    await type(within(dialog()).getByLabelText('Name'), 'On call')
    const stored = { ...localStorage }
    await chooseModel(AgentProvider.CLAUDE_CODE, 'opus')
    await choose('effort', 'High')
    await choose('permissions', 'Smart')
    await press('Create Role', dialog())
    expect({ ...localStorage }).toEqual(stored)
    expect(localStorageGet(KEY_MRU_LAUNCHER_MODELS)).toEqual(recent)
    expect(localStorageGet(KEY_MRU_AGENT_PROVIDERS)).toEqual([AgentProvider.CODEX])
  })

  it('saves over the change of another device only after the user knows about it', async () => {
    const machine = memoryMachine('mac-mini')
    machine.giveRole('r1', { name: 'On call' })
    await renderMemoryView(parts, { level: 'role:r1' })
    await press('Edit Role…')
    await type(within(dialog()).getByLabelText('Name'), 'Pager')
    machine.giveRole('r1', { name: 'Oncall' })
    await press('Save', dialog())
    expect(within(dialog()).getByText('Another device changed this role while you edited it. Save again to replace that change, or cancel to keep it.')).toBeVisible()
    expect(machine.roles.get('r1')?.role?.name).toBe('Oncall')
    await press('Save', dialog())
    expect(machine.roles.get('r1')?.role?.name).toBe('Pager')
  })

  it('keeps the text after a refusal and after a missing answer', async () => {
    const machine = memoryMachine('mac-mini')
    await renderMemoryView(parts)
    await press('New Role…')
    await type(within(dialog()).getByLabelText('Name'), 'On call')
    machine.before = (method) => {
      if (method === 'saveMemoryRole')
        throw refused(Code.AlreadyExists, 'Another role has this name.')
    }
    await press('Create Role', dialog())
    expect(within(dialog()).getByText('Another role has this name.')).toBeVisible()
    machine.before = (method) => {
      if (method === 'saveMemoryRole')
        throw new ChannelError('transport', 'The machine did not answer within 10 seconds.')
    }
    await press('Create Role', dialog())
    expect(within(dialog()).getByText('mac-mini did not answer, so LeapMux does not know whether the role is saved. Your text is still here.')).toBeVisible()
    machine.before = undefined
    await press('Retry', dialog())
    const [refusal, missing, retried] = machine.requestsOf('saveMemoryRole')
    expect(retried.changeId).toBe(missing.changeId)
    expect(missing.changeId).not.toBe(refusal.changeId)
    expect([...machine.roles.values()].map(role => role.role?.name)).toEqual(['On call'])
  })

  describe('asks before it drops a change', () => {
    const question = () => screen.queryByRole('dialog', { name: 'Discard Your Changes' })
    const EXIT_MS = 400
    /** The four ways to close. */
    const ways: Record<string, () => void> = {
      'Cancel': () => fireEvent.click(within(dialog()).getByRole('button', { name: 'Cancel' })),
      'the close button': () => fireEvent.click(within(dialog()).getByRole('button', { name: 'Close' })),
      'Escape': () => fireEvent(dialog(), new Event('cancel', { cancelable: true })),
      'a click beside the dialog': () => {
        vi.spyOn(dialog(), 'getBoundingClientRect').mockReturnValue(new DOMRect(100, 100, 200, 200))
        fireEvent.pointerDown(dialog(), { clientX: 5, clientY: 5 })
        fireEvent.click(dialog(), { clientX: 5, clientY: 5 })
      },
    }
    const leave = async (way: string) => {
      ways[way]!()
      await new Promise(resolve => setTimeout(resolve, EXIT_MS))
      await idle()
    }
    const changes: Record<string, () => Promise<void>> = {
      'the name': () => type(within(dialog()).getByLabelText('Name'), 'Pager'),
      'the instructions': () => type(within(dialog()).getByLabelText('Instructions'), 'Find the cause first.'),
      'a choice': () => choose('permissions', 'Smart'),
    }

    it.each(Object.keys(ways))('with %s', async (way) => {
      const machine = memoryMachine('mac-mini')
      machine.giveRole('r1', { name: 'On call', instructions: 'Look at the log.' })
      await renderMemoryView(parts, { level: 'role:r1' })
      for (const change of Object.values(changes)) {
        await press('Edit Role…')
        await change()
        const before = [within(dialog()).getByLabelText('Name'), within(dialog()).getByLabelText('Instructions')].map(field => (field as HTMLInputElement).value ?? field.textContent)
        await leave(way)
        expect(question()).toBeVisible()
        expect(within(question()!).getByText('You did not save your changes yet.')).toBeVisible()
        await press('Keep Editing')
        expect(question()).toBeNull()
        expect([within(dialog()).getByLabelText('Name'), within(dialog()).getByLabelText('Instructions')].map(field => (field as HTMLInputElement).value ?? field.textContent)).toEqual(before)
        await leave(way)
        await press('Discard')
        expect(screen.queryByTestId('memory-role-dialog')).toBeNull()
      }
      await press('Edit Role…')
      await leave(way)
      expect(question(), 'without a change').toBeNull()
      expect(screen.queryByTestId('memory-role-dialog')).toBeNull()
      expect(machine.requestsOf('saveMemoryRole')).toEqual([])
    })

    it('after a refused save also, and not after a saved one', async () => {
      const machine = memoryMachine('mac-mini')
      await renderMemoryView(parts)
      await press('New Role…')
      await changes['the name']!()
      machine.before = (method) => {
        if (method === 'saveMemoryRole')
          throw refused(Code.AlreadyExists, 'Another role has this name.')
      }
      await press('Create Role', dialog())
      await leave('Cancel')
      expect(question()).toBeVisible()
      await press('Keep Editing')
      machine.before = undefined
      await press('Create Role', dialog())
      expect(question()).toBeNull()
      expect(screen.queryByTestId('memory-role-dialog')).toBeNull()
    })
  })

  it('says in a toast that the role is not saved when the view closed before the answer', async () => {
    const machine = memoryMachine('mac-mini')
    const { unmount } = await renderMemoryView(parts)
    await press('New Role…')
    await type(within(dialog()).getByLabelText('Name'), 'On call')
    const refusal = deferred<void>()
    machine.before = method => method === 'saveMemoryRole'
      ? refusal.promise
      : undefined
    await press('Create Role', dialog())
    expect(within(dialog()).getByRole('button', { name: 'Close' })).toBeDisabled()
    unmount()
    refusal.reject(refused(Code.AlreadyExists, 'Another role has this name.'))
    await idle()
    expect(showWarnToastWithLoggedCause.mock.calls.map(([text]) => text)).toEqual(['LeapMux did not save the role. Another role has this name.'])
  })

  it('leaves Escape in the instructions to the dialog', async () => {
    memoryMachine('mac-mini')
    await renderMemoryView(parts)
    await press('New Role…')
    // The browser closes the dialog only after a key that nobody canceled.
    expect(fireEvent.keyDown(within(dialog()).getByLabelText('Instructions'), { key: 'Escape', keyCode: 27 })).toBe(true)
  })

  it('limits the name and the instructions', async () => {
    memoryMachine('mac-mini')
    await renderMemoryView(parts)
    await press('New Role…')
    await type(within(dialog()).getByLabelText('Name'), 'a'.repeat(61))
    expect(within(dialog()).getByText('The name is longer than 60 bytes.')).toBeVisible()
    expect(within(dialog()).getByRole('button', { name: 'Create Role' })).toBeDisabled()
    await type(within(dialog()).getByLabelText('Name'), 'a')
    await type(within(dialog()).getByLabelText('Instructions'), 'a'.repeat(4097))
    expect(within(dialog()).getByText('4,097 of 4,096 bytes')).toBeVisible()
    expect(within(dialog()).getByRole('button', { name: 'Create Role' })).toBeDisabled()
  })

  it('adds, reorders via menu, and removes agents, showing the drag handle only with two or more agents', async () => {
    const machine = memoryMachine('mac-mini')
    machine.giveRole('reviewer', {
      name: 'Reviewer',
      whenToUse: 'A second opinion on a plan.',
      instructions: 'Report only defects.',
      agents: [
        { provider: AgentProvider.CODEX, model: 'gpt-6.2', effort: 'xhigh' },
      ],
    })
    await renderMemoryView(parts, { level: 'role:reviewer' })
    await press('Edit Role…')

    expect(within(dialog()).queryByTestId('role-agent-handle-0')).toBeNull()
    expect(within(dialog()).getByLabelText('When to use it')).toHaveValue('A second opinion on a plan.')
    expect(within(dialog()).getByText('Leave a choice on “Not set” to use the last one of the launcher.')).toBeVisible()

    // Add a second agent -> drag handles appear and hint updates.
    fireEvent.click(within(dialog()).getByTestId('role-add-agent'))
    await idle()
    expect(within(dialog()).getByTestId('role-agent-handle-0')).toBeInTheDocument()
    expect(within(dialog()).getByTestId('role-agent-handle-1')).toBeInTheDocument()
    expect(within(dialog()).getByText('One agent: LeapMux takes the first that works on the machine. A council takes them all.')).toBeVisible()

    // Pick Claude Opus on row 1.
    const secondRow = within(dialog()).getByTestId('role-agent-row-1')
    fireEvent.click(within(secondRow).getByTestId('launcher-model-picker-trigger'))
    await idle()
    const toggle = within(dialog()).queryByTestId(`launcher-provider-toggle-${AgentProvider.CLAUDE_CODE}`)
    if (toggle?.getAttribute('aria-expanded') === 'false')
      fireEvent.click(toggle)
    fireEvent.click(within(dialog()).getByTestId(`launcher-model-option-${AgentProvider.CLAUDE_CODE}-opus`))
    await idle()

    // Move row 1 up via menu -> Claude becomes first, Codex becomes second.
    fireEvent.click(within(dialog()).getByTestId('role-agent-more-1'))
    await idle()
    fireEvent.click(within(dialog()).getByTestId('role-agent-move-up-1'))
    await idle()

    await press('Save', dialog())
    expect(machine.requestsOf('saveMemoryRole')[0]!.role.agents.map((a: { provider: AgentProvider }) => a.provider)).toEqual([
      AgentProvider.CLAUDE_CODE,
      AgentProvider.CODEX,
    ])

    // Reopen and verify order-only change triggers discard confirmation.
    await press('Edit Role…')
    fireEvent.click(within(dialog()).getByTestId('role-agent-more-0'))
    await idle()
    fireEvent.click(within(dialog()).getByTestId('role-agent-move-down-0'))
    await idle()
    fireEvent.click(within(dialog()).getByRole('button', { name: 'Cancel' }))
    await new Promise(resolve => setTimeout(resolve, 400))
    await idle()
    expect(screen.getByRole('dialog', { name: 'Discard Your Changes' })).toBeVisible()
    await press('Discard')

    // Reopen and remove the second agent.
    await press('Edit Role…')
    fireEvent.click(within(dialog()).getByTestId('role-agent-remove-1'))
    await idle()
    expect(within(dialog()).queryByTestId('role-agent-row-1')).toBeNull()
    expect(within(dialog()).queryByTestId('role-agent-handle-0')).toBeNull()
  })

  it('reorders agents with the drag handle and transforms rows during the drag', async () => {
    const machine = memoryMachine('mac-mini')
    machine.giveRole('reviewer', {
      name: 'Reviewer',
      agents: [
        { provider: AgentProvider.CODEX, model: 'gpt-6.2', effort: 'xhigh' },
        { provider: AgentProvider.CLAUDE_CODE, model: 'opus', effort: 'high' },
      ],
    })
    await renderMemoryView(parts, { level: 'role:reviewer' })
    await press('Edit Role…')

    const row0 = within(dialog()).getByTestId('role-agent-row-0')
    const row1 = within(dialog()).getByTestId('role-agent-row-1')
    const handle0 = within(dialog()).getByTestId('role-agent-handle-0')
    vi.spyOn(row0, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 400, 60))
    vi.spyOn(row1, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 60, 400, 60))

    expect(row0.style.transform).toBe('')
    expect(row1.style.transform).toBe('')

    handle0.dispatchEvent(pointerEvent('pointerdown', { x: 20, y: 30, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 20, y: 50, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 70, y: 100, pointerType: 'mouse' }))
    await idle()

    // Vertical-only drag: off-axis x movement is pinned to 0 while both rows shift vertically.
    expect(row0.style.transform).toBe('translate3d(0px, 70px, 0)')
    expect(row1.style.transform).toBe('translate3d(0px, -60px, 0)')

    document.dispatchEvent(pointerEvent('pointerup', { x: 70, y: 100, pointerType: 'mouse' }))
    await idle()
    expect(within(dialog()).getByTestId('role-agent-row-0').style.transform).toBe('')
    expect(within(dialog()).getByTestId('role-agent-row-1').style.transform).toBe('')

    await press('Save', dialog())
    expect(machine.requestsOf('saveMemoryRole')[0]!.role.agents.map((a: { provider: AgentProvider }) => a.provider)).toEqual([
      AgentProvider.CLAUDE_CODE,
      AgentProvider.CODEX,
    ])
  })

  it('configures extra options, machine patterns, and systems, showing the second-line summary and preserving stored patterns', async () => {
    const machine = memoryMachine('mac-mini')
    machine.giveRole('reviewer', {
      name: 'Reviewer',
      agents: [
        { provider: AgentProvider.CODEX, model: 'gpt-6.2', workers: ['gpu-*', 'build-*'] },
      ],
    })
    await renderMemoryView(parts, { level: 'role:reviewer' })
    await press('Edit Role…')
    expect(within(dialog()).getByTestId('role-agent-summary-0')).toHaveTextContent('Only on gpu-*, build-*')

    // Open menu -> Machines shows both stored patterns; save without editing keeps both.
    fireEvent.click(within(dialog()).getByTestId('role-agent-more-0'))
    await idle()
    fireEvent.click(within(dialog()).getByTestId('role-agent-machines-0'))
    await idle()
    const machinesPopover = within(dialog()).getByTestId('role-agent-machines-popover-0')
    expect(within(machinesPopover).getByLabelText('gpu-*')).toBeChecked()
    expect(within(machinesPopover).getByLabelText('build-*')).toBeChecked()

    // Select Linux under Systems and Fast Mode: On under Options.
    fireEvent.click(within(dialog()).getByTestId('role-agent-systems-0'))
    await idle()
    fireEvent.click(within(within(dialog()).getByTestId('role-agent-systems-popover-0')).getByLabelText('Linux'))
    await idle()
    fireEvent.click(within(dialog()).getByTestId('role-agent-0-opt-service_tier-trigger'))
    await idle()
    fireEvent.click(within(within(dialog()).getByTestId('role-agent-0-opt-service_tier-popover')).getByRole('menuitemradio', { name: 'On' }))
    await idle()

    expect(within(dialog()).getByTestId('role-agent-summary-0')).toHaveTextContent('Only on gpu-*, build-*, Linux · Fast Mode: On')
    await press('Save', dialog())
    expect(machine.requestsOf('saveMemoryRole')[0]!.role.agents[0]).toMatchObject({
      workers: ['gpu-*', 'build-*'],
      systems: ['linux'],
      options: { service_tier: 'fast' },
    })
  })

  it('caps at 10 agents and disables Save when a multi-agent list has a row without a program', async () => {
    memoryMachine('mac-mini')
    await renderMemoryView(parts)
    await press('New Role…')
    await type(within(dialog()).getByLabelText('Name'), 'Team')

    for (let i = 0; i < 9; i++)
      fireEvent.click(within(dialog()).getByTestId('role-add-agent'))
    await idle()
    expect(within(dialog()).getByTestId('role-add-agent')).toBeDisabled()

    // Remove down to 2 rows, set program on row 0 and only permissions on row 1 -> Save is disabled.
    for (let i = 9; i >= 2; i--)
      fireEvent.click(within(dialog()).getByTestId(`role-agent-remove-${i}`))
    await idle()
    fireEvent.click(within(within(dialog()).getByTestId('role-agent-row-0')).getByTestId('launcher-model-picker-trigger'))
    await idle()
    fireEvent.click(within(dialog()).getByRole('menuitemradio', { name: 'Codex' }))
    await idle()
    fireEvent.click(within(dialog()).getByTestId('agent-choice-1-permissions-trigger'))
    await idle()
    fireEvent.click(within(dialog()).getByRole('menuitemradio', { name: 'Smart' }))
    await idle()
    expect(within(dialog()).getByRole('button', { name: 'Create Role' })).toBeDisabled()
  })
})

describe('the end of a role', () => {
  async function openDeletion(entries: number, runningAgents: number) {
    const machine = memoryMachine('mac-mini')
    machine.giveRole('r1', { name: 'On call' }, { entries, runningAgents })
    machine.give('a', { title: 'A', level: levels.role('r1') })
    await renderMemoryView(parts, { level: 'role:r1' })
    fireEvent.click(screen.getByTestId('memory-level-more'))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Delete Role…' }))
    await idle()
    return { machine, dialog: screen.getByRole('dialog', { name: 'Delete the Role “On call”' }) }
  }

  it.each([
    [3, 2, '3 entries go to Deleted for 30 days. 2 running agents have this role, and they lose its memory with their next input.'],
    [1, 1, '1 entry goes to Deleted for 30 days. 1 running agent has this role, and it loses its memory with its next input.'],
    [0, 0, 'This role has no entries.'],
  ])('says what goes with %i entries and %i agents', async (entries, agents, text) => {
    const { dialog } = await openDeletion(entries, agents)
    expect(within(dialog).getByText((_, element) => element?.tagName === 'P' && element.textContent?.trim() === text)).toBeVisible()
  })

  it('deletes the role after the second click', async () => {
    const { machine, dialog } = await openDeletion(1, 0)
    await press('Delete', dialog)
    expect(machine.requestsOf('deleteMemoryRole')).toHaveLength(0)
    fireEvent.click(within(dialog).getAllByRole('button').at(-1)!)
    await idle()
    expect(machine.requestsOf('deleteMemoryRole')).toMatchObject([{ roleId: 'r1', expectedChangeId: expect.stringMatching(/^r1-/) }])
    expect(screen.queryByRole('dialog', { name: /^Delete the Role/ })).toBeNull()
  })
})
