import type { NewFileComment } from './fileReview'
import type { AgentSelectionDestination } from '~/components/common/selectionDestination'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { deferred, settle } from '~/test-support/async'
import { fakeFileReview, reviewDraft } from '~/test-support/fileReview'
import { ReviewCommentsBar } from './ReviewCommentsBar'

const toast = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn() }))
vi.mock('~/components/common/Toast', () => toast)

const AGENT: AgentSelectionDestination = {
  agentId: 'agent-1',
  workerId: 'w1',
  title: 'Claude',
  insert: () => true,
  formatSourcePath: path => path,
}
const LINES: Omit<NewFileComment, 'body'> = { startLine: 3, endLine: 4, side: ReviewCommentSide.NEW, quotedHunk: 'a\nb' }

beforeEach(() => {
  vi.clearAllMocks()
})

function renderBar(fake: ReturnType<typeof fakeFileReview>, destination: AgentSelectionDestination | undefined = AGENT) {
  const [newComment, setNewComment] = createSignal<Omit<NewFileComment, 'body'>>()
  const [sinceLastReview, setSinceLastReview] = createSignal(false)
  render(() => (
    <ReviewCommentsBar
      review={fake.review}
      destination={destination}
      sinceLastReview={sinceLastReview()}
      onSinceLastReviewChange={setSinceLastReview}
      newComment={newComment()}
      onNewCommentClose={() => setNewComment(undefined)}
    />
  ))
  return { setNewComment, sinceLastReview }
}

const drafts = () => screen.queryAllByTestId('review-comment-draft')
const input = () => screen.getByTestId<HTMLTextAreaElement>('review-comment-input')

