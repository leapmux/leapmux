import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Component } from 'solid-js'
import type { FileViewerComments } from './fileViewerComments'
import type { SelectionComment, SelectionCommentTarget } from '~/components/common/selectionComment'
import type { FileReviewJump } from '~/components/review/reviewJump'
import type { GitFileStatusEntry } from '~/generated/proto/leapmux/v1/common_pb'
import type { ReviewCommentAnchor, ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { WorkspaceDraftComment } from '~/stores/draftComments.store'
import type { FileDiffBase, FileViewMode } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { sha256 } from '@noble/hashes/sha2.js'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createRoot, createSignal, untrack, useContext } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { workerFile, workerGit } from '~/api/workerRpc'
import { SelectionCommentContext } from '~/components/common/selectionComment'
import { commentCardHighlighted } from '~/components/review/InlineCommentAnnotation.css'
import { GitFileStatusCode, GitFileStatusEntrySchema } from '~/generated/proto/leapmux/v1/common_pb'
import { ReadFileResponseSchema, StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { GetGitFileMetadataResponseSchema, GitFileRef, ReadGitFileResponseSchema, ReviewCommentAnchorSchema, ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { ChannelError } from '~/lib/channelError'
import { createDraftCommentsStore, DraftCommentsContext } from '~/stores/draftComments.store'
import { deferred } from '~/test-support/async'
import { hoverForTooltip } from '~/test-support/clipStub'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { commentJump, fakeDraftCommentsStore, fakeFileReview, reviewDraft } from '~/test-support/fileReview'
import { composedTextContent } from '~/test-support/shadowDomQueries'
import { FileViewer } from './FileViewer'
import { FileViewerCommentsContext } from './fileViewerComments'
import '~/test-support/preloadPierreSurface'

const toast = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn() }))
vi.mock('~/components/common/Toast', () => toast)

vi.mock('~/api/workerRpc', () => ({
  workerFile: { readFile: vi.fn(), statFile: vi.fn() },
  workerArtifact: { listArtifacts: vi.fn().mockResolvedValue({ artifacts: [] }) },
  workerGit: { readGitFile: vi.fn(), getGitFileMetadata: vi.fn() },
}))

vi.mock('~/context/PreferencesContext', () => ({
  usePreferences: () => ({
    revealAfterDownload: () => false,
    diffView: () => 'split',
  }),
}))

/** What the selection toolbar of the shown view can do, without a real selection. */
let selection: () => SelectionComment | undefined
/** What the viewer gives to the shown view. */
let fileComments: FileViewerComments | undefined
/** The view itself, which also tells what it got from the viewer. */
function observed<P extends object>(View: Component<P>): Component<P> {
  return (props) => {
    selection = useContext(SelectionCommentContext)!
    fileComments = useContext(FileViewerCommentsContext)
    return <View {...props} />
  }
}
vi.mock('./TextFileView', async (importOriginal) => {
  const original = await importOriginal<typeof import('./TextFileView')>()
  return { ...original, TextFileView: observed(original.TextFileView) }
})
vi.mock('./VersionDiffView', async (importOriginal) => {
  const original = await importOriginal<typeof import('./VersionDiffView')>()
  const View = observed(original.VersionDiffView)
  return {
    VersionDiffView: (props: Parameters<typeof original.VersionDiffView>[0]) => (
      <div data-testid="diff" data-view={props.view}>
        <View {...props} />
      </div>
    ),
  }
})

const read = vi.mocked(workerFile.readFile)
const stat = vi.mocked(workerFile.statFile)
const git = vi.mocked(workerGit.readGitFile)
const metadata = vi.mocked(workerGit.getGitFileMetadata)
const tick = (ms = 0) => vi.advanceTimersByTimeAsync(ms)
const encode = (text: string) => new TextEncoder().encode(text)
const REVIEWED = 'a'.repeat(40)
const RELEASE = 'refs/heads/release/1.4'

/** The Worker of these tests. A missing version does not exist there. */
let worker: { working: string | null, modTime: string, versions: Partial<Record<GitFileRef, string>> }

beforeEach(() => {
  vi.useFakeTimers()
  worker = {
    working: 'one\ntwo\nthree\n',
    modTime: '2026-01-01T00:00:00Z',
    versions: { [GitFileRef.HEAD]: 'one\nhead\nthree\n', [GitFileRef.MERGE_BASE]: 'one\nbase\nthree\n', [GitFileRef.REVIEWED]: 'one\nreviewed\nthree\n' },
  }
  read.mockImplementation(async (_, { limit }) => {
    if (worker.working === null)
      throw new ChannelError('rpc', 'missing', { code: 5 })
    const bytes = encode(worker.working)
    return create(ReadFileResponseSchema, {
      content: bytes.slice(0, Number(limit)),
      previewSha256: sha256(bytes),
      totalSize: BigInt(bytes.length),
      modTime: worker.modTime,
    })
  })
  stat.mockImplementation(async () => {
    if (worker.working === null)
      throw new ChannelError('rpc', 'missing', { code: 5 })
    return create(StatFileResponseSchema, { info: { size: BigInt(encode(worker.working).length), modTime: worker.modTime } })
  })
  git.mockImplementation(async (_, { ref, limit }) => {
    const text = worker.versions[ref!]
    if (text === undefined)
      return create(ReadGitFileResponseSchema)
    return create(ReadGitFileResponseSchema, { exists: true, blobOid: String(ref).repeat(40), totalSize: BigInt(text.length), content: encode(text).slice(0, Number(limit)) })
  })
})

afterEach(() => {
  vi.useRealTimers()
  vi.clearAllMocks()
  read.mockReset()
  stat.mockReset()
  git.mockReset()
  metadata.mockReset()
})

function makeDraftCommentsStore(initial: WorkspaceDraftComment[] = []) {
  const [drafts, setDrafts] = createSignal<WorkspaceDraftComment[]>(initial)
  const addComment = vi.fn().mockImplementation(async (workerId: string, req: { comment: Parameters<typeof reviewDraft>[0] }) => {
    const created = reviewDraft({ id: `c-${untrack(drafts).length + 1}`, body: req.comment?.body ?? '' })
    setDrafts(prev => [...prev, { workerId, comment: created }])
    return created
  })
  const resolvedTargetAgent = vi.fn(() => undefined)
  const store = fakeDraftCommentsStore({
    allDrafts: drafts,
    draftCount: () => drafts().length,
    draftsForFile: () => drafts(),
    addComment,
    resolvedTargetAgent,
  })
  return { store, drafts, setDrafts, addComment, resolvedTargetAgent }
}

async function renderViewer(init: {
  mode?: FileViewMode
  diffBase?: FileDiffBase
  baseRef?: string
  filePath?: string
  rootPath?: string
  selectionCheckout?: string
  workspaceArchived?: boolean
  fake?: ReturnType<typeof fakeFileReview>
  draftsStore?: ReturnType<typeof makeDraftCommentsStore>
  reviewJump?: () => FileReviewJump | undefined
  onReviewJumpConsumed?: (nonce: number) => void
  onShowDraftComment?: (comment: ReviewDraftComment) => void
  visible?: () => boolean
  tabId?: string
  /** How the viewer shows a Markdown file. */
  displayMode?: string
  /** The Git status of the file. The default is a file without an uncommitted change. */
  status?: () => GitFileStatusEntry | null | undefined
  /** The owner of the viewer goes back to the default base. */
  dropGoneBase?: boolean
}) {
  const gone: string[] = []
  fileComments = undefined
  const [mode, setMode] = createSignal<FileViewMode>(init.mode ?? 'working')
  const [diffBase, setDiffBase] = createSignal(init.diffBase)
  const [baseRef, setBaseRef] = createSignal(init.baseRef)
  const [displayMode, setDisplayMode] = createSignal(init.displayMode)
  const [filePath, setFilePath] = createSignal(init.filePath ?? '/repo/notes.txt')
  const renderBody = () => (
    <FileViewer
      visible={init.visible?.() ?? true}
      tabId={init.tabId}
      {...(displayMode() === undefined ? {} : { displayMode: displayMode()! })}
      onDisplayModeChange={setDisplayMode}
      workerId="one"
      filePath={filePath()}
      rootPath={init.rootPath ?? '/repo'}
      selectionCheckout={init.selectionCheckout}
      workspaceArchived={init.workspaceArchived}
      fileViewMode={mode()}
      {...(diffBase() === undefined
        ? {}
        : { fileDiffBase: diffBase()! })}
      baseRef={baseRef()}
      gitFileStatus={init.status
        ? init.status()
        : null}
      review={init.fake?.review}
      reviewJump={init.reviewJump?.()}
      onReviewJumpConsumed={init.onReviewJumpConsumed}
      onShowDraftComment={init.onShowDraftComment}
      onFileViewModeChange={setMode}
      onFileDiffBaseChange={setDiffBase}
      onBaseGone={(ref) => {
        gone.push(ref)
        if (init.dropGoneBase)
          setBaseRef('')
      }}
    />
  )
  const view = render(() => (
    init.draftsStore
      ? (
          <DraftCommentsContext.Provider value={init.draftsStore.store}>
            {renderBody()}
          </DraftCommentsContext.Provider>
        )
      : renderBody()
  ))
  await shown()
  return { ...view, mode, setMode, diffBase, setBaseRef, setFilePath, gone, text: () => composedTextContent(view.container) }
}

