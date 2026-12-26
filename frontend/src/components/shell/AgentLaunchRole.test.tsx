import type { AgentCreationSubmission } from './useTabCreation'
import type { AgentLaunchFieldsProps } from '~/components/shell/AgentLaunchFields'
import type { MemoryRoleView } from '~/generated/proto/leapmux/v1/memory_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerAgent } from '~/api/workerRpc'
import { AgentLaunchFields } from '~/components/shell/AgentLaunchFields'
import { AgentProvider, AvailableAgentProviderSchema, ListAvailableProvidersResponseSchema, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { isDraftDirty } from '~/stores/draftTabs.store'
import { provideMemory } from '~/stores/memory.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { settle } from '~/test-support/async'
import { testLaunch } from '~/test-support/launch'
import { pickMenuValue } from '~/test-support/menu'
import { withPreferences } from '~/test-support/preferencesProvider'
import { catalogWith, roleStore, roleView } from '~/test-support/roles'
import { closeMemory, memoryTarget } from '../memory/memoryShell'
import '~/components/chat/providers'

vi.mock('~/api/clients', () => ({
  workerClient: {
    listWorkers: vi.fn(async () => ({
      workers: [create(WorkerSchema, { id: 'w-1', online: true }), create(WorkerSchema, { id: 'w-2', online: true })],
    })),
  },
}))
vi.mock('~/api/workerRpc', () => ({
  workerGit: { getGitInfo: vi.fn(async () => ({})), listGitBranches: vi.fn(async () => ({ branches: [] })), listGitWorktrees: vi.fn(async () => ({ worktrees: [] })) },
  workerSystem: { getWorkerSystemInfo: vi.fn(async () => ({})) },
  workerMemory: {},
  workerFile: { statFile: vi.fn(async () => ({})), listDirectory: vi.fn(async () => ({ listings: [] })) },
  workerAgent: { listAgentSessions: vi.fn(async () => ({ sessions: [] })), listAvailableProviders: vi.fn() },
}))

const { CLAUDE_CODE, CODEX, PI } = AgentProvider
const CLAUDE = catalogWith(CLAUDE_CODE, { model: ['sonnet', 'opus'], effort: ['medium', 'high', 'low'], permissionMode: ['default', 'auto', 'bypass', 'plan'] })
const ON_CALL = roleView('on-call', { name: 'On call', provider: CLAUDE_CODE, model: 'opus', effort: 'high', permissions: { case: 'permissionPreset', value: PermissionPresetKind.SMART } })
const REVIEWER = roleView('reviewer', { name: 'Reviewer', provider: CODEX })
const CAREFUL = roleView('careful', { name: 'Careful', effort: 'low' })

/** The machines, by their ID, with what each one offers. */
let machines: Record<string, ReturnType<typeof catalogWith>[]>

function open(roles: readonly MemoryRoleView[] = [ON_CALL, REVIEWER, CAREFUL], { on = true, launch = testLaunch('agent', 'w-1', '/tmp'), ...props }: { on?: boolean, launch?: ReturnType<typeof testLaunch<'agent'>> } & Partial<AgentLaunchFieldsProps> = {}) {
  const memory = roleStore(roles, on)
  const created: AgentCreationSubmission[] = []
  const onCreate = async (input: AgentCreationSubmission) => {
    created.push(input)
    return true
  }
  render(withPreferences(() => {
    provideMemory(memory.store)
    return (
      <AgentLaunchFields
        launch={launch}
        repoGitStore={createRepoGitStore()}
        onCreate={onCreate}
        {...props}
      />
    )
  }))
  return {
    ...memory,
    launch,
    /** Start the agent, and return the request. */
    start: async () => {
      const button = await screen.findByTestId('launch-agent')
      await waitFor(() => expect(button).toBeEnabled())
      const before = created.length
      fireEvent.click(button)
      await waitFor(() => expect(created.length).toBeGreaterThan(before))
      return created.at(-1)!.request
    },
  }
}

const chip = () => screen.findByTestId('launcher-role-trigger')
const model = () => screen.getByTestId('launcher-model-picker-trigger')
const choose = (roleId: string) => pickMenuValue('launcher-role', roleId)

beforeEach(() => {
  closeMemory()
  machines = {
    'w-1': [CLAUDE, catalogWith(CODEX, { model: ['gpt-6'], effort: ['medium', 'low'] }), catalogWith(PI, { model: ['glm'] })],
    'w-2': [CLAUDE, catalogWith(CODEX, { model: ['gpt-6'] })],
  }
  vi.mocked(workerAgent.listAvailableProviders).mockImplementation(async workerId => create(ListAvailableProvidersResponseSchema, { providers: machines[workerId]! }))
})

describe('the role in the launcher', () => {
  it('stands before Options, with the choices of each role beside its name', async () => {
    open()
    expect(await chip()).toHaveTextContent('No Role')
    const bar = screen.getByTestId('launcher-context-bar')
    const chips = [...bar.querySelectorAll('[data-testid="launcher-role-trigger"], [data-testid="launcher-options"]')]
    expect(chips.map(button => button.getAttribute('data-testid'))).toEqual(['launcher-role-trigger', 'launcher-options'])
    fireEvent.click(await chip())
    await waitFor(() => expect(screen.getByRole('menuitemradio', { name: /^On call/ })).toHaveTextContent('On callOpus, High'))
    expect(screen.getByRole('menuitemradio', { name: /^Reviewer/ })).toHaveTextContent('ReviewerCodex')
    expect(screen.getByRole('menuitemradio', { name: /^Careful/ })).toHaveTextContent('Carefullow')
    fireEvent.click(screen.getByRole('menuitem', { name: 'Manage Roles…' }))
    expect(memoryTarget()).toEqual({ level: 'role:on-call' })
  })

  it('shows only while a role exists or the memory is on', async () => {
    const { setRoles, setEnabled } = open([])
    expect(await chip()).toBeInTheDocument()
    fireEvent.click(await chip())
    fireEvent.click(screen.getByRole('menuitem', { name: 'Manage Roles…' }))
    expect(memoryTarget(), 'without a role, the view opens at the user').toEqual({})
    setEnabled(false)
    expect(screen.queryByTestId('launcher-role-trigger')).toBeNull()
    setRoles([ON_CALL])
    expect(await chip()).toBeInTheDocument()
  })

  it('fills the agent, the model, the effort, and the mode at once', async () => {
    const { launch, start } = open(undefined, { launch: testLaunch('agent', 'w-1', '/tmp') })
    launch.edit({ provider: CODEX })
    await waitFor(() => expect(model()).toHaveTextContent('Codex'))
    launch.edit({ resume: 'old-session', startupOptions: { trust: 'yes' }, options: { effort: 'low' } })
    choose('on-call')
    expect(await chip()).toHaveTextContent('On call')
    expect(await chip()).toHaveAttribute('data-customized', 'true')
    await waitFor(() => expect(model()).toHaveTextContent('Claude Code·Opus'))
    expect(launch.form).toMatchObject({ provider: CLAUDE_CODE, lastProvider: CLAUDE_CODE, resume: '', startupOptions: {} })
    expect(isDraftDirty(launch.draft)).toBe(true)
    expect(await start()).toMatchObject({ roleId: 'on-call', agentProvider: CLAUDE_CODE, options: { model: 'opus', effort: 'high', permissionMode: 'auto' } })
  })

  it('stays selected when the user changes a choice, and the request states the one of the user', async () => {
    const { start } = open()
    await chip()
    choose('on-call')
    await waitFor(() => expect(model()).toHaveTextContent('Opus'))
    // The present value of the machine. Without it in the request, the Worker would take the one of the role.
    fireEvent.click(model())
    fireEvent.click(screen.getByTestId(`launcher-model-option-${CLAUDE_CODE}-sonnet`))
    await waitFor(() => expect(model()).toHaveTextContent('Sonnet'))
    expect(await chip()).toHaveTextContent('On call')
    expect(await start()).toMatchObject({ roleId: 'on-call', options: { model: 'sonnet', effort: 'high', permissionMode: 'auto' } })
  })

  it('keeps what a role leaves open, and gives nothing after No Role', async () => {
    const { launch, start } = open()
    await waitFor(() => expect(model()).toHaveTextContent('Claude Code'))
    launch.edit({ options: { permissionMode: 'plan', effort: 'high' } })
    choose('careful')
    expect(await start()).toMatchObject({ roleId: 'careful', agentProvider: CLAUDE_CODE, options: { permissionMode: 'plan', effort: 'low' } })
    choose('')
    expect(await start(), 'the choice No Role reaches the Worker').toMatchObject({ roleId: '' })
    expect(launch.form.roleId).toBe('')
  })

  it('gives its open choices to another agent also', async () => {
    const { start } = open()
    await waitFor(() => expect(model()).toHaveTextContent('Claude Code'))
    choose('careful')
    fireEvent.click(model())
    fireEvent.click(screen.getByTestId(`agent-provider-option-${CODEX}`))
    await waitFor(() => expect(model()).toHaveTextContent('Codex'))
    expect(await start()).toMatchObject({ roleId: 'careful', agentProvider: CODEX, options: { effort: 'low' } })
  })

  it('gives nothing of its own agent to another one', async () => {
    const { start } = open()
    await chip()
    choose('on-call')
    await waitFor(() => expect(model()).toHaveTextContent('Opus'))
    fireEvent.click(model())
    fireEvent.click(screen.getByTestId(`agent-provider-option-${CODEX}`))
    await waitFor(() => expect(model()).toHaveTextContent('Codex'))
    const { roleId, options } = await start()
    expect(roleId).toBe('on-call')
    expect(options?.model).not.toBe('opus')
    expect(options?.effort).not.toBe('high')
  })

  it('keeps the role and its choices on another machine', async () => {
    const { start, launch } = open()
    await chip()
    choose('on-call')
    await waitFor(() => expect(model()).toHaveTextContent('Opus'))
    await waitFor(() => pickMenuValue('worker-select-menu', 'w-2'))
    await settle()
    expect(await chip()).toHaveTextContent('On call')
    await waitFor(() => expect(model()).toHaveTextContent('Claude Code·Opus'))
    launch.edit({ workingDir: '/tmp' })
    expect(await start()).toMatchObject({ roleId: 'on-call', agentProvider: CLAUDE_CODE, options: { model: 'opus', effort: 'high', permissionMode: 'auto' } })
  })

  it('keeps the agent of the role on another machine that would start with another one', async () => {
    open()
    await chip()
    choose('reviewer')
    await waitFor(() => expect(model()).toHaveTextContent('Codex'))
    await waitFor(() => pickMenuValue('worker-select-menu', 'w-2'))
    await settle()
    await waitFor(() => expect(model()).toHaveTextContent('Codex'))
  })

  it.each<[string, () => void, string]>([
    ['agent', () => { machines['w-1'] = [catalogWith(CODEX, { model: ['gpt-6'] })] }, 'Claude Code is unavailable on this Worker.'],
    ['model', () => { machines['w-1'] = [catalogWith(CLAUDE_CODE, { model: ['sonnet'] })] }, 'opus is unavailable on this Worker.'],
  ])('says that the machine lacks the %s of the role, and starts nothing', async (_, change, text) => {
    change()
    open()
    await chip()
    choose('on-call')
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent(text))
    expect(screen.getByTestId('launch-agent')).toBeDisabled()
  })

  it('states the effort that another model has, because the Worker would take the one of the role', async () => {
    const effort = (value: string) => ({ id: 'effort', label: 'Effort', currentValue: value, defaultValue: value, options: [{ id: value, name: value }] })
    machines['w-1'] = [create(AvailableAgentProviderSchema, {
      provider: CLAUDE_CODE,
      optionGroups: [{
        id: 'model',
        label: 'Model',
        currentValue: 'opus',
        defaultValue: 'opus',
        options: [{ id: 'opus', name: 'Opus', subGroups: [effort('high')] }, { id: 'haiku', name: 'Haiku', subGroups: [effort('low')] }],
      }, effort('high')],
    })]
    const { start } = open([roleView('on-call', { name: 'On call', provider: CLAUDE_CODE, model: 'opus', effort: 'high' })])
    await chip()
    choose('on-call')
    await waitFor(() => expect(model()).toHaveTextContent('Opus'))
    fireEvent.click(model())
    fireEvent.click(screen.getByTestId(`launcher-model-option-${CLAUDE_CODE}-haiku`))
    expect(await start()).toMatchObject({ roleId: 'on-call', options: { model: 'haiku', effort: 'low' } })
  })

  it('lets the user select another model when the machine lacks the one of the role', async () => {
    machines['w-1'] = [catalogWith(CLAUDE_CODE, { model: ['sonnet', 'haiku'] })]
    const { start } = open()
    await chip()
    choose('on-call')
    await waitFor(() => expect(screen.getByRole('alert')).toBeInTheDocument())
    fireEvent.click(model())
    fireEvent.click(screen.getByTestId(`launcher-model-option-${CLAUDE_CODE}-sonnet`))
    expect(screen.queryByRole('alert')).toBeNull()
    expect(await start()).toMatchObject({ roleId: 'on-call', options: { model: 'sonnet' } })
  })

  it('shows none for a role that somebody deleted, and starts without it', async () => {
    const launch = testLaunch('agent', 'w-1', '/tmp')
    launch.edit({ roleId: 'gone' })
    const { start, setRoles } = open([ON_CALL], { launch })
    expect(await chip()).toHaveTextContent('No Role')
    expect(await start()).toMatchObject({ roleId: '' })
    choose('on-call')
    setRoles([])
    expect(await chip()).toHaveTextContent('No Role')
    const request = await start()
    expect(request.roleId).toBe('')
    expect(request.options?.effort).not.toBe('high')
  })
})

