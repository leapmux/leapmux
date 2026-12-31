import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AgentLaunchSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, screen, waitFor, within } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  AgentCommandAvailability,
  AgentCommandKind,
  AgentCommandOrigin,
  AgentCommandSchema,
  AgentCommandSource,
  AgentProvider,
  AvailableAgentProviderSchema,
  AvailableOptionGroupSchema,
  AvailableOptionSchema,
  DefaultPermission,
  ListAgentCommandsResponseSchema,
  ListAvailableProvidersResponseSchema,
  PermissionPresetKind,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { GitMode } from '~/hooks/useGitModeState'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { setCompletionMentionsProviderForTests } from '~/lib/completion/sources/mentionSource'
import { resetSkillSourceCacheForTests } from '~/lib/completion/sources/skillSource'
import { loadEmojiDataset, loadEntityDataset } from '~/lib/completion/unicodeLoader'
import { deferred } from '~/test-support/async'
import { addEvent, automationSpec, form, idle, pickGitMode, press, renderAutomationForm, saveButton, type } from '~/test-support/automationForm'
import { automationWorkerRpc, REPOSITORY } from '~/test-support/automationWorker'
import { pickMenuOption, pickMenuValue } from '~/test-support/menu'
import { roleView } from '~/test-support/roles'
import { reasonOf } from '~/test-support/tooltipReason'
import '~/components/chat/providers'

vi.mock('~/api/workerRpc', async () => (await import('~/test-support/automationWorker')).automationWorkerRpc)
const { AutomationDialog } = await import('./AutomationDialog')

type LaunchInit = MessageInitShape<typeof AgentLaunchSchema>
const stored = (launch: LaunchInit) => renderAutomationForm(AutomationDialog, { spec: automationSpec({ launch }) })
/** A new Automation with prepared values for its launch. */
const prepared = (launch: LaunchInit) => renderAutomationForm(AutomationDialog, { start: { workerId: 'w-1', spec: automationSpec({ launch }) } })
/** A new Automation that misses nothing but what the launcher fills in. */
async function fresh(setup = {}) {
  const view = await renderAutomationForm(AutomationDialog, { start: { workerId: 'w-1', workingDir: REPOSITORY }, ...setup })
  await type(within(form()).getByLabelText('Name'), 'Watch payments-api')
  await addEvent('Time')
  form().querySelector('[data-testid="automation-text-editor"] .ProseMirror p')!.textContent = 'Find the cause.'
  await idle()
  return view
}
const git = (mode: NonNullable<NonNullable<LaunchInit['gitSetup']>['mode']>): LaunchInit => ({ workingDir: REPOSITORY, agentProvider: AgentProvider.CLAUDE_CODE, gitSetup: { mode } as NonNullable<LaunchInit['gitSetup']> })

const prefix = () => screen.queryByLabelText<HTMLInputElement>('Branch prefix')
const warnings = () => within(form()).queryAllByRole('alert').map(alert => alert.textContent)
const SHARED = 'Runs change your files directly. LeapMux cannot undo that. Only one run works at a time.'
const CLEANUP = 'LeapMux deletes the worktrees of old runs. Files that Git ignores go with them.'
async function save(view: Awaited<ReturnType<typeof fresh>>) {
  fireEvent.click(saveButton())
  await idle()
  return view.saved().launch!
}

async function chooseFolder(path: string) {
  fireEvent.click(screen.getByTestId('choose-primary'))
  const field = screen.getByPlaceholderText('Enter path…')
  fireEvent.input(field, { target: { value: path } })
  fireEvent.keyDown(field, { key: 'Enter' })
  fireEvent.click(screen.getByRole('button', { name: 'Use Folder' }))
  await waitFor(() => expect(screen.getByTestId('git-mode-trigger')).toBeInTheDocument())
  await idle()
}

beforeEach(() => setStorageAccountForTests('user-1'))
afterEach(() => {
  cleanup()
  resetSkillSourceCacheForTests()
  setCompletionMentionsProviderForTests(undefined)
  vi.useRealTimers()
  vi.clearAllMocks()
})