/** Wait for the reads, and then for the diff of their answers. */
async function shown(ms = 0) {
  await tick(ms)
  await settleWorkerReplies()
  await tick()
}

const refsRead = () => git.mock.calls.map(([, request]) => request.ref)
const button = (name: string) => screen.getByRole('button', { name })

describe('the base of a branch', () => {
  it('shows the version of the merge base, and follows another base branch', async () => {
    const viewer = await renderViewer({ fake: fakeFileReview(), baseRef: RELEASE })
    fireEvent.click(button('Base'))
    await shown()
    expect(viewer.mode()).toBe('merge-base')
    expect(viewer.text()).toContain('base')
    expect(git).toHaveBeenCalledExactlyOnceWith('one', expect.objectContaining({ ref: GitFileRef.MERGE_BASE, baseRef: RELEASE }), expect.anything())
    viewer.setBaseRef('')
    await shown()
    expect(git).toHaveBeenCalledTimes(2)
    expect(git.mock.calls.at(-1)?.[1]).toMatchObject({ ref: GitFileRef.MERGE_BASE, baseRef: '' })
  })

  it('reads nothing again for another base branch while it shows HEAD', async () => {
    const viewer = await renderViewer({ mode: 'head', fake: fakeFileReview(), baseRef: RELEASE })
    viewer.setBaseRef('')
    await shown()
    expect(refsRead()).toEqual([GitFileRef.HEAD])
    expect(git.mock.calls[0]?.[1]).not.toHaveProperty('baseRef')
  })

  /** Somebody deletes the branch `RELEASE`. The default base stays. */
  function deleteRelease() {
    const answer = git.getMockImplementation()!
    git.mockImplementation(async (workerId, request, options) => {
      if (request.ref === GitFileRef.MERGE_BASE && request.baseRef === RELEASE)
        throw new ChannelError('rpc', 'The base branch release/1.4 does not exist.', { code: 5 })
      return answer(workerId, request, options)
    })
  }

  it('says that its base branch is gone, and shows the base that it gets then', async () => {
    deleteRelease()
    const viewer = await renderViewer({ mode: 'merge-base', baseRef: RELEASE, dropGoneBase: true })
    expect(viewer.gone).toEqual([RELEASE])
    expect(viewer.text()).toContain('base')
    expect(viewer.text()).not.toContain('does not exist')
  })

  it('shows the reason while it keeps a base branch that is gone', async () => {
    deleteRelease()
    const viewer = await renderViewer({ mode: 'merge-base', baseRef: RELEASE })
    expect(viewer.text()).toContain('The base branch release/1.4 does not exist.')
  })

  it('notices that its base branch goes away while both versions of a diff are open', async () => {
    const viewer = await renderViewer({ mode: 'unified-diff', diffBase: 'merge-base-vs-head', baseRef: RELEASE, fake: fakeFileReview(), dropGoneBase: true })
    expect(viewer.gone).toEqual([])
    deleteRelease()
    // The metadata leave a merge base out that the Worker cannot find.
    metadata.mockResolvedValue(create(GetGitFileMetadataResponseSchema, { head: { exists: true, blobOid: String(GitFileRef.HEAD).repeat(40), totalSize: BigInt(worker.versions[GitFileRef.HEAD]!.length) } }))
    await shown(2000)
    expect(viewer.gone).toEqual([RELEASE])
    expect(viewer.text()).toContain('base')
    expect(viewer.text()).toContain('head')
  })

  it('blames no base branch for a missing file or another failure', async () => {
    delete worker.versions[GitFileRef.MERGE_BASE]
    worker.working = null
    const absent = await renderViewer({ mode: 'unified-diff', diffBase: 'merge-base-vs-working', baseRef: RELEASE, fake: fakeFileReview() })
    expect(absent.gone).toEqual([])
    absent.unmount()
    git.mockRejectedValue(new ChannelError('rpc', 'git took too long', { code: 13 }))
    expect((await renderViewer({ mode: 'merge-base', baseRef: RELEASE })).gone).toEqual([])
    // The default base has no choice that somebody can drop.
    git.mockRejectedValue(new ChannelError('rpc', 'no default base', { code: 5 }))
    expect((await renderViewer({ mode: 'merge-base' })).gone).toEqual([])
  })

  it('compares a committed file with the merge base, and one that the branch leaves alone with HEAD', async () => {
    const committed = await renderViewer({ mode: 'unified-diff', fake: fakeFileReview() })
    expect(refsRead()).toEqual([GitFileRef.MERGE_BASE])
    expect(committed.text()).toContain('base')
    expect(committed.text()).toContain('two')
    committed.unmount()
    git.mockClear()
    await renderViewer({ mode: 'unified-diff', fake: fakeFileReview({ change: null }) })
    expect(refsRead()).toEqual([GitFileRef.HEAD])
    expect(screen.queryByTestId('review-comments-bar')).toBeNull()
    expect(screen.queryByTestId('review-mark-viewed')).toBeNull()
  })

  it('compares with HEAD until the Git status is known, and with the merge base only for a committed file', async () => {
    const [status, setStatus] = createSignal<GitFileStatusEntry | null>()
    const viewer = await renderViewer({ mode: 'unified-diff', fake: fakeFileReview(), status })
    expect(refsRead()).toEqual([GitFileRef.HEAD])
    setStatus(create(GitFileStatusEntrySchema, { path: 'notes.txt', unstagedStatus: GitFileStatusCode.MODIFIED }))
    await shown()
    expect(refsRead()).toEqual([GitFileRef.HEAD])
    expect(viewer.text()).toContain('head')

    // Somebody commits the change.
    setStatus(null)
    await shown()
    expect(refsRead()).toEqual([GitFileRef.HEAD, GitFileRef.MERGE_BASE])
    expect(viewer.text()).toContain('base')
  })

  it('checks both committed versions with one request for a stated base, and one by one for the default base', async () => {
    const viewer = await renderViewer({ mode: 'unified-diff', diffBase: 'merge-base-vs-head', baseRef: RELEASE, fake: fakeFileReview() })
    expect(refsRead()).toEqual([GitFileRef.MERGE_BASE, GitFileRef.HEAD])
    const stamp = (ref: GitFileRef) => ({ exists: true, blobOid: String(ref).repeat(40), totalSize: BigInt(worker.versions[ref]!.length) })
    metadata.mockResolvedValue(create(GetGitFileMetadataResponseSchema, { mergeBase: stamp(GitFileRef.MERGE_BASE), head: stamp(GitFileRef.HEAD) }))
    await shown(2000)
    expect(metadata).toHaveBeenCalledExactlyOnceWith('one', { path: '/repo/notes.txt', baseRef: RELEASE }, expect.anything())
    expect(git).toHaveBeenCalledTimes(2)

    // The Worker answers no merge base without a stated one.
    viewer.setBaseRef('')
    await shown()
    await shown(2000)
    expect(metadata).toHaveBeenCalledOnce()
    expect(git).toHaveBeenCalledTimes(6)
  })

  it.each([
    [GitFileStatusCode.ADDED, 'Binary file data.zip was added in the working copy.'],
    [GitFileStatusCode.DELETED, 'Binary file data.zip was deleted in the working copy.'],
    [GitFileStatusCode.MODIFIED, 'Binary file data.zip differs in the working copy.'],
  ])('describes the change %s of a binary file', async (status, message) => {
    await renderViewer({ mode: 'unified-diff', filePath: '/repo/data.zip', fake: fakeFileReview({ change: { status } }) })
    expect(screen.getByTestId('binary-diff-indicator')).toHaveTextContent(message)
  })

  it.each<[string, Parameters<typeof fakeFileReview>[0], FileDiffBase, string]>([
    ['a file that the branch leaves alone', { change: null }, 'merge-base-vs-working', 'The changes of this branch are unavailable for this file.'],
    ['two versions that Git holds', {}, 'merge-base-vs-head', 'Binary file data.zip has no text to compare.'],
  ])('describes the binary diff of %s', async (_label, init, diffBase, message) => {
    await renderViewer({ mode: 'unified-diff', filePath: '/repo/data.zip', diffBase, fake: fakeFileReview(init) })
    expect(screen.getByTestId('binary-diff-indicator')).toHaveTextContent(message)
  })
})