describe('the role in the launcher of a fork', () => {
  const source = { forkHeader: <p>Fork</p>, defaultAgentProvider: CLAUDE_CODE, initialOptions: { model: 'sonnet', effort: 'low', permissionMode: 'plan' }, initialRoleId: 'on-call', initialWithoutWorkspaceMemory: true }

  const withHistory = () => testLaunch('agent', 'w-1', '/tmp', 'source')

  it('is the one of the source, whose present options win', async () => {
    const { start, launch } = open(undefined, { ...source, launch: withHistory() })
    expect(await chip()).toHaveTextContent('On call')
    const request = await start()
    expect(request.options).toEqual(source.initialOptions)
    expect(request, 'the Worker takes the one of the source').not.toHaveProperty('roleId')
    expect(request).not.toHaveProperty('withoutWorkspaceMemory')
    // Settings only: the Worker knows no source, so the request states what the user sees.
    launch.edit({ history: false })
    expect(await start()).toMatchObject({ roleId: 'on-call', withoutWorkspaceMemory: true, options: source.initialOptions })
  })

  it('states each choice that the user cleared', async () => {
    const { start, launch } = open(undefined, { ...source, launch: withHistory() })
    await chip()
    choose('')
    expect(await start()).toMatchObject({ roleId: '' })
    expect(await start()).not.toHaveProperty('withoutWorkspaceMemory')
    fireEvent.click(screen.getByTestId('launcher-options'))
    const box = screen.getByRole('checkbox', { name: 'Start without the memory of the workspace' })
    expect(box).toBeChecked()
    await waitFor(() => expect(box, 'the start before is over').toBeEnabled())
    fireEvent.click(box)
    expect(await start()).toMatchObject({ roleId: '', withoutWorkspaceMemory: false })
    launch.edit({ history: false })
    expect(await start()).toMatchObject({ roleId: '', withoutWorkspaceMemory: false })
  })

  it('is none when somebody deleted the one of the source', async () => {
    const { start } = open([REVIEWER], { ...source, launch: withHistory() })
    expect(await chip()).toHaveTextContent('No Role')
    expect(await start()).toMatchObject({ roleId: '' })
  })

  it('can become none, and another role keeps the agent', async () => {
    const { start, launch } = open(undefined, source)
    await chip()
    choose('')
    expect(await start()).toMatchObject({ roleId: '' })
    choose('reviewer')
    expect(launch.form.provider).toBeUndefined()
    expect(await start()).toMatchObject({ roleId: 'reviewer', agentProvider: CLAUDE_CODE, options: source.initialOptions })
    choose('careful')
    expect(await start()).toMatchObject({ roleId: 'careful', options: { ...source.initialOptions, effort: 'low' } })
  })
})

