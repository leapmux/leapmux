import type { Tab } from '~/stores/tab.types'
import type { SideChatsFixture } from '~/test-support/sideChats'
import { create } from '@bufbuild/protobuf'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SideChatSourceSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ReviewCommentAnchorSchema, ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { repoKey } from '~/stores/repoGit'
import { reviewBaseOf } from '~/stores/reviewBases'
import { deferred } from '~/test-support/async'
import { acceptQuestion, codeSource, selectionSource, sideChatsFixture, sideChatSnapshot } from '~/test-support/sideChats'
import { jumpToAttemptMessage, jumpToTerminal, showSideChatSource } from './anchorJumps'

const toast = vi.hoisted(() => ({ showWarnToast: vi.fn(), showWarnToastWithLoggedCause: vi.fn() }))
vi.mock('~/components/common/Toast', () => toast)

afterEach(() => vi.clearAllMocks())

describe('showSideChatSource', () => {
  let f: SideChatsFixture
  const jumpToAnchor = vi.fn()
  beforeEach(() => {
    f = sideChatsFixture()
  })
  afterEach(() => f.dispose())
  const cardsInFile = () => f.store.forFile('worker', () => true).map(chat => chat.id)
  const show = (id: string) => showSideChatSource(id, { sideChats: f.store, jumpToAnchor })
  const openInFile = () => f.store.open({ source: codeSource, placement: { kind: 'code' } })

  it.each([
    ['a saved chat', true],
    ['a chat whose first question has no answer of the Worker yet', false],
  ])('moves the card of %s from another workspace to the active one', async (_name, saved) => {
    const id = openInFile()
    f.store.setQuestion(id, 'Why?')
    f.store.ask(id)
    if (saved)
      await acceptQuestion(f)
    f.store.collapse(id, true)
    f.setWorkspaceId('ws-2')
    expect(cardsInFile()).toEqual([])

    show(id)
    expect(cardsInFile()).toEqual([id])
    expect(f.store.get(id)).toMatchObject({ saved, card: { workspaceId: 'ws-2', collapsed: false } })
    expect(jumpToAnchor).toHaveBeenCalledExactlyOnceWith(
      'worker',
      { anchor: codeSource.subject.value, repoRoot: '', branchName: '' },
      { kind: 'sideChat', id },
    )
  })

  it('gives a card to a chat that only the tab shows, after its source arrived', () => {
    f.store.observe('worker', 'saved')
    show('saved')
    expect(jumpToAnchor).not.toHaveBeenCalled()
    f.openWatches()[0]!.handlers.onEvent(sideChatSnapshot('saved', codeSource, { id: 'turn' }))
    show('saved')
    expect(cardsInFile()).toEqual(['saved'])
    expect(jumpToAnchor).toHaveBeenCalledOnce()
  })

  it('expands the card that is in the file already, also before the first question', () => {
    const id = openInFile()
    f.store.takeFocus(id)
    f.store.collapse(id, true)
    const { card } = f.store.get(id)!
    show(id)
    expect(f.store.get(id)).toMatchObject({ workerId: undefined, saved: false, card: { ...card, collapsed: false } })
  })

  it.each([
    ['chooses the base branch of a chat on old lines', ReviewCommentSide.OLD, '/old', 'refs/heads/release'],
    ['keeps the base branch for a chat on new lines, which show against each one', ReviewCommentSide.NEW, '/new', ''],
  ])('%s', (_name, side, workingDir, base) => {
    const source = create(SideChatSourceSchema, {
      workerId: 'worker',
      baseRef: 'refs/heads/release',
      subject: { case: 'anchor', value: create(ReviewCommentAnchorSchema, { target: { case: 'fileDiff', value: { filePath: 'a.go', workingDir, diffBase: 'merge-base-vs-working', side, newStartLine: 1, newEndLine: 1, oldStartLine: 1, oldEndLine: 1 } } }) },
    })
    show(f.store.open({ source, placement: { kind: 'code' } }))
    expect(reviewBaseOf(repoKey('worker', workingDir))).toBe(base)
  })

  it('does nothing for a chat about a selection without an anchor', () => {
    show(f.store.open({ source: selectionSource, placement: { kind: 'floating', anchor: undefined, dialog: undefined } }))
    expect(jumpToAnchor).not.toHaveBeenCalled()
  })
})