describe('Mark Viewed', () => {
  it('marks the file and removes the mark', async () => {
    const fake = fakeFileReview({ state: 'changed' })
    await renderViewer({ fake })
    expect(screen.getByTestId('review-changed')).toHaveTextContent('Changed since last review')
    const checkbox = screen.getByRole('checkbox', { name: 'Mark Viewed' })
    expect(checkbox).not.toBeChecked()
    fireEvent.click(checkbox)
    await tick()
    expect(fake.review.setViewed).toHaveBeenLastCalledWith(true)
    expect(checkbox).toBeChecked()
    expect(screen.queryByTestId('review-changed')).toBeNull()
    fireEvent.click(checkbox)
    await tick()
    expect(fake.review.setViewed).toHaveBeenLastCalledWith(false)
    expect(checkbox).not.toBeChecked()
  })

  it('shows the real state again after the Worker refused the mark', async () => {
    const fake = fakeFileReview()
    fake.review.setViewed.mockRejectedValueOnce(new Error('the file changed'))
    await renderViewer({ fake })
    fireEvent.click(screen.getByTestId('review-mark-viewed'))
    await tick()
    expect(screen.getByTestId('review-mark-viewed')).not.toBeChecked()
    expect(screen.getByTestId('review-mark-viewed')).toBeEnabled()
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('Cannot mark the file as viewed', expect.any(Error))
  })

  // The list of the branch follows the events of the Worker, so its blob can be newer than the view.
  it.each([
    ['the file', 'working'],
    ['a diff', 'unified-diff'],
  ] as const)('refuses content that the user did not see yet, in %s', async (_label, mode) => {
    const fake = fakeFileReview()
    await renderViewer({ fake, mode })
    worker.working = 'other\n'
    worker.modTime = '2026-01-02T00:00:00Z'
    fireEvent.click(screen.getByTestId('review-mark-viewed'))
    await tick()
    expect(fake.review.setViewed).not.toHaveBeenCalled()
    expect(screen.getByTestId('review-mark-viewed')).not.toBeChecked()
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith(
      'Cannot mark the file as viewed',
      expect.objectContaining({ message: 'The file changed. Look at it again, and then mark it.' }),
    )

    // The view shows the new content now.
    await shown(2000)
    fireEvent.click(screen.getByTestId('review-mark-viewed'))
    await tick()
    expect(fake.review.setViewed).toHaveBeenCalledExactlyOnceWith(true)
  })

  it('marks a deleted file', async () => {
    worker.working = null
    const fake = fakeFileReview({ change: { status: GitFileStatusCode.DELETED, blobOid: '' } })
    await renderViewer({ fake, mode: 'unified-diff' })
    fireEvent.click(screen.getByTestId('review-mark-viewed'))
    await tick()
    expect(fake.review.setViewed).toHaveBeenCalledExactlyOnceWith(true)
  })

  it('is off on a detached HEAD, and its tooltip says why', async () => {
    await renderViewer({ fake: fakeFileReview({ disabledReason: 'Check out a branch to review it.' }) })
    const checkbox = screen.getByTestId('review-mark-viewed')
    expect(checkbox).toBeDisabled()
    expect(hoverForTooltip(checkbox.closest('label')!)).toHaveTextContent('Check out a branch to review it.')
    // Draft commenting stays available on detached HEAD (only archived workspaces disable commenting).
    expect(selection()?.disabledReason()).toBeUndefined()
  })

  it('reads the branch again when the shown file changes on disk, and not before', async () => {
    const fake = fakeFileReview()
    await renderViewer({ fake })
    await shown(4000)
    expect(fake.review.refresh).not.toHaveBeenCalled()
    worker.working = 'other\n'
    worker.modTime = '2026-01-02T00:00:00Z'
    await shown(2000)
    expect(fake.review.refresh).toHaveBeenCalledOnce()
  })
})

describe('Since Last Review', () => {
  it.each<[string, Parameters<typeof fakeFileReview>[0], string]>([
    ['that changed', { viewedBlob: REVIEWED }, 'Binary file data.zip differs in the working copy.'],
    ['that the user saw as deleted', { viewedBlob: '' }, 'Binary file data.zip was added in the working copy.'],
    ['that is gone now', { viewedBlob: REVIEWED, change: { status: GitFileStatusCode.DELETED } }, 'Binary file data.zip was deleted in the working copy.'],
  ])('describes the change of a binary file %s', async (_label, init, message) => {
    await renderViewer({ mode: 'unified-diff', filePath: '/repo/data.zip', fake: fakeFileReview({ state: 'changed', ...init }) })
    fireEvent.click(button('Since Last Review'))
    await shown()
    expect(screen.getByTestId('binary-diff-indicator')).toHaveTextContent(message)
  })

  it('compares the reviewed version with the working file, and goes back', async () => {
    const viewer = await renderViewer({ fake: fakeFileReview({ state: 'changed', viewedBlob: REVIEWED }) })
    fireEvent.click(button('Since Last Review'))
    await shown()
    expect(refsRead()).toEqual([GitFileRef.REVIEWED])
    expect(viewer.text()).toContain('reviewed')
    expect(viewer.text()).toContain('two')
    // The tab keeps its mode, and the diff starts in the preferred layout.
    expect(viewer.mode()).toBe('working')
    expect(screen.getByTestId('diff')).toHaveAttribute('data-view', 'split')
    fireEvent.click(button('Unified'))
    await shown()
    expect(screen.getByTestId('diff')).toHaveAttribute('data-view', 'unified')
    expect(viewer.text()).toContain('reviewed')

    fireEvent.click(button('Working'))
    await shown()
    expect(screen.queryByTestId('diff')).toBeNull()
    expect(screen.getByTestId('review-since-last')).toHaveAttribute('aria-pressed', 'false')
  })

  it('says that the reviewed version is gone', async () => {
    delete worker.versions[GitFileRef.REVIEWED]
    const viewer = await renderViewer({ fake: fakeFileReview({ state: 'changed', viewedBlob: REVIEWED }) })
    fireEvent.click(button('Since Last Review'))
    await shown()
    expect(viewer.text()).toContain('The version that you reviewed is no longer available.')
    await shown(2000)
    expect(viewer.text()).toContain('The version that you reviewed is no longer available.')
    fireEvent.click(button('Since Last Review'))
    await shown()
    expect(viewer.text()).toContain('two')
  })

  it('shows a file that came back after a reviewed deletion as added lines', async () => {
    const viewer = await renderViewer({ fake: fakeFileReview({ state: 'changed', viewedBlob: '' }) })
    fireEvent.click(button('Since Last Review'))
    await shown()
    expect(git).not.toHaveBeenCalled()
    expect(screen.getByTestId('diff')).toBeInTheDocument()
    expect(viewer.text()).toContain('two')
    expect(viewer.text()).not.toContain('no longer available')
  })

  it('shows a file that somebody deleted after the review as removed lines', async () => {
    worker.working = null
    const viewer = await renderViewer({ mode: 'unified-diff', fake: fakeFileReview({ state: 'changed', viewedBlob: REVIEWED, change: { status: GitFileStatusCode.DELETED, blobOid: '' } }) })
    fireEvent.click(button('Since Last Review'))
    await shown()
    expect(viewer.text()).toContain('reviewed')
  })

  it('ends when the user views the file, and does not start again by itself', async () => {
    const fake = fakeFileReview({ state: 'changed', viewedBlob: REVIEWED })
    await renderViewer({ fake })
    fireEvent.click(button('Since Last Review'))
    await shown()
    fireEvent.click(screen.getByTestId('review-mark-viewed'))
    await shown()
    expect(screen.queryByTestId('diff')).toBeNull()
    expect(screen.queryByTestId('review-since-last')).toBeNull()
    fake.setState('changed')
    await shown()
    expect(screen.queryByTestId('diff')).toBeNull()
  })
})

