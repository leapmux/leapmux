import type { SideChatSurface } from './sideChatStarter'
import type { SelectionSideChat } from '~/components/common/selectionSideChat'
import type { SideChatsFixture } from '~/test-support/sideChats'
import { create } from '@bufbuild/protobuf'
import { cleanup, render } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SideChatSourceKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { ReviewCommentAnchorSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { SideChatsContext } from '~/stores/sideChats.store'
import { sideChatsFixture } from '~/test-support/sideChats'
import { SideChatHostContext } from './sideChatHost'
import { SIDE_CHAT_EXCERPT_MAX_BYTES, sideChatSourceOf, useSideChatStarter } from './sideChatStarter'

const surface: SideChatSurface = { workerId: () => 'worker', label: () => 'src/backoff.go' }
const fileLines = create(ReviewCommentAnchorSchema, { target: { case: 'fileLines', value: { filePath: 'src/backoff.go', startLine: 1, endLine: 2 } } })
const fileQuote = (quoteExact: string) => create(ReviewCommentAnchorSchema, { target: { case: 'fileQuote', value: { filePath: 'notes.md', quoteExact } } })

describe('sideChatSourceOf', () => {
  it('describes a selection without an anchor by the label of its surface', () => {
    expect(sideChatSourceOf(surface, { excerpt: 'text' })).toMatchObject({
      subject: { case: 'unanchored', value: { kind: SideChatSourceKind.SELECTION, label: 'src/backoff.go' } },
      workerId: 'worker',
      excerpt: 'text',
      excerptTruncated: false,
      baseRef: '',
    })
    expect(sideChatSourceOf({ ...surface, kind: SideChatSourceKind.GOAL }, { excerpt: 'text' }).subject)
      .toMatchObject({ value: { kind: SideChatSourceKind.GOAL } })
  })

  it('keeps the anchor and the base branch of a file', () => {
    const source = sideChatSourceOf({ ...surface, baseRef: () => 'origin/main' }, { anchor: fileLines, excerpt: 'text' })
    expect(source.baseRef).toBe('origin/main')
    expect(source.subject).toMatchObject({ case: 'anchor', value: { target: { case: 'fileLines', value: { startLine: 1, endLine: 2 } } } })
  })

  it('cuts a long excerpt and a long quote, and leaves the anchor of the caller alone', () => {
    const long = 'x'.repeat(SIDE_CHAT_EXCERPT_MAX_BYTES + 1)
    const anchor = fileQuote(long)
    const source = sideChatSourceOf(surface, { anchor, excerpt: long })
    expect(source.excerpt).toHaveLength(SIDE_CHAT_EXCERPT_MAX_BYTES)
    expect(source.excerptTruncated).toBe(true)
    const quoteOf = (value: unknown) => (value as { target: { value: { quoteExact: string } } }).target.value.quoteExact
    expect(quoteOf(source.subject.value)).toHaveLength(SIDE_CHAT_EXCERPT_MAX_BYTES)
    expect(quoteOf(anchor)).toHaveLength(SIDE_CHAT_EXCERPT_MAX_BYTES + 1)
  })
})

describe('useSideChatStarter', () => {
  let f: SideChatsFixture
  beforeEach(() => {
    f = sideChatsFixture()
  })
  afterEach(() => {
    cleanup()
    f.dispose()
  })

  function starterOf(over: Partial<SideChatSurface> = {}, archived = false): SelectionSideChat | undefined {
    let starter: (() => SelectionSideChat | undefined) | undefined
    const Probe = () => {
      starter = useSideChatStarter({ ...surface, ...over })
      return null
    }
    const host = { openInTab: vi.fn(), showSource: vi.fn(), workers: () => [], isWorkspaceArchived: () => archived, isActiveWorkspaceArchived: () => archived }
    render(() => (
      <SideChatHostContext.Provider value={host}>
        <SideChatsContext.Provider value={f.store}><Probe /></SideChatsContext.Provider>
      </SideChatHostContext.Provider>
    ))
    return starter!()
  }
  const rect = new DOMRect(1, 2, 3, 4)
  const element = document.createElement('p')

  it.each([
    ['lines of a file viewer', true, fileLines, 'code'],
    ['rendered text of a file viewer', true, fileQuote('text'), 'floating'],
    ['a selection of a file viewer without an anchor', true, undefined, 'floating'],
    ['lines on a surface without inline cards', false, fileLines, 'floating'],
  ] as const)('places the card for %s', (_name, inline, anchor, kind) => {
    expect(starterOf({ inline })!.start({ anchor, excerpt: 'text', rect, element })).toBe(true)
    expect(f.store.forFile('worker', () => true)).toHaveLength(kind === 'code' ? 1 : 0)
    expect(f.store.floating().map(({ card }) => card?.placement)).toEqual(kind === 'code' ? [] : [{ kind, anchor: { selection: rect }, dialog: undefined }])
  })

  it('keeps the surroundings of the selection for the place of the card', () => {
    const content = new DOMRect(0, 0, 100, 50)
    const surroundings = vi.fn(() => ({ content, bottomLimit: 700 }))
    starterOf({ surroundings })!.start({ anchor: fileLines, excerpt: 'text', rect, element })
    expect(surroundings).toHaveBeenCalledWith(fileLines)
    expect(f.store.floating()[0]?.card?.placement).toMatchObject({ anchor: { selection: rect, content, bottomLimit: 700 } })
  })

  it('opens inside the open dialog of the selection, with the typed text unsent', () => {
    const dialog = document.createElement('dialog')
    dialog.setAttribute('open', '')
    const inside = dialog.appendChild(document.createElement('p'))
    starterOf()!.start({ excerpt: 'text', rect, element: inside, question: 'Why?' })
    expect(f.store.floating()[0]).toMatchObject({ question: 'Why?', card: { placement: { dialog } } })
    expect(f.ask).not.toHaveBeenCalled()
  })

  it('starts nothing without an agent or in an archived workspace, and says why', () => {
    const archived = starterOf({}, true)!
    expect(archived.disabledReason()).toBe('Unarchive this workspace to ask.')
    expect(archived.start({ excerpt: 'text', rect, element })).toBe(false)
    f.resolve.mockReturnValue(undefined)
    const alone = starterOf()!
    expect(alone.disabledReason()).toBe('No agent on this Worker can answer side chats.')
    expect(alone.start({ excerpt: 'text', rect, element })).toBe(false)
    expect(f.store.floating()).toHaveLength(0)
  })

  it('is absent for a surface without a Worker', () => {
    expect(starterOf({ workerId: () => undefined })).toBeUndefined()
  })
})
