import type { AgentCreationSubmission } from './useTabCreation'
import type { AgentLaunchFieldsProps } from '~/components/shell/AgentLaunchFields'
import type { MemoryRoleView } from '~/generated/proto/leapmux/v1/memory_pb'
import type { RoleStoreOptions } from '~/test-support/roles'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerAgent } from '~/api/workerRpc'
import { AgentLaunchFields } from '~/components/shell/AgentLaunchFields'
import { AgentProvider, AvailableAgentProviderSchema, DefaultPermission, ListAvailableProvidersResponseSchema, PermissionPresetKind, RoleAgentSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { ListMemoryRolesResponseSchema } from '~/generated/proto/leapmux/v1/memory_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { isDraftDirty } from '~/stores/draftTabs.store'
import { provideMemory } from '~/stores/memory.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { deferred, settle } from '~/test-support/async'
import { testLaunch } from '~/test-support/launch'
import { pickMenuValue } from '~/test-support/menu'
import { withPreferences } from '~/test-support/preferencesProvider'
import { catalogWith, roleStore, roleView } from '~/test-support/roles'
import { closeMemory, memoryTarget } from '../memory/memoryShell'
import '~/components/chat/providers'

vi.mock('~/api/clients', () => ({
  workerClient: {
    listWorkers: vi.fn(async () => ({
      workers: [
        create(WorkerSchema, { id: 'w-1', online: true }),
        create(WorkerSchema, { id: 'w-2', online: true }),
      ],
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
const ON_CALL = roleView('on-call', { name: 'On call', agents: [{ provider: CLAUDE_CODE, model: 'opus', effort: 'high', permissions: { case: 'permissionPreset', value: PermissionPresetKind.SMART } }] })
const REVIEWER = roleView('reviewer', { name: 'Reviewer', agents: [{ provider: CODEX }] })
const CAREFUL = roleView('careful', { name: 'Careful', agents: [{ effort: 'low' }] })

/** The machines, by their ID, with what each one offers. */
let machines: Record<string, ReturnType<typeof catalogWith>[]>

function open(
  roles: readonly MemoryRoleView[] = [ON_CALL, REVIEWER, CAREFUL],
  { on = true, launch = testLaunch('agent', 'w-1', '/tmp'), storeOptions, ...props }: { on?: boolean, launch?: ReturnType<typeof testLaunch<'agent'>>, storeOptions?: RoleStoreOptions } & Partial<AgentLaunchFieldsProps> = {},
) {
  const memory = roleStore(roles, on, storeOptions)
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
    /** Start the agent, and return the launch of the request. */
    start: async () => {
      const button = await screen.findByTestId('launch-agent')
      await waitFor(() => expect(button).toBeEnabled())
      const before = created.length
      fireEvent.click(button)
      await waitFor(() => expect(created.length).toBeGreaterThan(before))
      return created.at(-1)!.request.launch!
    },
    /** Start the agent, and return the whole OpenAgentRequest payload. */
    startRequest: async () => {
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
  vi.spyOn(workerInfoStore, 'getName').mockImplementation(id => (id === 'w-1' ? 'mac-mini' : id === 'w-2' ? 'gpu-1' : id))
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
    const { start } = open([roleView('on-call', { name: 'On call', agents: [{ provider: CLAUDE_CODE, model: 'opus', effort: 'high' }] })])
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

  it('picks the first agent that starts, allows clicking another agent, and sends the shown role_agent snapshot', async () => {
    const multi = roleView('multi', {
      name: 'Reviewer',
      agents: [
        { provider: CODEX, model: 'gpt-6', effort: 'medium' },
        { provider: CLAUDE_CODE, model: 'opus', effort: 'high' },
        { provider: PI, model: 'glm' },
      ],
    }, { allowedHere: [false, true, true] })
    const { startRequest, setRoles } = open([multi])
    await chip()
    await settle()
    choose('multi')
    await waitFor(() => expect(model()).toHaveTextContent('Claude Code·Opus'))

    // Click the third agent (Pi) in Agents of Reviewer.
    fireEvent.click(await chip())
    await waitFor(() => expect(screen.getByText('Agents of Reviewer')).toBeVisible())
    expect(screen.getByTestId('launcher-role-agent-1')).toBeDisabled()
    fireEvent.click(screen.getByTestId('launcher-role-agent-3'))
    await waitFor(() => expect(model()).toHaveTextContent('Pi·Glm'))
    expect(await startRequest()).toMatchObject({
      launch: { roleId: 'multi', agentProvider: PI },
      roleAgent: create(RoleAgentSchema, { provider: PI, model: 'glm' }),
    })

    // Switch back to agent #2, then mutate the store before clicking Send: the launcher sends the snapshot it showed.
    fireEvent.click(await chip())
    await waitFor(() => expect(screen.getByTestId('launcher-role-agent-2')).toBeEnabled())
    fireEvent.click(screen.getByTestId('launcher-role-agent-2'))
    await waitFor(() => expect(model()).toHaveTextContent('Claude Code·Opus'))
    setRoles([roleView('multi', { name: 'Reviewer', agents: [{ provider: PI, model: 'glm' }] })])
    const snapshotReq = await startRequest()
    expect(snapshotReq).toMatchObject({
      launch: { roleId: 'multi', agentProvider: CLAUDE_CODE },
      roleAgent: create(RoleAgentSchema, { provider: CLAUDE_CODE, model: 'opus', effort: 'high' }),
    })
  })

  it('shows not-for-machine alert, disables launch, and checks no disabled agent when no agent of a role can start here', async () => {
    const gpuOnly = roleView('gpu-role', {
      name: 'GPU Only',
      agents: [
        { provider: CODEX, model: 'gpt-6' },
        { provider: CLAUDE_CODE, model: 'opus' },
      ],
    }, { allowedHere: [false, false] })
    open([gpuOnly])
    await chip()
    await settle()
    choose('gpu-role')
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('Codex is not for mac-mini.'))
    expect(screen.getByTestId('launch-agent')).toBeDisabled()
    fireEvent.click(await chip())
    expect(screen.getByTestId('launcher-role-agent-1')).toBeDisabled()
    expect(screen.getByTestId('launcher-role-agent-1')).toHaveAttribute('aria-checked', 'false')
    expect(screen.getByTestId('launcher-role-agent-2')).toBeDisabled()
    expect(screen.getByTestId('launcher-role-agent-2')).toHaveAttribute('aria-checked', 'false')
  })

  it('keeps the clicked role agent when changing the model of the same provider', async () => {
    machines['w-1'] = [catalogWith(CLAUDE_CODE, { model: ['sonnet', 'opus', 'haiku'], effort: ['medium', 'high', 'low'], permissionMode: ['default', 'auto', 'bypass', 'plan'] })]
    const dual = roleView('dual', {
      name: 'Dual Claude',
      agents: [
        { provider: CLAUDE_CODE, model: 'opus', effort: 'high', permissions: { case: 'permissionPreset', value: PermissionPresetKind.SMART } },
        { provider: CLAUDE_CODE, model: 'sonnet', effort: 'low', permissions: { case: 'permissionMode', value: 'plan' } },
      ],
    }, { allowedHere: [true, true] })
    const { launch, startRequest } = open([dual])
    await chip()
    await settle()
    choose('dual')
    await waitFor(() => expect(model()).toHaveTextContent('Claude Code·Opus'))

    fireEvent.click(await chip())
    fireEvent.click(screen.getByTestId('launcher-role-agent-2'))
    await waitFor(() => expect(model()).toHaveTextContent('Claude Code·Sonnet'))

    fireEvent.click(model())
    fireEvent.click(screen.getByTestId(`launcher-model-option-${CLAUDE_CODE}-haiku`))
    await waitFor(() => expect(model()).toHaveTextContent('Claude Code·Haiku'))

    expect(launch.form.roleAgentNumber).toBe(2)
    const req = await startRequest()
    expect(req).toMatchObject({
      launch: { roleId: 'dual', agentProvider: CLAUDE_CODE, options: { model: 'haiku', effort: 'low', permissionMode: 'plan' } },
      roleAgent: create(RoleAgentSchema, { provider: CLAUDE_CODE, model: 'sonnet', effort: 'low', permissions: { case: 'permissionMode', value: 'plan' } }),
    })
  })

  it('does not apply another Worker’s allowedHere while rolesOfFolder for the target Worker is pending', async () => {
    const gpuOnly = roleView('gpu-role', {
      name: 'GPU Only',
      agents: [{ provider: CODEX, model: 'gpt-6' }],
    }, { allowedHere: [false] })
    const pendingW2 = deferred<ReturnType<typeof create<typeof ListMemoryRolesResponseSchema>>>()
    const { launch, startRequest } = open([gpuOnly], {
      storeOptions: {
        workerId: 'w-1',
        rolesOfFolder: workerId => workerId === 'w-2'
          ? pendingW2.promise
          : Promise.resolve(create(ListMemoryRolesResponseSchema, { roles: [gpuOnly] })),
      },
    })
    await chip()
    await settle()
    choose('gpu-role')
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('Codex is not for mac-mini.'))
    expect(screen.getByTestId('launch-agent')).toBeDisabled()

    await waitFor(() => pickMenuValue('worker-select-menu', 'w-2'))
    launch.edit({ workingDir: '/tmp' })
    await settle()

    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.getByTestId('launch-agent')).toBeEnabled()
    const req = await startRequest()
    expect(req.launch?.roleId).toBe('gpu-role')
    expect(req.roleAgent).toBeUndefined()
  })

  it('sends an empty role_agent when the selected program matches no agent, and omits role_agent before folder roles arrive', async () => {
    const pendingRoles = deferred<ReturnType<typeof create<typeof ListMemoryRolesResponseSchema>>>()
    const { startRequest } = open([ON_CALL], {
      storeOptions: {
        rolesOfFolder: () => pendingRoles.promise,
      },
    })
    await chip()
    choose('on-call')
    const beforeArrive = await startRequest()
    expect(beforeArrive.launch?.roleId).toBe('on-call')
    expect(beforeArrive.roleAgent).toBeUndefined()

    pendingRoles.resolve(create(ListMemoryRolesResponseSchema, { roles: [ON_CALL] }))
    await settle()
    fireEvent.click(model())
    fireEvent.click(screen.getByTestId(`agent-provider-option-${CODEX}`))
    await waitFor(() => expect(model()).toHaveTextContent('Codex'))
    const unmatched = await startRequest()
    expect(unmatched.launch?.roleId).toBe('on-call')
    expect(unmatched.roleAgent).toEqual(create(RoleAgentSchema))
  })

  it('selects only_worker for a user role, but never changes machine for a repository role', async () => {
    const userOnlyGpu = roleView('gpu-user', { name: 'GPU User', agents: [{ provider: CODEX }] }, { onlyWorker: 'gpu-1', allowedHere: [true] })
    const repoOnlyGpu = roleView('repository:GPU Repo', { name: 'GPU Repo', agents: [{ provider: CODEX }] }, { onlyWorker: 'gpu-1', allowedHere: [true] })
    const { launch } = open([userOnlyGpu], {
      launch: testLaunch('agent', 'w-1', '/repo/payments-api'),
      storeOptions: {
        folderRoles: {
          '/repo/payments-api': {
            file: { path: '/repo/payments-api/.leapmux/conf/roles.yaml', repository: 'github.com/acme/payments-api' },
            roles: [repoOnlyGpu],
          },
        },
      },
    })
    await chip()
    await settle()

    // Repository role keeps w-1.
    choose('repository:GPU Repo')
    expect(launch.form.workerId).toBe('w-1')

    // User role with only_worker='gpu-1' switches to w-2.
    choose('gpu-user')
    await waitFor(() => expect(launch.form.workerId).toBe('w-2'))
  })

  it('hides repository roles under Scratch and keeps a repository role name on a history fork even when the file lacks it', async () => {
    const repoRole = roleView('repository:Release notes', { name: 'Release notes', agents: [{ provider: CLAUDE_CODE }] })
    const launch = testLaunch('agent', 'w-1', '/repo/payments-api')
    const { start } = open([ON_CALL], {
      launch,
      storeOptions: {
        folderRoles: {
          '/repo/payments-api': {
            file: { path: '/repo/payments-api/.leapmux/conf/roles.yaml', repository: 'github.com/acme/payments-api' },
            roles: [repoRole],
          },
        },
      },
    })
    await chip()
    await settle()
    fireEvent.click(await chip())
    expect(screen.getByText('Roles in payments-api')).toBeVisible()
    fireEvent.click(await chip())

    // Toggle Scratch -> repository group disappears.
    launch.setScratch(true)
    launch.edit({ workingDir: '' })
    await settle()
    fireEvent.click(await chip())
    expect(screen.queryByText('Roles in payments-api')).toBeNull()
    expect(await start()).toBeDefined()
  })

  it('updates the repository roles group when changing folders, including a file fault and a folder without roles.yaml', async () => {
    const repoA = roleView('repository:Release notes', { name: 'Release notes', agents: [{ provider: CLAUDE_CODE }] })
    const repoB = roleView('repository:Security audit', { name: 'Security audit', agents: [{ provider: CODEX }] })
    const launch = testLaunch('agent', 'w-1', '/repo/payments-api')
    open([ON_CALL], {
      launch,
      storeOptions: {
        folderRoles: {
          '/repo/payments-api': {
            file: { path: '/repo/payments-api/.leapmux/conf/roles.yaml', repository: 'github.com/acme/payments-api' },
            roles: [repoA],
          },
          '/repo/billing-web': {
            file: { path: '/repo/billing-web/.leapmux/conf/roles.yaml', repository: 'github.com/acme/billing-web' },
            roles: [repoB],
          },
          '/repo/broken': {
            file: { path: '/repo/broken/.leapmux/conf/roles.yaml', repository: 'github.com/acme/broken', fault: 'line 4: unknown key "modle"' },
            roles: [],
          },
        },
      },
    })
    await chip()
    await settle()

    fireEvent.click(await chip())
    expect(screen.getByText('Roles in payments-api')).toBeVisible()
    expect(screen.getByTestId('loading-menu-option-repository:Release notes')).toBeInTheDocument()
    fireEvent.click(await chip())

    // Switch to another repository with its own roles.yaml.
    launch.edit({ workingDir: '/repo/billing-web' })
    await settle()
    fireEvent.click(await chip())
    await waitFor(() => expect(screen.getByText('Roles in billing-web')).toBeVisible())
    expect(screen.queryByText('Roles in payments-api')).toBeNull()
    expect(screen.getByTestId('loading-menu-option-repository:Security audit')).toBeInTheDocument()
    fireEvent.click(await chip())

    // Switch to a folder with a roles.yaml fault.
    launch.edit({ workingDir: '/repo/broken' })
    await settle()
    fireEvent.click(await chip())
    await waitFor(() => expect(screen.getByText('Roles in broken')).toBeVisible())
    expect(screen.getByTestId('launcher-role-file-fault')).toHaveTextContent('roles.yaml has a fault in line 4: unknown key "modle".')
    fireEvent.click(await chip())

    // Switch to a folder without roles.yaml.
    launch.edit({ workingDir: '/tmp/no-roles' })
    await settle()
    fireEvent.click(await chip())
    await waitFor(() => expect(screen.queryByText(/^Roles in /)).toBeNull())
    expect(screen.queryByTestId('launcher-role-file-fault')).toBeNull()
  })

  it('re-picks firstThatStarts on machine switch until clicked, keeps a clicked agent across machine switch, and switches agent on program change', async () => {
    const roleW1 = roleView('multi', {
      name: 'Reviewer',
      agents: [
        { provider: CODEX, model: 'gpt-6', effort: 'low' },
        { provider: CLAUDE_CODE, model: 'opus', effort: 'high' },
      ],
    }, { allowedHere: [false, true] })
    const roleW2 = roleView('multi', {
      name: 'Reviewer',
      agents: [
        { provider: CODEX, model: 'gpt-6', effort: 'low' },
        { provider: CLAUDE_CODE, model: 'opus', effort: 'high' },
      ],
    }, { allowedHere: [true, true] })
    machines['w-2'] = [CLAUDE, catalogWith(CODEX, { model: ['gpt-6'], effort: ['medium', 'low'] })]

    const { launch, startRequest } = open([roleW1], {
      storeOptions: {
        workerId: 'w-1',
        rolesOfFolder: workerId => Promise.resolve(create(ListMemoryRolesResponseSchema, {
          roles: [workerId === 'w-2' ? roleW2 : roleW1],
        })),
      },
    })
    await chip()
    await settle()
    choose('multi')
    // On w-1, Codex (#1) is disallowed, so firstThatStarts picks Claude Code (#2).
    await waitFor(() => expect(model()).toHaveTextContent('Claude Code·Opus'))

    // Without clicking an agent in Agents of …, switching to w-2 re-runs firstThatStarts and picks Codex (#1).
    await waitFor(() => pickMenuValue('worker-select-menu', 'w-2'))
    launch.edit({ workingDir: '/tmp' })
    await settle()
    await waitFor(() => expect(model()).toHaveTextContent('Codex·Gpt-6'))

    // Click the second agent (Claude Code · Opus) in Agents of Reviewer on w-2.
    fireEvent.click(await chip())
    fireEvent.click(screen.getByTestId('launcher-role-agent-2'))
    await waitFor(() => expect(model()).toHaveTextContent('Claude Code·Opus'))
    expect(launch.form.roleAgentNumber).toBe(2)

    // Switching back to w-1 and then to w-2 keeps the clicked agent (#2) instead of jumping back to #1.
    await waitFor(() => pickMenuValue('worker-select-menu', 'w-1'))
    launch.edit({ workingDir: '/tmp' })
    await settle()
    expect(model()).toHaveTextContent('Claude Code·Opus')
    await waitFor(() => pickMenuValue('worker-select-menu', 'w-2'))
    launch.edit({ workingDir: '/tmp' })
    await settle()
    expect(model()).toHaveTextContent('Claude Code·Opus')
    expect(launch.form.roleAgentNumber).toBe(2)

    // Changing the program in the model picker to Codex clears the clicked agent and fills in the first Codex agent's options.
    fireEvent.click(model())
    fireEvent.click(screen.getByTestId(`agent-provider-option-${CODEX}`))
    await waitFor(() => expect(model()).toHaveTextContent('Codex·Gpt-6'))
    expect(launch.form.roleAgentNumber).toBeUndefined()
    const req = await startRequest()
    expect(req).toMatchObject({
      launch: { roleId: 'multi', agentProvider: CODEX, options: { model: 'gpt-6', effort: 'low' } },
      roleAgent: create(RoleAgentSchema, { provider: CODEX, model: 'gpt-6', effort: 'low' }),
    })
  })

  it('shows repository role name in chip on a history fork even when the file lacks the role, and omits roleId on submit', async () => {
    const forkSource = {
      header: <p>Fork</p>,
      resumable: false,
      providerLocked: true,
      defaultAgentProvider: CLAUDE_CODE,
      initialOptions: { model: 'sonnet' },
      initialRoleId: 'repository:Gone Repo Role',
      launch: testLaunch('agent', 'w-1', '/tmp', 'source'),
    }
    const { startRequest } = open([ON_CALL], forkSource)
    expect(await chip()).toHaveTextContent('Gone Repo Role')
    const launched = await startRequest()
    expect(launched.launch).not.toHaveProperty('roleId')
    expect(launched).not.toHaveProperty('roleAgent')
  })

  it('hides launchDefault permission when a role agent sets a permission option like permission_profile', async () => {
    machines['w-1'] = [create(AvailableAgentProviderSchema, {
      provider: CODEX,
      optionGroups: [
        { id: 'model', label: 'Model', mutable: true, currentValue: 'gpt-6', defaultValue: 'gpt-6', options: [{ id: 'gpt-6', name: 'GPT-6' }] },
        { id: 'permissionMode', label: 'Approval', mutable: true, currentValue: 'on-request', defaultValue: 'on-request', options: [{ id: 'on-request', name: 'On Request' }, { id: 'never', name: 'Never' }] },
        { id: 'permission_profile', label: 'Permissions', mutable: true, currentValue: 'workspace', defaultValue: 'workspace', options: [{ id: 'workspace', name: 'Workspace' }, { id: 'full-access', name: 'Full Access' }] },
      ],
      permissionPresets: [
        { kind: PermissionPresetKind.SMART, options: { permissionMode: 'on-request', permission_profile: 'workspace' } },
        { kind: PermissionPresetKind.BYPASS, options: { permissionMode: 'never', permission_profile: 'full-access' } },
      ],
    })]
    const customPerm = roleView('custom-perm', {
      name: 'Custom Perm',
      agents: [{ provider: CODEX, options: { permission_profile: 'full-access' } }],
    })
    const { start } = open([customPerm], {
      launchDefault: { provider: AgentProvider.UNSPECIFIED, model: '', effort: '', permission: DefaultPermission.BYPASS },
    })
    await chip()
    await settle()
    expect(screen.getByTestId('launcher-opt-permissionMode-trigger')).toHaveTextContent('Never')
    choose('custom-perm')
    await waitFor(() => expect(screen.getByTestId('launcher-opt-permissionMode-trigger')).toHaveTextContent('On Request'))
    const launched = await start()
    expect(launched.options?.permission_profile).toBe('full-access')
    expect(launched.options?.permissionMode).not.toBe('never')
  })

  it('keeps matching-provider default effort when a role sets only model, and drops cross-provider default effort', async () => {
    machines['w-1'] = [CLAUDE, catalogWith(CODEX, { model: ['gpt-6'], effort: ['medium', 'high', 'low'] }), catalogWith(PI, { model: ['glm'] })]
    const modelOnlyRole = roleView('model-only', {
      name: 'Model Only',
      agents: [{ provider: CLAUDE_CODE, model: 'sonnet' }],
    })
    const codexRole = roleView('codex-role', {
      name: 'Codex Role',
      agents: [{ provider: CODEX }],
    })
    const { start } = open([modelOnlyRole, codexRole], {
      launchDefault: {
        provider: CLAUDE_CODE,
        model: 'opus',
        effort: 'high',
        permission: DefaultPermission.SMART,
      },
    })
    await chip()
    await settle()
    choose('model-only')
    await waitFor(() => expect(screen.getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Sonnet'))
    expect(screen.getByTestId('launcher-effort-trigger')).toHaveTextContent('High')

    choose('codex-role')
    await waitFor(() => expect(screen.getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Codex'))
    expect(screen.getByTestId('launcher-effort-trigger')).toHaveTextContent('Medium')
    const launched = await start()
    expect(launched.options?.effort).toBeUndefined()
  })
})

describe('the role in the launcher of a fork', () => {
  const source = { header: <p>Fork</p>, resumable: false, providerLocked: true, defaultAgentProvider: CLAUDE_CODE, initialOptions: { model: 'sonnet', effort: 'low', permissionMode: 'plan' }, initialRoleId: 'on-call', initialWithoutWorkspaceMemory: true }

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

  it('sends an empty role_agent on a Settings-only fork whose role nobody selected', async () => {
    const pendingRoles = deferred<ReturnType<typeof create<typeof ListMemoryRolesResponseSchema>>>()
    const { startRequest, launch } = open(undefined, {
      ...source,
      launch: withHistory(),
      storeOptions: {
        rolesOfFolder: () => pendingRoles.promise,
      },
    })
    expect(await chip()).toHaveTextContent('On call')
    launch.edit({ history: false })
    const req = await startRequest()
    expect(req.launch).toMatchObject({ roleId: 'on-call', withoutWorkspaceMemory: true, options: source.initialOptions })
    expect(req.roleAgent).toEqual(create(RoleAgentSchema))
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