describe('a comment on selected lines', () => {
  const LINES = { startLine: 2, endLine: 3 }
  const makeLinesTarget = (
    lines: { startLine: number, endLine: number },
    quotedHunk: string,
    opts: { filePath?: string, workingDir?: string, diffBase?: string } = {},
  ) => ({
    anchor: create(ReviewCommentAnchorSchema, {
      target: {
        case: 'fileLines',
        value: {
          filePath: opts.filePath ?? 'notes.txt',
          workingDir: opts.workingDir ?? '/repo',
          diffBase: opts.diffBase ?? 'working',
          startLine: lines.startLine,
          endLine: lines.endLine,
        },
      },
    }),
    quotedHunk,
  })
  const makeDiffTarget = (
    side: ReviewCommentSide,
    opts: {
      filePath?: string
      workingDir?: string
      diffBase?: string
      oldLines?: { startLine: number, endLine: number } | undefined
      newLines?: { startLine: number, endLine: number } | undefined
      quotedHunk: string
    },
  ) => ({
    anchor: create(ReviewCommentAnchorSchema, {
      target: {
        case: 'fileDiff',
        value: {
          filePath: opts.filePath ?? 'notes.txt',
          workingDir: opts.workingDir ?? '/repo',
          diffBase: opts.diffBase ?? 'merge-base-vs-working',
          side,
          oldStartLine: opts.oldLines?.startLine ?? 0,
          oldEndLine: opts.oldLines?.endLine ?? 0,
          newStartLine: opts.newLines?.startLine ?? 0,
          newEndLine: opts.newLines?.endLine ?? 0,
        },
      },
    }),
    quotedHunk: opts.quotedHunk,
  })

  it('starts an inline file_lines comment in Working mode and works without a Git review', async () => {
    const draftsStore = makeDraftCommentsStore()
    await renderViewer({ draftsStore })
    const target = makeLinesTarget(LINES, 'two\nthree')
    expect(selection()?.start(target)).toBe(true)
    expect(screen.getByTestId('inline-comment-composer')).toHaveTextContent('Lines 2–3')
    expect(fileComments!.newComment!().target()).toBe(target)
  })

  it.each([
    ['merge-base-vs-working', ReviewCommentSide.BOTH],
    ['merge-base-vs-working', ReviewCommentSide.OLD],
    ['head-vs-working', ReviewCommentSide.OLD],
    ['head-vs-staged', ReviewCommentSide.NEW],
    ['head-vs-staged', ReviewCommentSide.BOTH],
  ] as const)('accepts %s diff comments on side %s (including mixed BOTH hunks)', async (diffBase, side) => {
    worker.versions[GitFileRef.STAGED] = 'staged\n'
    const draftsStore = makeDraftCommentsStore()
    await renderViewer({ mode: 'unified-diff', diffBase, fake: fakeFileReview(), draftsStore })
    const accepted = selection()?.start(makeDiffTarget(side, {
      diffBase,
      oldLines: side === ReviewCommentSide.NEW ? undefined : { startLine: 1, endLine: 2 },
      newLines: side === ReviewCommentSide.OLD ? undefined : { startLine: 1, endLine: 2 },
      quotedHunk: '-old\n+new',
    }))
    expect(accepted).toBe(true)
    expect(fileComments!.newComment!().target()).toMatchObject({
      anchor: { target: { case: 'fileDiff', value: { side } } },
    })
  })

  it.each([
    ReviewCommentSide.OLD,
    ReviewCommentSide.BOTH,
  ] as const)('accepts reviewed-vs-working diff comments on side %s and saves diffBase reviewed-vs-working', async (side) => {
    const draftsStore = makeDraftCommentsStore()
    await renderViewer({
      fake: fakeFileReview({ state: 'changed', viewedBlob: REVIEWED }),
      draftsStore,
    })
    fireEvent.click(button('Since Last Review'))
    await shown()

    const accepted = selection()?.start(makeDiffTarget(side, {
      diffBase: 'reviewed-vs-working',
      oldLines: { startLine: 1, endLine: 2 },
      newLines: side === ReviewCommentSide.OLD ? undefined : { startLine: 1, endLine: 2 },
      quotedHunk: '-reviewed\n+two',
    }))
    expect(accepted).toBe(true)
    expect(fileComments!.newComment!().target()).toMatchObject({
      anchor: { target: { case: 'fileDiff', value: { side } } },
    })

    await fileComments!.onSaveNewComment!('Check since last review.', [])

    expect(draftsStore.addComment).toHaveBeenCalledExactlyOnceWith('one', expect.objectContaining({
      path: '/repo',
      comment: expect.objectContaining({
        anchor: expect.objectContaining({
          target: {
            case: 'fileDiff',
            value: expect.objectContaining({
              filePath: 'notes.txt',
              workingDir: '/repo',
              diffBase: 'reviewed-vs-working',
              side,
              oldStartLine: 1,
              oldEndLine: 2,
              newStartLine: side === ReviewCommentSide.OLD ? 0 : 1,
              newEndLine: side === ReviewCommentSide.OLD ? 0 : 2,
            }),
          },
        }),
        quotedHunk: '-reviewed\n+two',
        body: 'Check since last review.',
      }),
    }))
  })

  it('rejects comments when the workspace is archived', async () => {
    const draftsStore = makeDraftCommentsStore()
    await renderViewer({ draftsStore, workspaceArchived: true })
    expect(selection()?.disabledReason()).toBe('Unarchive this workspace to add comments.')
    expect(selection()?.start(makeLinesTarget(LINES, 'two\nthree'))).toBe(false)
    expect(toast.showWarnToast).toHaveBeenCalledWith('Unarchive this workspace to add comments.')
  })

  it('waits for marksSettled() before applying a reviewed-vs-working jump and falls back to merge-base-vs-working when not changed', async () => {
    const fake = fakeFileReview({ state: 'unviewed', marksSettled: false })
    const consumed = vi.fn()
    const jumpComment = reviewDraft({
      id: 'jump-rev',
      anchor: {
        target: {
          case: 'fileDiff',
          value: {
            filePath: 'notes.txt',
            diffBase: 'reviewed-vs-working',
            side: ReviewCommentSide.OLD,
            oldStartLine: 1,
            oldEndLine: 1,
          },
        },
      },
    })
    const [jump] = createSignal(commentJump(jumpComment, 1))
    const viewer = await renderViewer({
      mode: 'unified-diff',
      diffBase: 'head-vs-working',
      fake,
      draftsStore: makeDraftCommentsStore([{ workerId: 'one', comment: jumpComment }]),
      reviewJump: jump,
      onReviewJumpConsumed: consumed,
    })

    // While marksSettled() is false, jump waits without falling back or consuming.
    expect(consumed).not.toHaveBeenCalled()
    expect(viewer.diffBase()).toBe('head-vs-working')

    // Once marks settle with state !== 'changed', falls back to merge-base-vs-working and informs the user once.
    fake.setMarksSettled(true)
    await shown()
    expect(viewer.diffBase()).toBe('merge-base-vs-working')
    expect(toast.showInfoToast).toHaveBeenCalledExactlyOnceWith(
      'This file has not changed since you last marked it viewed; showing branch diff instead.',
    )
    expect(consumed).toHaveBeenCalledWith(1)
  })

  it('emits the reviewed-vs-working fallback toast at most once per jump nonce while the fallback diff is still loading', async () => {
    const fake = fakeFileReview({ state: 'unviewed', marksSettled: true })
    const consumed = vi.fn()
    const mergeBaseReply = deferred<ReturnType<typeof create<typeof ReadGitFileResponseSchema>>>()
    const defaultGit = git.getMockImplementation()!
    git.mockImplementation((workerId, request, options) => {
      if (request.ref === GitFileRef.MERGE_BASE)
        return mergeBaseReply.promise
      return defaultGit(workerId, request, options)
    })
    const jumpComment = reviewDraft({
      id: 'jump-rev-slow',
      anchor: {
        target: {
          case: 'fileDiff',
          value: {
            filePath: 'notes.txt',
            diffBase: 'reviewed-vs-working',
            side: ReviewCommentSide.OLD,
            oldStartLine: 1,
            oldEndLine: 1,
          },
        },
      },
    })
    const [jump, setJump] = createSignal(commentJump(jumpComment, 1))
    await renderViewer({
      mode: 'unified-diff',
      diffBase: 'head-vs-working',
      fake,
      draftsStore: makeDraftCommentsStore([{ workerId: 'one', comment: jumpComment }]),
      reviewJump: jump,
      onReviewJumpConsumed: consumed,
    })

    // While MERGE_BASE is still in flight, the jump waits and emits the fallback toast once.
    expect(consumed).not.toHaveBeenCalled()
    expect(toast.showInfoToast).toHaveBeenCalledTimes(1)

    // Resolving the fallback diff re-runs the jump effect and completes without a duplicate toast.
    mergeBaseReply.resolve(create(ReadGitFileResponseSchema, {
      exists: true,
      blobOid: String(GitFileRef.MERGE_BASE).repeat(40),
      totalSize: BigInt('one\nbase\nthree\n'.length),
      content: encode('one\nbase\nthree\n'),
    }))
    await shown()
    expect(consumed).toHaveBeenCalledExactlyOnceWith(1)
    expect(toast.showInfoToast).toHaveBeenCalledExactlyOnceWith(
      'This file has not changed since you last marked it viewed; showing branch diff instead.',
    )

    // The diff of the branch shows already, so a later jump changes nothing and explains nothing.
    setJump(commentJump(jumpComment, 2))
    await shown()
    expect(consumed).toHaveBeenCalledTimes(2)
    expect(consumed).toHaveBeenLastCalledWith(2)
    expect(toast.showInfoToast).toHaveBeenCalledTimes(1)
  })

  it('waits for the fallback merge-base-vs-working diff before consuming a reviewed-vs-working jump from head-vs-working', async () => {
    const fake = fakeFileReview({ state: 'unviewed', marksSettled: false })
    const consumed = vi.fn()
    const mergeBaseReply = deferred<ReturnType<typeof create<typeof ReadGitFileResponseSchema>>>()
    const defaultGit = git.getMockImplementation()!
    git.mockImplementation((workerId, request, options) => {
      if (request.ref === GitFileRef.MERGE_BASE)
        return mergeBaseReply.promise
      return defaultGit(workerId, request, options)
    })
    const jumpComment = reviewDraft({
      id: 'jump-rev-switch',
      anchor: {
        target: {
          case: 'fileDiff',
          value: {
            filePath: 'notes.txt',
            diffBase: 'reviewed-vs-working',
            side: ReviewCommentSide.OLD,
            oldStartLine: 1,
            oldEndLine: 1,
          },
        },
      },
    })
    const [jump] = createSignal(commentJump(jumpComment, 1))
    const viewer = await renderViewer({
      mode: 'unified-diff',
      diffBase: 'head-vs-working',
      fake,
      draftsStore: makeDraftCommentsStore([{ workerId: 'one', comment: jumpComment }]),
      reviewJump: jump,
      onReviewJumpConsumed: consumed,
    })

    fake.setMarksSettled(true)
    await tick()
    expect(viewer.diffBase()).toBe('merge-base-vs-working')
    expect(consumed).not.toHaveBeenCalled()
    expect(toast.showInfoToast).toHaveBeenCalledTimes(1)

    mergeBaseReply.resolve(create(ReadGitFileResponseSchema, {
      exists: true,
      blobOid: String(GitFileRef.MERGE_BASE).repeat(40),
      totalSize: BigInt('one\nbase\nthree\n'.length),
      content: encode('one\nbase\nthree\n'),
    }))
    await shown()
    expect(consumed).toHaveBeenCalledExactlyOnceWith(1)
    expect(toast.showInfoToast).toHaveBeenCalledExactlyOnceWith(
      'This file has not changed since you last marked it viewed; showing branch diff instead.',
    )
  })

  it.each([
    {
      label: 'parent workspace rootPath',
      rootPath: '/workspace',
      selectionCheckout: '/workspace/repo',
      filePath: '/workspace/repo/src/notes.txt',
      expectedRepoPath: '/workspace/repo',
      expectedFilePath: 'src/notes.txt',
    },
    {
      label: 'subdirectory rootPath',
      rootPath: '/repo/sub',
      selectionCheckout: '/repo',
      filePath: '/repo/notes.txt',
      expectedRepoPath: '/repo',
      expectedFilePath: 'notes.txt',
    },
  ])('prefers selectionCheckout over $label for anchor paths and ReviewCommentsBar workingDir', async ({
    rootPath,
    selectionCheckout,
    filePath,
    expectedRepoPath,
    expectedFilePath,
  }) => {
    const draftsStore = makeDraftCommentsStore()
    await renderViewer({
      mode: 'unified-diff',
      diffBase: 'merge-base-vs-working',
      rootPath,
      selectionCheckout,
      filePath,
      fake: fakeFileReview(),
      draftsStore,
    })

    expect(draftsStore.resolvedTargetAgent).toHaveBeenCalledWith({
      workerId: 'one',
      workingDir: expectedRepoPath,
    })

    const accepted = selection()?.start(makeDiffTarget(ReviewCommentSide.NEW, {
      filePath: expectedFilePath,
      workingDir: expectedRepoPath,
      newLines: { startLine: 2, endLine: 2 },
      quotedHunk: '+two',
    }))
    expect(accepted).toBe(true)
    await fileComments!.onSaveNewComment!('Verify repo-root-relative path.', [])

    expect(draftsStore.addComment).toHaveBeenCalledExactlyOnceWith('one', expect.objectContaining({
      path: expectedRepoPath,
      comment: expect.objectContaining({
        anchor: expect.objectContaining({
          target: {
            case: 'fileDiff',
            value: expect.objectContaining({
              filePath: expectedFilePath,
              workingDir: expectedRepoPath,
            }),
          },
        }),
        body: 'Verify repo-root-relative path.',
      }),
    }))
  })

  it('waits for marksSettled() and activates Since Last Review when file is changed', async () => {
    const fake = fakeFileReview({ state: 'unviewed', viewedBlob: REVIEWED, marksSettled: false })
    const consumed = vi.fn()
    const jumpComment = reviewDraft({
      id: 'jump-changed',
      anchor: {
        target: {
          case: 'fileDiff',
          value: {
            filePath: 'notes.txt',
            diffBase: 'reviewed-vs-working',
            side: ReviewCommentSide.OLD,
            oldStartLine: 1,
            oldEndLine: 1,
          },
        },
      },
    })
    const [jump] = createSignal(commentJump(jumpComment, 2))
    const viewer = await renderViewer({
      mode: 'unified-diff',
      diffBase: 'merge-base-vs-working',
      fake,
      draftsStore: makeDraftCommentsStore([{ workerId: 'one', comment: jumpComment }]),
      reviewJump: jump,
      onReviewJumpConsumed: consumed,
    })

    expect(consumed).not.toHaveBeenCalled()
    // Marks arrive with 'changed' and settled=true -> switches to Since Last Review without resetting sinceReviewChosen.
    fake.setState('changed')
    fake.setMarksSettled(true)
    await shown()
    expect(refsRead()).toContain(GitFileRef.REVIEWED)
    expect(viewer.text()).toContain('reviewed')
    expect(consumed).toHaveBeenCalledWith(2)
  })

  it('clears Since Last Review when jumping to a merge-base-vs-working or fileLines comment on the same file', async () => {
    const fake = fakeFileReview({ state: 'changed', marksSettled: true })
    const consumed = vi.fn()
    const mergeBaseComment = reviewDraft({
      id: 'jump-merge-base',
      anchor: {
        target: {
          case: 'fileDiff',
          value: {
            filePath: 'notes.txt',
            diffBase: 'merge-base-vs-working',
            side: ReviewCommentSide.OLD,
            oldStartLine: 1,
            oldEndLine: 1,
          },
        },
      },
    })
    const fileLinesComment = reviewDraft({
      id: 'jump-file-lines',
      anchor: {
        target: {
          case: 'fileLines',
          value: {
            filePath: 'notes.txt',
            diffBase: 'head',
            startLine: 1,
            endLine: 2,
          },
        },
      },
    })
    const [jump, setJump] = createSignal<FileReviewJump | undefined>(undefined)
    const viewer = await renderViewer({
      mode: 'unified-diff',
      diffBase: 'merge-base-vs-working',
      fake,
      draftsStore: makeDraftCommentsStore([
        { workerId: 'one', comment: mergeBaseComment },
        { workerId: 'one', comment: fileLinesComment },
      ]),
      reviewJump: jump,
      onReviewJumpConsumed: consumed,
    })

    // Enter Since Last Review mode first.
    fireEvent.click(screen.getByTestId('review-since-last'))
    await shown()
    expect(viewer.text()).toContain('reviewed')

    // Jump to a merge-base-vs-working comment on the same file -> must leave Since Last Review and show merge-base diff.
    setJump(commentJump(mergeBaseComment, 10))
    await shown()
    expect(viewer.text()).toContain('base')
    expect(viewer.text()).not.toMatch(/\breviewed\b/)
    expect(consumed).toHaveBeenCalledWith(10)

    // Re-enter Since Last Review, then jump to a fileLines comment -> must clear Since Last Review too.
    fireEvent.click(screen.getByTestId('review-since-last'))
    await shown()
    expect(viewer.text()).toContain('reviewed')
    setJump(commentJump(fileLinesComment, 11))
    await shown()
    expect(viewer.mode()).toBe('head')
    expect(consumed).toHaveBeenCalledWith(11)
    // Switching back to diff mode confirms Since Last Review was cleared instead of staying active.
    viewer.setMode('unified-diff')
    await shown()
    expect(viewer.text()).toContain('base')
    expect(viewer.text()).not.toMatch(/\breviewed\b/)
  })

  it('is absent without a review or DraftCommentsContext', async () => {
    await renderViewer({})
    expect(selection()).toBeUndefined()
    expect(screen.queryByTestId('review-comments-bar')).toBeNull()
  })

  it('shows the slim review footer when workspace drafts exist even without a branch change', async () => {
    const draftsStore = makeDraftCommentsStore([
      { workerId: 'one', comment: reviewDraft({ body: 'Keep this.' }) },
    ])
    await renderViewer({ fake: fakeFileReview({ change: null }), draftsStore })
    expect(screen.getByTestId('review-comments-bar')).toBeInTheDocument()
    expect(screen.getByTestId('review-send')).toHaveTextContent('Send 1 Comment')
  })

  it.each(['head', 'merge-base'] as const)('refuses Mark Viewed in %s mode where the working copy is not shown', async (mode) => {
    const fake = fakeFileReview()
    await renderViewer({ fake, mode })
    fireEvent.click(screen.getByTestId('review-mark-viewed'))
    await tick()
    expect(fake.review.setViewed).not.toHaveBeenCalled()
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith(
      'Cannot mark the file as viewed',
      expect.objectContaining({ message: 'Switch to Working or a diff against the working file to mark it as viewed.' }),
    )
  })

  it('distinguishes known-clean null gitFileStatus from unavailable undefined for binary diffs against HEAD', async () => {
    await renderViewer({ mode: 'unified-diff', diffBase: 'head-vs-working', filePath: '/repo/data.zip', status: () => null })
    expect(screen.getByTestId('binary-diff-indicator')).toHaveTextContent('Binary file data.zip matches HEAD.')
  })

  it('refuses file_quote in diff and working text views where FloatingCommentOverlay is not mounted', async () => {
    const draftsStore = makeDraftCommentsStore()
    await renderViewer({ mode: 'working', draftsStore })
    const started = selection()?.start({
      anchor: create(ReviewCommentAnchorSchema, {
        target: {
          case: 'fileQuote',
          value: {
            filePath: 'notes.txt',
            workingDir: '/repo',
            quoteExact: 'line 1',
            quotePrefix: '',
            quoteSuffix: '',
          },
        },
      }),
      quotedHunk: 'line 1',
    })
    expect(started).toBe(false)
    expect(toast.showWarnToast).toHaveBeenCalledWith('Select lines to comment on this view.')
  })

  it('preserves unsaved composer text when selecting a new line range', async () => {
    const draftsStore = makeDraftCommentsStore()
    await renderViewer({ mode: 'working', draftsStore })
    expect(selection()?.start(makeLinesTarget({ startLine: 1, endLine: 1 }, 'first'))).toBe(true)
    await shown()

    expect(screen.getByTestId('inline-comment-composer')).toHaveTextContent('Line 1')
    fileComments!.newComment!().setBody('Unsaved review note')

    // Retargeting to line 2 keeps unsaved text intact instead of clearing composerBody.
    expect(selection()?.start(makeLinesTarget({ startLine: 2, endLine: 2 }, 'second'))).toBe(true)
    await shown()
    expect(screen.getByTestId('inline-comment-composer')).toHaveTextContent('Line 2')
    expect(fileComments!.newComment!().body()).toBe('Unsaved review note')
  })

  it('shows a comment in each view of its version, and counts the others in the footer', async () => {
    const comment = (id: string, target: NonNullable<MessageInitShape<typeof ReviewCommentAnchorSchema>['target']>) =>
      ({ workerId: 'one', comment: reviewDraft({ id, body: `Comment ${id}`, anchor: create(ReviewCommentAnchorSchema, { target }) }) })
    const file = { filePath: 'notes.txt', workingDir: '/repo' }
    const draftsStore = makeDraftCommentsStore([
      comment('c-diff', { case: 'fileDiff', value: { ...file, diffBase: 'head-vs-working', side: ReviewCommentSide.NEW, newStartLine: 1, newEndLine: 1 } }),
      comment('c-lines', { case: 'fileLines', value: { ...file, startLine: 2, endLine: 2 } }),
      comment('c-head', { case: 'fileLines', value: { ...file, diffBase: 'head', startLine: 2, endLine: 2 } }),
      // A quote shows in a view that renders the file. No other version has it.
      comment('c-quote', { case: 'fileQuote', value: { ...file, quoteExact: 'two' } }),
    ])
    const onShowDraftComment = vi.fn()
    const viewer = await renderViewer({ mode: 'working', diffBase: 'merge-base-vs-working', draftsStore, onShowDraftComment })
    const hidden = () => screen.queryByTestId('review-hidden-comments')
    expect(hidden()).toHaveTextContent('1 comment in another version')
    fireEvent.click(screen.getByRole('button', { name: 'Show Comment' }))
    expect(onShowDraftComment).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'c-head' }))

    viewer.setMode('unified-diff')
    await shown()
    expect(screen.getByText('Comment c-diff')).toBeInTheDocument()
    expect(screen.getByText('Comment c-lines')).toBeInTheDocument()
    expect(screen.queryByText('Comment c-head')).not.toBeInTheDocument()
    expect(hidden()).toHaveTextContent('1 comment in another version')

    viewer.setMode('head')
    await shown()
    expect(hidden()).toHaveTextContent('2 comments in another version')
  })
})