describe('jumpToAttemptMessage', () => {
  const live: Tab = { type: TabType.AGENT, id: 'now', workspaceId: 'ws', workerId: 'worker', workingDir: '/repo' }
  const message = { workerId: 'worker', agentId: 'before', seq: 7n, messageId: 'm7', kind: 'sideChat' as const }
  const setup = (resolveTab: (agentId: string) => Promise<Tab | undefined>) => ({
    resolveTab: vi.fn(resolveTab),
    showAttemptMessage: vi.fn(),
    isCurrent: vi.fn(() => true),
  })

  it('shows the message of an earlier attempt over the tab that the agent has now', async () => {
    const deps = setup(async () => live)
    await jumpToAttemptMessage(message, deps)
    expect(deps.resolveTab).toHaveBeenCalledExactlyOnceWith('before')
    expect(deps.showAttemptMessage).toHaveBeenCalledExactlyOnceWith(live, { agentId: 'before', workerId: 'worker', targetSeq: 7n, targetMessageId: 'm7' })
    expect(toast.showWarnToast).not.toHaveBeenCalled()
  })

  it.each([
    ['comment', undefined, 'The agent tab for this comment is no longer open.'],
    ['sideChat', undefined, 'The agent tab for this side chat is no longer open.'],
    ['comment', { ...live, id: 'before' }, 'The agent tab for this comment is no longer open.'],
  ] as const)('says that the agent of a %s has no tab here', async (kind, tab, text) => {
    const deps = setup(async () => tab)
    await jumpToAttemptMessage({ ...message, kind }, deps)
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith(text)
    expect(deps.showAttemptMessage).not.toHaveBeenCalled()
  })

  it.each([['finds the tab', live], ['finds nothing', undefined]])('stays quiet after another jump when the Hub %s', async (_name, tab) => {
    const reply = deferred<Tab | undefined>()
    const deps = setup(() => reply.promise)
    const done = jumpToAttemptMessage(message, deps)
    deps.isCurrent.mockReturnValue(false)
    reply.resolve(tab)
    await done
    expect(deps.showAttemptMessage).not.toHaveBeenCalled()
    expect(toast.showWarnToast).not.toHaveBeenCalled()
  })
})

describe('jumpToTerminal', () => {
  const agentTab: Tab = { type: TabType.AGENT, id: 'a1', workspaceId: 'ws', workerId: 'worker', workingDir: '/repo' }
  const terminalTab: Tab = { type: TabType.TERMINAL, id: 't1', workspaceId: 'ws', workerId: 'worker', workingDir: '/repo' }
  const setup = (findTabOfTerminal: (terminalId: string, key: { workerId: string, workingDir: string }) => Promise<Tab | undefined>) => ({
    tabView: { getById: (type: TabType, id: string) => type === TabType.TERMINAL && id === 't1' ? terminalTab : undefined },
    quakeStore: { findTabOfTerminal: vi.fn(findTabOfTerminal), open: vi.fn(async () => {}) },
    revealTab: vi.fn(),
    isCurrent: vi.fn(() => true),
  })
  const quake = { workerId: 'worker', terminalId: 'quake-1', workingDir: '/repo', kind: 'comment' as const }

  it('selects a terminal tab at once, and asks nobody', () => {
    const deps = setup(async () => undefined)
    void jumpToTerminal({ ...quake, terminalId: 't1' }, deps)
    expect(deps.revealTab).toHaveBeenCalledExactlyOnceWith(terminalTab)
    expect(deps.quakeStore.findTabOfTerminal).not.toHaveBeenCalled()
    expect(deps.quakeStore.open).not.toHaveBeenCalled()
  })

  it('opens the Quake panel over a tab of its folder', async () => {
    const deps = setup(async () => agentTab)
    await jumpToTerminal(quake, deps)
    expect(deps.quakeStore.findTabOfTerminal).toHaveBeenCalledExactlyOnceWith('quake-1', { workerId: 'worker', workingDir: '/repo' })
    expect(deps.revealTab).toHaveBeenCalledExactlyOnceWith(agentTab)
    expect(deps.quakeStore.open).toHaveBeenCalledExactlyOnceWith(agentTab)
    expect(toast.showWarnToast).not.toHaveBeenCalled()
  })

  it.each([
    ['comment', 'The terminal for this comment is no longer open.'],
    ['sideChat', 'The terminal for this side chat is no longer open.'],
  ] as const)('says that the terminal of a %s is closed', async (kind, message) => {
    const deps = setup(async () => undefined)
    await jumpToTerminal({ ...quake, kind }, deps)
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith(message)
    expect(deps.revealTab).not.toHaveBeenCalled()
  })

  it('does not say that a terminal is closed when the Worker does not answer', async () => {
    const offline = new Error('offline')
    const deps = setup(async () => {
      throw offline
    })
    await jumpToTerminal(quake, deps)
    expect(toast.showWarnToastWithLoggedCause).toHaveBeenCalledExactlyOnceWith('Could not find out whether the terminal is still open. Try again.', offline)
    expect(toast.showWarnToast).not.toHaveBeenCalled()
  })

  it.each([
    ['finds the tab', (reply: ReturnType<typeof deferred<Tab | undefined>>) => reply.resolve(agentTab)],
    ['finds nothing', (reply: ReturnType<typeof deferred<Tab | undefined>>) => reply.resolve(undefined)],
    ['fails', (reply: ReturnType<typeof deferred<Tab | undefined>>) => reply.reject(new Error('offline'))],
  ])('stays quiet after another jump when the Worker %s', async (_name, answer) => {
    const reply = deferred<Tab | undefined>()
    const deps = setup(() => reply.promise)
    const done = jumpToTerminal(quake, deps)
    deps.isCurrent.mockReturnValue(false)
    answer(reply)
    await done
    expect(deps.revealTab).not.toHaveBeenCalled()
    expect(deps.quakeStore.open).not.toHaveBeenCalled()
    expect(toast.showWarnToast).not.toHaveBeenCalled()
    expect(toast.showWarnToastWithLoggedCause).not.toHaveBeenCalled()
  })
})