describe('the parts of the launcher', () => {
  it('leaves out what belongs to a tab', async () => {
    await fresh()
    expect(screen.getByTestId('choose-primary')).toHaveTextContent('payments-api')
    expect(screen.getByTestId('launcher-role-trigger')).toHaveTextContent('No Role')
    for (const id of ['launch-agent', 'launcher-attach-button', 'launcher-options', 'launcher-keep-draft'])
      expect(screen.queryByTestId(id), id).toBeNull()
    expect(screen.queryByLabelText('Tab title')).toBeNull()
  })

  it('shows the options of a program that has some for its start', async () => {
    const view = await prepared({ agentProvider: AgentProvider.MUSE_CODE, workingDir: REPOSITORY })
    fireEvent.click(screen.getByTestId('launcher-options'))
    const group = within(screen.getByTestId('launcher-options-panel')).getAllByRole('radiogroup')[0]!
    const other = within(group).getAllByRole('radio').find(option => option.getAttribute('aria-checked') !== 'true')!
    fireEvent.click(other)
    await idle()
    expect(Object.keys((await save(view)).options)).toHaveLength(1)
  })

  it('shows the choice about the memory of the workspace only when a file set it', async () => {
    await stored({ workingDir: REPOSITORY, withoutWorkspaceMemory: true })
    fireEvent.click(screen.getByTestId('launcher-options'))
    expect(screen.getByRole('checkbox', { name: 'Start without the memory of the workspace' })).toBeChecked()
  })

  it('says that a program without permissions never asks', async () => {
    await prepared({ agentProvider: AgentProvider.PI, workingDir: REPOSITORY })
    expect(warnings()).toContain('Pi never asks for a permission. Its runs work as with Bypass.')
    cleanup()
    await fresh()
    expect(warnings()).toEqual([])
  })

  it('notes that runs start without earlier notes while shared memory is off', async () => {
    const view = await fresh({ sharedMemoryEnabled: false })
    expect(screen.getByText('Each run starts without the notes of the earlier ones.')).toBeVisible()
    view.setSharedMemoryEnabled(true)
    await idle()
    expect(screen.queryByText('Each run starts without the notes of the earlier ones.')).toBeNull()
    cleanup()
    await renderAutomationForm(AutomationDialog, {
      sharedMemoryEnabled: false,
      start: {
        workerId: 'w-1',
        spec: automationSpec({ tidiesMemory: true, launch: { scratch: true, workingDir: '', agentProvider: AgentProvider.CLAUDE_CODE } }),
      },
    })
    expect(screen.queryByText('Each run starts without the notes of the earlier ones.')).toBeNull()
  })
})