describe('Start without the memory of the workspace', () => {
  const box = () => screen.queryByRole('checkbox', { name: 'Start without the memory of the workspace' })

  it('reaches the request, and shows in the closed Options', async () => {
    const { start, launch } = open()
    fireEvent.click(await screen.findByTestId('launcher-options'))
    expect(box()).not.toBeChecked()
    expect(box()).toHaveAccessibleDescription(/^The agent gets an independent view/)
    fireEvent.click(box()!)
    expect(launch.form.withoutWorkspaceMemory).toBe(true)
    expect(isDraftDirty(launch.draft)).toBe(true)
    fireEvent.click(screen.getByTestId('launcher-options'))
    expect(within(screen.getByTestId('launcher-options')).getByTestId('launcher-options-summary')).toHaveTextContent('Without workspace memory')
    expect(await start()).toMatchObject({ withoutWorkspaceMemory: true })
  })

  it('is absent while the memory is off, and in a launcher without a workspace', async () => {
    const { setEnabled } = open()
    fireEvent.click(await screen.findByTestId('launcher-options'))
    expect(box()).toBeInTheDocument()
    setEnabled(false)
    expect(box()).toBeNull()
  })

  it('is absent in a launcher that creates its workspace', async () => {
    const launch = testLaunch('agent', 'w-1', '/tmp', undefined, '')
    const { start } = open(undefined, { launch })
    fireEvent.click(await screen.findByTestId('launcher-options'))
    expect(box()).toBeNull()
    expect(await start()).not.toHaveProperty('withoutWorkspaceMemory')
  })
})
