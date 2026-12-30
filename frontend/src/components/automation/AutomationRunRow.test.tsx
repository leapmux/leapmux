import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AutomationRun, AutomationRunFolder } from '~/generated/proto/leapmux/v1/automation_pb'
import type { AgentTab, Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SHOW_DELAY_MS } from '~/components/common/Tooltip'
import { AgentActivityState, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { AutomationRunFolderSchema, AutomationRunSchema, AutomationRunStatus } from '~/generated/proto/leapmux/v1/automation_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { AutomationRunRow, collectOpenedAgents, copyFolderMenuLabel, evaluateRunKeepState, isDirPinned, keptFolderLine } from './AutomationRunRow'

const mockCopy = vi.hoisted(() => vi.fn().mockResolvedValue(true))
const mockStop = vi.hoisted(() => vi.fn().mockResolvedValue(undefined))
vi.mock('~/lib/clipboard', () => ({ copyTextToClipboard: mockCopy }))
vi.mock('./automationActions', () => ({ stopRun: mockStop }))

const NOW = new Date('2026-12-28T10:00:00Z')

type RunInit = Exclude<MessageInitShape<typeof AutomationRunSchema>, { $typeName: string }>
type FolderInit = Exclude<MessageInitShape<typeof AutomationRunFolderSchema>, { $typeName: string }>

function makeRun(overrides: RunInit = {}): AutomationRun {
  return create(AutomationRunSchema, {
    runId: 'run-1',
    automationId: 'a-1',
    eventId: 'ev-1',
    status: AutomationRunStatus.FINISHED,
    agentId: 'ag-1',
    title: 'Nightly check',
    startedAt: timestampFromDate(new Date('2026-12-28T09:50:00Z')),
    endedAt: timestampFromDate(new Date('2026-12-28T09:55:00Z')),
    ...overrides,
  })
}

function makeFolder(overrides: FolderInit = {}): AutomationRunFolder {
  return create(AutomationRunFolderSchema, {
    path: '/tmp/worktrees/run-1',
    reason: 'It has uncommitted changes',
    scratch: false,
    ...overrides,
  })
}

function makeAgentTab(overrides: Partial<AgentTab> = {}): AgentTab {
  return {
    id: 'ag-1',
    type: TabType.AGENT,
    title: 'Main agent',
    workspaceId: 'ws-1',
    workerId: 'w-1',
    pinned: false,
    agentStatus: AgentStatus.ACTIVE,
    ...overrides,
  } as AgentTab
}

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
})

describe('keptFolderLine', () => {
  it('formats worktree and scratch folder reasons for the main agent and child agents', () => {
    expect(keptFolderLine(makeFolder({ reason: 'It has uncommitted changes' })))
      .toBe('Its worktree stays: It has uncommitted changes.')
    expect(keptFolderLine(makeFolder({ scratch: true, reason: 'You kept it.' })))
      .toBe('Its scratch folder stays: You kept it.')
    expect(keptFolderLine(makeFolder({ agentTitle: 'Fixer', reason: 'Branch is unmerged' })))
      .toBe('The worktree of “Fixer” stays: Branch is unmerged.')
  })

  it('renders deletion failures directly without prefixing "Its worktree stays:" when deletionFailed is true', () => {
    expect(keptFolderLine(makeFolder({ deletionFailed: true, reason: 'LeapMux could not delete its branch: ref locked' })))
      .toBe('LeapMux could not delete its branch: ref locked.')
    expect(keptFolderLine(makeFolder({ deletionFailed: true, agentTitle: 'Reviewer', reason: 'LeapMux could not delete its branch: ref locked.' })))
      .toBe('Reviewer: LeapMux could not delete its branch: ref locked.')
    expect(keptFolderLine(makeFolder({ deletionFailed: false, reason: 'LeapMux could not delete something else' })))
      .toBe('Its worktree stays: LeapMux could not delete something else.')
  })

  it('builds Copy Path labels for worktree, scratch, and named child folders', () => {
    expect(copyFolderMenuLabel(makeFolder())).toBe('Copy Path of the Worktree')
    expect(copyFolderMenuLabel(makeFolder({ scratch: true }))).toBe('Copy Path of the Scratch Folder')
    expect(copyFolderMenuLabel(makeFolder({ agentTitle: 'Sub' }))).toBe('Copy Path of “Sub”')
  })
})

