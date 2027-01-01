import type { TargetAgentOption, WorkspaceDraftComment } from '~/stores/draftComments.store'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { AgentActivityState, AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { ReviewCommentSide, ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { fakeDraftCommentsStore } from '~/test-support/fileReview'
import { DraftCommentsDrawer } from './DraftCommentsDrawer'

const toast = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn() }))
vi.mock('~/components/common/Toast', () => toast)

beforeEach(() => {
  vi.clearAllMocks()
})

const AGENT: TargetAgentOption = {
  agentId: 'agent-1',
  workerId: 'w-1',
  title: 'Claude Code',
  agentProvider: AgentProvider.CLAUDE_CODE,
  branchLabel: 'feat-review',
  workingDir: '/repo',
  activityState: AgentActivityState.IDLE,
  isBusy: false,
  capabilities: undefined,
}

function makeThreeDrafts(): WorkspaceDraftComment[] {
  return [
    {
      workerId: 'w-1',
      comment: create(ReviewDraftCommentSchema, {
        id: 'c-diff',
        workspaceId: 'ws-1',
        body: 'Check null branch',
        quotedHunk: '-old\n+new',
        anchor: {
          target: {
            case: 'fileDiff',
            value: {
              filePath: 'src/app.ts',
              workingDir: '/repo',
              diffBase: 'merge-base-vs-working',
              side: ReviewCommentSide.BOTH,
              oldStartLine: 10,
              oldEndLine: 11,
              newStartLine: 10,
              newEndLine: 12,
            },
          },
        },
      }),
    },
    {
      workerId: 'w-1',
      comment: create(ReviewDraftCommentSchema, {
        id: 'c-art',
        workspaceId: 'ws-1',
        body: 'Tighten diagram caption',
        quotedHunk: 'Figure 1',
        anchor: {
          target: {
            case: 'artifact',
            value: {
              artifactId: 'art-1',
              artifactRevisionId: 'rev-1',
              artifactOrdinal: 2n,
              artifactTitle: 'Architecture',
              elementId: 'fig-1',
              elementLabel: 'Figure 1',
              quoteExact: 'Figure 1',
            },
          },
        },
      }),
    },
    {
      workerId: 'w-1',
      comment: create(ReviewDraftCommentSchema, {
        id: 'c-chat',
        workspaceId: 'ws-1',
        body: 'Explain fallback order',
        quotedHunk: 'retries 3 times',
        anchor: {
          target: {
            case: 'chatMessage',
            value: {
              agentId: 'agent-1',
              agentTitle: 'Claude Code',
              messageSeq: 7n,
              messageId: 'msg-7',
              quoteExact: 'retries 3 times',
            },
          },
        },
      }),
    },
  ]
}

function makeFakeStore(opts: {
  drafts?: WorkspaceDraftComment[]
  agents?: TargetAgentOption[]
  offline?: { workerId: string, workerName: string, draftCount: number }[]
  unsupported?: string[]
} = {}) {
  const initialList = opts.drafts ?? makeThreeDrafts()
  const [list, setList] = createSignal<WorkspaceDraftComment[]>(initialList)
  const [selectedId, setSelectedId] = createSignal<string | undefined>(undefined)
  const agents = opts.agents ?? [AGENT]
  const sendDrafts = vi.fn().mockResolvedValue(initialList.length)
  const deleteComment = vi.fn().mockImplementation(async (_w: string, id: string) => {
    setList(prev => prev.filter(e => e.comment.id !== id))
  })
  const updateComment = vi.fn().mockResolvedValue(undefined)
  const editComment = vi.fn().mockResolvedValue(undefined)
  const store = fakeDraftCommentsStore({
    allDrafts: list,
    draftCount: () => list().length,
    offlineDraftWorkers: () => opts.offline ?? [],
    updateComment,
    editComment,
    deleteComment,
    writableAgents: () => agents,
    selectedTargetAgentId: selectedId,
    setSelectedTargetAgentId: setSelectedId,
    resolvedTargetAgent: () => agents.find(a => a.agentId === selectedId()) ?? agents[0],
    unsupportedAttachmentsFor: () => opts.unsupported ?? [],
    sendDrafts,
  })
  return { store, setList, sendDrafts, deleteComment, updateComment, editComment }
}

