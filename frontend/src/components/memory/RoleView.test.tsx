import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AvailableAgentProviderSchema } from '~/generated/proto/leapmux/v1/agent_pb'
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
  ListAgentCommandsResponseSchema,
  PermissionPresetKind,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { loadEmojiDataset, loadEntityDataset } from '~/lib/completion/unicodeLoader'
import { memoryMachine, memoryMachines, memoryWorkerRpc } from '~/test-support/fakeMemoryWorker'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { idle, openLevel, renderMemoryView, type } from '~/test-support/memoryView'
import { roleView } from '~/test-support/roles'

vi.mock('~/stores/workerInfo.store', () => ({ workerInfoStore: { getName: (id: string) => id } }))
// oxlint-disable-next-line eslint/no-use-before-define -- Providers are read after module setup.
vi.mock('~/api/workerRpc', () => memoryWorkerRpc(() => PROVIDERS))
const { MemoryDialog } = await import('./MemoryDialog')
const { createMemoryStore } = await import('~/stores/memory.store')
const { setCompletionMentionsProviderForTests } = await import('~/lib/completion/sources/mentionSource')
const { resetSkillSourceCacheForTests } = await import('~/lib/completion/sources/skillSource')
const parts = { MemoryDialog, createMemoryStore }

const CLAUDE: MessageInitShape<typeof AvailableAgentProviderSchema> = {
  provider: AgentProvider.CLAUDE_CODE,
  optionGroups: [
    { id: 'model', label: 'Model', mutable: true, options: [{ id: 'opus', name: 'Opus' }, { id: 'haiku', name: 'Haiku' }] },
    { id: 'effort', label: 'Effort', mutable: true, options: [{ id: 'low', name: 'Low' }, { id: 'high', name: 'High' }] },
    { id: 'permissionMode', label: 'Permission Mode', mutable: true, options: [{ id: 'auto', name: 'Auto Mode' }] },
  ],
  permissionPresets: [{ kind: PermissionPresetKind.SMART, options: { permissionMode: 'auto' } }],
}
const CODEX: MessageInitShape<typeof AvailableAgentProviderSchema> = {
  provider: AgentProvider.CODEX,
  optionGroups: [
    { id: 'model', label: 'Model', mutable: true, options: [{ id: 'gpt-6.2', name: 'GPT-6.2' }] },
    { id: 'effort', label: 'Effort', mutable: true, options: [{ id: 'xhigh', name: 'Extra High' }] },
    { id: 'service_tier', label: 'Fast Mode', mutable: true, options: [{ id: 'fast', name: 'On' }] },
  ],
}
let PROVIDERS: MessageInitShape<typeof AvailableAgentProviderSchema>[] = [CLAUDE, CODEX]

beforeEach(() => {
  setStorageAccountForTests('user-1')
  PROVIDERS = [CLAUDE, CODEX]
})

afterEach(() => {
  cleanup()
  resetSkillSourceCacheForTests()
  setCompletionMentionsProviderForTests(undefined)
  memoryMachines.clear()
  vi.clearAllMocks()
})