describe('the cards between the lines', () => {
  const FILE = { filePath: 'notes.txt', workingDir: '/repo' }
  const onLines = (line: number, init: { diffBase?: string, filePath?: string } = {}) => create(ReviewCommentAnchorSchema, {
    target: { case: 'fileLines', value: { ...FILE, diffBase: 'working', ...init, startLine: line, endLine: line } },
  })
  const onDiff = (line: number, diffBase = 'head-vs-working') => create(ReviewCommentAnchorSchema, {
    target: { case: 'fileDiff', value: { ...FILE, diffBase, side: ReviewCommentSide.NEW, newStartLine: line, newEndLine: line } },
  })
  const onQuote = () => create(ReviewCommentAnchorSchema, { target: { case: 'fileQuote', value: { ...FILE, filePath: 'notes.md', quoteExact: 'two' } } })
  const makeComment = (anchor: ReviewCommentAnchor, id = 'c-1') => reviewDraft({ id, body: `Comment ${id}`, anchor })
  const storeOf = (...comments: ReviewDraftComment[]) => makeDraftCommentsStore(comments.map(comment => ({ workerId: 'one', comment })))
  const targetOf = (anchor: ReviewCommentAnchor) => ({ anchor, quotedHunk: 'two' }) as SelectionCommentTarget
  const hidden = (kind: 'comment' | 'unsaved-comment') => screen.queryByTestId(`review-hidden-${kind}s`)
  const editor = () => screen.queryByTestId('inline-comment-composer')
  let scrolledTo: (string | null)[]
  beforeEach(() => {
    scrolledTo = []
    vi.spyOn(Element.prototype, 'scrollIntoView').mockImplementation(function (this: Element) {
      scrolledTo.push(this.getAttribute('data-comment-id') ?? this.getAttribute('data-testid'))
    })
  })
  afterEach(() => void vi.restoreAllMocks())

  it.each([
    ['a diff without a change', onLines(2), () => {
      worker.versions[GitFileRef.HEAD] = worker.working!
      return { mode: 'unified-diff', diffBase: 'head-vs-working' } as const
    }],
    ['the rendered file', onLines(2, { filePath: 'notes.md' }), () => ({ filePath: '/repo/notes.md', displayMode: 'render' })],
    ['a file that lost the line', onLines(40), () => ({})],
  ])('counts a comment in the footer that %s does not show', async (_name, anchor, prepare) => {
    await renderViewer({ ...prepare(), draftsStore: storeOf(makeComment(anchor)) })
    expect(document.querySelector('[data-comment-id="c-1"]')).toBeNull()
    expect(hidden('comment')).toHaveTextContent('1 comment on a line not shown here')
  })

  it('tells a lost line from the part that the viewer does not read', async () => {
    worker.working = 'x\n'.repeat(700_000)
    await renderViewer({ draftsStore: storeOf(makeComment(onLines(650_000)), makeComment(onLines(900_000), 'c-2')) })
    expect(hidden('comment')).toHaveTextContent('2 comments past the shown part')
  })

  it('tells the part that the viewer does not read also in a git version', async () => {
    worker.versions[GitFileRef.HEAD] = Array.from({ length: 300 }, () => 'x'.repeat(4000)).join('\n')
    await renderViewer({ mode: 'head', draftsStore: storeOf(makeComment(onLines(290, { diffBase: 'head' })), makeComment(onLines(400, { diffBase: 'head' }), 'c-2')) })
    expect(hidden('comment')).toHaveTextContent('2 comments past the shown part')
  })

  describe('when the file changes below a card', () => {
    const badgeOf = (id: string) => document.querySelector(`[data-comment-id="${id}"] [data-testid="anchor-moved"]`)
    const quoting = (quotedHunk: string, anchor: ReviewCommentAnchor) => reviewDraft({ id: 'c-1', body: 'Comment c-1', anchor, quotedHunk })
    let changes = 0
    const write = async (text: string) => {
      worker.working = text
      worker.modTime = `2026-01-02T00:00:0${++changes}Z`
      await shown(2000)
    }

    it.each([
      ['the working file', 'working', onLines(2)],
      ['a unified diff', 'unified-diff', onDiff(2)],
      ['a split diff', 'split-diff', onDiff(2)],
    ] as const)('marks the card in %s, and takes the mark away when the text comes back', async (_name, mode, anchor) => {
      const draftsStore = storeOf(quoting('two', anchor))
      const moved = () => vi.mocked(draftsStore.store.reportOverlayAnchors).mock.lastCall![1].get('c-1')
      await renderViewer({ mode, diffBase: 'head-vs-working', draftsStore })
      expect(document.querySelector('[data-comment-id="c-1"]')).toBeInTheDocument()
      expect(badgeOf('c-1')).toBeNull()
      expect(moved()).toBe(false)

      await write('zero\none\ntwo\nthree\n')
      expect(badgeOf('c-1')).toBeInTheDocument()
      expect(moved()).toBe(true)
      expect(hidden('comment')).toBeNull()

      await write('one\ntwo\nthree\n')
      expect(badgeOf('c-1')).toBeNull()
      expect(moved()).toBe(false)
    })

    describe('in two tabs with the same file', () => {
      /** Mounts both tabs over one store that decides as the one of the app. Each tab reads the file before it hides. */
      async function mountTabs(init: { filePath?: string, displayMode?: string }, comment: ReviewDraftComment) {
        const draftsStore = storeOf(comment)
        const store = createRoot((dispose) => {
          onTestFinished(dispose)
          return createDraftCommentsStore({
            workspaceId: () => 'ws-1',
            isWorkspaceArchived: () => false,
            tabs: () => [],
            activeTab: () => null,
            visibleAgentIds: () => new Set(),
            onlineWorkerIds: () => new Set(),
            acceptsComposerText: () => false,
            checkoutOf: () => '',
          })
        })
        draftsStore.store.reportOverlayAnchors = store.reportOverlayAnchors
        draftsStore.store.clearOverlayAnchors = store.clearOverlayAnchors
        const [onScreen, setOnScreen] = createSignal<'first' | 'second' | undefined>('first')
        await renderViewer({ ...init, draftsStore, visible: () => onScreen() === 'first' })
        setOnScreen('second')
        await renderViewer({ ...init, draftsStore, visible: () => onScreen() === 'second' })
        const show = async (tab: 'first' | 'second' | undefined) => {
          setOnScreen(tab)
          await shown(2000)
        }
        return { show, movedInDrafts: () => store.isAnchorMoved('c-1') }
      }

      it.each([
        ['lines', {}, () => quoting('two', onLines(2)), 'zero\none\ntwo\nthree\n', 'one\ntwo\nthree\n'],
        ['a quote of the rendered file', { filePath: '/repo/notes.md', displayMode: 'render' }, () => quoting('two', onQuote()), 'one\n\nthree\n', 'one\n\ntwo\n'],
      ])('lets the tab that was on the screen last decide in the drafts about %s', async (_name, init, makeComment, changed, original) => {
        worker.working = original
        const tabs = await mountTabs(init, makeComment())
        expect(tabs.movedInDrafts()).toBe(false)
        // The hidden tab does not read the file again, and still has the old text.
        await write(changed)
        expect(tabs.movedInDrafts()).toBe(true)
        // The user opens the drafts beside another tab.
        await tabs.show(undefined)
        expect(tabs.movedInDrafts()).toBe(true)
        await tabs.show('first')
        expect(tabs.movedInDrafts()).toBe(true)
        // Now the other tab is the one with an old text.
        await write(original)
        expect(tabs.movedInDrafts()).toBe(false)
        await tabs.show(undefined)
        expect(tabs.movedInDrafts()).toBe(false)
      })
    })

    it('marks the editor of a new comment', async () => {
      await renderViewer({ draftsStore: storeOf() })
      selection()?.start(targetOf(onLines(2)))
      await shown()
      expect(editor()).toBeInTheDocument()
      expect(editor()!.querySelector('[data-testid="anchor-moved"]')).toBeNull()
      expect(editor()!.querySelector('[data-testid="comment-quote"]')).toBeNull()
      await write('zero\none\ntwo\nthree\n')
      expect(editor()!.querySelector('[data-testid="anchor-moved"]')).toBeInTheDocument()
      expect(editor()!.querySelector('[data-testid="comment-quote"]')).toHaveTextContent('two')
    })

    it('goes to a marked card for a jump', async () => {
      const comment = quoting('gone', onLines(2))
      const consumed = vi.fn()
      await renderViewer({ draftsStore: storeOf(comment), reviewJump: () => commentJump(comment, 1), onReviewJumpConsumed: consumed })
      expect(badgeOf('c-1')).toBeInTheDocument()
      expect(scrolledTo).toEqual(['c-1'])
      expect(consumed).toHaveBeenCalledExactlyOnceWith(1)
      expect(toast.showWarnToast).not.toHaveBeenCalled()
    })

    it('marks the comment on a reviewed version that the diff of the branch shows in its place', async () => {
      const anchor = create(ReviewCommentAnchorSchema, {
        target: { case: 'fileDiff', value: { ...FILE, diffBase: 'reviewed-vs-working', side: ReviewCommentSide.OLD, oldStartLine: 2, oldEndLine: 2 } },
      })
      const draftsStore = storeOf(quoting('reviewed', anchor))
      await renderViewer({ mode: 'unified-diff', diffBase: 'merge-base-vs-working', fake: fakeFileReview({ state: 'viewed' }), draftsStore })
      expect(badgeOf('c-1')).toBeInTheDocument()
    })
  })

  it('shows the editor of a new comment in each view of its version, with its text', async () => {
    const viewer = await renderViewer({ mode: 'unified-diff', diffBase: 'head-vs-working', draftsStore: storeOf() })
    expect(selection()?.start(targetOf(onDiff(2)))).toBe(true)
    fileComments!.newComment!().setBody('Name this limit.')
    await shown()
    expect(editor()).toHaveTextContent('Name this limit.')
    expect(hidden('unsaved-comment')).toBeNull()

    viewer.setMode('working')
    await shown()
    expect(editor()).toHaveTextContent('Name this limit.')
    expect(hidden('unsaved-comment')).toBeNull()

    viewer.setMode('head')
    await shown()
    expect(editor()).toBeNull()
    expect(hidden('unsaved-comment')).toHaveTextContent('1 unsaved comment in another version')
    fireEvent.click(screen.getByRole('button', { name: 'Show Unsaved Comment' }))
    await shown()
    expect(viewer.mode()).toBe('split-diff')
    expect(editor()).toHaveTextContent('Name this limit.')
    expect(scrolledTo).toEqual(['inline-comment-composer'])
    expect(hidden('unsaved-comment')).toBeNull()
  })

  it('opens the source of a rendered file for the editor of a new comment', async () => {
    const viewer = await renderViewer({ filePath: '/repo/notes.md', displayMode: 'source', draftsStore: storeOf() })
    expect(selection()?.start(targetOf(onLines(2, { filePath: 'notes.md' })))).toBe(true)
    await shown()
    fireEvent.click(screen.getByRole('button', { name: /^Render/ }))
    await shown()
    expect(editor()).toBeNull()
    expect(hidden('unsaved-comment')).toHaveTextContent('1 unsaved comment on a line not shown here')
    fireEvent.click(screen.getByTestId('review-show-unsaved-comment'))
    await shown()
    expect(editor()).toBeInTheDocument()
    expect(hidden('unsaved-comment')).toBeNull()
    expect(viewer.mode()).toBe('working')
  })

  it('shows the diff of the branch for a new comment on a reviewed version that is gone', async () => {
    const fake = fakeFileReview({ state: 'changed', viewedBlob: REVIEWED })
    const viewer = await renderViewer({ fake, draftsStore: storeOf() })
    fireEvent.click(button('Since Last Review'))
    await shown()
    const anchor = create(ReviewCommentAnchorSchema, {
      target: { case: 'fileDiff', value: { ...FILE, diffBase: 'reviewed-vs-working', side: ReviewCommentSide.OLD, oldStartLine: 2, oldEndLine: 2 } },
    })
    expect(selection()?.start(targetOf(anchor))).toBe(true)
    await shown()
    expect(editor()).toBeInTheDocument()
    // The user views the file, and no view has the reviewed version after that.
    fake.setState('viewed')
    await shown()
    expect(editor()).toBeNull()
    fireEvent.click(screen.getByTestId('review-show-unsaved-comment'))
    await shown()
    expect(viewer.mode()).toBe('split-diff')
    expect(refsRead()).toContain(GitFileRef.MERGE_BASE)
    expect(editor()).toBeInTheDocument()
  })

  it('keeps the new comment of a tab when the layout builds the viewer again', async () => {
    const draftsStore = storeOf()
    const first = await renderViewer({ tabId: 'tab-1', draftsStore })
    selection()?.start(targetOf(onLines(2)))
    fileComments!.newComment!().setBody('Name this limit.')
    first.unmount()
    const second = await renderViewer({ tabId: 'tab-1', draftsStore })
    expect(editor()).toHaveTextContent('Name this limit.')
    second.unmount()
    await renderViewer({ tabId: 'tab-2', draftsStore })
    expect(editor()).toBeNull()
  })

  it('opens the working file for a jump to a line after the end of a cut diff', async () => {
    // The read limit cuts HEAD in its long lines. A line after the cut can equal a new one, so the diff draws none of
    // the new lines. The short working file shows them.
    const common = Array.from({ length: 50 }, (_, index) => `line ${index + 1}`)
    worker.versions[GitFileRef.HEAD] = [...common, ...Array.from({ length: 300 }, () => 'x'.repeat(4000))].join('\n')
    worker.working = [...common, 'new 1', 'new 2', 'new 3'].join('\n')
    const comment = makeComment(onLines(52))
    const consumed = vi.fn()
    const viewer = await renderViewer({
      mode: 'unified-diff',
      diffBase: 'head-vs-working',
      draftsStore: storeOf(comment),
      reviewJump: () => commentJump(comment, 1),
      onReviewJumpConsumed: consumed,
    })
    await shown()
    expect(viewer.mode()).toBe('working')
    expect(scrolledTo).toEqual(['c-1'])
    expect(consumed).toHaveBeenCalledExactlyOnceWith(1)
    expect(toast.showWarnToast).not.toHaveBeenCalled()
  })

  it.each([
    ['the file is gone', () => {
      worker.working = null
    }, 2, 'This version of the file is no longer available.'],
    ['the line is gone', () => {}, 400, 'This version of the file no longer has that line.'],
  ])('ends a jump with a message when %s', async (_name, prepare, line, message) => {
    prepare()
    const comment = makeComment(onLines(line))
    const consumed = vi.fn()
    await renderViewer({ draftsStore: storeOf(comment), reviewJump: () => commentJump(comment, 1), onReviewJumpConsumed: consumed })
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith(message)
    expect(consumed).toHaveBeenCalledExactlyOnceWith(1)
  })

  it.each<[string, 'comment' | 'sideChat', () => ReviewCommentAnchor, string]>([
    ['comment', 'comment', () => onLines(2), 'This file does not show the comment. The comment can belong to another branch.'],
    ['comment on a quote', 'comment', () => onQuote(), 'This file does not show the comment. The comment can belong to another branch.'],
    ['side chat', 'sideChat', () => onLines(2), 'This file does not show the side chat.'],
  ])('ends a jump to a %s that the file does not list, and tells the user', async (_name, kind, makeAnchor, message) => {
    const anchor = makeAnchor()
    const consumed = vi.fn()
    await renderViewer({
      ...(anchor.target.case === 'fileQuote' ? { filePath: '/repo/notes.md', displayMode: 'render' } : {}),
      draftsStore: storeOf(),
      reviewJump: () => ({ target: { kind, id: 'c-1', anchor }, nonce: 1 }),
      onReviewJumpConsumed: consumed,
    })
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith(message)
    expect(consumed).toHaveBeenCalledExactlyOnceWith(1)
  })

  it('highlights the comment of a jump, and no other one', async () => {
    const comment = makeComment(onLines(2))
    await renderViewer({ draftsStore: storeOf(comment, makeComment(onLines(3), 'c-2')), reviewJump: () => commentJump(comment, 1) })
    const highlighted = (id: string) => [...document.querySelectorAll(`[data-comment-id="${id}"]`)].map(card => card.classList.contains(commentCardHighlighted))
    expect(highlighted('c-1')).toEqual([true])
    expect(highlighted('c-2')).toEqual([false])
  })

  it('opens the pin of a comment on a quote for a jump to it', async () => {
    const comment = makeComment(onQuote())
    await renderViewer({ filePath: '/repo/notes.md', displayMode: 'source', draftsStore: storeOf(comment), reviewJump: () => commentJump(comment, 1) })
    await shown()
    expect(screen.getByTestId('floating-comment-popover')).toHaveTextContent('Comment c-1')
    expect(toast.showWarnToast).not.toHaveBeenCalled()
  })

  it('ends the new comment when the viewer shows another file', async () => {
    const viewer = await renderViewer({ tabId: 'tab-1', draftsStore: storeOf() })
    selection()?.start(targetOf(onLines(2)))
    await shown()
    expect(editor()).toBeInTheDocument()
    viewer.setFilePath('/repo/other.txt')
    await shown()
    expect(editor()).toBeNull()
    expect(fileComments!.newComment!().target()).toBeUndefined()
  })

  it('ends a jump to the editor without a message when the user closes the editor on the way', async () => {
    const viewer = await renderViewer({ mode: 'head', draftsStore: storeOf() })
    selection()?.start(targetOf(onLines(2)))
    await shown()
    const release = deferred<void>()
    const answer = read.getMockImplementation()!
    read.mockImplementation(async (...args) => {
      await release.promise
      return answer(...args)
    })
    fireEvent.click(screen.getByTestId('review-show-unsaved-comment'))
    await shown()
    expect(viewer.mode()).toBe('working')
    expect(viewer.text()).not.toContain('two')
    fileComments!.newComment!().close()
    release.resolve()
    await shown()
    expect(viewer.text()).toContain('two')
    expect(scrolledTo).toEqual([])
    expect(toast.showWarnToast).not.toHaveBeenCalled()
  })

  it('keeps a jump while a read can still succeed', async () => {
    read.mockRejectedValueOnce(new ChannelError('transport', 'The connection dropped.'))
    const comment = makeComment(onLines(2))
    const consumed = vi.fn()
    await renderViewer({ draftsStore: storeOf(comment), reviewJump: () => commentJump(comment, 1), onReviewJumpConsumed: consumed })
    expect(consumed).not.toHaveBeenCalled()
    expect(toast.showWarnToast).not.toHaveBeenCalled()
    await shown(2000)
    expect(scrolledTo).toEqual(['c-1'])
    expect(consumed).toHaveBeenCalledExactlyOnceWith(1)
  })

  it('leaves a jump to the visible one of two tabs with the same file', async () => {
    const comment = makeComment(onLines(2, { diffBase: 'head' }))
    const consumed = vi.fn()
    const [visible, setVisible] = createSignal(false)
    const viewer = await renderViewer({ visible, draftsStore: storeOf(comment), reviewJump: () => commentJump(comment, 1), onReviewJumpConsumed: consumed })
    expect(viewer.mode()).toBe('working')
    expect(consumed).not.toHaveBeenCalled()
    setVisible(true)
    await shown()
    expect(viewer.mode()).toBe('head')
    expect(consumed).toHaveBeenCalledExactlyOnceWith(1)
  })
})