describe('the choices of the launcher', () => {
  it('leaves the default permissions open, and shows them', async () => {
    const view = await fresh({
      launchDefault: { provider: AgentProvider.UNSPECIFIED, model: '', effort: '', permission: DefaultPermission.BYPASS },
    })
    expect(screen.getByTestId('launcher-mode-trigger')).toHaveTextContent('Bypass')
    expect(await save(view)).toMatchObject({ permissionPreset: PermissionPresetKind.UNSPECIFIED, options: {} })
  })

  it('freezes new_automations agent, model, and effort while keeping unbroken Smart permissions graceful, and omits them when a role sets them or for stored Automations', async () => {
    const view = await fresh({
      launchDefault: {
        provider: AgentProvider.CLAUDE_CODE,
        model: 'haiku',
        effort: 'high',
        permission: DefaultPermission.SMART,
      },
    })
    expect(screen.getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Haiku')
    expect(screen.getByTestId('launcher-effort-trigger')).toHaveTextContent('High')
    expect(screen.getByTestId('launcher-mode-trigger')).toHaveTextContent('Auto')
    expect(await save(view)).toMatchObject({
      agentProvider: AgentProvider.CLAUDE_CODE,
      permissionPreset: PermissionPresetKind.UNSPECIFIED,
      options: { model: 'haiku', effort: 'high' },
    })

    // Selecting a role that sets model and effort omits launchDefault model/effort from saved spec.
    pickMenuValue('launcher-role', 'on-call')
    await idle()
    expect(await save(view)).toMatchObject({
      roleId: 'on-call',
      agentProvider: AgentProvider.CLAUDE_CODE,
      options: {},
    })

    // Stored Automation ignores launchDefault completely even when provider matches.
    cleanup()
    const edited = await renderAutomationForm(AutomationDialog, {
      spec: automationSpec({
        launch: {
          workingDir: REPOSITORY,
          agentProvider: AgentProvider.CLAUDE_CODE,
          permissionPreset: PermissionPresetKind.SMART,
          options: {},
        },
      }),
      launchDefault: {
        provider: AgentProvider.CLAUDE_CODE,
        model: 'haiku',
        effort: 'high',
        permission: DefaultPermission.BYPASS,
      },
    })
    expect(screen.getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Claude Code')
    expect(screen.getByTestId('launcher-model-picker-trigger')).not.toHaveTextContent('Haiku')
    expect(screen.getByTestId('launcher-effort-trigger')).not.toHaveTextContent('High')
    expect(screen.getByTestId('launcher-mode-trigger')).toHaveTextContent('Auto')
    await type(within(form()).getByLabelText('Name'), 'Watch payments-api edited')
    await idle()
    expect(await save(edited)).toMatchObject({
      agentProvider: AgentProvider.CLAUDE_CODE,
      options: {},
    })
  })

  it('omits effort from AutomationSpec.Launch when switching a new Automation to a model without an effort axis', async () => {
    const effortGroup = create(AvailableOptionGroupSchema, {
      id: 'effort',
      label: 'Effort',
      mutable: true,
      currentValue: 'medium',
      defaultValue: 'medium',
      options: [
        create(AvailableOptionSchema, { id: 'medium', name: 'Medium' }),
        create(AvailableOptionSchema, { id: 'high', name: 'High' }),
      ],
    })
    const original = automationWorkerRpc.workerAgent.listAvailableProviders.getMockImplementation()
    automationWorkerRpc.workerAgent.listAvailableProviders.mockImplementation(async () => create(ListAvailableProvidersResponseSchema, {
      providers: [
        create(AvailableAgentProviderSchema, {
          provider: AgentProvider.CLAUDE_CODE,
          optionGroups: [
            create(AvailableOptionGroupSchema, {
              id: 'model',
              label: 'Model',
              mutable: true,
              currentValue: 'opus',
              defaultValue: 'opus',
              options: [
                create(AvailableOptionSchema, {
                  id: 'opus',
                  name: 'Opus',
                  subGroups: [effortGroup],
                }),
                create(AvailableOptionSchema, { id: 'haiku', name: 'Haiku' }),
              ],
            }),
            effortGroup,
          ],
        }),
      ],
    }))
    try {
      const view = await fresh({
        launchDefault: {
          provider: AgentProvider.CLAUDE_CODE,
          model: 'opus',
          effort: 'high',
          permission: DefaultPermission.SMART,
        },
      })
      expect(screen.getByTestId('launcher-effort-trigger')).toHaveTextContent('High')

      fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
      fireEvent.click(await screen.findByRole('menuitemradio', { name: 'Haiku' }))
      await idle()
      expect(screen.queryByTestId('launcher-effort-trigger')).toBeNull()
      expect((await save(view)).options).toEqual({ model: 'haiku' })
    }
    finally {
      if (original)
        automationWorkerRpc.workerAgent.listAvailableProviders.mockImplementation(original)
    }
  })

  it('states a mode of the user, also the default of the program', async () => {
    const view = await fresh()
    expect(screen.getByTestId('launcher-mode-trigger')).toHaveTextContent('Auto')
    fireEvent.click(screen.getByTestId('launcher-mode-trigger'))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Default' }))
    await idle()
    expect((await save(view)).options).toEqual({ permissionMode: 'default' })
  })

  it('asks for no preference in a stored Automation', async () => {
    await stored({ workingDir: REPOSITORY, agentProvider: AgentProvider.CLAUDE_CODE, options: { permissionMode: 'plan' } })
    expect(screen.getByTestId('launcher-mode-trigger')).toHaveTextContent('Plan')
  })

  it('stores only the own choices, and not the ones of the role', async () => {
    const view = await fresh()
    pickMenuValue('launcher-role', 'on-call')
    await idle()
    expect(screen.getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Haiku')
    expect(screen.getByTestId('launcher-mode-trigger')).toHaveTextContent('Bypass')
    fireEvent.click(screen.getByTestId('launcher-effort-trigger'))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Medium' }))
    await idle()
    expect(await save(view)).toMatchObject({ roleId: 'on-call', agentProvider: AgentProvider.CLAUDE_CODE, options: { effort: 'medium' }, permissionPreset: PermissionPresetKind.UNSPECIFIED })
  })

  it('sends the program that a role shows, and keeps a program that the user selects after it', async () => {
    const view = await fresh()
    pickMenuValue('launcher-role', 'reviewer')
    await idle()
    expect(screen.getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Codex')
    expect((await save(view)).agentProvider).toBe(AgentProvider.CODEX)
    fireEvent.click(screen.getByTestId('launcher-model-picker-trigger'))
    fireEvent.click(screen.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`))
    await idle()
    expect(await save(view)).toMatchObject({ roleId: 'reviewer', agentProvider: AgentProvider.CLAUDE_CODE })
  })

  it('shows a stored preset as the present mode, and stores another one as a preset', async () => {
    const view = await stored({ workingDir: REPOSITORY, agentProvider: AgentProvider.CLAUDE_CODE, permissionPreset: PermissionPresetKind.BYPASS })
    expect(screen.getByTestId('launcher-mode-trigger')).toHaveTextContent('Bypass')
    fireEvent.click(screen.getByTestId('launcher-more-options-trigger'))
    fireEvent.click(screen.getByTestId(`launcher-preset-${PermissionPresetKind.SMART}`))
    await idle()
    expect(await save(view)).toMatchObject({ permissionPreset: PermissionPresetKind.SMART, options: {} })
  })

  it('shows the first agent that starts for a multi-agent role, hides Agents of …, sends the shown program, and keeps the machine on only_worker', async () => {
    const multi = roleView('multi', {
      name: 'Reviewer',
      agents: [
        { provider: AgentProvider.CODEX, model: 'gpt-6' },
        { provider: AgentProvider.CLAUDE_CODE, model: 'haiku', effort: 'high' },
      ],
    }, { allowedHere: [false, true], onlyWorker: 'w-2' })
    const view = await fresh({ roles: [multi] })
    pickMenuValue('launcher-role', 'multi')
    await idle()

    // First agent (Codex) is not allowed here, so the second agent (Claude Code · Haiku) starts.
    expect(screen.getByTestId('launcher-model-picker-trigger')).toHaveTextContent('Claude Code·Haiku')
    // Machine stays w-1 despite onlyWorker='w-2'.
    expect(screen.getByTestId('worker-select-menu-trigger')).toHaveTextContent('w-1')
    // Role menu hides "Agents of Reviewer".
    fireEvent.click(screen.getByTestId('launcher-role-trigger'))
    expect(screen.queryByText('Agents of Reviewer')).toBeNull()
    fireEvent.click(screen.getByTestId('launcher-role-trigger'))

    expect(await save(view)).toMatchObject({ roleId: 'multi', agentProvider: AgentProvider.CLAUDE_CODE })
  })
})

describe('the Git mode of a run', () => {
  it('starts with a new worktree, from the remote branch', async () => {
    const view = await fresh()
    expect(screen.getByTestId('git-mode-trigger')).toHaveTextContent('main·Create New Worktree')
    expect(prefix()).toHaveValue('automation/watch-payments-api')
    expect(screen.getByText(CLEANUP)).toBeVisible()
    expect(warnings()).toEqual([])
    expect(automationWorkerRpc.workerGit.getGitWorkingTreeState, 'its state of today means nothing for a later run').not.toHaveBeenCalled()
    expect((await save(view)).gitSetup!.mode).toMatchObject({ case: 'createWorktree', value: { branch: 'automation/watch-payments-api', baseBranch: 'refs/remotes/origin/main' } })
  })

  it.each([
    ['Use Current State', GitMode.Current, SHARED],
    ['Create New Branch', GitMode.CreateBranch, `Each run creates a branch and switches this folder to it, also while you work there. ${SHARED}`],
    ['Use Existing Worktree', GitMode.UseWorktree, SHARED],
  ])('warns about the shared folder of %s', async (_name, mode, warning) => {
    await fresh()
    await pickGitMode(mode)
    expect(warnings()).toEqual([warning])
    expect(screen.queryByText(CLEANUP)).toBeNull()
    expect(prefix() !== null, 'only two modes create a branch').toBe(mode === GitMode.CreateBranch)
  })

  it('gives the branch in the warning of Switch to Branch, once the user selected one', async () => {
    const view = await fresh()
    await pickGitMode(GitMode.SwitchBranch)
    expect(warnings()).toEqual([SHARED])
    expect(reasonOf(saveButton())).toBe('Choose a branch.')
    pickMenuOption('branch-select-menu', 'release/1.4')
    await idle()
    expect(warnings()).toEqual([`Each run switches this folder to release/1.4, also while you work there. ${SHARED}`])
    expect(prefix()).toBeNull()
    expect((await save(view)).gitSetup!.mode).toEqual({ case: 'checkoutBranch', value: 'refs/heads/release/1.4' })
  })

  it('says for Scratch what happens with the folder, and warns about nothing', async () => {
    const view = await prepared({ scratch: true })
    expect(screen.getByText('Each run starts in a new folder on this Worker. LeapMux deletes the folder together with the run.')).toBeVisible()
    expect(screen.queryByText('Previous Scratch Folders')).toBeNull()
    expect(screen.queryByTestId('git-mode-trigger')).toBeNull()
    expect(warnings()).toEqual([])
    expect(screen.queryByText(CLEANUP)).toBeNull()
    expect(await save(view)).toMatchObject({ scratch: true, workingDir: '' })
  })

  it('warns about a folder outside of Git', async () => {
    const view = await fresh({ start: { workerId: 'w-1', workingDir: '/tmp' } })
    expect(screen.queryByTestId('git-mode-trigger')).toBeNull()
    expect(warnings()).toEqual([SHARED])
    expect((await save(view)).gitSetup).toBeUndefined()
  })

  it('says nothing about the folder, and saves nothing, until the machine read it', async () => {
    const answer = deferred<Awaited<ReturnType<typeof automationWorkerRpc.workerGit.getGitInfo>>>()
    automationWorkerRpc.workerGit.getGitInfo.mockReturnValueOnce(answer.promise)
    await fresh()
    expect(warnings()).toEqual([])
    expect(reasonOf(saveButton())).toBe('The machine still reads the folder.')
    answer.resolve({ isGitRepo: true, isRepoRoot: true, isWorktreeRoot: false, repoRoot: REPOSITORY, repoDirName: 'payments-api', currentBranch: 'main', attachedBranch: 'main', errorHint: '' })
    await idle()
    expect(screen.getByTestId('git-mode-trigger')).toHaveTextContent('Create New Worktree')
    expect(saveButton()).toBeEnabled()
  })

  it('starts again with a new worktree in another folder, and keeps the choice for the first one', async () => {
    await fresh()
    await pickGitMode(GitMode.Current)
    await chooseFolder('/src/other')
    expect(screen.getByTestId('git-mode-trigger')).toHaveTextContent('Create New Worktree')
    await chooseFolder(REPOSITORY)
    expect(screen.getByTestId('git-mode-trigger')).toHaveTextContent('Use Current State')
  })
})

describe('a stored Git choice', () => {
  it.each([
    ['createWorktree', git({ case: 'createWorktree', value: { branch: 'automation/watch', baseBranch: 'origin/main' } }), 'Create New Worktree', 'origin/main'],
    ['createBranch', git({ case: 'createBranch', value: { name: 'auto', baseBranch: '' } }), 'Create New Branch', 'Current branch'],
  ])('shows %s, and keeps it beside a change of the prefix', async (_name, launch, mode, base) => {
    const view = await stored(launch)
    expect(screen.getByTestId('git-mode-trigger')).toHaveTextContent(mode)
    expect(screen.getByTestId('branch-select-menu-trigger')).toHaveTextContent(base)
    await type(prefix()!, 'other')
    const { value } = (await save(view)).gitSetup!.mode as { value: { baseBranch: string } }
    expect(value).toMatchObject({ baseBranch: base === 'Current branch' ? '' : base })
  })

  it('shows the branch of Switch to Branch, and the worktree of Use Existing Worktree', async () => {
    await stored(git({ case: 'checkoutBranch', value: 'refs/remotes/origin/feature:refs/heads/feature' }))
    expect(screen.getByTestId('branch-select-menu-trigger')).toHaveTextContent('feature')
    expect(warnings()).toEqual([`Each run switches this folder to feature, also while you work there. ${SHARED}`])
    expect(saveButton()).toBeEnabled()
    cleanup()
    await stored(git({ case: 'useWorktree', value: { selector: { case: 'branch', value: 'fix' } } }))
    expect(screen.getByTestId('worktree-select-menu-trigger')).toHaveTextContent('fix — /src/fix')
    expect(saveButton()).toBeEnabled()
  })

  it('keeps Use Current State', async () => {
    await stored({ workingDir: REPOSITORY })
    expect(screen.getByTestId('git-mode-trigger')).toHaveTextContent('Use Current State')
    expect(warnings()).toEqual([SHARED])
  })
})

describe('the branch prefix', () => {
  const example = () => screen.getByText(/^Each run gets its own branch/).textContent

  it('follows the name until the user edits it, and the example follows the prefix', async () => {
    vi.useFakeTimers({ now: new Date(2026, 11, 28, 9, 12), toFake: ['Date'] })
    await fresh()
    expect(example()).toBe('Each run gets its own branch, such as automation/watch-payments-api-20261228-0912-4f2a.')
    await type(within(form()).getByLabelText('Name'), 'Disk')
    expect(prefix()).toHaveValue('automation/disk')
    await type(prefix()!, 'automation/x')
    expect(example()).toBe('Each run gets its own branch, such as automation/x-20261228-0912-4f2a.')
    await type(within(form()).getByLabelText('Name'), 'Other')
    expect(prefix()).toHaveValue('automation/x')
    expect(screen.queryByRole('button', { name: 'Generate Random Name' })).toBeNull()
  })

  it('says why it gives no branch name, and turns the button off', async () => {
    await fresh()
    await type(prefix()!, 'automation/watch..ci')
    expect(warnings()).toEqual(['This gives no valid branch name: it must not contain “..”.'])
    expect(prefix()).toHaveAttribute('aria-invalid', 'true')
    expect(screen.queryByText(/^Each run gets its own branch/)).toBeNull()
    expect(saveButton()).toBeDisabled()
    expect(reasonOf(saveButton())).toBe('Correct the branch prefix.')
    await type(prefix()!, 'automation/watch')
    expect(saveButton()).toBeEnabled()
  })

  it('stays when the user goes to Scratch and back', async () => {
    await fresh()
    await type(prefix()!, 'automation/x')
    await press('Scratch')
    expect(prefix()).toBeNull()
    await press('Scratch')
    await chooseFolder(REPOSITORY)
    expect(prefix()).toHaveValue('automation/x')
  })
})

function pasteIntoProseMirror(pm: HTMLElement, text: string): void {
  pm.focus()
  const event = new Event('paste', { bubbles: true, cancelable: true })
  Object.defineProperty(event, 'clipboardData', {
    value: {
      getData: (mime: string) => (mime === 'text/plain' ? text : ''),
      items: [],
      files: [],
      types: ['text/plain'],
    },
  })
  pm.dispatchEvent(event)
}

describe('automation editor completion', () => {
  it('keeps leading / closed while opening @skill: mentions and supporting : and & completion', async () => {
    await Promise.all([loadEmojiDataset(), loadEntityDataset()])
    const listCommandsRpc = vi.fn(async () => create(ListAgentCommandsResponseSchema, {
      commands: [
        create(AgentCommandSchema, {
          name: 'triage',
          description: 'Triage new failures',
          kind: AgentCommandKind.SKILL,
          source: AgentCommandSource.PROJECT,
          leadingText: '/triage ',
          availability: AgentCommandAvailability.AVAILABLE,
          userInvocable: true,
        }),
      ],
      origin: AgentCommandOrigin.PREDICTED,
      triggerPrefixes: ['/'],
      revision: 1n,
    }))
    resetSkillSourceCacheForTests(listCommandsRpc)

    await renderAutomationForm(AutomationDialog, { start: { workerId: 'w-1', workingDir: REPOSITORY } })
    const pm = await waitFor(() => {
      const el = form().querySelector<HTMLElement>('[data-testid="automation-text-editor"] .ProseMirror')
      expect(el).toBeTruthy()
      return el!
    })

    // Leading `/` stays closed and does not fetch executable slash skills in automations.
    pasteIntoProseMirror(pm, '/tri')
    await idle()
    expect(screen.queryByRole('option')).toBeNull()
    expect(listCommandsRpc).not.toHaveBeenCalled()

    // `@skill:` opens reference-only skill completion for the automation's Worker/provider/dir.
    pasteIntoProseMirror(pm, 'x @skill:tri')
    const skillOption = await screen.findByRole('option', { name: /\/triage/ })
    expect(skillOption).toBeInTheDocument()
    expect(listCommandsRpc).toHaveBeenCalledWith('w-1', expect.objectContaining({
      target: expect.objectContaining({ case: 'draft' }),
    }))

    // `:` emoji and `&` character completion also open.
    pasteIntoProseMirror(pm, 'x :sm')
    expect(await screen.findByRole('option', { name: /:smile:/ })).toBeInTheDocument()
    pasteIntoProseMirror(pm, 'x &mid')
    expect(await screen.findByRole('option', { name: /&middot;/ })).toBeInTheDocument()
  })
})