describe('DraftCommentsDrawer', () => {
  it('groups multi-source drafts, filters categories, hides empty pills, pins across Jump, and sends to target agent', async () => {
    const { store, sendDrafts } = makeFakeStore()
    const onClose = vi.fn()
    const onJump = vi.fn()

    render(() => (
      <PreferencesProvider>
        <DraftCommentsContext.Provider value={store}>
          <DraftCommentsDrawer
            open
            workspaceId="ws-1"
            onClose={onClose}
            onJump={onJump}
            isAnchorMoved={entry => entry.comment.id === 'c-art'}
          />
        </DraftCommentsContext.Provider>
      </PreferencesProvider>
    ))

    await settleWorkerReplies()
    expect(screen.getByTestId('draft-comments-drawer-title')).toHaveTextContent('Draft Comments (3)')
    expect(screen.getAllByTestId('draft-drawer-card')).toHaveLength(3)
    expect(screen.getByTestId('draft-drawer-anchor-moved')).toHaveTextContent('Anchor moved')

    // Filter to Chat only.
    fireEvent.click(screen.getByRole('radio', { name: 'Chat (1)' }))
    expect(screen.getAllByTestId('draft-drawer-card')).toHaveLength(1)
    expect(screen.getByTestId('draft-drawer-send')).toHaveTextContent('Send 1 Comment')

    // Back to All.
    fireEvent.click(screen.getByRole('radio', { name: 'All (3)' }))
    expect(screen.getAllByTestId('draft-drawer-card')).toHaveLength(3)

    // Pin the drawer -> Jump keeps drawer open (does not call onClose).
    fireEvent.click(screen.getByTestId('draft-drawer-pin'))
    fireEvent.click(screen.getAllByTestId('draft-drawer-jump')[0]!)
    expect(onJump).toHaveBeenCalledOnce()
    expect(onClose).not.toHaveBeenCalled()

    // Unpin -> Escape closes drawer.
    fireEvent.click(screen.getByTestId('draft-drawer-pin'))
    fireEvent.keyDown(document, { key: 'Escape' })
    expect(onClose).toHaveBeenCalledOnce()

    // Send invokes store.sendDrafts with resolved target agent.
    fireEvent.click(screen.getByTestId('draft-drawer-send'))
    await waitFor(() => {
      expect(sendDrafts).toHaveBeenCalledExactlyOnceWith(AGENT)
    })
  })

  it('closes unpinned drawer on workspace switch and keeps pinned drawer open', () => {
    const { store } = makeFakeStore()
    const [wsId, setWsId] = createSignal('ws-1')
    const onClose = vi.fn()

    render(() => (
      <PreferencesProvider>
        <DraftCommentsContext.Provider value={store}>
          <DraftCommentsDrawer
            open
            workspaceId={wsId()}
            onClose={onClose}
            onJump={vi.fn()}
          />
        </DraftCommentsContext.Provider>
      </PreferencesProvider>
    ))

    // Unpinned closes on workspace change.
    setWsId('ws-2')
    expect(onClose).toHaveBeenCalledTimes(1)

    // Pinned stays open on workspace change.
    fireEvent.click(screen.getByTestId('draft-drawer-pin'))
    setWsId('ws-3')
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('shows offline Worker warning and unsupported attachment banner and disables Send when Worker is offline', () => {
    const { store } = makeFakeStore({
      offline: [{ workerId: 'w-1', workerName: 'remote-box', draftCount: 3 }],
      unsupported: ['Claude Code does not support ZIP attachments.'],
    })

    render(() => (
      <PreferencesProvider>
        <DraftCommentsContext.Provider value={store}>
          <DraftCommentsDrawer
            open
            workspaceId="ws-1"
            onClose={vi.fn()}
            onJump={vi.fn()}
          />
        </DraftCommentsContext.Provider>
      </PreferencesProvider>
    ))

    expect(screen.getByTestId('draft-drawer-offline-warning')).toHaveTextContent('remote-box is offline')
    expect(screen.getByTestId('draft-drawer-attachment-warning')).toHaveTextContent('ZIP attachments')
    expect(screen.getByTestId('draft-drawer-send')).toBeDisabled()
  })

  it('does not close unpinned drawer on Escape while inline edit editor is open', () => {
    const { store } = makeFakeStore()
    const onClose = vi.fn()

    render(() => (
      <PreferencesProvider>
        <DraftCommentsContext.Provider value={store}>
          <DraftCommentsDrawer
            open
            workspaceId="ws-1"
            onClose={onClose}
            onJump={vi.fn()}
          />
        </DraftCommentsContext.Provider>
      </PreferencesProvider>
    ))

    fireEvent.click(screen.getAllByTestId('draft-drawer-edit')[0]!)
    expect(screen.getByTestId('draft-comment-editor')).toBeInTheDocument()
    fireEvent.keyDown(document, { key: 'Escape' })
    expect(onClose).not.toHaveBeenCalled()
  })

  it('closes unpinned drawer on Jump and hides empty category filter pills', () => {
    const onlyFileDraft = [makeThreeDrafts()[0]!]
    const { store } = makeFakeStore({ drafts: onlyFileDraft })
    const onClose = vi.fn()
    const onJump = vi.fn()

    render(() => (
      <PreferencesProvider>
        <DraftCommentsContext.Provider value={store}>
          <DraftCommentsDrawer
            open
            workspaceId="ws-1"
            onClose={onClose}
            onJump={onJump}
          />
        </DraftCommentsContext.Provider>
      </PreferencesProvider>
    ))

    expect(screen.getByRole('radio', { name: 'All (1)' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'Files (1)' })).toBeInTheDocument()
    expect(screen.queryByRole('radio', { name: /Artifacts/ })).toBeNull()
    expect(screen.queryByRole('radio', { name: /Chat/ })).toBeNull()

    fireEvent.click(screen.getByTestId('draft-drawer-jump'))
    expect(onJump).toHaveBeenCalledWith(onlyFileDraft[0])
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('clears editingId when the edited comment is deleted externally so Escape closes the drawer', () => {
    const { store, setList } = makeFakeStore()
    const onClose = vi.fn()

    render(() => (
      <PreferencesProvider>
        <DraftCommentsContext.Provider value={store}>
          <DraftCommentsDrawer
            open
            workspaceId="ws-1"
            onClose={onClose}
            onJump={vi.fn()}
          />
        </DraftCommentsContext.Provider>
      </PreferencesProvider>
    ))

    fireEvent.click(screen.getAllByTestId('draft-drawer-edit')[0]!)
    expect(screen.getByTestId('draft-comment-editor')).toBeInTheDocument()

    // Externally remove the comment being edited.
    setList(prev => prev.filter(e => e.comment.id !== 'c-diff'))
    fireEvent.keyDown(document, { key: 'Escape' })
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('disambiguates colliding relative file paths across different repositories or branches', () => {
    const a = create(ReviewDraftCommentSchema, {
      id: 'c-repo-a',
      workspaceId: 'ws-1',
      repoRoot: '/repo-a',
      branchName: 'feat-1',
      anchor: {
        target: {
          case: 'fileDiff',
          value: { filePath: 'README.md', workingDir: '/repo-a', side: ReviewCommentSide.NEW, newStartLine: 1, newEndLine: 1 },
        },
      },
      body: 'Comment on repo A',
    })
    const b = create(ReviewDraftCommentSchema, {
      id: 'c-repo-b',
      workspaceId: 'ws-1',
      repoRoot: '/repo-b',
      branchName: 'feat-2',
      anchor: {
        target: {
          case: 'fileDiff',
          value: { filePath: 'README.md', workingDir: '/repo-b', side: ReviewCommentSide.NEW, newStartLine: 2, newEndLine: 2 },
        },
      },
      body: 'Comment on repo B',
    })
    const { store, setList } = makeFakeStore()
    setList([
      { workerId: 'w-1', comment: a },
      { workerId: 'w-1', comment: b },
    ])

    render(() => (
      <PreferencesProvider>
        <DraftCommentsContext.Provider value={store}>
          <DraftCommentsDrawer open workspaceId="ws-1" onClose={vi.fn()} onJump={vi.fn()} />
        </DraftCommentsContext.Provider>
      </PreferencesProvider>
    ))

    expect(screen.getByText('README.md · repo-a · feat-1')).toBeInTheDocument()
    expect(screen.getByText('README.md · repo-b · feat-2')).toBeInTheDocument()
  })

  it('groups and filters the comments on terminals', async () => {
    const terminal: WorkspaceDraftComment = {
      workerId: 'w-1',
      comment: create(ReviewDraftCommentSchema, {
        id: 'c-terminal',
        workspaceId: 'ws-1',
        body: 'Pass a fixed random source',
        quotedHunk: 'FAIL: TestCalculateBackoff',
        anchor: { target: { case: 'terminal', value: { terminalId: 't-1', terminalTitle: 'zsh', workingDir: '/repo', lineCount: 2 } } },
      }),
    }
    // Without an artifact comment, the filters fit a pill group.
    const { store, setList } = makeFakeStore({ drafts: [...makeThreeDrafts().filter(({ comment }) => comment.id !== 'c-art'), terminal] })
    render(() => (
      <PreferencesProvider>
        <DraftCommentsContext.Provider value={store}>
          <DraftCommentsDrawer open workspaceId="ws-1" onClose={() => {}} onJump={() => {}} />
        </DraftCommentsContext.Provider>
      </PreferencesProvider>
    ))
    fireEvent.click(screen.getByRole('radio', { name: 'Terminal (1)' }))
    const group = screen.getByTestId('draft-comments-group')
    expect(group).toHaveTextContent('zsh')
    expect(group).toHaveTextContent('2 lines')
    await waitFor(() => expect(group).toHaveTextContent('Pass a fixed random source'))

    // Five filters do not fit a pill group, and a menu keeps the choice.
    setList([...makeThreeDrafts(), terminal])
    expect(screen.queryByRole('radio')).not.toBeInTheDocument()
    expect(screen.getByTestId('draft-drawer-filter-trigger')).toHaveTextContent('Terminal (1)')
    expect(screen.getAllByTestId('draft-comments-group')).toHaveLength(1)
  })
})
