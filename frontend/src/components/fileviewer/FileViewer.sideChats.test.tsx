import type { FileReviewJump } from '~/components/review/reviewJump'
import type { SideChatHost } from '~/components/sidechat/sideChatHost'
import type { FileDiffBase, FileViewMode } from '~/stores/tab.types'
import type { SideChatsFixture } from '~/test-support/sideChats'
import { create } from '@bufbuild/protobuf'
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
import { ChannelError } from '~/lib/channelError'
import { SideChatsContext } from '~/stores/sideChats.store'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { fakeFileReview } from '~/test-support/fileReview'
import { acceptQuestion, sideChatDelta, sideChatsFixture, sideChatSnapshot } from '~/test-support/sideChats'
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
  NO_SIDE_CHAT_AGENT: '',
  SideChatCard: (props: { chatId: string, variant: string }) => <div data-testid="card" data-side-chat-id={props.chatId} data-variant={props.variant} />,
}))

const RELEASE = 'refs/heads/release/1.4'
const encode = (text: string) => new TextEncoder().encode(text)
const tick = () => vi.advanceTimersByTimeAsync(0)
async function shown() {
  await tick()
  await settleWorkerReplies()
  await tick()
}

describe('side chats in a file', () => {
  let f: SideChatsFixture
  let working: string
  const versions: Partial<Record<GitFileRef, string>> = {}
  const host = { openInTab: vi.fn(), showSource: vi.fn(), workers: () => [], isWorkspaceArchived: () => false, isActiveWorkspaceArchived: () => false } satisfies SideChatHost

  beforeEach(() => {
    vi.useFakeTimers()
    f = sideChatsFixture()
    working = 'one\ntwo\nthree\n'
    versions[GitFileRef.HEAD] = 'one\nhead\nthree\n'
    versions[GitFileRef.MERGE_BASE] = 'one\nbase\nthree\n'
    vi.mocked(workerFile.readFile).mockImplementation(async (_, { limit }) => create(ReadFileResponseSchema, {
      previewSha256: sha256(encode(working)),
      content: encode(working).slice(0, Number(limit)),
      totalSize: BigInt(working.length),
      modTime: '2026-01-01T00:00:00Z',
    }))
    vi.mocked(workerFile.statFile).mockImplementation(async () => create(StatFileResponseSchema, { info: { size: BigInt(working.length), modTime: '2026-01-01T00:00:00Z' } }))
    vi.mocked(workerGit.readGitFile).mockImplementation(async (_, { ref }) => {
      const text = versions[ref!]
      if (text === undefined)
        throw new ChannelError('rpc', 'missing', { code: 5 })
      return create(ReadGitFileResponseSchema, { exists: true, blobOid: String(ref).repeat(40), totalSize: BigInt(text.length), content: encode(text) })
    })
  })
  afterEach(() => {
    cleanup()
    f.dispose()
    vi.useRealTimers()
    vi.clearAllMocks()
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

  async function mount(init: { mode?: FileViewMode, diffBase?: FileDiffBase, baseRef?: string } = {}) {
    const [mode, setMode] = createSignal<FileViewMode>(init.mode ?? 'working')
    const [jump, setJump] = createSignal<FileReviewJump>()
    const [baseRef, setBaseRef] = createSignal(init.baseRef)
    const consumed = vi.fn()
    const view = render(() => (
      <SideChatHostContext.Provider value={host}>
        <SideChatsContext.Provider value={f.store}>
          <FileViewer
            workerId="worker"
            filePath="/repo/notes.txt"
            rootPath="/repo"
            selectionCheckout="/repo"
            fileViewMode={mode()}
            {...(init.diffBase ? { fileDiffBase: init.diffBase } : {})}
            baseRef={baseRef()}
            gitFileStatus={null}
            review={fakeFileReview().review}
            reviewJump={jump()}
            onReviewJumpConsumed={consumed}
            onFileViewModeChange={setMode}
          />
        </SideChatsContext.Provider>
      </SideChatHostContext.Provider>
    ))
    await shown()
    const jumpTo = (chatId: string) => setJump(previous => ({
      target: { kind: 'sideChat', id: chatId, anchor: sideChatAnchor(f.store.get(chatId)?.source) },
      nonce: (previous?.nonce ?? 0) + 1,
    }))
    return { ...view, setMode, setBaseRef, jumpTo, consumed }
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

  it('tells a missing line from a line past the part that the viewer reads', async () => {
    open(linesSource({ line: 400_000 }))
    await mount()
    expect(footer()).toHaveTextContent('1 side chat in another version')
    cleanup()
    working = 'x\n'.repeat(700_000)
    await mount()
    expect(footer()).toHaveTextContent('1 side chat past the shown part')
  })

  it('counts a chat on a diff without hunks', async () => {
    open(diffSource())
    versions[GitFileRef.HEAD] = working
    await mount({ mode: 'unified-diff', diffBase: 'head-vs-working' })
    expect(footer()).toHaveTextContent('1 side chat in another version')
  })

  it('shows a chat on a merge base only against its own base branch', async () => {
    open(diffSource({ diffBase: 'merge-base-vs-working', baseRef: RELEASE }))
    const view = await mount({ mode: 'unified-diff', diffBase: 'merge-base-vs-working' })
    expect(footer()).toHaveTextContent('1 side chat in another version')
    view.setBaseRef(RELEASE)
    await shown()
    expect(screen.getByTestId('card')).toBeInTheDocument()
    expect(footer()).not.toBeInTheDocument()
  })

  it('scrolls to the card of a jump after the view shows its version', async () => {
    const scrolled = vi.fn()
    vi.spyOn(Element.prototype, 'scrollIntoView').mockImplementation(function (this: Element) {
      scrolled(this.getAttribute('data-side-chat-id'))
    })
    const id = open(linesSource({ diffBase: 'head' }))
    const view = await mount()
    view.jumpTo(id)
    await shown()
    // The mode of the jump did not arrive yet.
    expect(view.consumed).not.toHaveBeenCalled()
    view.setMode('head')
    await shown()
    expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
    expect(scrolled).toHaveBeenCalledWith(id)
    expect(toast.showWarnToast).not.toHaveBeenCalled()
  })

  it('says that the version is gone when a jump finds no place for the card', async () => {
    const id = open(diffSource({ diffBase: 'merge-base-vs-working', baseRef: RELEASE }))
    // Somebody deleted the base branch, so the viewer shows the default one.
    const view = await mount({ mode: 'unified-diff', diffBase: 'merge-base-vs-working' })
    view.jumpTo(id)
    await shown()
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('This version of the file is no longer available.')
    expect(view.consumed).toHaveBeenCalledExactlyOnceWith(1)
  })
})
