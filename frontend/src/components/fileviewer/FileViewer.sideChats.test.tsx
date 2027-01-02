import type { ComponentProps } from 'solid-js'
import type { FileReview } from './fileReview'
import type { FileReviewJump } from '~/components/review/reviewJump'
import type { PierreSurfaceModule } from '~/lib/pierreSurfaceLoader'
import type { FileDiffBase, FileViewMode } from '~/stores/tab.types'
import type { SideChatsFixture } from '~/test-support/sideChats'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { sha256 } from '@noble/hashes/sha2.js'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerFile, workerGit } from '~/api/workerRpc'
import { SideChatHostContext } from '~/components/sidechat/sideChatHost'
import { sideChatAnchor } from '~/components/sidechat/sideChatSource'
import { SideChatSourceSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { ReadFileResponseSchema, StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { GitFileRef, ReadGitFileResponseSchema, ReviewCommentAnchorSchema, ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { AvailableProvidersContext } from '~/hooks/useAvailableProviders'
import { ChannelError } from '~/lib/channelError'
import * as pierreSurface from '~/lib/pierreSurface'
import { _setPierreSurfaceImporterForTests, _setPierreSurfaceModuleForTests } from '~/lib/pierreSurfaceLoader'
import { FileChangedError } from '~/lib/readWorkerFile'
import { SideChatsContext } from '~/stores/sideChats.store'
import { deferred } from '~/test-support/async'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { fakeFileReview } from '~/test-support/fileReview'
import { acceptQuestion, sideChatDelta, sideChatHost, sideChatProviders, sideChatsFixture, sideChatSnapshot } from '~/test-support/sideChats'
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
  usePreferences: () => ({ revealAfterDownload: () => false, diffView: () => 'split' }),
}))
// The card has its own tests. Here only its place matters.
vi.mock('~/components/sidechat/SideChatCard', () => ({
  SideChatCard: (props: { chatId: string, variant: string, anchorMoved?: boolean }) =>
    <div data-testid="card" data-side-chat-id={props.chatId} data-variant={props.variant} data-moved={props.anchorMoved === true} />,
}))

const RELEASE = 'refs/heads/release/1.4'
const encode = (text: string) => new TextEncoder().encode(text)
const tick = () => vi.advanceTimersByTimeAsync(0)
async function shown() {
  await tick()
  await settleWorkerReplies()
  await tick()
}

/** Records each scroll to a card: the ID of its chat, and what `detail` gives at that time. */
function spyOnCardScroll(detail?: () => unknown) {
  const scrolled = vi.fn()
  vi.spyOn(Element.prototype, 'scrollIntoView').mockImplementation(function (this: Element) {
    scrolled(this.getAttribute('data-side-chat-id'), ...(detail ? [detail()] : []))
  })
  return scrolled
}