describe('collectOpenedAgents', () => {
  it('traces transitive spawnedByAgentId chains across machines and ignores cycles and non-agents', () => {
    const tabs: Tab[] = [
      makeAgentTab({ id: 'ag-root', title: 'Root' }),
      makeAgentTab({ id: 'ag-child', title: 'Child' }),
      makeAgentTab({ id: 'ag-grand', title: 'Grandchild', workerId: 'w-2' }),
      makeAgentTab({ id: 'ag-unrelated', title: 'Other' }),
      { id: 'term-1', type: TabType.TERMINAL, title: 'Shell', workspaceId: 'ws-1' } as Tab,
    ]
    const parentOf: Record<string, string> = {
      'ag-child': 'ag-root',
      'ag-grand': 'ag-child',
      'ag-root': 'ag-grand', // cycle should not loop forever
      'term-1': 'ag-root',
    }
    const opened = collectOpenedAgents('ag-root', tabs, id => parentOf[id])
    expect(opened.map(t => t.id)).toEqual(['ag-child', 'ag-grand'])
  })
})

describe('isDirPinned', () => {
  it('matches the folder itself, trailing slashes, and subdirectories without colliding on sibling prefixes', () => {
    expect(isDirPinned('/work/run-1', ['/work/run-1'])).toBe(true)
    expect(isDirPinned('/work/run-1/', ['/work/run-1'])).toBe(true)
    expect(isDirPinned('/work/run-1', ['/work/run-1/apps/web'])).toBe(true)
    expect(isDirPinned('/work/run-1', ['/work/run-10'])).toBe(false)
    expect(isDirPinned('/work/run-1', ['/work'])).toBe(false)
    expect(isDirPinned('', ['/work/run-1'])).toBe(false)
    expect(isDirPinned('/work/run-1', [])).toBe(false)
  })

  it('matches Windows paths case-insensitively across forward and back slashes', () => {
    expect(isDirPinned('C:\\Worktrees\\Run-1', ['c:/worktrees/run-1/sub'])).toBe(true)
    expect(isDirPinned('C:\\Worktrees\\Run-1', ['C:\\Worktrees\\Run-10'])).toBe(false)
  })
})

describe('evaluateRunKeepState', () => {
  it('checks own and same-worker opened child tabs for pins, folders, and workspaces, while ignoring cross-worker children', () => {
    const mainTab = makeAgentTab({ id: 'ag-1', workspaceId: 'ws-1', workerId: 'w-1', workingDir: '/src/shared', gitToplevel: '/src/shared' })
    const remoteChild = makeAgentTab({ id: 'ag-remote', workspaceId: 'ws-other', workerId: 'w-2', pinned: true, workingDir: '/remote/wt' })
    const crossWorkerOnly = evaluateRunKeepState({
      run: makeRun({ agentId: 'ag-1' }),
      workerId: 'w-1',
      workspaceId: 'ws-1',
      tabs: [mainTab, remoteChild],
      spawnedByAgentId: id => (id === 'ag-remote' ? 'ag-1' : undefined),
      isFolderPinned: (_w, dir) => dir === '/remote/wt',
      ownWorktree: false,
    })
    expect(crossWorkerOnly.isKept).toBe(false)
    expect(crossWorkerOnly.reasons).toEqual([])

    const localChild = makeAgentTab({
      id: 'ag-local',
      workspaceId: 'ws-other',
      workerId: 'w-1',
      pinned: true,
      scratchId: 'scr-child',
      workingDir: '/scratch/scr-child',
    })
    const keptByChild = evaluateRunKeepState({
      run: makeRun({ agentId: 'ag-1' }),
      workerId: 'w-1',
      workspaceId: 'ws-1',
      tabs: [mainTab, localChild],
      spawnedByAgentId: id => (id === 'ag-local' ? 'ag-1' : undefined),
      isFolderPinned: (w, dir) => w === 'w-1' && dir === '/scratch/scr-child',
      ownWorktree: false,
    })
    expect(keptByChild.isKept).toBe(true)
    expect(keptByChild.ownTabPinned).toBe(false)
    expect(keptByChild.hasPinnedTab).toBe(true)
    expect(keptByChild.hasPinnedFolder).toBe(true)
    expect(keptByChild.inOtherWorkspace).toBe(true)
    expect(keptByChild.reasons).toEqual([
      'Stays: its tab is pinned.',
      'Stays: its folder is pinned.',
      'Stays: its tab is in another workspace.',
    ])
  })

  it('does not treat a pinned shared repository folder as a kept run folder when ownWorktree is false', () => {
    const mainTab = makeAgentTab({ id: 'ag-1', workingDir: '/src/payments-api', gitToplevel: '/src/payments-api' })
    const state = evaluateRunKeepState({
      run: makeRun({ agentId: 'ag-1' }),
      workerId: 'w-1',
      workspaceId: 'ws-1',
      tabs: [mainTab],
      isFolderPinned: (_w, dir) => dir === '/src/payments-api',
      ownWorktree: false,
    })
    expect(state.hasPinnedFolder).toBe(false)
    expect(state.isKept).toBe(false)
  })
})