describe('RoleView and repository roles in MemoryDialog', () => {
  it('shows a user role with three agents, numbers, When to use it, limits summary, and unavailable reasons', async () => {
    const machine = memoryMachine('mac-mini')
    machine.giveRole('reviewer', {
      name: 'Reviewer',
      whenToUse: 'A second opinion on a plan or a large diff.',
      instructions: 'Report only defects that you can prove in the code.',
      agents: [
        {
          provider: AgentProvider.CODEX,
          model: 'gpt-6.2',
          effort: 'xhigh',
          options: { service_tier: 'fast' },
          workers: ['gpu-*'],
          systems: ['linux'],
        },
        {
          provider: AgentProvider.CLAUDE_CODE,
          model: 'opus',
          effort: 'high',
          permissions: { case: 'permissionMode', value: 'auto' },
        },
        {
          provider: AgentProvider.ANTIGRAVITY_CLI,
          effort: 'high',
        },
      ],
    }, { allowedHere: [false, true, true] })

    await renderMemoryView(parts, { level: 'role:reviewer' })
    await settleWorkerReplies()

    expect(screen.getByText('When to use it')).toBeVisible()
    expect(screen.getByText('A second opinion on a plan or a large diff.')).toBeVisible()
    expect(screen.getByTestId('role-view-agent-0')).toHaveTextContent('1')
    expect(screen.getByTestId('role-view-agent-0')).toHaveTextContent('Not for mac-mini')
    expect(screen.getByTestId('role-view-agent-0')).toHaveTextContent('Only on gpu-*, Linux · Fast Mode: On')
    expect(screen.getByTestId('role-view-agent-1')).toHaveTextContent('2')
    expect(screen.getByTestId('role-view-agent-1')).toHaveTextContent('Claude Code · Opus · High · Auto Mode')
    expect(screen.getByTestId('role-view-agent-2')).toHaveTextContent('3')
    expect(screen.getByTestId('role-view-agent-2')).toHaveTextContent('Not installed on mac-mini')
  })

  it('shows repository roles under Roles in payments-api, hides edit/delete/add controls, and opens the file', async () => {
    PROVIDERS = [CLAUDE]
    const machine = memoryMachine('mac-mini')
    const openFile = vi.fn()
    const repoPath = '/repo/payments-api/.leapmux/conf/roles.yaml'
    machine.giveRepositoryRoles('/repo/payments-api', {
      path: repoPath,
      repository: 'github.com/acme/payments-api',
    }, [
      roleView('repository:Release notes', {
        name: 'Release notes',
        whenToUse: 'Write the notes of a release from its commits.',
        instructions: 'Read the commits since the last tag.',
        agents: [
          { provider: AgentProvider.CLAUDE_CODE, model: 'haiku', effort: 'low', permissions: { case: 'permissionPreset', value: PermissionPresetKind.SMART } },
          { provider: AgentProvider.CODEX, model: 'gpt-6.2', effort: 'low' },
        ],
      }, { allowedHere: [true, true] }),
    ])

    const { onClose } = await renderMemoryView(parts, {}, {
      activeFolder: () => ({ workerId: 'mac-mini', directory: '/repo/payments-api' }),
      openFile,
    })
    await settleWorkerReplies()

    expect(screen.getByTestId('memory-repo-roles-header')).toHaveTextContent('Roles in payments-api')
    await openLevel('Release notes')
    await settleWorkerReplies()

    expect(screen.getByRole('heading', { name: 'Release notes' })).toBeVisible()
    expect(screen.getByText((_, el) => el?.tagName === 'P' && el.textContent === 'From .leapmux/conf/roles.yaml in acme/payments-api')).toBeVisible()
    expect(screen.getByText('Write the notes of a release from its commits.')).toBeVisible()
    expect(screen.getByText('This role has no memory of its own. What its agents learn goes to the repository.')).toBeVisible()
    expect(screen.getByTestId('role-view-agent-1')).toHaveTextContent('Not installed on mac-mini')

    expect(screen.queryByRole('button', { name: 'Edit Role…' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Add Entry' })).toBeNull()
    expect(screen.queryByTestId('memory-level-more')).toBeNull()
    expect(screen.queryByTestId('memory-search')).toBeNull()

    fireEvent.click(screen.getByTestId('memory-open-roles-file'))
    await idle()
    expect(onClose).toHaveBeenCalledOnce()
    expect(openFile).toHaveBeenCalledWith('mac-mini', repoPath, '/repo/payments-api')
  })

  it('hides the repository group without a file, and shows a fault row without hiding user roles', async () => {
    const machine = memoryMachine('mac-mini')
    machine.giveRole('on-call', { name: 'On call' })

    const view1 = await renderMemoryView(parts, {}, {
      activeFolder: () => ({ workerId: 'mac-mini', directory: '/repo/no-file' }),
    })
    await settleWorkerReplies()
    expect(screen.queryByTestId('memory-repo-roles-header')).toBeNull()
    view1.unmount()

    machine.giveRepositoryRoles('/repo/payments-api', {
      path: '/repo/payments-api/.leapmux/conf/roles.yaml',
      repository: 'github.com/acme/payments-api',
      fault: 'line 7: unknown key "modle"',
    }, [])

    await renderMemoryView(parts, {}, {
      activeFolder: () => ({ workerId: 'mac-mini', directory: '/repo/payments-api' }),
    })
    await settleWorkerReplies()

    expect(screen.getByTestId('memory-repo-roles-header')).toHaveTextContent('Roles in payments-api')
    expect(screen.getByTestId('memory-repo-roles-fault')).toHaveTextContent('roles.yaml has a fault in line 7: unknown key "modle".')
    expect(within(screen.getByTestId('memory-levels')).getByRole('button', { name: 'On call' })).toBeVisible()
  })

  it('shows a repository role without an empty-search notice when a search query is active', async () => {
    const machine = memoryMachine('mac-mini')
    machine.give('a', { title: 'Port', text: '5433' })
    machine.giveRepositoryRoles('/repo/payments-api', {
      path: '/repo/payments-api/.leapmux/conf/roles.yaml',
      repository: 'github.com/acme/payments-api',
    }, [
      roleView('repository:Release notes', {
        name: 'Release notes',
        whenToUse: 'Write the notes of a release from its commits.',
        instructions: 'Read the commits since the last tag.',
        agents: [
          { provider: AgentProvider.CLAUDE_CODE, model: 'haiku', effort: 'low' },
        ],
      }, { allowedHere: [true] }),
    ])

    await renderMemoryView(parts, {}, {
      activeFolder: () => ({ workerId: 'mac-mini', directory: '/repo/payments-api' }),
    })
    await settleWorkerReplies()

    await type(screen.getByLabelText('Search the memory'), 'nonexistent')
    expect(screen.getByText('No entry contains “nonexistent”.')).toBeVisible()

    // Switching to a repository role with a level search active must show RoleView and no empty-search notice.
    await openLevel('Release notes')
    await settleWorkerReplies()
    expect(screen.getByRole('heading', { name: 'Release notes' })).toBeVisible()
    expect(screen.getByText('Write the notes of a release from its commits.')).toBeVisible()
    expect(screen.getByText('Read the commits since the last tag.')).toBeVisible()
    expect(screen.getByText('This role has no memory of its own. What its agents learn goes to the repository.')).toBeVisible()
    expect(screen.queryByText(/No entry contains/)).toBeNull()
    expect(screen.queryByTestId('memory-search')).toBeNull()

    // Switching to a repository role while searching all levels must also clear everywhere and show RoleView.
    await openLevel('You')
    fireEvent.keyDown(screen.getByLabelText('Search the memory'), { key: 'Enter' })
    await idle()
    expect(screen.getByRole('heading', { name: 'All Levels' })).toBeVisible()

    await openLevel('Release notes')
    await settleWorkerReplies()
    expect(screen.getByRole('heading', { name: 'Release notes' })).toBeVisible()
    expect(screen.getByText('Write the notes of a release from its commits.')).toBeVisible()
    expect(screen.queryByText(/No entry contains/)).toBeNull()
  })

  it('wires @, :, and & completion into RoleFormFields When to use it and Instructions while excluding the role Name input', async () => {
    await Promise.all([loadEmojiDataset(), loadEntityDataset()])
    setCompletionMentionsProviderForTests(() => [
      { kind: 'memory', id: 'mem_role', label: 'Review Checklist' },
    ])

    const machine = memoryMachine('mac-mini')
    machine.giveRole('reviewer', {
      name: 'Reviewer',
      whenToUse: '',
      instructions: '',
      agents: [{ provider: AgentProvider.CLAUDE_CODE, model: 'opus', effort: 'high' }],
    }, { allowedHere: [true] })

    await renderMemoryView(parts, { level: 'role:reviewer' })
    await settleWorkerReplies()

    fireEvent.click(screen.getByRole('button', { name: 'Edit Role…' }))
    const dialog = await screen.findByTestId('memory-role-dialog')

    // 1. Role `Name` input never attaches completion or auto-replaces.
    const nameInput = within(dialog).getByLabelText('Name') as HTMLInputElement
    nameInput.value = ':laugh:'
    nameInput.setSelectionRange(7, 7)
    fireEvent.input(nameInput)
    expect(nameInput.value).toBe(':laugh:')
    nameInput.value = '@Rev'
    nameInput.setSelectionRange(4, 4)
    fireEvent.input(nameInput)
    await idle()
    expect(within(dialog).queryByRole('option')).toBeNull()
    expect(nameInput.getAttribute('role')).toBeNull()

    // 2. `"When to use it"` input supports `@`, `:`, `&` and blocks `/`.
    const whenInput = within(dialog).getByTestId('role-when-input') as HTMLInputElement
    whenInput.value = '/review'
    whenInput.setSelectionRange(7, 7)
    fireEvent.input(whenInput)
    await idle()
    expect(within(dialog).queryByRole('option')).toBeNull()

    whenInput.value = 'Use @Rev'
    whenInput.setSelectionRange(8, 8)
    fireEvent.input(whenInput)
    expect(await within(dialog).findByRole('option', { name: /Review Checklist/ })).toBeInTheDocument()
    whenInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    expect(whenInput.value).toBe('Use [Review Checklist](leapmux:memory/mem_role) ')

    whenInput.value = ':laugh:'
    whenInput.setSelectionRange(7, 7)
    fireEvent.input(whenInput)
    expect(whenInput.value).toBe('😆')
    whenInput.value = '&middot;'
    whenInput.setSelectionRange(8, 8)
    fireEvent.input(whenInput)
    expect(whenInput.value).toBe('·')

    // 3. Instructions body (`MemoryTextEditor`) supports `@`, `:`, `&` without leading `/`.
    const editorBox = within(dialog).getByTestId('memory-text-box')
    const editorHost = within(dialog).getByTestId('memory-text-editor')
    const pm = await waitFor(() => {
      const el = editorHost.querySelector<HTMLElement>('.ProseMirror')
      expect(el).toBeTruthy()
      return el!
    })
    const pasteBody = (text: string) => {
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

    pasteBody('/review')
    await idle()
    expect(within(editorBox).queryByRole('option')).toBeNull()

    pasteBody('x @Rev')
    expect(await within(editorBox).findByRole('option', { name: /Review Checklist/ })).toBeInTheDocument()
    pm.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
    await waitFor(() => expect(within(editorBox).queryByRole('option')).toBeNull())

    pasteBody('x :sm')
    expect(await within(editorBox).findByRole('option', { name: /:smile:/ })).toBeInTheDocument()
    pm.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
    await waitFor(() => expect(within(editorBox).queryByRole('option')).toBeNull())

    pasteBody('x &mid')
    expect(await within(editorBox).findByRole('option', { name: /&middot;/ })).toBeInTheDocument()
  })

  it('resolves @skill: mentions in RoleFormFields When to use it input', async () => {
    const listCommandsRpc = vi.fn(async () => create(ListAgentCommandsResponseSchema, {
      commands: [
        create(AgentCommandSchema, {
          name: 'review-diff',
          description: 'Review current diff',
          kind: AgentCommandKind.SKILL,
          source: AgentCommandSource.USER,
          leadingText: '/review-diff ',
          availability: AgentCommandAvailability.AVAILABLE,
          userInvocable: true,
        }),
      ],
      origin: AgentCommandOrigin.PREDICTED,
      triggerPrefixes: ['/'],
      revision: 1n,
    }))
    resetSkillSourceCacheForTests(listCommandsRpc)

    const machine = memoryMachine('mac-mini')
    machine.giveRole('reviewer', {
      name: 'Reviewer',
      whenToUse: '',
      instructions: '',
      agents: [{ provider: AgentProvider.CLAUDE_CODE, model: 'opus', effort: 'high' }],
    }, { allowedHere: [true] })

    await renderMemoryView(parts, { level: 'role:reviewer' })
    await settleWorkerReplies()

    fireEvent.click(screen.getByRole('button', { name: 'Edit Role…' }))
    const dialog = await screen.findByTestId('memory-role-dialog')
    const whenInput = within(dialog).getByTestId('role-when-input') as HTMLInputElement

    whenInput.value = 'Run @skill:rev'
    whenInput.setSelectionRange(14, 14)
    fireEvent.input(whenInput)

    expect(await within(dialog).findByRole('option', { name: /\/review-diff/ })).toBeInTheDocument()
    expect(listCommandsRpc).toHaveBeenCalledWith(
      'mac-mini',
      expect.objectContaining({
        target: expect.objectContaining({
          case: 'draft',
          value: expect.objectContaining({ provider: AgentProvider.UNSPECIFIED }),
        }),
      }),
    )

    whenInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    expect(whenInput.value).toBe('Run [／review-diff](leapmux:skill/review-diff) ')
  })
})
