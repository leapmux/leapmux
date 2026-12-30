import type { SelectionComment } from '~/components/common/selectionComment'
import type { GitFileStatusEntry } from '~/generated/proto/leapmux/v1/common_pb'
import type { FileDiffBase, FileViewMode } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { sha256 } from '@noble/hashes/sha2.js'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal, useContext } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerFile, workerGit } from '~/api/workerRpc'
import { SelectionCommentContext } from '~/components/common/selectionComment'
import { GitFileStatusCode, GitFileStatusEntrySchema } from '~/generated/proto/leapmux/v1/common_pb'
import { ReadFileResponseSchema, StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { GetGitFileMetadataResponseSchema, GitFileRef, ReadGitFileResponseSchema, ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { ChannelError } from '~/lib/channelError'
import { hoverForTooltip } from '~/test-support/clipStub'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { fakeFileReview, reviewDraft } from '~/test-support/fileReview'
import { composedTextContent } from '~/test-support/shadowDomQueries'
import { FileViewer } from './FileViewer'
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
vi.mock('./TextFileView', () => ({
  TextFileView: (props: { content: Uint8Array }) => {
    selection = useContext(SelectionCommentContext)!
    return <pre>{new TextDecoder().decode(props.content)}</pre>
  },
}))
vi.mock('./VersionDiffView', async (importOriginal) => {
  const original = await importOriginal<typeof import('./VersionDiffView')>()
  return {
    VersionDiffView: (props: Parameters<typeof original.VersionDiffView>[0]) => {
      selection = useContext(SelectionCommentContext)!
      return <div data-testid="diff" data-view={props.view}><original.VersionDiffView {...props} /></div>
    },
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

async function renderViewer(init: {
  mode?: FileViewMode
  diffBase?: FileDiffBase
  baseRef?: string
  filePath?: string
  fake?: ReturnType<typeof fakeFileReview>
  /** The Git status of the file. The default is a file without an uncommitted change. */
  status?: () => GitFileStatusEntry | null | undefined
  /** The owner of the viewer goes back to the default base. */
  dropGoneBase?: boolean
}) {
  const gone: string[] = []
  const [mode, setMode] = createSignal<FileViewMode>(init.mode ?? 'working')
  const [diffBase, setDiffBase] = createSignal(init.diffBase)
  const [baseRef, setBaseRef] = createSignal(init.baseRef)
  const view = render(() => (
    <FileViewer
      workerId="one"
      filePath={init.filePath ?? '/repo/notes.txt'}
      fileViewMode={mode()}
      {...(diffBase() === undefined
        ? {}
        : { fileDiffBase: diffBase()! })}
      baseRef={baseRef()}
      gitFileStatus={init.status
        ? init.status()
        : null}
      review={init.fake?.review}
      onFileViewModeChange={setMode}
      onFileDiffBaseChange={setDiffBase}
      onBaseGone={(ref) => {
        gone.push(ref)
        if (init.dropGoneBase)
          setBaseRef('')
      }}
    />
  ))
  await shown()
  return { ...view, mode, setBaseRef, gone, text: () => composedTextContent(view.container) }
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
    expect(selection()?.disabledReason()).toBe('Check out a branch to review it.')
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
  const form = () => screen.queryByTestId('review-comment-form')

  async function save(fake: ReturnType<typeof fakeFileReview>) {
    fireEvent.input(screen.getByTestId('review-comment-input'), { target: { value: 'Why?' } })
    fireEvent.click(button('Add Comment'))
    await tick()
    return fake.review.addComment.mock.calls.at(-1)?.[0]
  }

  it('quotes the lines of the working file', async () => {
    const fake = fakeFileReview()
    await renderViewer({ fake })
    expect(selection()?.start(LINES, false)).toBe(true)
    expect(await save(fake)).toEqual({ ...LINES, side: ReviewCommentSide.NEW, quotedHunk: 'two\nthree', body: 'Why?' })
  })

  it('quotes the merge base for its side of a diff, and in the base view', async () => {
    const fake = fakeFileReview()
    await renderViewer({ mode: 'unified-diff', fake })
    expect(selection()?.start(LINES, true)).toBe(true)
    expect(await save(fake)).toEqual({ ...LINES, side: ReviewCommentSide.OLD, quotedHunk: 'base\nthree', body: 'Why?' })
    expect(selection()?.start(LINES, false)).toBe(true)
    expect(await save(fake)).toMatchObject({ side: ReviewCommentSide.NEW, quotedHunk: 'two\nthree' })
    fireEvent.click(button('Base'))
    await shown()
    expect(selection()?.start(LINES, false)).toBe(true)
    expect(await save(fake)).toMatchObject({ side: ReviewCommentSide.OLD, quotedHunk: 'base\nthree' })
  })

  it.each([
    ['HEAD in a diff', 'head-vs-working', true],
    ['the staged file', 'head-vs-staged', false],
  ] as const)('refuses lines of %s, which no comment can point at', async (_, diffBase, beforeChange) => {
    worker.versions[GitFileRef.STAGED] = 'staged\n'
    await renderViewer({ mode: 'unified-diff', diffBase, fake: fakeFileReview() })
    expect(selection()?.start({ startLine: 1, endLine: 1 }, beforeChange)).toBe(false)
    expect(form()).toBeNull()
    expect(toast.showWarnToast).toHaveBeenCalledOnce()
  })

  it('refuses a selection without lines, and lines that the file lost', async () => {
    await renderViewer({ fake: fakeFileReview() })
    expect(selection()?.start(undefined, false)).toBe(false)
    expect(selection()?.start({ startLine: 3, endLine: 4 }, false)).toBe(false)
    expect(form()).toBeNull()
    expect(toast.showWarnToast.mock.calls.map(([message]) => message)).toEqual([
      'Select lines of one version of the file to comment on them.',
      'The file no longer has these lines. Select them again.',
    ])
  })

  it('works on a file that the branch leaves alone, whose drafts then show', async () => {
    const fake = fakeFileReview({ change: null })
    await renderViewer({ fake })
    expect(screen.queryByTestId('review-comments-bar')).toBeNull()
    expect(selection()?.start(LINES, false)).toBe(true)
    await save(fake)
    expect(screen.getByTestId('review-comment-draft')).toHaveTextContent('Why?')
  })

  it('is absent without a review', async () => {
    await renderViewer({})
    expect(selection()).toBeUndefined()
    expect(screen.queryByTestId('review-comments-bar')).toBeNull()
  })

  it('shows the drafts of a file without a change', async () => {
    await renderViewer({ fake: fakeFileReview({ change: null, drafts: [reviewDraft({ body: 'Keep this.' })] }) })
    expect(screen.getByTestId('review-comments-bar')).toHaveTextContent('Keep this.')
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
})
