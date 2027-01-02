import type { PaletteActions, PaletteSkillTarget } from './commandPalette'
import type { MemoryQuestion } from '~/components/memory/memoryQuestions'
import type { AttentionItem } from '~/components/workspace/attentionQueue'
import type { MemoryEntryView, MemoryLevel } from '~/generated/proto/leapmux/v1/memory_pb'
import type { ResolvedPin } from '~/stores/checkoutPins.store'
import type { ControlRequest } from '~/stores/control.store'
import type { RepoGitStore } from '~/stores/repoGit'
import type { AgentTab, Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentActivityState, AgentCommandAvailability, AgentCommandKind, AgentCommandOrigin, AgentCommandSchema, AgentCommandSource, AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { GitFileStatusEntrySchema, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { MemoryEntryViewSchema } from '~/generated/proto/leapmux/v1/memory_pb'
import { registerCommand, resetCommands } from '~/lib/shortcuts/commands'
import { resetContext, setContext } from '~/lib/shortcuts/context'
import { formatShortcut } from '~/lib/shortcuts/display'
import { activateBindings, unbindAll } from '~/lib/shortcuts/keybindings'
import { prependToAgentEditor, registerEditorRef, unregisterEditorRef } from '~/stores/editorRef.store'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { claudeSettings } from '~/test-support/agentSettings'
import { levels } from '~/test-support/fakeMemoryWorker'
import { fakeTitleOf, titledWorkspace } from '~/test-support/workspaceTitles'
import { agentCommandsToPaletteSkills, paletteContent, skillTargetToCompletionContext } from './commandPalette'
import { CommandPaletteDialog } from './CommandPaletteDialog'
import { canFastPathRunPaletteSkillWith, preparePaletteSkillWith, resolvePaletteSkillTargetsWith, runPaletteSkillWith } from './paletteSkillPolicy'
import { createShellMentionActivator } from './shellMentionActivation'
import '~/components/chat/providers'

function agent(id: string, title: string, workspaceId = 'ws-1', fields: Partial<AgentTab> = {}): AgentTab {
  return { type: TabType.AGENT, id, title, workspaceId, workerId: 'w1', ...fields }
}

function waiting(tab: AgentTab, prompt: ControlRequest['prompt'], workspaceTitle = 'Auth PKCE'): AttentionItem {
  return {
    kind: 'tab',
    key: `${tab.type}:${tab.id}`,
    title: tab.title ?? '',
    tab,
    workspaceId: tab.workspaceId,
    workspaceTitle,
    tier: 'action',
    reasonLabel: 'Needs answer',
    subtitle: '',
    pendingCount: 1,
    timestamp: 0,
    dismissable: false,
    request: { requestId: 'r', agentId: tab.id, prompt, editorRole: 'none', payload: {} },
  }
}

function memoryQuestionItem(): AttentionItem {
  return { kind: 'memory', key: 'memory:q', title: 'Change an entry', tier: 'question', reasonLabel: 'Codex asks', subtitle: '', timestamp: 0, dismissable: false, question: {} as MemoryQuestion }
}

const BASH: ControlRequest['prompt'] = { kind: 'permission', permission: { title: 'Bash', command: 'task  test-backend-fast\n-- -short', options: [] } }

let actions: { [K in keyof PaletteActions]-?: ReturnType<typeof vi.fn<NonNullable<PaletteActions[K]>>> }
const run = vi.fn()
const onClose = vi.fn()
const onOpenPreferences = vi.fn()

beforeEach(() => {
  vi.clearAllMocks()
  resetCommands()
  resetContext()
  registerCommand({ id: 'app.openPreferences', title: 'Open Preferences', handler: () => run('app.openPreferences') })
  registerCommand({ id: 'app.closeActiveTab', title: 'Close Active Tab', handler: () => run('app.closeActiveTab') })
  registerCommand({ id: 'chat.sendMessage', title: 'Send Message', handler: () => run('chat.sendMessage') })
  registerCommand({ id: 'app.commandPalette', title: 'Command Palette', handler: () => {} })
  registerCommand({ id: 'terminal.lineStart', title: 'Go to Line Start', handler: () => {} })
  activateBindings([
    { key: '$mod+Comma', command: 'app.openPreferences' },
    { key: '$mod+j', command: 'app.nextAttentionTab' },
    { key: 'Control+a', command: 'terminal.lineStart', when: 'terminalFocused' },
  ], 'workspace')
  actions = { openPrompt: vi.fn(), openHistoryEntry: vi.fn(), openWorkspace: vi.fn(), openTab: vi.fn(), openMemory: vi.fn(), openFile: vi.fn(), runCommand: vi.fn() }
})
afterEach(() => {
  unbindAll()
  fireEvent(window, new Event('blur'))
})

function content(sources: { approvals?: AttentionItem[], historyEntries?: import('./useNavigationHistory').ResolvedNavigationHistoryItem[], workspaces?: Record<string, Tab[]>, pins?: Record<string, ResolvedPin[]>, files?: string[], memory?: MemoryEntryView[], automations?: Record<string, string | undefined> } = {}) {
  const workspaces = sources.workspaces ?? {}
  const repoGitStore = createRepoGitStore()
  repoGitStore.upsert(repoKey('w1', '/repo'), { workerId: 'w1', toplevel: '/repo', branch: 'feat/pkce' })
  const files = (sources.files ?? []).map(path => create(GitFileStatusEntrySchema, { path, linesAdded: 46, linesDeleted: 9 }))
  return paletteContent({
    attentionItems: sources.approvals ?? [],
    workspaces: Object.keys(workspaces).map(id => titledWorkspace(id, id)),
    titleOf: fakeTitleOf,
    activeWorkspaceId: Object.keys(workspaces)[0] ?? null,
    tabsOf: id => workspaces[id] ?? [],
    pinsOf: id => sources.pins?.[id] ?? [],
    workerInfoFn: () => null,
    repoGitStore: {
      ...repoGitStore,
      focusedKey: () => 'w1\0/repo',
      branches: { get: () => ({}) },
      getChangedFiles: () => files,
    } as unknown as RepoGitStore,
    automationStateOf: id => sources.automations && id in sources.automations ? { text: sources.automations[id] } : undefined,
    memoryEntries: sources.memory ?? [],
    levelName: key => key === 'user:' ? 'You' : key.replace('repository:github.com/', ''),
    ...(sources.historyEntries ? { historyEntries: sources.historyEntries } : {}),
  }, actions)
}

function open(shown: ReturnType<typeof content>, doubleTapShift = true) {
  const [visible, setVisible] = createSignal(true)
  onClose.mockImplementation(() => setVisible(false))
  render(() => (
    <Show when={visible()}>
      <CommandPaletteDialog content={shown} doubleTapShift={doubleTapShift} onOpenPreferences={onOpenPreferences} onClose={onClose} />
    </Show>
  ))
  const search = screen.getByTestId('command-palette-search')
  return {
    type: (text: string) => fireEvent.input(search, { target: { value: text } }),
    press: (key: string) => fireEvent.keyDown(search, { key }),
    highlighted: () => {
      const id = search.getAttribute('aria-activedescendant')
      return id === null
        ? undefined
        : document.getElementById(id)?.textContent
    },
  }
}

const rows = () => screen.queryAllByRole('menuitemradio').map(row => row.textContent)

describe('the entries of the palette', () => {
  it('stand in a fixed order: prompts, workspaces and tabs, files, commands', () => {
    const asks = agent('a1', 'PKCE verifier')
    open(content({
      approvals: [waiting(asks, BASH), waiting(agent('a2', 'Planner'), { kind: 'question', questions: [] })],
      workspaces: { 'Auth PKCE': [asks], 'Token store': [] },
      files: ['backend/scope.go'],
    }))
    expect(rows()).toEqual([
      expect.stringMatching(/^Auth PKCE · Approval: task test-backend-fast -- -short.*J$/),
      'Auth PKCE · Needs answer: Planner',
      'Workspace · Auth PKCEActive',
      'Workspace · Token store',
      'Tab · PKCE verifierAuth PKCE',
      'backend/scope.go+46 -9',
      expect.stringMatching(/^Open Preferences.*,$/),
      'Close Active Tab',
    ])
    expect(screen.getByTestId('command-palette')).toHaveTextContent('Workspaces and tabs (1 open)')
  })

  it('show the place of a workspace only when its title does not say it', () => {
    const inRepo = (id: string) => agent(id, id, 'ws-1', { gitToplevel: '/repo' })
    const inNotes = (id: string) => agent(id, id, 'ws-1', { workingDir: '~/meeting-notes' })
    const inScratch = (id: string) => agent(id, id, 'ws-1', { workingDir: '/data/scratch/V1StGXR8', scratchId: 'V1StGXR8' })
    open(content({
      workspaces: {
        'feat/pkce': [inRepo('a1')],
        'Auth PKCE': [inRepo('a2')],
        '~/meeting-notes': [inNotes('a3')],
        'Notes': [inNotes('a4')],
        'Try an idea': [inScratch('a5')],
        'Scratch': [inScratch('a6')],
        // The row in the sidebar shows both places on a second level, so no single place is that of the workspace.
        'Two places': [inRepo('a7'), inNotes('a8')],
        'Another repository': [agent('a9', 'a9', 'ws-1', { gitToplevel: '/unborn' })],
        'Pinned only': [],
      },
      pins: { 'Pinned only': [{ pinId: 'pin', workerId: 'w1', path: '/repo', gitToplevel: '/repo', branchName: 'main', state: 'ready' }] },
    }))
    expect(rows().filter(row => row?.startsWith('Workspace · '))).toEqual([
      'Workspace · feat/pkceActive',
      'Workspace · Auth PKCE (feat/pkce)',
      'Workspace · ~/meeting-notes',
      'Workspace · Notes (~/meeting-notes)',
      'Workspace · Try an idea (Scratch)',
      'Workspace · Scratch',
      'Workspace · Two places',
      'Workspace · Another repository (no branch)',
      'Workspace · Pinned only (main)',
    ])
  })

  it('say what an Automation does now, in the place of where its workspace is', () => {
    const inRepo = agent('a1', 'Run 4', 'ws', { gitToplevel: '/repo' })
    open(content({
      workspaces: { 'Watch CI': [inRepo], 'Clean up': [], 'Auth': [] },
      automations: { 'Watch CI': 'Paused', 'Clean up': undefined },
    }))
    expect(rows().slice(0, 3)).toEqual(['Automation · Watch CIPaused', 'Automation · Clean up', 'Workspace · Auth'])
    const [watch, , auth] = screen.getAllByRole('menuitemradio')
    expect(watch!.querySelector('.lucide-zap')).not.toBeNull()
    expect(auth!.querySelector('.lucide-zap')).toBeNull()
    fireEvent.click(watch!)
    expect(actions.openWorkspace).toHaveBeenCalledExactlyOnceWith('Watch CI')
  })

  it('stand below a search field that shows the key to leave', () => {
    open(content())
    const header = screen.getByTestId('command-palette-search').parentElement!
    expect(header.querySelector('svg')).toHaveClass('lucide-search')
    expect(header.querySelector('kbd')).toHaveTextContent('Esc')
  })

  // The browser says that the pointer entered a row when the list appears or changes below it.
  it('keep the first match when the pointer only rests on another entry', () => {
    const { press, highlighted, type } = open(content({ workspaces: { 'Auth PKCE': [], 'Token store': [] } }))
    const command = screen.getByRole('menuitemradio', { name: /^Close Active Tab/ })
    fireEvent.mouseOver(command)
    fireEvent.mouseEnter(command)
    expect(highlighted()).toContain('Auth PKCE')
    type('token')
    fireEvent.mouseEnter(screen.getAllByRole('menuitemradio').at(-1)!)
    press('Enter')
    expect(run).not.toHaveBeenCalled()
    expect(actions.openWorkspace).toHaveBeenCalledExactlyOnceWith('Token store')
  })

  it('find a tab by its kind, because its title can leave the kind out', () => {
    const { type } = open(content({ workspaces: {
      Billing: [
        { type: TabType.COMPUTER, id: 'c1', workspaceId: 'Billing', title: 'imac · Display 1' },
        { type: TabType.TERMINAL, id: 't1', workspaceId: 'Billing', title: 'dev server' },
      ],
    } }))
    type('computer')
    expect(rows().filter(row => row?.startsWith('Tab ·'))).toEqual([expect.stringContaining('imac · Display 1')])
  })

  it('follow the pointer when it moves', () => {
    const { highlighted } = open(content({ workspaces: { 'Auth PKCE': [], 'Token store': [] } }))
    fireEvent.mouseMove(screen.getByRole('menuitemradio', { name: /Token store/ }))
    expect(highlighted()).toContain('Token store')
  })

  // A frame later, the first letters of a fast user would go nowhere.
  it('have a search field with the focus from the start', () => {
    const frame = vi.spyOn(window, 'requestAnimationFrame').mockReturnValue(0)
    open(content())
    expect(screen.getByTestId('command-palette-search')).toHaveFocus()
    frame.mockRestore()
  })

  it('hold no command that answers a prompt, and none that has no effect here', () => {
    open(content())
    expect(rows()).toHaveLength(2)
    setContext('terminalFocused', true)
    expect(content().commands.map(({ label }) => label)).toContain('Go to Line Start')
    expect(content().commands.map(({ id }) => id)).not.toContain('command:chat.sendMessage')
  })

  it('show the first ten files, and all of them in a search', () => {
    const palette = open(content({ files: Array.from({ length: 30 }, (_, i) => `src/file-${i}.ts`) }))
    expect(rows().filter(row => row?.startsWith('src/'))).toHaveLength(10)
    palette.type('file-29')
    expect(rows()).toEqual(['src/file-29.ts+46 -9', 'Search Everything for “file-29”'])
  })
})

describe('Enter in the palette', () => {
  it.each([
    ['a tab by words across fields', 'NOTES Writer', () => expect(actions.openTab.mock.calls[0]?.[0].id).toBe('n1')],
    ['a workspace', 'token', () => expect(actions.openWorkspace).toHaveBeenCalledExactlyOnceWith('Token store')],
    ['a workspace by its folder', 'meeting', () => expect(actions.openWorkspace).toHaveBeenCalledExactlyOnceWith('Notes')],
    ['a tab beyond the ninth', 'agent 12', () => expect(actions.openTab.mock.calls[0]?.[0].id).toBe('t12')],
    ['a file', 'scope', () => expect(actions.openFile).toHaveBeenCalledExactlyOnceWith('backend/scope.go')],
    ['a command', 'prefer', () => expect(actions.runCommand).toHaveBeenCalledExactlyOnceWith('app.openPreferences')],
  ])('opens %s that the search finds', (_, query, check) => {
    const palette = open(content({
      workspaces: {
        'Auth PKCE': Array.from({ length: 14 }, (_, i) => agent(`t${i}`, `Agent ${i}`)),
        'Token store': [],
        'Notes': [agent('n1', 'Writer', 'ws-3', { workingDir: '~/meeting-notes' })],
      },
      files: ['backend/scope.go'],
    }))
    palette.type(query)
    palette.press('Enter')
    check()
    expect(onClose).toHaveBeenCalledOnce()
    expect(screen.queryByTestId('command-palette')).toBeNull()
  })

  it('find an entry of the memory only in a search, between the workspaces and the files', () => {
    const entry = (entryId: string, title: string, level: MemoryLevel) => create(MemoryEntryViewSchema, { entryId, entry: { title, text: 'Never shown here.', level } })
    const shown = content({
      workspaces: { Docker: [] },
      files: ['docker/Dockerfile'],
      memory: [entry('e1', 'The tests need Docker', levels.repository('github.com/acme/app')), entry('e2', 'Docker for the user', levels.user()), entry('e3', 'Something else', levels.user())],
      approvals: [memoryQuestionItem()],
    })
    const palette = open(shown)
    expect(screen.queryByText('Memory')).toBeNull()
    expect(screen.queryByText(/Docker for the user/)).toBeNull()
    palette.type('docker')
    expect(rows()).toEqual([
      expect.stringContaining('Workspace'),
      'Docker for the userYou',
      'The tests need Dockeracme/app',
      expect.stringContaining('docker/Dockerfile'),
      'Search Everything for “docker”',
    ])
    expect(screen.getByText('Memory')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('menuitemradio', { name: /The tests need Docker/ }))
    expect(actions.openMemory).toHaveBeenCalledExactlyOnceWith({ level: 'repository:github.com/acme/app', entryId: 'e1' })
    expect(actions.openPrompt).not.toHaveBeenCalled()
  })

  it('show no question about the memory, because no entry answers one', () => {
    open(content({ approvals: [memoryQuestionItem()] }))
    expect(screen.queryByText('Needs attention')).toBeNull()
    expect(screen.queryByText(/Change an entry/)).toBeNull()
  })

  it('opens the prompt of an approval and closes first, and it answers nothing', () => {
    const item = waiting(agent('a1', 'PKCE verifier'), BASH)
    const palette = open(content({ approvals: [item], workspaces: { 'Auth PKCE': [] } }))
    actions.openPrompt.mockImplementation(() => expect(screen.queryByTestId('command-palette')).toBeNull())
    expect(palette.highlighted()).toContain('Approval: task test-backend-fast')
    palette.press('Enter')
    expect(actions.openPrompt).toHaveBeenCalledExactlyOnceWith(item)
    expect(run).not.toHaveBeenCalled()
    // The prompt has a button that a held key would press.
    const button = document.body.appendChild(document.createElement('button'))
    expect(fireEvent.keyDown(button, { key: 'Enter', repeat: true })).toBe(false)
    button.remove()
  })

  it('starts on the first workspace without an approval', () => {
    const palette = open(content({ workspaces: { 'Auth PKCE': [] } }))
    expect(palette.highlighted()).toContain('Workspace · Auth PKCE')
  })

  it('does nothing while only commands are there, until the user moves or types', () => {
    const palette = open(content())
    expect(palette.highlighted()).toBeUndefined()
    palette.press('Enter')
    expect(actions.runCommand).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()
    palette.type('close')
    expect(palette.highlighted()).toContain('Close Active Tab')
    palette.type('')
    expect(palette.highlighted()).toBeUndefined()
    palette.press('ArrowDown')
    palette.press('Enter')
    expect(actions.runCommand).toHaveBeenCalledExactlyOnceWith('app.openPreferences')
  })

  it('orders Navigation History after Needs attention and before Workspaces and tabs, and keeps navigation commands available in terminals', () => {
    registerCommand({ id: 'app.goBack', title: 'Go Back', category: 'Navigation', paletteAvailable: () => true, handler: () => run('app.goBack') })
    registerCommand({ id: 'app.goForward', title: 'Go Forward', category: 'Navigation', paletteAvailable: () => true, handler: () => run('app.goForward') })
    registerCommand({ id: 'app.showNavigationHistory', title: 'Show Navigation History\u2026', category: 'Navigation', paletteAvailable: () => true, handler: () => run('app.showNavigationHistory') })
    activateBindings([
      { key: 'Alt+ArrowLeft', command: 'app.goBack', when: '!dialogOpen && !terminalFocused' },
    ], 'workspace')
    setContext('terminalFocused', true)

    const approval = waiting(agent('a1', 'PKCE verifier'), BASH)
    const histTab = agent('a2', 'Fix login')
    const palette = open(content({
      approvals: [approval],
      historyEntries: [{
        visitId: 'v-1',
        entry: {
          visitId: 'v-1',
          target: { kind: 'tab', tabType: TabType.AGENT, tabId: 'a2', workspaceHintId: 'Storefront' },
          recordedAt: 100,
        },
        title: 'Fix login',
        workspaceName: 'Storefront',
        detail: 'Line 142',
        tabType: TabType.AGENT,
        tab: histTab,
        kind: 'tab',
        section: 'back',
      }],
      workspaces: { Storefront: [histTab] },
    }))

    // Needs attention remains #1 and keeps initial highlight.
    expect(palette.highlighted()).toContain('Approval: task test-backend-fast')
    const dialogText = screen.getByTestId('command-palette').textContent ?? ''
    const idxNeeds = dialogText.indexOf('Needs attention')
    const idxHistory = dialogText.indexOf('Navigation History')
    const idxWorkspaces = dialogText.indexOf('Workspaces and tabs')
    expect(idxNeeds).toBeGreaterThan(-1)
    expect(idxHistory).toBeGreaterThan(idxNeeds)
    expect(idxWorkspaces).toBeGreaterThan(idxHistory)

    // Navigation commands stay visible in Commands even while terminalFocused is true.
    expect(dialogText).toContain('Go Back')
    expect(dialogText).toContain('Go Forward')
    expect(dialogText).toContain('Show Navigation History\u2026')

    // Clicking the Navigation History row invokes openHistoryEntry with visitId.
    const historyRow = screen.getAllByRole('menuitemradio').find(el => el.textContent?.includes('Line 142'))!
    fireEvent.click(historyRow)
    expect(actions.openHistoryEntry).toHaveBeenCalledExactlyOnceWith('v-1')
  })
})

describe('the footer of the palette', () => {
  it('says how to open the palette, and opens its setting', () => {
    activateBindings([{ key: '$mod+k', command: 'app.commandPalette' }], 'workspace')
    open(content())
    expect(screen.getByTestId('command-palette')).toHaveTextContent(/Open withShiftShiftor\S*K/)
    fireEvent.click(screen.getByTestId('command-palette-preferences'))
    expect(onClose).toHaveBeenCalledOnce()
    expect(onOpenPreferences).toHaveBeenCalledOnce()
  })

  it('leaves out the two taps while the setting is off', () => {
    open(content(), false)
    expect(screen.getByTestId('command-palette')).not.toHaveTextContent('Shift')
  })

  it('offers Search Everything handoff when the query is non-empty', () => {
    const onSearchEverything = vi.fn()
    const { type } = open(content(), true)
    expect(screen.queryByTestId('command-palette-search-everything')).toBeNull()
    type('retryDelay')
    expect(screen.getByTestId('command-palette-search-everything')).toHaveTextContent('Search Everything for “retryDelay”')
    // Also verify explicit callback handoff closes palette and passes trimmed query.
    onClose.mockClear()
    const handle = render(() => (
      <CommandPaletteDialog
        content={content()}
        doubleTapShift={false}
        onOpenPreferences={onOpenPreferences}
        onSearchEverything={onSearchEverything}
        onClose={onClose}
      />
    ))
    const inputs = handle.getAllByTestId('command-palette-search')
    fireEvent.input(inputs.at(-1)!, { target: { value: '  backoff  ' } })
    fireEvent.click(handle.getAllByTestId('command-palette-search-everything').at(-1)!)
    expect(onClose).toHaveBeenCalledOnce()
    expect(onSearchEverything).toHaveBeenCalledExactlyOnceWith('backoff')
  })

  it('renders Navigation History alongside the pinned Search Everything row with full keyboard navigation', () => {
    const onSearchEverything = vi.fn()
    const histTab = agent('h-search', 'auth.go', 'ws-1')
    const shown = content({
      historyEntries: [{
        visitId: 'v-hist-1',
        entry: {
          visitId: 'v-hist-1',
          target: { kind: 'tab', tabType: TabType.AGENT, tabId: 'h-search', workspaceHintId: 'ws-1' },
          recordedAt: 100,
        },
        title: 'auth.go',
        workspaceName: 'Storefront',
        detail: 'Line 42',
        tabType: TabType.AGENT,
        tab: histTab,
        kind: 'tab',
        section: 'back',
      }],
    })
    render(() => (
      <CommandPaletteDialog
        content={shown}
        doubleTapShift={false}
        onOpenPreferences={onOpenPreferences}
        onSearchEverything={onSearchEverything}
        onClose={onClose}
      />
    ))

    const search = screen.getByTestId('command-palette-search')
    fireEvent.input(search, { target: { value: 'auth' } })

    const paletteText = screen.getByTestId('command-palette').textContent ?? ''
    expect(paletteText).toContain('Navigation History')
    expect(screen.getByTestId('command-palette-search-everything')).toHaveTextContent('Search Everything for “auth”')

    const activeText = () => {
      const id = search.getAttribute('aria-activedescendant')
      return id ? document.getElementById(id)?.textContent : undefined
    }
    expect(activeText()).toContain('auth.go')

    // ArrowDown reaches the pinned bottom Search Everything row and Enter invokes onSearchEverything.
    let reachedPinned = false
    for (let i = 0; i < 10; i++) {
      fireEvent.keyDown(search, { key: 'ArrowDown' })
      if (activeText()?.includes('Search Everything for “auth”')) {
        reachedPinned = true
        break
      }
    }
    expect(reachedPinned).toBe(true)
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(onClose).toHaveBeenCalledOnce()
    expect(onSearchEverything).toHaveBeenCalledExactlyOnceWith('auth')
  })
})

describe('skills, prefix modes, and execution policy', () => {
  const targetA: PaletteSkillTarget = {
    id: 'agent:a1',
    kind: 'active-agent',
    agentId: 'a1',
    workerId: 'w1',
    title: 'Primary Agent',
    idle: true,
    supportsSideQuestion: true,
  }
  const targetB: PaletteSkillTarget = {
    id: 'agent:a2',
    kind: 'mru-agent',
    agentId: 'a2',
    workerId: 'w1',
    title: 'Secondary Agent',
    idle: false,
  }

  const skillsA = [
    create(AgentCommandSchema, {
      name: 'compact',
      description: 'Compact conversation history',
      kind: AgentCommandKind.COMMAND,
      source: AgentCommandSource.BUILTIN,
      sourceLabel: 'Built-in',
      leadingText: '/compact ',
      availability: AgentCommandAvailability.AVAILABLE,
      userInvocable: true,
      fastPathBuiltin: true,
    }),
    create(AgentCommandSchema, {
      name: 'review',
      description: 'Review current changes',
      argumentHint: '[branch]',
      kind: AgentCommandKind.SKILL,
      source: AgentCommandSource.PROJECT,
      sourceLabel: 'Project',
      leadingText: '/review ',
      availability: AgentCommandAvailability.AVAILABLE,
      userInvocable: true,
      fastPathBuiltin: false,
    }),
    create(AgentCommandSchema, {
      name: 'untrusted',
      description: 'Blocked until trusted',
      kind: AgentCommandKind.SKILL,
      source: AgentCommandSource.PROJECT,
      sourceLabel: 'Project',
      leadingText: '/untrusted ',
      availability: AgentCommandAvailability.TRUST_REQUIRED,
      userInvocable: true,
      fastPathBuiltin: false,
    }),
  ]

  const skillsB = [
    create(AgentCommandSchema, {
      name: 'deploy',
      description: 'Deploy to staging',
      kind: AgentCommandKind.SKILL,
      source: AgentCommandSource.PROJECT,
      sourceLabel: 'Project',
      leadingText: '/deploy ',
      availability: AgentCommandAvailability.AVAILABLE,
      userInvocable: true,
      fastPathBuiltin: false,
    }),
  ]

  it.each([false, true])('routes /emoji locally unless a provider owns it (provider %s)', (provider) => {
    registerCommand({ id: 'chat.insertEmoji', title: 'Insert Emoji', category: 'Chat', handler: vi.fn() })
    const onPrepare = vi.fn()
    const onRun = vi.fn()
    const commands = provider
      ? [create(AgentCommandSchema, { name: 'emoji', source: AgentCommandSource.PROJECT, leadingText: '/emoji ', userInvocable: true })]
      : skillsA
    render(() => (
      <CommandPaletteDialog
        content={content()}
        doubleTapShift={false}
        initialSkillTarget={targetA}
        initialSkills={commands}
        onPrepareSkill={onPrepare}
        onRunSkill={onRun}
        onOpenPreferences={onOpenPreferences}
        onClose={onClose}
      />
    ))
    const search = screen.getByTestId('command-palette-search')
    fireEvent.input(search, { target: { value: '/emoji' } })
    fireEvent.click(screen.getByRole('menuitemradio', { name: /^\/\s*emoji/ }))
    expect(onClose).toHaveBeenCalledOnce()
    expect(onRun).not.toHaveBeenCalled()
    if (provider) {
      expect(actions.runCommand).not.toHaveBeenCalled()
      expect(onPrepare).toHaveBeenCalledOnce()
    }
    else {
      expect(actions.runCommand).toHaveBeenCalledExactlyOnceWith('chat.insertEmoji')
      expect(onPrepare).not.toHaveBeenCalled()
    }
  })

  it('supports /, >, and @ prefix modes, excludes Skills from initial highlight, and enforces Enter vs Mod+Enter / Run policy', async () => {
    const onPrepare = vi.fn()
    const onRun = vi.fn()
    const loadSkills = vi.fn(async (target: PaletteSkillTarget) => ({
      commands: target.id === targetA.id ? skillsA : skillsB,
      origin: AgentCommandOrigin.LIVE,
    }))
    const [visible, setVisible] = createSignal(true)
    onClose.mockImplementation(() => setVisible(false))

    render(() => (
      <Show when={visible()}>
        <CommandPaletteDialog
          content={content({ files: ['src/app.ts'] })}
          doubleTapShift={false}
          initialSkillTarget={targetA}
          availableSkillTargets={[targetA, targetB]}
          initialSkills={skillsA}
          loadSkills={loadSkills}
          canFastPathRunSkill={(skill, t) => skill.command.fastPathBuiltin && t.kind === 'active-agent' && t.idle}
          onPrepareSkill={onPrepare}
          onRunSkill={onRun}
          onOpenPreferences={onOpenPreferences}
          onClose={onClose}
        />
      </Show>
    ))

    const search = screen.getByTestId('command-palette-search')

    // `/` shows only Skills.
    fireEvent.input(search, { target: { value: '/' } })
    expect(rows().every(r => r?.startsWith('/'))).toBe(true)
    expect(rows()).toHaveLength(3)

    // `>` shows only Commands.
    fireEvent.input(search, { target: { value: '>' } })
    expect(rows()).toEqual([expect.stringMatching(/^Open Preferences/), 'Close Active Tab'])

    // `@` shows places/files (no Commands or Skills).
    fireEvent.input(search, { target: { value: '@app' } })
    expect(rows()).toEqual(['src/app.ts+46 -9'])

    // Switch target via Change… without automatic drift while typing.
    fireEvent.input(search, { target: { value: '/' } })
    expect(screen.getByTestId('command-palette-skill-target')).toHaveTextContent('Skills → Primary Agent')
    fireEvent.click(screen.getByTestId('command-palette-change-target'))
    fireEvent.click(screen.getByTestId(`command-palette-target-${targetB.id}`))
    expect(await screen.findByRole('menuitemradio', { name: /\/deploy/ })).toBeInTheDocument()
    expect(screen.getByTestId('command-palette-skill-target')).toHaveTextContent('Skills → Secondary Agent')

    // Switch back to targetA and test Enter on ordinary skill -> prepares.
    fireEvent.click(screen.getByTestId('command-palette-change-target'))
    fireEvent.click(screen.getByTestId(`command-palette-target-${targetA.id}`))
    expect(await screen.findByRole('menuitemradio', { name: /\/review/ })).toBeInTheDocument()
    fireEvent.input(search, { target: { value: '/rev' } })
    expect(screen.getByTestId('command-palette-skill-preview')).toHaveTextContent('/review')
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(onPrepare).toHaveBeenCalledOnce()
    expect(onRun).not.toHaveBeenCalled()
    expect(onPrepare.mock.calls[0]?.[0].label).toBe('/review')
  })

  it('fast-paths Enter for eligible built-ins like /compact and dispatches immediately on Mod+Enter / Run for other skills', () => {
    const onPrepare = vi.fn()
    const onRun = vi.fn()
    const { unmount } = render(() => (
      <CommandPaletteDialog
        content={content()}
        doubleTapShift={false}
        initialSkillTarget={targetA}
        initialSkills={skillsA}
        canFastPathRunSkill={(skill, t) => skill.command.fastPathBuiltin && t.kind === 'active-agent' && t.idle}
        onPrepareSkill={onPrepare}
        onRunSkill={onRun}
        onOpenPreferences={onOpenPreferences}
        onClose={onClose}
      />
    ))

    const search = screen.getByTestId('command-palette-search')
    // When only skills & commands exist and query is empty, nothing is highlighted initially.
    expect(search.getAttribute('aria-activedescendant')).toBeNull()

    // Fast-path Enter on /compact runs immediately.
    fireEvent.input(search, { target: { value: '/compact' } })
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(onRun).toHaveBeenCalledOnce()
    expect(onRun.mock.calls[0]?.[0].label).toBe('/compact')
    expect(onPrepare).not.toHaveBeenCalled()
    unmount()

    // Mod+Enter on /review runs immediately instead of preparing.
    onRun.mockClear()
    render(() => (
      <CommandPaletteDialog
        content={content()}
        doubleTapShift={false}
        initialSkillTarget={targetA}
        initialSkills={skillsA}
        canFastPathRunSkill={() => false}
        onPrepareSkill={onPrepare}
        onRunSkill={onRun}
        onOpenPreferences={onOpenPreferences}
        onClose={onClose}
      />
    ))
    const search2 = screen.getByTestId('command-palette-search')
    fireEvent.input(search2, { target: { value: '/review' } })
    fireEvent.keyDown(search2, { key: 'Enter', metaKey: true })
    expect(onRun).toHaveBeenCalledOnce()
    expect(onRun.mock.calls[0]?.[0].label).toBe('/review')
    expect(onPrepare).not.toHaveBeenCalled()
  })

  it('shows inline Mod+Enter hint beside Enter Prepare, dispatches on Run button click, and disables TRUST_REQUIRED skills', () => {
    const onPrepare = vi.fn()
    const onRun = vi.fn()
    render(() => (
      <CommandPaletteDialog
        content={content()}
        doubleTapShift={false}
        initialSkillTarget={targetA}
        initialSkills={skillsA}
        canFastPathRunSkill={() => false}
        onPrepareSkill={onPrepare}
        onRunSkill={onRun}
        onOpenPreferences={onOpenPreferences}
        onClose={onClose}
      />
    ))

    const search = screen.getByTestId('command-palette-search')
    fireEvent.input(search, { target: { value: '/' } })

    const untrustedRow = screen.getByRole('menuitemradio', { name: /\/untrusted/ })
    expect(untrustedRow).toBeDisabled()
    fireEvent.click(untrustedRow)
    expect(onPrepare).not.toHaveBeenCalled()
    expect(onRun).not.toHaveBeenCalled()

    fireEvent.input(search, { target: { value: '/review' } })
    const preview = screen.getByTestId('command-palette-skill-preview')
    const modEnterLabel = formatShortcut('$mod+Enter')
    expect(preview).toHaveTextContent(`⏎Prepare`)
    expect(preview).toHaveTextContent(`${modEnterLabel}Run`)

    const runButton = screen.getByTestId('command-palette-run-skill')
    expect(runButton).toBeEnabled()
    fireEvent.click(runButton)
    expect(onRun).toHaveBeenCalledOnce()
    expect(onRun.mock.calls[0]?.[0].label).toBe('/review')
    expect(onPrepare).not.toHaveBeenCalled()
  })

  it('omits /btw on drafts and prepares on Enter vs runs on Mod+Enter/Run for live agents', () => {
    const btwCommand = create(AgentCommandSchema, {
      name: 'btw',
      description: 'Ask in a read-only side chat without interrupting the current turn',
      argumentHint: '[question]',
      kind: AgentCommandKind.COMMAND,
      source: AgentCommandSource.LEAPMUX,
      sourceLabel: 'LeapMux',
      leadingText: '/btw ',
      availability: AgentCommandAvailability.AVAILABLE,
      userInvocable: true,
      fastPathBuiltin: false,
    })
    const draftTarget: PaletteSkillTarget = {
      id: 'draft:d1',
      kind: 'draft-tab',
      draftId: 'd1',
      workerId: 'w1',
      title: 'New Agent (Draft)',
    }
    expect(skillTargetToCompletionContext(draftTarget).allowClientBuiltins).toBe(false)
    expect(skillTargetToCompletionContext(targetA).allowClientBuiltins).toBe(true)
    expect(skillTargetToCompletionContext(targetA).supportsSideQuestion).toBe(true)

    const onPrepare = vi.fn()
    const onRun = vi.fn()
    const { unmount } = render(() => (
      <CommandPaletteDialog
        content={content()}
        doubleTapShift={false}
        initialSkillTarget={targetA}
        initialSkills={[btwCommand]}
        canFastPathRunSkill={() => true}
        onPrepareSkill={onPrepare}
        onRunSkill={onRun}
        onOpenPreferences={onOpenPreferences}
        onClose={onClose}
      />
    ))
    const search = screen.getByTestId('command-palette-search')
    fireEvent.input(search, { target: { value: '/btw' } })
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(onPrepare).toHaveBeenCalledOnce()
    expect(onRun).not.toHaveBeenCalled()
    unmount()

    onPrepare.mockClear()
    render(() => (
      <CommandPaletteDialog
        content={content()}
        doubleTapShift={false}
        initialSkillTarget={targetA}
        initialSkills={[btwCommand]}
        canFastPathRunSkill={() => false}
        onPrepareSkill={onPrepare}
        onRunSkill={onRun}
        onOpenPreferences={onOpenPreferences}
        onClose={onClose}
      />
    ))
    const search2 = screen.getByTestId('command-palette-search')
    fireEvent.input(search2, { target: { value: '/btw' } })
    fireEvent.click(screen.getByTestId('command-palette-run-skill'))
    expect(onRun).toHaveBeenCalledOnce()
    expect(onPrepare).not.toHaveBeenCalled()
  })

  it('shows the prediction hint when opening a cached catalog', () => {
    render(() => (
      <CommandPaletteDialog
        content={content()}
        doubleTapShift={false}
        initialSkillTarget={targetA}
        initialSkills={skillsA}
        initialSkillOrigin={AgentCommandOrigin.PREDICTED}
        onOpenPreferences={onOpenPreferences}
        onClose={onClose}
      />
    ))
    expect(screen.getByText(/More skills may appear after launch/)).toBeVisible()
  })

  it('invokes loadSkills at most once and renders empty state when entering / mode on a target with zero skills', async () => {
    // 1. Uncached target resolving 0 skills on mount must not re-fetch or loop when typing `/`.
    let callsA = 0
    const loadSkillsA = vi.fn(async () => {
      callsA++
      if (callsA > 10)
        throw new Error('infinite reactive loop in CommandPaletteDialog')
      return { commands: [], origin: AgentCommandOrigin.LIVE }
    })
    const { unmount } = render(() => (
      <CommandPaletteDialog
        content={content()}
        doubleTapShift={false}
        initialSkillTarget={targetA}
        loadSkills={loadSkillsA}
        onOpenPreferences={onOpenPreferences}
        onClose={onClose}
      />
    ))

    await vi.waitFor(() => expect(loadSkillsA).toHaveBeenCalledTimes(1))
    const searchA = screen.getByTestId('command-palette-search')
    fireEvent.input(searchA, { target: { value: '/' } })
    await new Promise(resolve => setTimeout(resolve, 10))

    expect(loadSkillsA).toHaveBeenCalledTimes(1)
    expect(screen.getByText('No skills available for this target')).toBeVisible()

    // Typing further in `/` mode or leaving and re-entering `/` does not re-fetch.
    fireEvent.input(searchA, { target: { value: '/foo' } })
    fireEvent.input(searchA, { target: { value: '' } })
    fireEvent.input(searchA, { target: { value: '/' } })
    await new Promise(resolve => setTimeout(resolve, 10))
    expect(loadSkillsA).toHaveBeenCalledTimes(1)
    unmount()

    // 2. Target with empty `initialSkills` performs at most one fetch on entering `/` and never loops.
    let callsB = 0
    const loadSkillsB = vi.fn(async () => {
      callsB++
      if (callsB > 10)
        throw new Error('infinite reactive loop in CommandPaletteDialog')
      return { commands: [], origin: AgentCommandOrigin.LIVE }
    })
    render(() => (
      <CommandPaletteDialog
        content={content()}
        doubleTapShift={false}
        initialSkillTarget={targetB}
        initialSkills={[]}
        loadSkills={loadSkillsB}
        onOpenPreferences={onOpenPreferences}
        onClose={onClose}
      />
    ))

    expect(loadSkillsB).not.toHaveBeenCalled()
    const searchB = screen.getByTestId('command-palette-search')
    fireEvent.input(searchB, { target: { value: '/' } })
    await new Promise(resolve => setTimeout(resolve, 10))

    expect(loadSkillsB).toHaveBeenCalledTimes(1)
    expect(screen.getByText('No skills available for this target')).toBeVisible()

    fireEvent.input(searchB, { target: { value: '' } })
    fireEvent.input(searchB, { target: { value: '/' } })
    await new Promise(resolve => setTimeout(resolve, 10))
    expect(loadSkillsB).toHaveBeenCalledTimes(1)
  })
})

describe('palette skill execution policy and target resolution', () => {
  const [compactSkill, reviewSkill] = agentCommandsToPaletteSkills([
    create(AgentCommandSchema, {
      name: 'compact',
      description: 'Compact conversation history',
      kind: AgentCommandKind.COMMAND,
      source: AgentCommandSource.BUILTIN,
      sourceLabel: 'Built-in',
      leadingText: '/compact ',
      availability: AgentCommandAvailability.AVAILABLE,
      userInvocable: true,
      fastPathBuiltin: true,
    }),
    create(AgentCommandSchema, {
      name: 'review',
      description: 'Review current changes',
      kind: AgentCommandKind.SKILL,
      source: AgentCommandSource.PROJECT,
      sourceLabel: 'Project',
      leadingText: '/review ',
      availability: AgentCommandAvailability.AVAILABLE,
      userInvocable: true,
      fastPathBuiltin: false,
    }),
  ])
  const [btwSkill] = agentCommandsToPaletteSkills([
    create(AgentCommandSchema, {
      name: 'btw',
      description: 'Ask in a read-only side chat',
      argumentHint: '[question]',
      kind: AgentCommandKind.COMMAND,
      source: AgentCommandSource.LEAPMUX,
      sourceLabel: 'LeapMux',
      leadingText: '/btw ',
      availability: AgentCommandAvailability.AVAILABLE,
      userInvocable: true,
      fastPathBuiltin: false,
    }),
  ])

  const activeTarget: PaletteSkillTarget = {
    id: 'agent:a1',
    kind: 'active-agent',
    agentId: 'a1',
    workerId: 'w1',
    title: 'Primary',
    idle: true,
    supportsSideQuestion: true,
  }

  it('enforces all fast-path Enter preconditions for built-ins', () => {
    const baseEditor = {
      get: () => '',
      set: vi.fn(),
      focus: vi.fn(),
      insert: vi.fn(),
      composerMode: () => 'message' as const,
      writable: () => true,
    }
    const baseDeps = {
      getEditorRef: () => baseEditor,
      getAttachmentCount: () => 0,
      hasPendingAttachmentReads: () => false,
      hasPendingControlRequests: () => false,
    }
    expect(canFastPathRunPaletteSkillWith(compactSkill!, activeTarget, baseDeps)).toBe(true)
    expect(canFastPathRunPaletteSkillWith(compactSkill!, activeTarget, { ...baseDeps, getEditorRef: () => ({ ...baseEditor, writable: () => false }) })).toBe(false)
    expect(canFastPathRunPaletteSkillWith(reviewSkill!, activeTarget, baseDeps)).toBe(false)
    expect(canFastPathRunPaletteSkillWith(compactSkill!, { ...activeTarget, idle: false }, baseDeps)).toBe(false)
    expect(canFastPathRunPaletteSkillWith(compactSkill!, { ...activeTarget, kind: 'mru-agent' }, baseDeps)).toBe(false)
    expect(canFastPathRunPaletteSkillWith(compactSkill!, activeTarget, { ...baseDeps, getEditorRef: () => ({ ...baseEditor, get: () => 'draft' }) })).toBe(false)
    expect(canFastPathRunPaletteSkillWith(compactSkill!, activeTarget, { ...baseDeps, getEditorRef: () => ({ ...baseEditor, composerMode: () => 'control' }) })).toBe(false)
    expect(canFastPathRunPaletteSkillWith(compactSkill!, activeTarget, { ...baseDeps, getEditorRef: () => ({ ...baseEditor, composerMode: () => 'queue-edit' }) })).toBe(false)
    expect(canFastPathRunPaletteSkillWith(compactSkill!, activeTarget, { ...baseDeps, getAttachmentCount: () => 1 })).toBe(false)
    expect(canFastPathRunPaletteSkillWith(compactSkill!, activeTarget, { ...baseDeps, hasPendingAttachmentReads: () => true })).toBe(false)
    expect(canFastPathRunPaletteSkillWith(compactSkill!, activeTarget, { ...baseDeps, hasPendingControlRequests: () => true })).toBe(false)
  })

  it('keeps a queueable agent selected during a choices-only prompt', () => {
    const active = agent('a1', 'Primary')
    const resolved = resolvePaletteSkillTargetsWith({
      activeWorkspaceId: () => 'ws-1',
      isWorkspaceArchived: () => false,
      activeDraft: () => undefined,
      activeTab: () => active,
      getAgentTab: () => active,
      workspaceTabs: () => [active],
      agentActivity: () => AgentActivityState.WAITING_FOR_USER,
      isWorkerOnline: () => true,
      workerName: () => 'local',
      acceptsSideChat: tab => tab.supportsSideQuestion === true,
      firstOnlineWorkerId: () => 'w1',
      defaultProvider: () => AgentProvider.CODEX,
      focusedCheckout: () => undefined,
      getEditorRef: () => ({ get: () => '', set: vi.fn(), focus: vi.fn(), insert: vi.fn(), writable: () => false, composerMode: () => 'control' }),
    })
    expect(resolved.initial?.id).toBe('agent:a1')
    expect(resolved.available.map(t => t.id)).toEqual(['agent:a1'])
    expect(skillTargetToCompletionContext(resolved.initial!).allowClientBuiltins).toBe(false)
  })

  it('takes the new draft provider and path from the focused Worker', () => {
    const resolved = resolvePaletteSkillTargetsWith({
      activeWorkspaceId: () => 'ws-1',
      isWorkspaceArchived: () => false,
      activeDraft: () => undefined,
      activeTab: () => undefined,
      getAgentTab: () => undefined,
      workspaceTabs: () => [],
      agentActivity: () => undefined,
      isWorkerOnline: () => true,
      workerName: () => 'remote',
      acceptsSideChat: tab => tab.supportsSideQuestion === true,
      firstOnlineWorkerId: () => 'w1',
      defaultProvider: workerId => workerId === 'w2' ? AgentProvider.CODEX : AgentProvider.CLAUDE_CODE,
      focusedCheckout: () => ({ workerId: 'w2', workingDir: '/shared' }),
      getEditorRef: () => undefined,
    })
    expect(resolved.initial).toMatchObject({ workerId: 'w2', workingDir: '/shared', provider: AgentProvider.CODEX })
  })

  it('excludes non-writable subagents and read-only editors from Change… targets', () => {
    const writableRoot = agent('root-1', 'Root Agent', 'ws-1', { agentProvider: AgentProvider.CLAUDE_CODE })
    const steerableSubagent = agent('sub-rw', 'Steerable Subagent', 'ws-1', {
      parentAgentId: 'root-1',
      agentProvider: AgentProvider.CLAUDE_CODE,
      acceptsMessages: true,
    })
    const readOnlySubagent = agent('sub-ro', 'Read-only Subagent', 'ws-1', {
      parentAgentId: 'root-1',
      agentProvider: AgentProvider.CLAUDE_CODE,
      acceptsMessages: false,
    })
    const readOnlyMounted = agent('root-ro', 'Read-only Mounted', 'ws-1', { agentProvider: AgentProvider.CLAUDE_CODE })

    const resolved = resolvePaletteSkillTargetsWith({
      activeWorkspaceId: () => 'ws-1',
      isWorkspaceArchived: () => false,
      activeDraft: () => undefined,
      activeTab: () => writableRoot,
      resolveSelectionDestination: () => ({ agentId: writableRoot.id }),
      getAgentTab: id => [writableRoot, steerableSubagent, readOnlySubagent, readOnlyMounted].find(t => t.id === id),
      workspaceTabs: () => [writableRoot, steerableSubagent, readOnlySubagent, readOnlyMounted],
      agentActivity: () => AgentActivityState.IDLE,
      isWorkerOnline: () => true,
      workerName: () => 'local',
      acceptsSideChat: tab => tab.supportsSideQuestion === true,
      firstOnlineWorkerId: () => 'w1',
      defaultProvider: () => AgentProvider.CLAUDE_CODE,
      focusedCheckout: () => ({ workerId: 'w1', workingDir: '/repo' }),
      getEditorRef: id => id === readOnlyMounted.id
        ? { get: () => '', set: vi.fn(), focus: vi.fn(), insert: vi.fn(), writable: () => false }
        : undefined,
    })

    expect(resolved.available.map(t => t.id)).toEqual(['agent:root-1', 'agent:sub-rw'])
  })

  it('never mutates a pending control-prompt composer on an unmounted mru-agent tab and guards delayed mounts', () => {
    const mruTab = agent('mru-ctrl', 'MRU Agent', 'ws-1')
    const mruTarget: PaletteSkillTarget = {
      id: 'agent:mru-ctrl',
      kind: 'mru-agent',
      agentId: 'mru-ctrl',
      workerId: 'w1',
      title: 'MRU Agent',
      idle: false,
    }
    const showInfoToast = vi.fn()
    const revealTab = vi.fn()
    const prependSpy = vi.fn(prependToAgentEditor)

    // Case 1: Unmounted with an already-known pending control request -> refused immediately with notice, never queued.
    preparePaletteSkillWith(reviewSkill!, mruTarget, {
      getEditorRef: () => undefined,
      hasPendingControlRequests: () => true,
      getAgentTab: () => mruTab,
      revealTab,
      prependToAgentEditor: prependSpy,
      prependDraftPrompt: vi.fn(),
      openNewDraft: vi.fn(),
      showInfoToast,
    })
    expect(prependSpy).not.toHaveBeenCalled()
    expect(revealTab).not.toHaveBeenCalled()
    expect(showInfoToast).toHaveBeenCalledOnce()

    // Case 2: Unmounted with no control request yet, but mounts in 'control' mode -> queued insert is dropped on mount without mutating.
    showInfoToast.mockClear()
    const mruTab2 = agent('mru-delayed', 'MRU Delayed', 'ws-1')
    const mruTarget2: PaletteSkillTarget = { ...mruTarget, id: 'agent:mru-delayed', agentId: 'mru-delayed' }
    const setMock = vi.fn()
    const prependMock = vi.fn()
    let registeredRef: { composerMode: () => 'control' } | undefined
    preparePaletteSkillWith(reviewSkill!, mruTarget2, {
      getEditorRef: () => registeredRef as never,
      hasPendingControlRequests: () => false,
      getAgentTab: () => mruTab2,
      revealTab: () => {
        registeredRef = { composerMode: () => 'control' }
        const release = registerEditorRef('mru-delayed', {
          get: () => 'answer text',
          set: setMock,
          focus: vi.fn(),
          insert: vi.fn(),
          prepend: prependMock,
          composerMode: () => 'control',
          writable: () => true,
        })
        release()
      },
      prependToAgentEditor,
      prependDraftPrompt: vi.fn(),
      openNewDraft: vi.fn(),
      showInfoToast,
    })
    unregisterEditorRef('mru-delayed')
    expect(setMock).not.toHaveBeenCalled()
    expect(prependMock).not.toHaveBeenCalled()
    expect(showInfoToast).toHaveBeenCalledOnce()
  })

  it.each([
    ['an active agent with a control request', 'active-agent', true, 'message'],
    ['an agent whose tab has no composer yet, with a control request', 'mru-agent', true, undefined],
    ['a composer that holds an answer', 'active-agent', false, 'control'],
    ['a composer that holds a queued message', 'mru-agent', false, 'queue-edit'],
  ] as const)('refuses /btw for %s, and says why', (_name, kind, hasRequest, mode) => {
    const openSideChat = vi.fn()
    const revealTab = vi.fn()
    const sendAgentInput = vi.fn(async () => {})
    const showInfoToast = vi.fn()
    runPaletteSkillWith(btwSkill!, { ...activeTarget, kind }, {
      getEditorRef: () => mode && { get: () => '', set: vi.fn(), focus: vi.fn(), insert: vi.fn(), composerMode: () => mode, writable: () => true },
      hasPendingControlRequests: () => hasRequest,
      getAgentTab: () => agent('a1', 'Primary'),
      revealTab,
      openSideChat,
      sendAgentInput,
      showInfoToast,
      showWarnToast: vi.fn(),
    })
    expect(showInfoToast).toHaveBeenCalledExactlyOnceWith('Side chats are available while composing a normal message.')
    expect(openSideChat).not.toHaveBeenCalled()
    expect(revealTab).not.toHaveBeenCalled()
    expect(sendAgentInput).not.toHaveBeenCalled()
  })

  it('opens a side chat for /btw without calling sendAgentInput and catches sendAgentInput rejections with a warning toast', async () => {
    const openSideChat = vi.fn()
    const sendAgentInput = vi.fn(async () => {})
    const showWarnToast = vi.fn()
    const showInfoToast = vi.fn()

    runPaletteSkillWith(btwSkill!, activeTarget, {
      getEditorRef: () => ({ get: () => '', set: vi.fn(), focus: vi.fn(), insert: vi.fn(), composerMode: () => 'message', writable: () => true }),
      hasPendingControlRequests: () => false,
      getAgentTab: () => agent('a1', 'Primary'),
      revealTab: vi.fn(),
      openSideChat,
      sendAgentInput,
      showInfoToast,
      showWarnToast,
    })
    expect(openSideChat).toHaveBeenCalledExactlyOnceWith('a1')
    expect(sendAgentInput).not.toHaveBeenCalled()

    const boom = new Error('worker offline')
    sendAgentInput.mockRejectedValueOnce(boom)
    runPaletteSkillWith(reviewSkill!, activeTarget, {
      getEditorRef: () => undefined,
      hasPendingControlRequests: () => false,
      getAgentTab: () => agent('a1', 'Primary'),
      revealTab: vi.fn(),
      openSideChat,
      sendAgentInput,
      showInfoToast,
      showWarnToast,
    })
    await Promise.resolve()
    expect(sendAgentInput).toHaveBeenCalledWith({
      agentId: 'a1',
      workerId: 'w1',
      message: '/review',
      mode: 'queue',
    })
    expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('Could not run /review', boom)
  })
})

describe('activateMentionInShell', () => {
  it('reveals Workers section for worker mentions, opens role mentions by level, and routes worker-qualified file/dir mentions through localLinkActivator', () => {
    const revealWorkersSection = vi.fn()
    const openMemory = vi.fn()
    const activateLocalLink = vi.fn()
    const activate = createShellMentionActivator({
      findLiveTab: () => undefined,
      revealTab: vi.fn(),
      selectWorkspace: vi.fn(),
      revealWorkersSection,
      openMemory,
      openAutomation: vi.fn(),
      activeTabWorkerId: () => 'w1',
      activeWorkspaceId: () => 'ws-1',
      openArtifact: vi.fn(),
      openArtifactGroup: vi.fn(),
      activateLocalLink,
      workerHomeDir: () => '/home/dev',
      workerFlavor: () => 'posix',
    })
    const anchorEl = document.createElement('span')

    activate({
      mention: { kind: 'worker', id: 'w1', params: {} },
      href: 'leapmux:worker/w1',
      label: 'local',
      anchorEl,
    })
    expect(revealWorkersSection).toHaveBeenCalledOnce()

    activate({
      mention: { kind: 'role', id: 'reviewer', params: {} },
      href: 'leapmux:role/reviewer',
      label: 'Reviewer',
      anchorEl,
    })
    expect(openMemory).toHaveBeenCalledExactlyOnceWith({ level: 'role:reviewer' })

    activate({
      mention: { kind: 'memory', id: 'mem-1', params: {} },
      href: 'leapmux:memory/mem-1',
      label: 'Retry Policy',
      anchorEl,
    })
    expect(openMemory).toHaveBeenLastCalledWith({ entryId: 'mem-1' })

    activate({
      mention: { kind: 'dir', id: 'src/components', params: { worker: 'w1', dir: '/repo' } },
      href: 'leapmux:dir/src/components,worker=w1,dir=/repo',
      label: 'src/components',
      anchorEl,
    })
    expect(activateLocalLink).toHaveBeenCalledExactlyOnceWith('src/components', {
      workerId: 'w1',
      literalPath: true,
      baseDir: '/repo',
      workingDir: '/repo',
      homeDir: '/home/dev',
      flavor: 'posix',
    })

    activate({
      mention: { kind: 'file', id: 'src/retry.ts', params: { worker: 'w1', dir: '/repo' } },
      href: 'leapmux:file/src/retry.ts,worker=w1,dir=/repo',
      label: 'src/retry.ts',
      anchorEl,
    })
    expect(activateLocalLink).toHaveBeenLastCalledWith('src/retry.ts', {
      workerId: 'w1',
      literalPath: true,
      baseDir: '/repo',
      workingDir: '/repo',
      homeDir: '/home/dev',
      flavor: 'posix',
    })

    activate({
      mention: { kind: 'branch', id: 'main', params: { worker: 'w1', dir: '/checkout' } },
      href: 'leapmux:branch/main,worker=w1,dir=/checkout',
      label: 'main',
      anchorEl,
    })
    expect(activateLocalLink).toHaveBeenLastCalledWith('/checkout', expect.objectContaining({ workerId: 'w1' }))

    // Relative same-checkout file mention without `worker=` falls back to localLinks.onActivate.
    const onActivate = vi.fn()
    activate({
      mention: { kind: 'file', id: 'src/local.ts', params: {} },
      href: 'leapmux:file/src/local.ts',
      label: 'src/local.ts',
      anchorEl,
      localLinks: {
        workerId: 'w1',
        baseDir: '/repo',
        workingDir: '/repo',
        homeDir: '/home/dev',
        flavor: 'posix',
        onActivate,
      },
    })
    expect(onActivate).toHaveBeenCalledExactlyOnceWith('src/local.ts', { literalPath: true, workingDir: undefined })
  })
})

describe('the agent settings in the palette', () => {
  const live: PaletteSkillTarget = { id: 'agent:claude', kind: 'active-agent', agentId: 'claude', workerId: 'w1', title: 'Claude', idle: true }
  const draft: PaletteSkillTarget = { id: 'draft:d1', kind: 'draft-tab', draftId: 'd1', workerId: 'w1', title: 'Prompt (Draft)' }
  const command = (name: string) => create(AgentCommandSchema, { name, leadingText: `/${name} `, source: AgentCommandSource.BUILTIN, userInvocable: true })

  function openSettings(options: { target?: PaletteSkillTarget, disabledReason?: string, tabs?: string[] } = {}) {
    const applied = vi.fn()
    const [visible, setVisible] = createSignal(true)
    onClose.mockImplementation(() => setVisible(false))
    const loadSkills = async () => ({ commands: [command('model'), command('review')], origin: AgentCommandOrigin.LIVE })
    const settingsOf = (target: PaletteSkillTarget) => claudeSettings({
      targetId: target.id,
      disabledReason: options.disabledReason,
      applySetting: change => applied(target.id, change),
    })
    const tabs = (options.tabs ?? []).map((title, index) => agent(`t${index}`, title))
    render(() => (
      <Show when={visible()}>
        <CommandPaletteDialog
          content={content({ workspaces: { Main: tabs } })}
          doubleTapShift={false}
          initialSkillTarget={options.target ?? live}
          availableSkillTargets={[live, draft]}
          initialSkills={[command('model'), command('review')]}
          loadSkills={loadSkills}
          getTargetSettings={settingsOf}
          onOpenPreferences={onOpenPreferences}
          onClose={onClose}
        />
      </Show>
    ))
    const search = screen.getByTestId<HTMLInputElement>('command-palette-search')
    return {
      applied,
      search,
      type: (text: string) => fireEvent.input(search, { target: { value: text } }),
      press: (key: string) => fireEvent.keyDown(search, { key }),
      highlighted: () => document.getElementById(search.getAttribute('aria-activedescendant') ?? '')?.textContent,
    }
  }

  it.each([
    ['xhigh', { sets: { effort: 'xhigh' } }],
    ['opus', { sets: { model: 'opus' } }],
    ['plan', { sets: { permissionMode: 'plan' } }],
    ['bypass', { sets: { permissionMode: 'bypassPermissions' }, permissionPreset: 'bypass' }],
    ['smart', { sets: { permissionMode: 'auto' }, permissionPreset: 'smart' }],
    ['/model opus', { sets: { model: 'opus' } }],
    ['/opus', { sets: { model: 'opus' } }],
    ['>opus', { sets: { model: 'opus' } }],
  ])('applies %s with one Enter', (query, change) => {
    const { applied, type, press } = openSettings()
    type(query)
    press('Enter')
    expect(applied).toHaveBeenCalledExactlyOnceWith('agent:claude', change)
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('changes the settings of a draft', () => {
    const { applied, type, press } = openSettings({ target: draft })
    type('opus')
    press('Enter')
    expect(applied).toHaveBeenCalledExactlyOnceWith('draft:d1', { sets: { model: 'opus' } })
  })

  it('lists no setting before a search and starts on none', () => {
    const { type, highlighted } = openSettings()
    expect(screen.queryByText('Agent Settings')).toBeNull()
    type('>')
    expect(rows()).toEqual(expect.arrayContaining([expect.stringContaining('Switch Model…'), 'Enter Plan Mode']))
    expect(highlighted()).toMatch(/^Open Preferences/)
  })

  it('leaves the first place to a tab that matches equally well', () => {
    const { applied, type, press } = openSettings({ tabs: ['Compare claude prices'] })
    type('claude')
    press('Enter')
    expect(applied).not.toHaveBeenCalled()
    expect(actions.openTab).toHaveBeenCalledOnce()
  })

  it('opens the options of a setting, starts on the present one, and goes back without closing', () => {
    const { applied, search, type, press, highlighted } = openSettings()
    type('model')
    press('Enter')
    expect(search.value).toBe('')
    expect(rows()).toEqual(['Claude Sonnet 5.6Current', 'Claude Opus 5.6'])
    expect(highlighted()).toContain('Sonnet')
    expect(screen.getByTestId('command-palette-setting-back')).toHaveTextContent('Model')
    press('Escape')
    expect(search.value).toBe('model')
    press('Enter')
    type('opus')
    press('Backspace')
    expect(rows()).toEqual(['Claude Opus 5.6'])
    type('')
    press('Backspace')
    expect(search.value).toBe('model')
    expect(onClose).not.toHaveBeenCalled()
    press('Enter')
    press('ArrowDown')
    press('Enter')
    expect(applied).toHaveBeenCalledExactlyOnceWith('agent:claude', { sets: { model: 'opus' } })
  })

  it('replaces the text command of the agent in slash mode', () => {
    const { type } = openSettings()
    type('/')
    expect(rows().filter(row => row?.startsWith('/model'))).toEqual(['/modelCurrent: Claude Sonnet 5.6'])
    type('/model ')
    expect(rows()[0]).toBe('Claude Sonnet 5.6Current')
  })

  it('applies nothing for the present value', () => {
    const { applied, type, press } = openSettings()
    type('/model ')
    press('Enter')
    expect(applied).not.toHaveBeenCalled()
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('follows the target of Change… and leaves the open setting', () => {
    const { applied, type, press } = openSettings()
    type('model')
    press('Enter')
    fireEvent.click(screen.getByTestId('command-palette-change-target'))
    fireEvent.click(screen.getByTestId('command-palette-target-draft:d1'))
    expect(screen.queryByTestId('command-palette-setting-back')).toBeNull()
    type('xhigh')
    press('Enter')
    expect(applied).toHaveBeenCalledExactlyOnceWith('draft:d1', { sets: { effort: 'xhigh' } })
  })

  it('disables the settings while a change is in progress', () => {
    const { applied, type, press } = openSettings({ disabledReason: 'Applying a settings change…' })
    type('opus')
    expect(screen.getByRole('menuitemradio', { name: /Opus/ })).toBeDisabled()
    press('Enter')
    expect(applied).not.toHaveBeenCalled()
  })
})
