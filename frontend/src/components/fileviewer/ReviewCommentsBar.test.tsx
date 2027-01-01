import type { HiddenCards } from './ReviewCommentsBar'
import type { TargetAgentOption, WorkspaceDraftComment } from '~/stores/draftComments.store'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentActivityState, AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { deferred, settle } from '~/test-support/async'
import { fakeDraftCommentsStore, fakeFileReview, reviewDraft } from '~/test-support/fileReview'
import { ReviewCommentsBar } from './ReviewCommentsBar'

const toast = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn() }))
vi.mock('~/components/common/Toast', () => toast)

beforeAll(() => {
  HTMLElement.prototype.showPopover = vi.fn()
  HTMLElement.prototype.hidePopover = vi.fn()
  HTMLElement.prototype.togglePopover = function (this: HTMLElement): boolean {
    const event = new Event('toggle')
    Object.defineProperty(event, 'newState', { value: 'open' })
    this.dispatchEvent(event)
    return true
  }
})

const AGENT: TargetAgentOption = {
  agentId: 'agent-1',
  workerId: 'w1',
  title: 'Claude',
  agentProvider: AgentProvider.CLAUDE_CODE,
  branchLabel: 'feat',
  workingDir: '/repo',
  activityState: AgentActivityState.IDLE,
  isBusy: false,
  capabilities: undefined,
}

beforeEach(() => {
  vi.clearAllMocks()
})

function makeDraftsStore(opts: {
  drafts?: WorkspaceDraftComment[]
  agents?: TargetAgentOption[]
  offline?: { workerId: string, workerName: string, draftCount: number }[]
} = {}) {
  const initialDrafts = opts.drafts ?? []
  const [drafts, setDrafts] = createSignal<WorkspaceDraftComment[]>(initialDrafts)
  const [sending, setSending] = createSignal(false)
  const [selectedId, setSelectedId] = createSignal<string | undefined>(undefined)
  const agents = opts.agents ?? [AGENT]
  const sendDrafts = vi.fn().mockResolvedValue(initialDrafts.length)
  const store = fakeDraftCommentsStore({
    allDrafts: drafts,
    draftCount: () => drafts().length,
    draftsForFile: () => drafts(),
    offlineDraftWorkers: () => opts.offline ?? [],
    writableAgents: () => agents,
    selectedTargetAgentId: selectedId,
    setSelectedTargetAgentId: setSelectedId,
    resolvedTargetAgent: () => agents.find(a => a.agentId === selectedId()) ?? agents[0],
    sending,
    sendDrafts,
  })
  return { store, setDrafts, setSending, sendDrafts }
}

function renderBar(opts: {
  fake?: ReturnType<typeof fakeFileReview> | undefined
  draftsStore?: ReturnType<typeof makeDraftsStore>
  onOpenDraftsDrawer?: () => void
  workspaceArchived?: boolean
  hiddenCards?: readonly HiddenCards[]
} = {}) {
  const [sinceLastReview, setSinceLastReview] = createSignal(false)
  const draftsStore = opts.draftsStore ?? makeDraftsStore()
  render(() => (
    <DraftCommentsContext.Provider value={draftsStore.store}>
      <ReviewCommentsBar
        review={opts.fake?.review}
        workerId="w1"
        workingDir="/repo"
        workspaceArchived={opts.workspaceArchived}
        sinceLastReview={sinceLastReview()}
        onSinceLastReviewChange={setSinceLastReview}
        onOpenDraftsDrawer={opts.onOpenDraftsDrawer}
        hiddenCards={opts.hiddenCards}
      />
    </DraftCommentsContext.Provider>
  ))
  return { sinceLastReview, draftsStore }
}