describe('side chats in a file', () => {
  let f: SideChatsFixture
  let working: string
  const versions: Partial<Record<GitFileRef, string>> = {}
  const host = sideChatHost()

  beforeEach(() => {
    vi.useFakeTimers()
    f = sideChatsFixture()
    working = 'one\ntwo\nthree\n'
    versions[GitFileRef.HEAD] = 'one\nhead\nthree\n'
    versions[GitFileRef.MERGE_BASE] = 'one\nbase\nthree\n'
    vi.mocked(workerFile.readFile).mockImplementation(async (_, { offset, limit }) => create(ReadFileResponseSchema, {
      previewSha256: sha256(encode(working)),
      content: encode(working).slice(Number(offset ?? 0), Number(offset ?? 0) + Number(limit)),
      totalSize: BigInt(working.length),
      modTime: '2026-01-01T00:00:00Z',
    }))
    vi.mocked(workerFile.statFile).mockImplementation(async () => create(StatFileResponseSchema, { info: { size: BigInt(working.length), modTime: '2026-01-01T00:00:00Z' } }))
    vi.mocked(workerGit.readGitFile).mockImplementation(async (_, { ref, limit }) => {
      const text = versions[ref!]
      if (text === undefined)
        throw new ChannelError('rpc', 'missing', { code: 5 })
      return create(ReadGitFileResponseSchema, { exists: true, blobOid: String(ref).repeat(40), totalSize: BigInt(text.length), content: encode(text).slice(0, Number(limit)) })
    })
  })
  afterEach(() => {
    cleanup()
    f.dispose()
    vi.useRealTimers()
    vi.clearAllMocks()
    // It restores the spies, which `clearAllMocks` keeps.
    vi.restoreAllMocks()
  })

  const linesSource = (init: { diffBase?: string, line?: number, filePath?: string, workerId?: string, baseRef?: string } = {}) => create(SideChatSourceSchema, {
    workerId: init.workerId ?? 'worker',
    baseRef: init.baseRef ?? '',
    subject: { case: 'anchor', value: create(ReviewCommentAnchorSchema, { target: { case: 'fileLines', value: {
      filePath: init.filePath ?? 'notes.txt',
      workingDir: '/repo',
      diffBase: init.diffBase ?? 'working',
      startLine: init.line ?? 2,
      endLine: init.line ?? 2,
    } } }) },
  })
  const diffSource = (init: { diffBase?: string, side?: ReviewCommentSide, line?: number, baseRef?: string } = {}) => create(SideChatSourceSchema, {
    workerId: 'worker',
    baseRef: init.baseRef ?? '',
    subject: { case: 'anchor', value: create(ReviewCommentAnchorSchema, { target: { case: 'fileDiff', value: {
      filePath: 'notes.txt',
      workingDir: '/repo',
      diffBase: init.diffBase ?? 'head-vs-working',
      side: init.side ?? ReviewCommentSide.NEW,
      ...(init.side === ReviewCommentSide.OLD
        ? { oldStartLine: init.line ?? 2, oldEndLine: init.line ?? 2 }
        : { newStartLine: init.line ?? 2, newEndLine: init.line ?? 2 }),
    } } }) },
  })
  const open = (source: ReturnType<typeof linesSource>) => f.store.open({ source, placement: { kind: 'code' } })

  const quoteSource = () => create(SideChatSourceSchema, {
    workerId: 'worker',
    subject: { case: 'anchor', value: create(ReviewCommentAnchorSchema, { target: { case: 'fileQuote', value: {
      filePath: 'notes.txt',
      workingDir: '/repo',
      quoteExact: 'two',
    } } }) },
  })

  async function mount(init: { mode?: FileViewMode, diffBase?: FileDiffBase, baseRef?: string, review?: FileReview | undefined, workspaceArchived?: boolean, jumpTo?: string, selectionCheckout?: string | undefined, holdsModes?: boolean, searchWindowRequest?: ComponentProps<typeof FileViewer>['searchWindowRequest'] } = {}) {
    const jumpOf = (chatId: string, nonce: number): FileReviewJump => ({
      target: { kind: 'sideChat', id: chatId, anchor: sideChatAnchor(f.store.get(chatId)?.source) },
      nonce,
    })
    const [mode, setMode] = createSignal<FileViewMode>(init.mode ?? 'working')
    const [diffBase, setDiffBase] = createSignal(init.diffBase)
    /** The Hub stores the mode of a tab, so the answer can arrive later. */
    const askedMode = vi.fn((next: FileViewMode) => {
      if (!init.holdsModes)
        setMode(next)
    })
    const [jump, setJump] = createSignal(init.jumpTo === undefined ? undefined : jumpOf(init.jumpTo, 1))
    const [baseRef, setBaseRef] = createSignal(init.baseRef)
    const [review, setReview] = createSignal('review' in init ? init.review : fakeFileReview().review)
    const consumed = vi.fn()
    const view = render(() => (
      <SideChatHostContext.Provider value={host}>
        <AvailableProvidersContext.Provider value={sideChatProviders(undefined)}>
          <SideChatsContext.Provider value={f.store}>
            <FileViewer
              workerId="worker"
              filePath="/repo/notes.txt"
              rootPath="/repo"
              selectionCheckout={'selectionCheckout' in init ? init.selectionCheckout : '/repo'}
              fileViewMode={mode()}
              {...(diffBase() ? { fileDiffBase: diffBase()! } : {})}
              baseRef={baseRef()}
              gitFileStatus={null}
              review={review()}
              workspaceArchived={init.workspaceArchived}
              searchWindowRequest={init.searchWindowRequest}
              reviewJump={jump()}
              onReviewJumpConsumed={consumed}
              onFileViewModeChange={askedMode}
              onFileDiffBaseChange={setDiffBase}
            />
          </SideChatsContext.Provider>
        </AvailableProvidersContext.Provider>
      </SideChatHostContext.Provider>
    ))
    await shown()
    const jumpTo = (chatId: string) => setJump(previous => jumpOf(chatId, (previous?.nonce ?? 0) + 1))
    return { ...view, mode, diffBase, askedMode, setMode, setBaseRef, setReview, jumpTo, consumed }
  }
  const footer = () => screen.queryByTestId('review-hidden-side-chats')

  it('shows the card between the lines of its own version, also after the answer grows', async () => {
    const id = open(linesSource())
    await mount()
    expect(screen.getByTestId('card')).toHaveAttribute('data-side-chat-id', id)
    expect(screen.getByTestId('card')).toHaveAttribute('data-variant', 'inline')
    expect(footer()).not.toBeInTheDocument()
    const card = screen.getByTestId('card')
    f.store.setQuestion(id, 'Why?')
    f.store.ask(id)
    await acceptQuestion(f)
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot(id, linesSource(), { id: 'turn', state: 1 }))
    f.openWatches()[0]!.handlers.onEvent(sideChatDelta('turn', 'Because.'))
    await shown()
    expect(screen.getByTestId('card')).toBe(card)
  })

  it.each(['unified-diff', 'split-diff'] as const)('shows the cards of both sides in the %s view', async (mode) => {
    const added = open(diffSource({ side: ReviewCommentSide.NEW }))
    const removed = open(diffSource({ side: ReviewCommentSide.OLD }))
    await mount({ mode, diffBase: 'head-vs-working' })
    expect(screen.getAllByTestId('card').map(card => card.dataset.sideChatId).sort()).toEqual([added, removed].sort())
    expect(footer()).not.toBeInTheDocument()
  })

  it('counts a chat of another version in the footer, and asks for its place with Show', async () => {
    const id = open(linesSource())
    const view = await mount()
    view.setMode('head')
    await shown()
    expect(screen.queryByTestId('card')).not.toBeInTheDocument()
    expect(footer()).toHaveTextContent('1 side chat in another version')
    open(linesSource({ diffBase: 'staged' }))
    expect(footer()).toHaveTextContent('2 side chats in another version')
    fireEvent.click(within(footer()!).getByRole('button'))
    expect(host.showSource).toHaveBeenCalledExactlyOnceWith(id)
  })

  it('ignores the chats of other files, Workers, and workspaces', async () => {
    open(linesSource({ filePath: 'other.txt' }))
    open(linesSource({ workerId: 'worker-2' }))
    f.setWorkspaceId('ws-2')
    open(linesSource())
    f.setWorkspaceId('ws-1')
    await mount()
    expect(screen.queryByTestId('card')).not.toBeInTheDocument()
    expect(footer()).not.toBeInTheDocument()
  })

  // Show in File of the Side Chats tab calls `openSaved`, and then jumps.
  it.each([
    ['a saved chat', true],
    ['a chat whose first question is on its way', false],
  ])('moves the card of %s from another workspace', async (_name, saved) => {
    const id = open(linesSource())
    f.store.setQuestion(id, 'Why?')
    f.store.ask(id)
    if (saved)
      await acceptQuestion(f)
    f.store.setQuestion(id, 'And then?')
    f.setWorkspaceId('ws-2')
    const view = await mount()
    expect(screen.queryByTestId('card')).not.toBeInTheDocument()

    f.store.openSaved('worker', id, { kind: 'code' })
    view.jumpTo(id)
    await shown()
    expect(screen.getByTestId('card')).toHaveAttribute('data-side-chat-id', id)
    expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
    expect(toast.showWarnToast).not.toHaveBeenCalled()
    expect(f.store.get(id)!.saved).toBe(saved)
    expect(f.openWatches()).toHaveLength(saved ? 1 : 0)
  })

  it('leaves a card alone that is in the file of the active workspace already', async () => {
    const id = open(linesSource())
    f.store.takeFocus(id)
    f.store.collapse(id, true)
    const { card } = f.store.get(id)!
    f.store.openSaved('worker', id, { kind: 'code' })
    expect(f.store.get(id)!.card).toBe(card)
  })

  it('tells a missing line from a line past the part that the viewer reads', async () => {
    open(linesSource({ line: 400_000 }))
    await mount()
    expect(footer()).toHaveTextContent('1 side chat on a line not shown here')
    cleanup()
    working = 'x\n'.repeat(700_000)
    await mount()
    expect(footer()).toHaveTextContent('1 side chat past the shown part')
  })

  it('counts a chat on a diff without hunks', async () => {
    open(diffSource())
    versions[GitFileRef.HEAD] = working
    await mount({ mode: 'unified-diff', diffBase: 'head-vs-working' })
    expect(footer()).toHaveTextContent('1 side chat on a line not shown here')
  })

  it('shows a chat on a merge base only against its own base branch', async () => {
    const removed = open(diffSource({ diffBase: 'merge-base-vs-working', side: ReviewCommentSide.OLD, baseRef: RELEASE }))
    const view = await mount({ mode: 'unified-diff', diffBase: 'merge-base-vs-working' })
    expect(footer()).toHaveTextContent('1 side chat in another version')
    view.setBaseRef(RELEASE)
    await shown()
    expect(screen.getByTestId('card')).toHaveAttribute('data-side-chat-id', removed)
    expect(footer()).not.toBeInTheDocument()
  })

  it('shows a chat on new lines against every base branch', async () => {
    const added = open(diffSource({ diffBase: 'merge-base-vs-working', baseRef: RELEASE }))
    await mount({ mode: 'unified-diff', diffBase: 'merge-base-vs-working' })
    expect(screen.getByTestId('card')).toHaveAttribute('data-side-chat-id', added)
    expect(footer()).not.toBeInTheDocument()
  })

  it('keeps the card in each view that shows the version of its line', async () => {
    const id = open(diffSource())
    const view = await mount({ mode: 'unified-diff', diffBase: 'head-vs-working' })
    for (const mode of ['working', 'split-diff'] as const) {
      view.setMode(mode)
      await shown()
      expect(screen.getByTestId('card')).toHaveAttribute('data-side-chat-id', id)
      expect(footer()).not.toBeInTheDocument()
    }
    view.setMode('head')
    await shown()
    expect(screen.queryByTestId('card')).not.toBeInTheDocument()
    expect(footer()).toHaveTextContent('1 side chat in another version')
  })

  it.each([
    ['the working file', 'working', undefined, () => diffSource()],
    ['HEAD', 'head', undefined, () => diffSource({ side: ReviewCommentSide.OLD })],
    ['another diff', 'unified-diff', 'merge-base-vs-working', () => linesSource()],
  ] as const)('keeps %s for a jump, when it shows the version of the card', async (_name, mode, diffBase, source) => {
    const id = open(source())
    const view = await mount({ mode, ...(diffBase ? { diffBase } : {}) })
    view.jumpTo(id)
    await shown()
    expect(view.askedMode).not.toHaveBeenCalled()
    expect(view.diffBase()).toBe(diffBase)
    expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
    expect(toast.showWarnToast).not.toHaveBeenCalled()
  })

  it('opens the file alone for a jump when the diff has no change', async () => {
    const id = open(diffSource())
    versions[GitFileRef.HEAD] = working
    const view = await mount({ mode: 'unified-diff', diffBase: 'head-vs-working' })
    view.jumpTo(id)
    await shown()
    expect(view.mode()).toBe('working')
    expect(screen.getByTestId('card')).toHaveAttribute('data-side-chat-id', id)
    expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
    expect(toast.showWarnToast).not.toHaveBeenCalled()
  })

  it.each([
    ['the working file', 'working'],
    ['a unified diff', 'unified-diff'],
    ['a split diff', 'split-diff'],
  ] as const)('marks the card in %s while its lines hold another text', async (_name, mode) => {
    const source = mode === 'working' ? linesSource() : diffSource()
    source.excerpt = 'two'
    const id = open(source)
    await mount({ mode, diffBase: 'head-vs-working' })
    const card = () => screen.getByTestId('card')
    expect(card()).toHaveAttribute('data-moved', 'false')
    for (const [text, moved] of [['zero\none\ntwo\n', 'true'], ['one\ntwo\nthree\n', 'false']] as const) {
      working = text
      await vi.advanceTimersByTimeAsync(2000)
      await shown()
      expect(card()).toHaveAttribute('data-moved', moved)
    }
    // The selection of an empty line has no text.
    f.store.close(id)
    source.excerpt = ''
    open(source)
    expect(card()).toHaveAttribute('data-moved', 'false')
  })

  it('stays in a part of a large file for a jump to a marked card there', async () => {
    const scrolled = spyOnCardScroll()
    working = Array.from({ length: 20_000 }, (_, index) => `line ${index + 1} ${'x'.repeat(60)}`).join('\n')
    const source = linesSource({ line: 18_001 })
    source.excerpt = 'another line'
    const id = open(source)
    const view = await mount({ searchWindowRequest: { aroundByteOffset: working.indexOf('line 18000'), targetLine: 18_000, nonce: 1 } })
    await shown()
    expect(screen.getByTestId('file-large-window-banner')).toBeInTheDocument()
    expect(screen.getByTestId('card')).toHaveAttribute('data-moved', 'true')
    view.jumpTo(id)
    await shown()
    expect(screen.getByTestId('file-large-window-banner')).toBeInTheDocument()
    expect(scrolled).toHaveBeenLastCalledWith(id)
    expect(toast.showWarnToast).not.toHaveBeenCalled()
  })

  it('scrolls to the card of a jump after the view shows its version', async () => {
    const scrolled = spyOnCardScroll()
    const id = open(linesSource({ diffBase: 'head' }))
    const view = await mount({ holdsModes: true })
    view.jumpTo(id)
    await shown()
    // The mode of the jump did not arrive yet.
    expect(view.askedMode).toHaveBeenCalledExactlyOnceWith('head')
    expect(view.consumed).not.toHaveBeenCalled()
    view.setMode('head')
    await shown()
    expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
    expect(scrolled).toHaveBeenCalledWith(id)
    expect(toast.showWarnToast).not.toHaveBeenCalled()
  })

  describe.each([
    // The first code view of the page loads the chunk. Until then, a file shows plain rows, and a diff shows nothing.
    ['while the highlighter loads', () => {
      const chunk = deferred<PierreSurfaceModule>()
      _setPierreSurfaceModuleForTests(undefined)
      _setPierreSurfaceImporterForTests(() => chunk.promise)
      return () => chunk.resolve(pierreSurface)
    }],
    ['without the highlighter', () => {
      vi.stubGlobal('Worker', undefined)
      return () => {}
    }],
  ])('%s', (_name, prepare) => {
    afterEach(() => void vi.unstubAllGlobals())

    describe.each([
      ['lines of the working file', 'head', 'working', () => linesSource()],
      ['lines of a git version', 'working', 'head', () => linesSource({ diffBase: 'head' })],
      ['a diff', 'working', 'unified-diff', () => diffSource({ side: ReviewCommentSide.OLD })],
    ] as const)('scrolls to the card of a jump to %s', (_target, otherMode, mode, source) => {
      it.each([
        ['that changes the mode of the view', false],
        ['that opens the file', true],
      ])('%s', async (_jump, opensFile) => {
        const scrolled = spyOnCardScroll()
        const finishLoad = prepare()
        const id = open(source())
        const view = await mount(opensFile
          ? { mode, diffBase: 'head-vs-working', jumpTo: id }
          : { mode: otherMode, diffBase: 'head-vs-working' })
        if (!opensFile) {
          view.jumpTo(id)
          view.setMode(mode)
          await shown()
        }
        finishLoad()
        await shown()
        expect(screen.getByTestId('card')).toHaveAttribute('data-side-chat-id', id)
        expect(toast.showWarnToast).not.toHaveBeenCalled()
        expect(scrolled).toHaveBeenCalledExactlyOnceWith(id)
        expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
      })
    })
  })

  it('says that the version is gone when a jump finds no place for the card', async () => {
    const id = open(diffSource({ diffBase: 'merge-base-vs-working', side: ReviewCommentSide.OLD, baseRef: RELEASE }))
    // Somebody deleted the base branch, so the viewer shows the default one.
    const view = await mount({ mode: 'unified-diff', diffBase: 'merge-base-vs-working' })
    view.jumpTo(id)
    await shown()
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('This version of the file is no longer available.')
    expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
  })

  it('says that the line is gone when a jump finds a shorter file', async () => {
    const view = await mount()
    view.jumpTo(open(linesSource({ line: 400 })))
    await shown()
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('This version of the file no longer has that line.')
    expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
  })

  it('opens the working file for a jump to a line after the end of a cut diff', async () => {
    const common = Array.from({ length: 50 }, (_, index) => `line ${index + 1}`)
    versions[GitFileRef.HEAD] = [...common, ...Array.from({ length: 300 }, () => 'x'.repeat(4000))].join('\n')
    working = [...common, 'new 1', 'new 2', 'new 3'].join('\n')
    const id = open(linesSource({ line: 52 }))
    const view = await mount({ mode: 'unified-diff', diffBase: 'head-vs-working' })
    expect(footer()).toHaveTextContent('1 side chat past the shown part')
    view.jumpTo(id)
    await shown()
    expect(view.mode()).toBe('working')
    expect(screen.getByTestId('card')).toHaveAttribute('data-side-chat-id', id)
    expect(toast.showWarnToast).not.toHaveBeenCalled()
    expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
  })

  it('goes back from a part of a large file to the start of it for a jump to a card there', async () => {
    const scrolled = spyOnCardScroll()
    // Long lines pass the read limit of the viewer with few rows, and each row takes time.
    working = Array.from({ length: 5_000 }, (_, index) => `line ${index + 1} ${'x'.repeat(300)}`).join('\n')
    const id = open(linesSource({ line: 5 }))
    const view = await mount({ searchWindowRequest: { aroundByteOffset: working.indexOf('line 4000 '), targetLine: 4_000, nonce: 1 } })
    await shown()
    expect(screen.getByTestId('file-large-window-banner')).toBeInTheDocument()
    expect(footer()).toHaveTextContent('1 side chat past the shown part')
    view.jumpTo(id)
    await shown()
    expect(screen.queryByTestId('file-large-window-banner')).not.toBeInTheDocument()
    expect(screen.getByTestId('card')).toHaveAttribute('data-side-chat-id', id)
    expect(scrolled).toHaveBeenLastCalledWith(id)
    expect(toast.showWarnToast).not.toHaveBeenCalled()
    expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
  })

  it.each([
    ['lines', () => linesSource()],
    ['a quote', () => quoteSource()],
  ])('says that the version is gone when a jump to %s finds a deleted working file', async (_name, source) => {
    const gone = new ChannelError('rpc', 'no such file', { code: Code.NotFound })
    vi.mocked(workerFile.readFile).mockRejectedValue(gone)
    vi.mocked(workerFile.statFile).mockRejectedValue(gone)
    const view = await mount()
    view.jumpTo(open(source()))
    await shown()
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('This version of the file is no longer available.')
    expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
  })

  it.each([
    ['lines', 'staged', linesSource],
    ['a diff', 'unified-diff', diffSource],
  ] as const)('says that the version is gone when a jump to %s finds a version that git cannot read', async (_name, mode, source) => {
    delete versions[GitFileRef.HEAD]
    const view = await mount({ mode, diffBase: 'head-vs-working' })
    view.jumpTo(open(source({ diffBase: mode === 'staged' ? 'staged' : 'head-vs-working' })))
    await shown()
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('This version of the file is no longer available.')
    expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
  })

  describe('when a read fails on its way to the Worker', () => {
    const lost = new ChannelError('transport', 'The connection dropped.')
    let scrolled: ReturnType<typeof spyOnCardScroll>
    beforeEach(() => {
      scrolled = spyOnCardScroll()
    })
    const failOnce = (mode: FileViewMode) => mode === 'working'
      ? vi.mocked(workerFile.readFile).mockRejectedValueOnce(lost)
      : vi.mocked(workerGit.readGitFile).mockRejectedValueOnce(lost)

    it.each([
      ['the working file', 'working', () => linesSource()],
      ['a git version', 'head', () => linesSource({ diffBase: 'head' })],
      ['a side of a diff', 'unified-diff', () => diffSource()],
    ] as const)('waits for the next read of %s', async (_name, mode, source) => {
      failOnce(mode)
      const id = open(source())
      const view = await mount({ mode, diffBase: 'head-vs-working' })
      view.jumpTo(id)
      await shown()
      expect(screen.getByText('The connection dropped.')).toBeInTheDocument()
      expect(toast.showWarnToast).not.toHaveBeenCalled()
      expect(view.consumed).not.toHaveBeenCalled()

      await vi.advanceTimersByTimeAsync(2000)
      await shown()
      expect(scrolled).toHaveBeenCalledWith(id)
      expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
      expect(toast.showWarnToast).not.toHaveBeenCalled()
    })

    it.each([
      ['the Worker does not answer in time', new ChannelError('client', 'The Worker did not answer within 10 s.')],
      ['the Hub does not open the channel again', new ConnectError('The Worker is not connected.', Code.Unavailable)],
      ['the file changes between two pages', new FileChangedError()],
      ['the file changes during the read', new ChannelError('rpc', 'The selected Git file changed.', { code: Code.Aborted })],
    ])('waits for the next read also when %s', async (_name, error) => {
      vi.mocked(workerGit.readGitFile).mockRejectedValueOnce(error)
      const id = open(linesSource({ diffBase: 'head' }))
      const view = await mount({ mode: 'head' })
      view.jumpTo(id)
      await shown()
      expect(view.consumed).not.toHaveBeenCalled()
      await vi.advanceTimersByTimeAsync(2000)
      await shown()
      expect(scrolled).toHaveBeenCalledWith(id)
      expect(toast.showWarnToast).not.toHaveBeenCalled()
    })

    it('keeps the jump while the channel to the Worker opens again', async () => {
      vi.mocked(workerFile.readFile)
        .mockRejectedValueOnce(lost)
        .mockRejectedValueOnce(new ConnectError('The Worker is not connected.', Code.Unavailable))
      const id = open(linesSource())
      const view = await mount()
      view.jumpTo(id)
      await shown()
      await vi.advanceTimersByTimeAsync(2000)
      await shown()
      expect(view.consumed).not.toHaveBeenCalled()
      await vi.advanceTimersByTimeAsync(2000)
      await shown()
      expect(scrolled).toHaveBeenCalledWith(id)
      expect(toast.showWarnToast).not.toHaveBeenCalled()
    })

    it.each([Code.NotFound, Code.PermissionDenied])('ends the jump when the Hub refuses the Worker with code %s', async (code) => {
      vi.mocked(workerFile.readFile).mockRejectedValue(new ConnectError('no such Worker', code))
      const view = await mount()
      view.jumpTo(open(linesSource()))
      await shown()
      expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('This version of the file is no longer available.')
      expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
    })

    it.each([
      ['the working file', 'working', () => linesSource()],
      ['a git version', 'head', () => linesSource({ diffBase: 'head' })],
      ['a side of a diff', 'unified-diff', () => diffSource()],
    ] as const)('says that the version is gone when the Worker then cannot read %s', async (_name, mode, source) => {
      failOnce(mode)
      const view = await mount({ mode, diffBase: 'head-vs-working' })
      view.jumpTo(open(source()))
      await shown()
      // The Worker answers with this code for a read error of the disk, and for a folder without a checkout.
      const broken = new ChannelError('rpc', 'The Worker cannot read it.', { code: Code.Internal })
      vi.mocked(workerFile.statFile).mockRejectedValue(broken)
      vi.mocked(workerFile.readFile).mockRejectedValue(broken)
      vi.mocked(workerGit.readGitFile).mockRejectedValue(broken)
      await vi.advanceTimersByTimeAsync(2000)
      await shown()
      expect(screen.getByText('The Worker cannot read it.')).toBeInTheDocument()
      expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('This version of the file is no longer available.')
      expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
    })
  })

  it('waits for the version of a jump while the view cannot read another one', async () => {
    const gone = new ChannelError('rpc', 'no such file', { code: Code.NotFound })
    vi.mocked(workerFile.readFile).mockRejectedValue(gone)
    vi.mocked(workerFile.statFile).mockRejectedValue(gone)
    const view = await mount({ holdsModes: true })
    const inHead = open(linesSource({ diffBase: 'head' }))
    view.jumpTo(inHead)
    await shown()
    expect(view.consumed).not.toHaveBeenCalled()
    view.setMode('head')
    await shown()
    expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
    expect(toast.showWarnToast).not.toHaveBeenCalled()

    // The index has no such file either, and a quote is always about the working file.
    view.setMode('staged')
    await shown()
    view.jumpTo(open(quoteSource()))
    await shown()
    expect(view.consumed).toHaveBeenCalledOnce()
    expect(toast.showWarnToast).not.toHaveBeenCalled()
  })

  describe('since the last review', () => {
    const changed = () => fakeFileReview({ state: 'changed', viewedBlob: 'a'.repeat(40) }).review
    const reviewed = () => open(diffSource({ diffBase: 'reviewed-vs-working', side: ReviewCommentSide.OLD }))
    beforeEach(() => {
      versions[GitFileRef.REVIEWED] = 'one\nviewed\nthree\n'
    })

    it('waits until the branch of the checkout is known', async () => {
      const id = reviewed()
      const view = await mount({ review: undefined })
      view.jumpTo(id)
      await shown()
      expect(view.consumed).not.toHaveBeenCalled()
      expect(toast.showWarnToast).not.toHaveBeenCalled()
      view.setReview(changed())
      await shown()
      expect(screen.getByTestId('card')).toHaveAttribute('data-side-chat-id', id)
      expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
      expect(toast.showWarnToast).not.toHaveBeenCalled()
    })

    it('says that the version is gone when the checkout is gone', async () => {
      const gone = new ChannelError('rpc', 'file not found', { code: Code.NotFound })
      vi.mocked(workerFile.readFile).mockRejectedValue(gone)
      vi.mocked(workerFile.statFile).mockRejectedValue(gone)
      // A folder without a checkout has no root, so its file tab never gets a review.
      vi.mocked(workerGit.readGitFile).mockRejectedValue(new ChannelError('rpc', 'not a git repository', { code: Code.Internal }))
      const view = await mount({ mode: 'unified-diff', diffBase: 'merge-base-vs-working', review: undefined, selectionCheckout: undefined })
      view.jumpTo(reviewed())
      await shown()
      expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('This version of the file is no longer available.')
      expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
    })

    it('waits for the review of a checkout whose chosen base branch is gone', async () => {
      const readGitFile = vi.mocked(workerGit.readGitFile).getMockImplementation()!
      vi.mocked(workerGit.readGitFile).mockImplementation((workerId, request, options) => request.ref === GitFileRef.MERGE_BASE
        ? Promise.reject(new ChannelError('rpc', 'the base branch is gone', { code: Code.NotFound }))
        : readGitFile(workerId, request, options))
      const view = await mount({ mode: 'unified-diff', diffBase: 'merge-base-vs-working', baseRef: 'deleted', review: undefined })
      const id = reviewed()
      view.jumpTo(id)
      await shown()
      expect(toast.showWarnToast).not.toHaveBeenCalled()
      expect(view.consumed).not.toHaveBeenCalled()
      view.setReview(changed())
      await shown()
      expect(screen.getByTestId('card')).toHaveAttribute('data-side-chat-id', id)
      expect(toast.showWarnToast).not.toHaveBeenCalled()
      expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
    })

    it('does not take a version that the view showed before for the one of the jump', async () => {
      const view = await mount({ mode: 'staged', diffBase: 'merge-base-vs-working', review: undefined })
      expect(screen.getByText('missing')).toBeInTheDocument()
      const id = reviewed()
      view.jumpTo(id)
      await shown()
      view.setMode('unified-diff')
      await shown()
      expect(view.consumed).not.toHaveBeenCalled()
      view.setReview(changed())
      await shown()
      expect(screen.getByTestId('card')).toHaveAttribute('data-side-chat-id', id)
      expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
      expect(toast.showWarnToast).not.toHaveBeenCalled()
    })

    it.each([
      ['the file is viewed', { review: fakeFileReview({ state: 'viewed' }).review }],
      // An archived workspace has no review.
      ['the workspace is archived', { review: undefined, workspaceArchived: true }],
    ])('shows the card in the diff of the branch when %s', async (_name, init) => {
      const view = await mount(init)
      const id = reviewed()
      expect(footer()).toHaveTextContent('1 side chat in another version')
      view.jumpTo(id)
      await shown()
      expect(view.mode()).toBe('split-diff')
      expect(screen.getByTestId('card')).toHaveAttribute('data-side-chat-id', id)
      expect(toast.showInfoToast).toHaveBeenCalledOnce()
      expect(toast.showWarnToast).not.toHaveBeenCalled()
      expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
    })
  })

  describe('in a collapsed gap of a diff', () => {
    /** A file of 400 lines that differs only in `changedLine`. */
    const changeAt = (changedLine: number) => {
      const lines = Array.from({ length: 400 }, (_, index) => `line ${index + 1}`)
      versions[GitFileRef.HEAD] = `${lines.join('\n')}\n`
      working = `${lines.with(changedLine - 1, 'changed').join('\n')}\n`
    }
    /** Whether Pierre draws the row that shows the cards of a line. */
    const drawsSlot = (container: HTMLElement, name: string) =>
      container.querySelector('diffs-container')!.shadowRoot!.querySelector(`slot[name="${name}"]`) !== null

    it.each([
      ['before the change', 399, 'unified-diff', ReviewCommentSide.NEW, 'annotation-additions-200'],
      ['before the change', 399, 'split-diff', ReviewCommentSide.OLD, 'annotation-deletions-200'],
      ['after the change', 2, 'unified-diff', ReviewCommentSide.OLD, 'annotation-deletions-200'],
      ['after the change', 2, 'split-diff', ReviewCommentSide.NEW, 'annotation-additions-200'],
    ] as const)('shows the line of a chat %s on line %i in the %s view (side %i)', async (_name, changedLine, mode, side, slot) => {
      changeAt(changedLine)
      const { container } = await mount({ mode, diffBase: 'head-vs-working' })
      expect(container.querySelector('diffs-container')!.shadowRoot!.querySelector('[data-separator]')).not.toBeNull()
      // A chat that opens after the diff shows, as from Show in File.
      const id = open(diffSource({ line: 200, side }))
      await shown()
      expect(screen.getByTestId('card')).toHaveAttribute('data-side-chat-id', id)
      expect(drawsSlot(container, slot)).toBe(true)
      expect(footer()).not.toBeInTheDocument()
    })

    it('shows the lines again after the diff changes', async () => {
      changeAt(399)
      open(diffSource({ line: 100 }))
      open(diffSource({ line: 300 }))
      const view = await mount({ mode: 'unified-diff', diffBase: 'head-vs-working' })
      expect(drawsSlot(view.container, 'annotation-additions-100')).toBe(true)
      expect(drawsSlot(view.container, 'annotation-additions-300')).toBe(true)
      view.setMode('working')
      await shown()
      changeAt(2)
      view.setMode('split-diff')
      await shown()
      expect(drawsSlot(view.container, 'annotation-additions-100')).toBe(true)
      expect(drawsSlot(view.container, 'annotation-additions-300')).toBe(true)
    })

    it('draws the line before a jump scrolls to its card', async () => {
      changeAt(399)
      const id = open(diffSource({ line: 200, side: ReviewCommentSide.OLD }))
      const view = await mount({ diffBase: 'head-vs-working', holdsModes: true })
      const scrolled = spyOnCardScroll(() => drawsSlot(view.container, 'annotation-deletions-200'))
      view.jumpTo(id)
      view.setMode('unified-diff')
      await shown()
      expect(scrolled).toHaveBeenCalledExactlyOnceWith(id, true)
      expect(toast.showWarnToast).not.toHaveBeenCalled()
      expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
    })

    it.each(['unified-diff', 'split-diff'] as const)('shows the line in the %s view also without the highlighter', async (mode) => {
      vi.stubGlobal('Worker', undefined)
      try {
        changeAt(399)
        const id = open(diffSource({ line: 200 }))
        const { container } = await mount({ mode, diffBase: 'head-vs-working' })
        expect(container.querySelector('diffs-container')).toBeNull()
        expect(screen.getByTestId('card')).toHaveAttribute('data-side-chat-id', id)
        expect(footer()).not.toBeInTheDocument()
      }
      finally {
        vi.unstubAllGlobals()
      }
    })
  })
})