describe('AutomationRunRow', () => {
  it('renders last reply and run output as plain text without HTML or links, and clamps long output with Show All', () => {
    const run = makeRun({
      lastReply: '**bold** <script>alert(1)</script> https://example.com',
      text: 'line 1\nline 2\nline 3\nline 4\nline 5',
    })
    const { container } = render(() => (
      <AutomationRunRow
        run={run}
        workerId="w-1"
        workspaceId="ws-1"
        tabs={[makeAgentTab()]}
        now={NOW}
        onOpenTab={vi.fn()}
      />
    ))

    expect(container.querySelector('a')).toBeNull()
    expect(container.querySelector('strong')).toBeNull()
    expect(container.querySelector('script')).toBeNull()
    expect(screen.getByText('**bold** <script>alert(1)</script> https://example.com')).toBeInTheDocument()

    const toggle = screen.getByRole('button', { name: 'Show All' })
    fireEvent.click(toggle)
    expect(screen.getByRole('button', { name: 'Show Less' })).toBeInTheDocument()
  })

  it('shows active controls (Stop and Open), stay reasons, kept folders, and cross-worker child agents', async () => {
    const onOpenTab = vi.fn()
    const onTogglePin = vi.fn()
    const mainTab = makeAgentTab({ id: 'ag-1', title: 'Run tab', pinned: false })
    const localChild = makeAgentTab({ id: 'ag-2', title: 'Local helper', workerId: 'w-1' })
    const remoteChild = makeAgentTab({ id: 'ag-3', title: 'Remote helper', workerId: 'w-2' })
    const run = makeRun({
      status: AutomationRunStatus.WORKING,
      waitsForUser: true,
      programOpen: true,
      userWrote: true,
      addedLines: 12,
      deletedLines: 3,
      keptFolders: [makeFolder({ reason: 'LeapMux could not delete its branch: locked' })],
    })
    render(() => (
      <AutomationRunRow
        run={run}
        workerId="w-1"
        workspaceId="ws-1"
        tabs={[mainTab, localChild, remoteChild]}
        spawnedByAgentId={id => (id === 'ag-2' ? 'ag-1' : id === 'ag-3' ? 'ag-2' : undefined)}
        agentActivity={id => (id === 'ag-2' ? AgentActivityState.WAITING_FOR_USER : undefined)}
        now={NOW}
        onOpenTab={onOpenTab}
        onTogglePin={onTogglePin}
      />
    ))

    expect(screen.getByTestId('automation-run-status')).toHaveTextContent('Waits for you')
    expect(screen.getByText('Stays: you wrote to its agent.')).toBeInTheDocument()
    expect(screen.getByText('+12')).toBeInTheDocument()
    expect(screen.getByText('−3')).toBeInTheDocument()
    expect(screen.getByTestId('automation-kept-folder')).toHaveTextContent('LeapMux could not delete its branch: locked.')
    expect(screen.getByText('Agents that it opened')).toBeInTheDocument()
    expect(screen.getByText('Local helper')).toBeInTheDocument()
    expect(screen.getByText('Remote helper')).toBeInTheDocument()
    expect(screen.getByText('goes on by itself')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Open' }))
    expect(onOpenTab).toHaveBeenCalledWith('ag-1')

    fireEvent.click(screen.getByRole('button', { name: 'Stop' }))
    expect(mockStop).toHaveBeenCalledWith('w-1', 'run-1')

    fireEvent.click(screen.getByTestId('automation-run-menu-run-1'))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Pin Tab' }))
    expect(onTogglePin).toHaveBeenCalledWith(mainTab)

    fireEvent.click(screen.getByTestId('automation-run-menu-run-1'))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Copy Path of the Worktree' }))
    expect(mockCopy).toHaveBeenCalledWith('/tmp/worktrees/run-1')
  })

  it('omits sub-minute milliseconds and seconds from elapsed run times of at least one minute', () => {
    const start = new Date(NOW.getTime() - (7 * 60_000 + 12_072))
    render(() => (
      <AutomationRunRow
        run={makeRun({ status: AutomationRunStatus.WORKING, startedAt: timestampFromDate(start), endedAt: undefined })}
        workerId="w-1"
        workspaceId="ws-1"
        tabs={[]}
        now={NOW}
        onOpenTab={vi.fn()}
      />
    ))
    expect(screen.getByTestId('automation-run-status')).toHaveTextContent(/^Working for 7 minutes$/)
  })

  it('renders non-run rows (SKIPPED, MISSED, CONDITION_NOT_MET, CONDITION_FAILED, TOO_FEW_CHANGES) without Open or Stop buttons', () => {
    for (const [status, label] of [
      [AutomationRunStatus.SKIPPED, 'Skipped'],
      [AutomationRunStatus.MISSED, 'Missed'],
      [AutomationRunStatus.CONDITION_NOT_MET, 'Condition not met'],
      [AutomationRunStatus.CONDITION_FAILED, 'Condition failed'],
      [AutomationRunStatus.TOO_FEW_CHANGES, 'Skipped'],
    ] as const) {
      cleanup()
      render(() => (
        <AutomationRunRow
          run={makeRun({ status, agentId: '' })}
          workerId="w-1"
          workspaceId="ws-1"
          tabs={[]}
          now={NOW}
          onOpenTab={vi.fn()}
        />
      ))
      expect(screen.getByTestId('automation-run-status')).toHaveTextContent(label)
      expect(screen.queryByRole('button', { name: 'Open' })).toBeNull()
      expect(screen.queryByRole('button', { name: 'Stop' })).toBeNull()
    }
  })

  it('shows the pinned stay reason, pin icon beside Open, and Unpin Tab when the run tab is pinned', () => {
    const onTogglePin = vi.fn()
    const pinnedTab = makeAgentTab({ id: 'ag-1', pinned: true })
    render(() => (
      <AutomationRunRow
        run={makeRun({ agentId: 'ag-1' })}
        workerId="w-1"
        workspaceId="ws-1"
        tabs={[pinnedTab]}
        now={NOW}
        onOpenTab={vi.fn()}
        onTogglePin={onTogglePin}
      />
    ))

    expect(screen.getByText('Stays: its tab is pinned.')).toBeInTheDocument()
    expect(screen.getByTestId('automation-run-pin')).toBeInTheDocument()

    fireEvent.click(screen.getByTestId('automation-run-menu-run-1'))
    const unpinItem = screen.getByRole('menuitem', { name: 'Unpin Tab' })
    fireEvent.click(unpinItem)
    expect(onTogglePin).toHaveBeenCalledExactlyOnceWith(pinnedTab)
  })

  it('shows the user-wrote status tooltip after hovering the status when userWrote is true', () => {
    vi.useFakeTimers()
    try {
      render(() => (
        <AutomationRunRow
          run={makeRun({ userWrote: true })}
          workerId="w-1"
          workspaceId="ws-1"
          tabs={[makeAgentTab()]}
          now={NOW}
          onOpenTab={vi.fn()}
        />
      ))

      expect(screen.getByText('Stays: you wrote to its agent.')).toBeInTheDocument()
      const status = screen.getByTestId('automation-run-status')
      fireEvent.mouseEnter(status)
      vi.advanceTimersByTime(SHOW_DELAY_MS)
      expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('You wrote to its agent, so no time limit stops it.')
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('hides the run menu trigger when there are no menu items', () => {
    render(() => (
      <AutomationRunRow
        run={makeRun({ agentId: '', keptFolders: [] })}
        workerId="w-1"
        workspaceId="ws-1"
        tabs={[]}
        now={NOW}
        onOpenTab={vi.fn()}
        onTogglePin={vi.fn()}
      />
    ))
    expect(screen.getByText('Tab closed')).toBeInTheDocument()
    expect(screen.queryByTestId('automation-run-menu-run-1')).toBeNull()
  })

  it('renders run.notice and two kept folders (main worktree and an opened agent) with Copy Path menu items', () => {
    const mainFolder = makeFolder({ path: '/tmp/wt-main', reason: '2 changed files' })
    const childFolder = makeFolder({ path: '/tmp/wt-load', agentTitle: 'Load test', reason: '1 commit that no branch has' })
    render(() => (
      <AutomationRunRow
        run={makeRun({
          agentId: '',
          notice: 'It worked without the MCP servers of the project, because GitHub Copilot does not trust ~/src/payments-api.',
          keptFolders: [mainFolder, childFolder],
        })}
        workerId="w-1"
        workspaceId="ws-1"
        tabs={[]}
        now={NOW}
        onOpenTab={vi.fn()}
      />
    ))

    expect(screen.getByText('It worked without the MCP servers of the project, because GitHub Copilot does not trust ~/src/payments-api.')).toBeInTheDocument()
    const folders = screen.getAllByTestId('automation-kept-folder')
    expect(folders).toHaveLength(2)
    expect(folders[0]).toHaveTextContent('Its worktree stays: 2 changed files.')
    expect(folders[1]).toHaveTextContent('The worktree of “Load test” stays: 1 commit that no branch has.')

    fireEvent.click(screen.getByTestId('automation-run-menu-run-1'))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Copy Path of “Load test”' }))
    expect(mockCopy).toHaveBeenCalledExactlyOnceWith('/tmp/wt-load')
  })

  it('renders a 2-line output without Show All and a 40-line output with Show All', () => {
    const { container } = render(() => (
      <AutomationRunRow
        run={makeRun({ text: 'first line\nsecond line' })}
        workerId="w-1"
        workspaceId="ws-1"
        tabs={[makeAgentTab()]}
        now={NOW}
        onOpenTab={vi.fn()}
      />
    ))
    expect(container.querySelector('pre')).toHaveTextContent('first line\nsecond line', { normalizeWhitespace: false })
    expect(screen.queryByRole('button', { name: 'Show All' })).toBeNull()

    cleanup()
    const fortyLines = Array.from({ length: 40 }, (_, i) => `line ${i + 1}`).join('\n')
    render(() => (
      <AutomationRunRow
        run={makeRun({ text: fortyLines })}
        workerId="w-1"
        workspaceId="ws-1"
        tabs={[makeAgentTab()]}
        now={NOW}
        onOpenTab={vi.fn()}
      />
    ))
    fireEvent.click(screen.getByRole('button', { name: 'Show All' }))
    expect(screen.getByRole('button', { name: 'Show Less' })).toBeInTheDocument()
  })

  it('shows stay reasons for pinned folders, pinned opened child tabs (keeping Pin Tab for unpinned main tab), and opened child tabs in another workspace', () => {
    const mainTab = makeAgentTab({ id: 'ag-1', workspaceId: 'ws-1', workerId: 'w-1', pinned: false, workingDir: '/tmp/wt-1', gitToplevel: '/tmp/wt-1' })
    const childTab = makeAgentTab({ id: 'ag-2', title: 'Helper', workspaceId: 'ws-2', workerId: 'w-1', pinned: true, workingDir: '/tmp/wt-1' })
    render(() => (
      <AutomationRunRow
        run={makeRun({ agentId: 'ag-1' })}
        workerId="w-1"
        workspaceId="ws-1"
        tabs={[mainTab, childTab]}
        spawnedByAgentId={id => (id === 'ag-2' ? 'ag-1' : undefined)}
        isFolderPinned={(wId, dir) => wId === 'w-1' && dir === '/tmp/wt-1'}
        ownWorktree
        now={NOW}
        onOpenTab={vi.fn()}
        onTogglePin={vi.fn()}
      />
    ))

    expect(screen.getByTestId('automation-run-pin')).toBeInTheDocument()
    expect(screen.getByText('Stays: its tab is pinned.')).toBeInTheDocument()
    expect(screen.getByText('Stays: its folder is pinned.')).toBeInTheDocument()
    expect(screen.getByText('Stays: its tab is in another workspace.')).toBeInTheDocument()

    // Main tab itself is not pinned, so the row menu still offers Pin Tab for ownTab.
    fireEvent.click(screen.getByTestId('automation-run-menu-run-1'))
    expect(screen.getByRole('menuitem', { name: 'Pin Tab' })).toBeInTheDocument()
    expect(screen.queryByRole('menuitem', { name: 'Unpin Tab' })).toBeNull()
  })
})