describe('ReviewCommentsBar', () => {
  it.each([
    [{ files: 4, viewed: 1, unreviewedLines: 142 }, '142 unreviewed lines across 3 files'],
    [{ files: 1, viewed: 0, unreviewedLines: 1 }, '1 unreviewed line across 1 file'],
    [{ files: 2, viewed: 2, unreviewedLines: 0 }, 'You viewed every changed file.'],
    [{ files: 0, viewed: 0, unreviewedLines: 0 }, 'This branch changes no files.'],
  ])('says what is left of the review: %o', (summary, text) => {
    renderBar(fakeFileReview({ summary }))
    expect(screen.getByTestId('review-summary')).toHaveTextContent(text)
    expect(screen.queryByTestId('review-send')).toBeNull()
  })

  it('says branch changes are unavailable when loading failed with zero files', () => {
    renderBar(fakeFileReview({ summary: { files: 0, viewed: 0, unreviewedLines: 0 }, error: 'git failed' }))
    expect(screen.getByTestId('review-summary')).toHaveTextContent('The changes of this branch are unavailable.')
  })

  it('offers what changed since the last review only for a file that changed after it', () => {
    const fake = fakeFileReview({ state: 'viewed' })
    const bar = renderBar(fake)
    expect(screen.queryByTestId('review-since-last')).toBeNull()
    fake.setState('changed')
    fireEvent.click(screen.getByRole('button', { name: 'Since Last Review' }))
    expect(bar.sinceLastReview()).toBe(true)
    expect(screen.getByTestId('review-since-last')).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(screen.getByTestId('review-since-last'))
    expect(bar.sinceLastReview()).toBe(false)
  })

  it('shows each draft on the file with its lines, and deletes only the chosen one', async () => {
    const fake = fakeFileReview({ drafts: [
      reviewDraft({ id: 'one', startLine: 218, endLine: 218, body: 'Why?' }),
      reviewDraft({ id: 'two', startLine: 3, endLine: 4, side: ReviewCommentSide.OLD, body: 'Keep these.' }),
    ] })
    renderBar(fake)
    expect(drafts()[0]).toHaveTextContent('Draft review comment · line 218')
    expect(drafts()[1]).toHaveTextContent('Draft review comment · lines 3-4 (old version)')
    expect(screen.getByTestId('review-comment-batch')).toHaveTextContent('2 queued in batch')
    fireEvent.click(screen.getAllByRole('button', { name: 'Delete' })[1]!)
    await settle()
    expect(fake.review.deleteComment).toHaveBeenCalledExactlyOnceWith('two')
    expect(drafts()).toHaveLength(1)
    expect(drafts()[0]).toHaveTextContent('Why?')
  })

  it('keeps a draft whose deletion fails', async () => {
    const fake = fakeFileReview({ drafts: [reviewDraft({ id: 'one' })] })
    fake.review.deleteComment.mockRejectedValueOnce(new Error('offline'))
    renderBar(fake)
    fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
    await settle()
    expect(drafts()).toHaveLength(1)
    expect(screen.getByRole('button', { name: 'Delete' })).toBeEnabled()
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('Cannot delete the comment', expect.any(Error))
  })

  it('sends every draft of the branch in one message', async () => {
    const fake = fakeFileReview({ drafts: [reviewDraft({ id: 'one' }), reviewDraft({ id: 'two' })] })
    const answer = deferred<number>()
    fake.review.send.mockReturnValueOnce(answer.promise)
    renderBar(fake)
    const button = screen.getByRole('button', { name: 'Send 2 Review Comments' })
    fireEvent.click(button)
    expect(button).toBeDisabled()
    fireEvent.click(button)
    expect(fake.review.send).toHaveBeenCalledExactlyOnceWith(AGENT)
    fake.setDrafts([])
    answer.resolve(2)
    await settle()
    expect(screen.queryByTestId('review-send')).toBeNull()
    expect(toast.showInfoToast).toHaveBeenCalledExactlyOnceWith('Sent 2 review comments to Claude.')
  })

  it('keeps the drafts when the send fails, and lets the user try again', async () => {
    const fake = fakeFileReview({ drafts: [reviewDraft({ id: 'one' })] })
    fake.review.send.mockRejectedValueOnce(new Error('offline'))
    renderBar(fake)
    fireEvent.click(screen.getByRole('button', { name: 'Send 1 Review Comment' }))
    await settle()
    expect(drafts()).toHaveLength(1)
    expect(screen.getByTestId('review-send')).toBeEnabled()
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('Cannot send the review comments', expect.any(Error))
    expect(toast.showInfoToast).not.toHaveBeenCalled()
  })

  it('cannot send without an agent', () => {
    render(() => (
      <ReviewCommentsBar
        review={fakeFileReview({ drafts: [reviewDraft({ id: 'one' })] }).review}
        destination={undefined}
        sinceLastReview={false}
        onSinceLastReviewChange={() => {}}
        newComment={undefined}
        onNewCommentClose={() => {}}
      />
    ))
    expect(screen.getByTestId('review-send')).toBeDisabled()
    expect(screen.getByTestId('review-send')).toHaveAccessibleDescription('No agent in this workspace accepts messages.')
  })

  it('states why the review is off on a detached HEAD', () => {
    renderBar(fakeFileReview({ state: 'changed', drafts: [reviewDraft({ id: 'one' })], disabledReason: 'Check out a branch to review it.' }))
    for (const control of ['review-send', 'review-since-last']) {
      expect(screen.getByTestId(control)).toBeDisabled()
      expect(screen.getByTestId(control)).toHaveAccessibleDescription('Check out a branch to review it.')
    }
  })

  describe('a new comment', () => {
    it('saves the text with its lines, and closes the form', async () => {
      const fake = fakeFileReview()
      const bar = renderBar(fake)
      bar.setNewComment(LINES)
      expect(screen.getByTestId('review-comment-form')).toHaveTextContent('New review comment · lines 3-4')
      expect(input()).toHaveFocus()
      expect(screen.getByRole('button', { name: 'Add Comment' })).toBeDisabled()
      fireEvent.input(input(), { target: { value: '  Use a map.\n' } })
      fireEvent.click(screen.getByRole('button', { name: 'Add Comment' }))
      await settle()
      expect(fake.review.addComment).toHaveBeenCalledExactlyOnceWith({ ...LINES, body: 'Use a map.' })
      expect(screen.queryByTestId('review-comment-form')).toBeNull()
      expect(drafts()).toHaveLength(1)

      // The next comment starts empty.
      bar.setNewComment({ ...LINES, startLine: 1, endLine: 1 })
      expect(input()).toHaveValue('')
    })

    it('saves with Ctrl+Enter, and never an empty comment', async () => {
      const fake = fakeFileReview()
      renderBar(fake).setNewComment(LINES)
      fireEvent.input(input(), { target: { value: '   ' } })
      fireEvent.keyDown(input(), { key: 'Enter', ctrlKey: true })
      fireEvent.input(input(), { target: { value: 'Why?' } })
      fireEvent.keyDown(input(), { key: 'Enter' })
      expect(fake.review.addComment).not.toHaveBeenCalled()
      fireEvent.keyDown(input(), { key: 'Enter', ctrlKey: true })
      await settle()
      expect(fake.review.addComment).toHaveBeenCalledOnce()
    })

    it('keeps the text when the save fails, and when the user selects other lines', async () => {
      const fake = fakeFileReview()
      fake.review.addComment.mockRejectedValueOnce(new Error('offline'))
      const bar = renderBar(fake)
      bar.setNewComment(LINES)
      fireEvent.input(input(), { target: { value: 'Why?' } })
      fireEvent.click(screen.getByRole('button', { name: 'Add Comment' }))
      await settle()
      expect(input()).toHaveValue('Why?')
      expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('Cannot save the comment', expect.any(Error))

      bar.setNewComment({ ...LINES, startLine: 9, endLine: 9 })
      expect(screen.getByTestId('review-comment-form')).toHaveTextContent('line 9')
      expect(input()).toHaveValue('Why?')
      fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
      expect(screen.queryByTestId('review-comment-form')).toBeNull()
    })
  })
})