describe('ReviewCommentsBar', () => {
  it.each([
    [{ files: 4, viewed: 1, unreviewedLines: 142 }, '142 unreviewed lines across 3 files'],
    [{ files: 1, viewed: 0, unreviewedLines: 1 }, '1 unreviewed line across 1 file'],
    [{ files: 2, viewed: 2, unreviewedLines: 0 }, 'You viewed every changed file.'],
    [{ files: 0, viewed: 0, unreviewedLines: 0 }, 'This branch changes no files.'],
  ])('says what is left of the review: %o', (summary, text) => {
    renderBar({ fake: fakeFileReview({ summary }) })
    expect(screen.getByTestId('review-summary')).toHaveTextContent(text)
    expect(screen.queryByTestId('review-send')).toBeNull()
  })

  it('counts the hidden cards of each kind, and offers Show only where something can open them', () => {
    const onShow = vi.fn()
    renderBar({ hiddenCards: [
      { kind: 'comment', count: 2, where: 'in another version' },
      { kind: 'side-chat', count: 1, where: 'past the shown part', onShow },
    ] })
    expect(screen.getByTestId('review-hidden-comments')).toHaveTextContent(/^2 comments in another version$/)
    expect(screen.getByTestId('review-hidden-side-chats')).toHaveTextContent('1 side chat past the shown part')
    fireEvent.click(screen.getByRole('button', { name: 'Show Side Chat' }))
    expect(onShow).toHaveBeenCalledOnce()
    expect(screen.queryByRole('button', { name: 'Show Comment' })).not.toBeInTheDocument()
  })

  it('says branch changes are unavailable when loading failed with zero files', () => {
    renderBar({ fake: fakeFileReview({ summary: { files: 0, viewed: 0, unreviewedLines: 0 }, error: 'git failed' }) })
    expect(screen.getByTestId('review-summary')).toHaveTextContent('The changes of this branch are unavailable.')
  })

  it('offers what changed since the last review only for a file that changed after it', () => {
    const fake = fakeFileReview({ state: 'viewed' })
    const bar = renderBar({ fake })
    expect(screen.queryByTestId('review-since-last')).toBeNull()
    fake.setState('changed')
    fireEvent.click(screen.getByRole('button', { name: 'Since Last Review' }))
    expect(bar.sinceLastReview()).toBe(true)
    expect(screen.getByTestId('review-since-last')).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(screen.getByTestId('review-since-last'))
    expect(bar.sinceLastReview()).toBe(false)
  })

  it('shows Drafts (N) drawer trigger, TargetAgentPicker, and sends all queued workspace drafts even without a Git review', async () => {
    const onOpenDraftsDrawer = vi.fn()
    const draftsStore = makeDraftsStore({
      drafts: [
        { workerId: 'w1', comment: reviewDraft({ id: 'one' }) },
        { workerId: 'w1', comment: reviewDraft({ id: 'two' }) },
      ],
    })
    const answer = deferred<number>()
    draftsStore.sendDrafts.mockImplementationOnce(async () => {
      draftsStore.setSending(true)
      try {
        return await answer.promise
      }
      finally {
        draftsStore.setSending(false)
      }
    })

    // Works with review={undefined} (non-Git / detached HEAD).
    renderBar({ fake: undefined, draftsStore, onOpenDraftsDrawer })
    expect(screen.queryByTestId('review-summary')).toBeNull()

    const drawerBtn = screen.getByTestId('review-open-drafts')
    expect(drawerBtn).toHaveTextContent('Drafts (2)')
    fireEvent.click(drawerBtn)
    expect(onOpenDraftsDrawer).toHaveBeenCalledOnce()

    expect(screen.getByTestId('review-target-agent-trigger')).toHaveTextContent('Claude')

    const sendBtn = screen.getByRole('button', { name: 'Send 2 Comments' })
    fireEvent.click(sendBtn)
    expect(sendBtn).toBeDisabled()
    expect(draftsStore.sendDrafts).toHaveBeenCalledExactlyOnceWith(AGENT)

    draftsStore.setDrafts([])
    answer.resolve(2)
    await settle()
    expect(screen.queryByTestId('review-send')).toBeNull()
    expect(toast.showInfoToast).toHaveBeenCalledExactlyOnceWith('Sent 2 draft comments to Claude.')
  })

  it('keeps drafts and shows warning toast when send fails', async () => {
    const draftsStore = makeDraftsStore({
      drafts: [{ workerId: 'w1', comment: reviewDraft({ id: 'one' }) }],
    })
    draftsStore.sendDrafts.mockRejectedValueOnce(new Error('offline'))
    renderBar({ fake: fakeFileReview(), draftsStore })

    fireEvent.click(screen.getByRole('button', { name: 'Send 1 Comment' }))
    await settle()
    expect(screen.getByTestId('review-send')).toBeEnabled()
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('Cannot send draft comments', expect.any(Error))
    expect(toast.showInfoToast).not.toHaveBeenCalled()
  })

  it('cannot send without a writable agent or when a Worker holding drafts is offline', () => {
    const noAgents = makeDraftsStore({
      drafts: [{ workerId: 'w1', comment: reviewDraft({ id: 'one' }) }],
      agents: [],
    })
    const first = renderBar({ fake: fakeFileReview(), draftsStore: noAgents })
    expect(screen.getByTestId('review-send')).toBeDisabled()
    expect(screen.getByTestId('review-send')).toHaveAccessibleDescription('No writable agent in this workspace.')
    void first
  })

  it('disables Since Last Review on a detached HEAD while keeping Send Comments enabled', () => {
    const draftsStore = makeDraftsStore({
      drafts: [{ workerId: 'w1', comment: reviewDraft({ id: 'one' }) }],
    })
    renderBar({
      fake: fakeFileReview({ state: 'changed', disabledReason: 'Check out a branch to review it.' }),
      draftsStore,
    })
    expect(screen.getByTestId('review-since-last')).toBeDisabled()
    expect(screen.getByTestId('review-since-last')).toHaveAccessibleDescription('Check out a branch to review it.')
    expect(screen.getByTestId('review-send')).toBeEnabled()
  })
})
