import type { MessageInitShape } from '@bufbuild/protobuf'
import type { FileSideChat } from './fileCards'
import type { ShownVersionDiff } from './versionDiff'
import type { SelectionCommentTarget } from '~/components/common/selectionComment'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import { create } from '@bufbuild/protobuf'
import { render, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { computedPatchDiff } from '~/components/chat/diff/diffCompute'
import { createRenderReadinessScope } from '~/components/chat/renderReadiness'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { ReviewCommentAnchorSchema, ReviewCommentSide, ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { resetPierreWorkerPoolForTests } from '~/lib/pierreWorkerPool'
import { _resetSyntaxThemeForTests, setSyntaxTheme } from '~/lib/syntaxThemeStore'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { SideChatsContext } from '~/stores/sideChats.store'
import { createUnsavedComment } from '~/stores/unsavedComments'
import { holdWorkerReplies, settleWorkerReplies } from '~/test-support/fakeWorker'
import { fakeDraftCommentsStore, fileViewerComments } from '~/test-support/fileReview'
import { composedTextContent, queryComposed } from '~/test-support/shadowDomQueries'
import { sideChatsFixture } from '~/test-support/sideChats'
import { FileViewerCommentsContext } from './fileViewerComments'
import { VersionDiffView } from './VersionDiffView'
import { versionDiffMounting } from './VersionDiffView.css'

afterEach(() => {
  vi.unstubAllGlobals()
  resetPierreWorkerPoolForTests()
  _resetSyntaxThemeForTests()
})

function makeShownDiff(oldLine: string, newLine: string): ShownVersionDiff {
  return {
    diff: computedPatchDiff({
      kind: 'hunks',
      hunks: [
        {
          oldStart: 1,
          oldLines: 1,
          newStart: 1,
          newLines: 1,
          lines: [`-${oldLine}`, `+${newLine}`],
        },
      ],
    }),
    originalFile: `${oldLine}\n`,
    stopsAtCut: false,
  }
}

describe('VersionDiffView', () => {
  it('keeps the wrapper visible without versionDiffMounting during an in-place diff replacement', async () => {
    const scope = createRenderReadinessScope()
    let measurableEvents = 0
    const [shown, setShown] = createSignal<ShownVersionDiff>(makeShownDiff('const a = 1', 'const a = 2'))

    const { container } = render(() => {
      scope.onMeasurable(() => {
        measurableEvents += 1
      })
      return (
        <VersionDiffView
          shown={shown()}
          view="unified"
          filePath="example.ts"
          readLimit={1024}
          readiness={scope}
        />
      )
    })

    await settleWorkerReplies()
    await waitFor(() => {
      expect(scope.pending()).toBe(false)
      expect(scope.measurable()).toBe(true)
      expect(queryComposed(container, 'diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })
    const wrapper = container.firstElementChild as HTMLElement
    expect(wrapper.hasAttribute('aria-busy')).toBe(false)
    expect(wrapper.classList.contains(versionDiffMounting)).toBe(false)
    const countBeforeReplace = measurableEvents

    const held = holdWorkerReplies('lib/pierreDiffsWorker.ts')
    setShown(makeShownDiff('const a = 1', 'const a = 999'))

    expect(scope.pending()).toBe(false)
    expect(scope.replacing()).toBe(true)
    expect(scope.measurable()).toBe(false)
    expect(wrapper.hasAttribute('aria-busy')).toBe(false)
    expect(wrapper.classList.contains(versionDiffMounting)).toBe(false)
    expect(composedTextContent(container)).toContain('const a = 2')

    await held.release()
    await settleWorkerReplies()
    await waitFor(() => {
      expect(composedTextContent(container)).toContain('const a = 999')
      expect(scope.replacing()).toBe(false)
      expect(scope.measurable()).toBe(true)
    })
    expect(measurableEvents).toBeGreaterThan(countBeforeReplace)
  })

  it('mounts direct Light-DOM annotation slots on diffs-container, preserves slot identity across sibling updates, and clears slots when empty', async () => {
    const scope = createRenderReadinessScope()
    const makeComment = (id: string, body: string, side: ReviewCommentSide): ReviewDraftComment =>
      create(ReviewDraftCommentSchema, {
        id,
        workspaceId: 'ws-1',
        body,
        anchor: {
          target: {
            case: 'fileDiff',
            value: {
              filePath: 'example.ts',
              workingDir: '/repo',
              diffBase: 'merge-base-vs-working',
              side,
              oldStartLine: side === ReviewCommentSide.NEW ? 0 : 1,
              oldEndLine: side === ReviewCommentSide.NEW ? 0 : 1,
              newStartLine: side === ReviewCommentSide.OLD ? 0 : 1,
              newEndLine: side === ReviewCommentSide.OLD ? 0 : 1,
            },
          },
        },
      })

    const [drafts, setDrafts] = createSignal<ReviewDraftComment[]>([
      makeComment('c-1', 'First inline comment', ReviewCommentSide.BOTH),
    ])

    const { container } = render(() => (
      <FileViewerCommentsContext.Provider value={fileViewerComments('merge-base-vs-working', { comments: drafts })}>
        <VersionDiffView
          shown={makeShownDiff('const a = 1', 'const a = 2')}
          view="unified"
          filePath="example.ts"
          readLimit={1024}
          readiness={scope}
        />
      </FileViewerCommentsContext.Provider>
    ))

    await settleWorkerReplies()
    await waitFor(() => {
      expect(queryComposed(container, 'diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })

    const host = container.querySelector('diffs-container')!
    const slotEl = host.querySelector<HTMLElement>(':scope > div[slot="annotation-additions-1"]')
    expect(slotEl).not.toBeNull()
    expect(slotEl).toHaveAttribute('data-annotation-slot', '')
    expect(slotEl).toHaveAttribute('data-inline-comment-overlay', '')
    expect(slotEl).toHaveAttribute('data-selection-skip', '')
    expect(slotEl).toHaveAttribute('data-no-tap-select', '')
    expect(slotEl!.textContent).toContain('First inline comment')
    expect(host.shadowRoot?.querySelector('slot[name="annotation-additions-1"]')).not.toBeNull()

    // Adding a sibling comment on the same slot keeps the Light-DOM slot node mounted (preserving editor focus).
    setDrafts([
      makeComment('c-1', 'First inline comment', ReviewCommentSide.BOTH),
      makeComment('c-2', 'Second sibling comment', ReviewCommentSide.NEW),
    ])
    await waitFor(() => {
      expect(slotEl!.textContent).toContain('Second sibling comment')
    })
    expect(host.querySelector(':scope > div[slot="annotation-additions-1"]')).toBe(slotEl)

    // Clearing all comments passes `lineAnnotations: []` and removes both the Light-DOM slot and Shadow DOM <slot>.
    setDrafts([])
    await settleWorkerReplies()
    await waitFor(() => {
      expect(host.querySelector(':scope > div[slot="annotation-additions-1"]')).toBeNull()
      expect(host.shadowRoot?.querySelector('slot[name="annotation-additions-1"]')).toBeNull()
    })
  })

  it('preserves an open DraftCommentEditor DOM node and focus across sibling draft updates and syntax refreshes', async () => {
    const scope = createRenderReadinessScope()
    const makeComment = (id: string, body: string): ReviewDraftComment =>
      create(ReviewDraftCommentSchema, {
        id,
        workspaceId: 'ws-1',
        body,
        anchor: {
          target: {
            case: 'fileDiff',
            value: {
              filePath: 'example.ts',
              workingDir: '/repo',
              diffBase: 'merge-base-vs-working',
              side: ReviewCommentSide.NEW,
              oldStartLine: 0,
              oldEndLine: 0,
              newStartLine: 1,
              newEndLine: 1,
            },
          },
        },
      })

    const [drafts, setDrafts] = createSignal<ReviewDraftComment[]>([])
    const newComment = createUnsavedComment<SelectionCommentTarget>()
    newComment.open({
      anchor: create(ReviewCommentAnchorSchema, {
        target: {
          case: 'fileDiff',
          value: {
            filePath: 'example.ts',
            workingDir: '/repo',
            diffBase: 'merge-base-vs-working',
            side: ReviewCommentSide.NEW,
            newStartLine: 1,
            newEndLine: 1,
          },
        },
      }),
      quotedHunk: '+const a = 2',
    } as SelectionCommentTarget, { body: 'Draft note' })

    const { container } = render(() => (
      <PreferencesProvider>
        <FileViewerCommentsContext.Provider value={fileViewerComments('merge-base-vs-working', { comments: drafts, newComment })}>
          <VersionDiffView
            shown={makeShownDiff('const a = 1', 'const a = 2')}
            view="unified"
            filePath="example.ts"
            readLimit={1024}
            readiness={scope}
          />
        </FileViewerCommentsContext.Provider>
      </PreferencesProvider>
    ))

    await settleWorkerReplies()
    await waitFor(() => {
      expect(queryComposed(container, 'diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })

    const host = container.querySelector('diffs-container')!
    const slotEl = host.querySelector<HTMLElement>(':scope > div[slot="annotation-additions-1"]')!
    const editorEl = slotEl.querySelector<HTMLElement>('[data-testid="draft-comment-editor"]')!
    expect(editorEl).not.toBeNull()

    // Focus a control inside the mounted DraftCommentEditor so we can assert focus preservation.
    const focusable = editorEl.querySelector<HTMLElement>('[contenteditable="true"], textarea, button')!
    focusable.focus()
    expect(document.activeElement).toBe(focusable)

    // 1. Add a sibling draft comment on the exact same slot.
    setDrafts([makeComment('c-sib', 'Sibling comment on same line')])
    await waitFor(() => {
      expect(slotEl.textContent).toContain('Sibling comment on same line')
    })
    expect(host.querySelector(':scope > div[slot="annotation-additions-1"]')).toBe(slotEl)
    expect(slotEl.querySelector('[data-testid="draft-comment-editor"]')).toBe(editorEl)
    expect(document.activeElement).toBe(focusable)

    // 2. Trigger a Pierre syntax theme refresh.
    await setSyntaxTheme({
      pair: { light: 'github-light', dark: 'github-dark' },
      variant: { id: 'default-dark', polarity: 'dark' },
    })
    await settleWorkerReplies()
    await waitFor(() => {
      expect(queryComposed(container, 'diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })
    expect(host.querySelector(':scope > div[slot="annotation-additions-1"]')).toBe(slotEl)
    expect(slotEl.querySelector('[data-testid="draft-comment-editor"]')).toBe(editorEl)
    expect(document.activeElement).toBe(focusable)

    // 3. A save closes the editor while a saved comment stays in the slot. The editor must go away without an error.
    expect(await newComment.run(async () => {}, 'Failed.')).toBe(true)
    await waitFor(() => {
      expect(slotEl.querySelector('[data-testid="draft-comment-editor"]')).toBeNull()
    })
    expect(slotEl.textContent).toContain('Sibling comment on same line')
  })

  it('renders inline comment annotations in PlainDiffBody fallback with isolation attributes when Worker is unavailable', () => {
    vi.stubGlobal('Worker', undefined)
    const scope = createRenderReadinessScope()
    const comment = create(ReviewDraftCommentSchema, {
      id: 'c-plain-diff',
      workspaceId: 'ws-1',
      body: 'Plain fallback diff note.',
      anchor: {
        target: {
          case: 'fileDiff',
          value: {
            filePath: 'example.ts',
            workingDir: '/repo',
            diffBase: 'merge-base-vs-working',
            side: ReviewCommentSide.NEW,
            oldStartLine: 0,
            oldEndLine: 0,
            newStartLine: 1,
            newEndLine: 1,
          },
        },
      },
    })

    const { container } = render(() => (
      <PreferencesProvider>
        <FileViewerCommentsContext.Provider value={fileViewerComments('merge-base-vs-working', { comments: () => [comment] })}>
          <VersionDiffView
            shown={makeShownDiff('const a = 1', 'const a = 2')}
            view="unified"
            filePath="example.ts"
            readLimit={1024}
            readiness={scope}
          />
        </FileViewerCommentsContext.Provider>
      </PreferencesProvider>
    ))

    expect(container.querySelector('[data-plain-diff-type="unified"]')).not.toBeNull()
    expect(container.querySelector('diffs-container')).toBeNull()
    const slotRow = container.querySelector<HTMLElement>('[data-annotation-slot]')
    expect(slotRow).not.toBeNull()
    expect(slotRow).toHaveAttribute('data-inline-comment-overlay', '')
    expect(slotRow).toHaveAttribute('data-selection-skip', '')
    expect(slotRow).toHaveAttribute('data-no-tap-select', '')
    expect(slotRow!.textContent).toContain('New 1')
  })

  it('reports anchor-moved state for out-of-range or reverted diffs while respecting diffBase and stopsAtCut guards', () => {
    const scope = createRenderReadinessScope()
    const reportOverlayAnchors = vi.fn()
    const clearOverlayAnchors = vi.fn()
    const store = fakeDraftCommentsStore({ reportOverlayAnchors, clearOverlayAnchors })

    const makeDiffDraft = (id: string, diffBase: string, newLine: number) => create(ReviewDraftCommentSchema, {
      id,
      workspaceId: 'ws-1',
      body: id,
      anchor: {
        target: {
          case: 'fileDiff',
          value: {
            filePath: 'example.ts',
            workingDir: '/repo',
            diffBase,
            side: ReviewCommentSide.NEW,
            newStartLine: newLine,
            newEndLine: newLine,
          },
        },
      },
    })

    const inRange = makeDiffDraft('c-ok', 'merge-base-vs-working', 1)
    const missingLine = makeDiffDraft('c-oob', 'merge-base-vs-working', 42)
    const otherBase = makeDiffDraft('c-other', 'head-vs-staged', 42)

    const [shown, setShown] = createSignal<ShownVersionDiff>(makeShownDiff('const a = 1', 'const a = 2'))
    const view = render(() => (
      <DraftCommentsContext.Provider value={store}>
        <FileViewerCommentsContext.Provider
          value={fileViewerComments('merge-base-vs-working', { comments: () => [inRange, missingLine, otherBase] })}
        >
          <VersionDiffView
            shown={shown()}
            view="unified"
            filePath="example.ts"
            readLimit={1024}
            readiness={scope}
          />
        </FileViewerCommentsContext.Provider>
      </DraftCommentsContext.Provider>
    ))

    const firstReport = reportOverlayAnchors.mock.lastCall?.[1] as Map<string, boolean>
    expect(firstReport.get('c-ok')).toBe(false)
    expect(firstReport.get('c-oob')).toBe(true)
    expect(firstReport.has('c-other')).toBe(false)

    // Reverted equal-versions diff marks all matching fileDiff comments moved.
    setShown({
      diff: computedPatchDiff({ kind: 'hunks', hunks: [] }),
      originalFile: 'const a = 1',
      stopsAtCut: false,
    })
    const emptyReport = reportOverlayAnchors.mock.lastCall?.[1] as Map<string, boolean>
    expect(emptyReport.get('c-ok')).toBe(true)
    expect(emptyReport.get('c-oob')).toBe(true)
    expect(emptyReport.has('c-other')).toBe(false)

    // Truncated diff omits lines past the cut instead of reporting false positives.
    setShown({ ...makeShownDiff('const a = 1', 'const a = 2'), stopsAtCut: true })
    const truncatedReport = reportOverlayAnchors.mock.lastCall?.[1] as Map<string, boolean>
    expect(truncatedReport.get('c-ok')).toBe(false)
    expect(truncatedReport.has('c-oob')).toBe(false)

    view.unmount()
    expect(clearOverlayAnchors).toHaveBeenCalledOnce()
  })

  describe('a comment on lines whose text changed', () => {
    const on = (side: ReviewCommentSide, quotedHunk: string, lines: { old?: [number, number], new?: [number, number] }) => create(ReviewDraftCommentSchema, {
      id: 'c-1',
      workspaceId: 'ws-1',
      body: 'A note',
      quotedHunk,
      anchor: { target: { case: 'fileDiff', value: {
        filePath: 'a.ts',
        workingDir: '/repo',
        diffBase: 'head-vs-working',
        side,
        ...(lines.old ? { oldStartLine: lines.old[0], oldEndLine: lines.old[1] } : {}),
        ...(lines.new ? { newStartLine: lines.new[0], newEndLine: lines.new[1] } : {}),
      } } },
    })
    // Line 1 and line 3 are equal. Line 2 is `old` on the left and `new` on the right.
    const shownLines = (first: string, old: string, added: string): ShownVersionDiff => ({
      diff: computedPatchDiff({ kind: 'hunks', hunks: [{ oldStart: 1, oldLines: 3, newStart: 1, newLines: 3, lines: [` ${first}`, `-${old}`, `+${added}`, ' end'] }] }),
      originalFile: `${first}\n${old}\nend\n`,
      stopsAtCut: false,
    })
    function mount(comment: ReviewDraftComment, initial: ShownVersionDiff) {
      const reportOverlayAnchors = vi.fn()
      const reportCards = vi.fn()
      const [shown, setShown] = createSignal(initial)
      vi.stubGlobal('Worker', undefined)
      const { container } = render(() => (
        <DraftCommentsContext.Provider value={fakeDraftCommentsStore({ reportOverlayAnchors })}>
          <FileViewerCommentsContext.Provider value={{ ...fileViewerComments('head-vs-working', { comments: () => [comment] }), reportCards }}>
            <VersionDiffView shown={shown()} view="unified" filePath="a.ts" readLimit={1024} readiness={createRenderReadinessScope()} />
          </FileViewerCommentsContext.Provider>
        </DraftCommentsContext.Provider>
      ))
      return {
        setShown,
        card: () => container.querySelector('[data-comment-id="c-1"]'),
        badge: () => container.querySelector('[data-testid="anchor-moved"]'),
        place: () => reportCards.mock.lastCall![1].get('comment:c-1') as string | undefined,
        movedInDrafts: () => reportOverlayAnchors.mock.lastCall![1].get('c-1') as boolean | undefined,
      }
    }

    it.each([
      ['the left side', on(ReviewCommentSide.OLD, 'first\nold', { old: [1, 2] }), shownLines('first', 'other', 'new')],
      ['the right side', on(ReviewCommentSide.NEW, 'new', { new: [2, 2] }), shownLines('first', 'old', 'other')],
      ['the left side of a patch', on(ReviewCommentSide.BOTH, ' first\n-old\n+new', { old: [1, 2], new: [1, 2] }), shownLines('first', 'other', 'new')],
      ['the right side of a patch', on(ReviewCommentSide.BOTH, ' first\n-old\n+new', { old: [1, 2], new: [1, 2] }), shownLines('first', 'old', 'other')],
    ])('keeps the card with a badge after a change of %s', (_name, comment, changed) => {
      const view = mount(comment, shownLines('first', 'old', 'new'))
      expect(view.card()).toBeInTheDocument()
      expect(view.badge()).toBeNull()
      expect(view.movedInDrafts()).toBe(false)
      view.setShown(changed)
      expect(view.place()).toBe('moved')
      expect(view.movedInDrafts()).toBe(true)
      expect(view.card()).toContainElement(view.badge() as HTMLElement)
      view.setShown(shownLines('first', 'old', 'new'))
      expect(view.badge()).toBeNull()
    })

    it('leaves the card alone when only the other side changes', () => {
      const left = mount(on(ReviewCommentSide.OLD, 'old', { old: [2, 2] }), shownLines('first', 'old', 'new'))
      left.setShown(shownLines('first', 'old', 'other'))
      expect(left.place()).toBe('placed')
    })

    it('shows a badge when the left version of a patch lost its lines, unless the read of it is cut', () => {
      // The right version still has line 2, where the card stands. The left one has three lines.
      const view = mount(on(ReviewCommentSide.BOTH, '-gone\n+new', { old: [40, 40], new: [2, 2] }), shownLines('first', 'old', 'new'))
      expect(view.place()).toBe('moved')
      view.setShown({ ...shownLines('first', 'old', 'new'), stopsAtCut: true })
      expect(view.place()).toBe('placed')
    })

    it('shows no badge for the last line of a cut read, which can lack its end', () => {
      const cut = { ...shownLines('first', 'old', 'new'), stopsAtCut: true }
      expect(mount(on(ReviewCommentSide.NEW, 'end of the line', { new: [3, 3] }), cut).place()).toBe('placed')
      expect(mount(on(ReviewCommentSide.NEW, 'newer', { new: [2, 2] }), cut).place()).toBe('moved')
    })
  })

  describe.each(['unified', 'split'] as const)('the draft comments in the %s view', (view) => {
    const range = (side: ReviewCommentSide, line: number) => side === ReviewCommentSide.OLD
      ? { side, oldStartLine: line, oldEndLine: line }
      : { side, newStartLine: line, newEndLine: line }
    const onLines = (diffBase: string, line: number): MessageInitShape<typeof ReviewCommentAnchorSchema> =>
      ({ target: { case: 'fileLines', value: { filePath: 'a.ts', workingDir: '/repo', diffBase, startLine: line, endLine: line } } })
    const onDiff = (diffBase: string, side: ReviewCommentSide, line: number): MessageInitShape<typeof ReviewCommentAnchorSchema> =>
      ({ target: { case: 'fileDiff', value: { filePath: 'a.ts', workingDir: '/repo', diffBase, ...range(side, line) } } })
    const lines = Array.from({ length: 400 }, (_, index) => `line ${index + 1}`)

    it.each([
      ['a comment on the working file, on the right', onLines('working', 399), 'annotation-additions-399'],
      ['a comment on HEAD, on the left', onLines('head', 399), 'annotation-deletions-399'],
      ['new lines of another diff, on the right', onDiff('merge-base-vs-working', ReviewCommentSide.NEW, 399), 'annotation-additions-399'],
      // HEAD is on the right of the diff where the user wrote this comment.
      ['lines of HEAD from another diff, on the left', onDiff('merge-base-vs-head', ReviewCommentSide.NEW, 399), 'annotation-deletions-399'],
      ['a new line in a collapsed gap', onDiff('head-vs-working', ReviewCommentSide.NEW, 200), 'annotation-additions-200'],
      ['an old line in a collapsed gap', onDiff('head-vs-working', ReviewCommentSide.OLD, 200), 'annotation-deletions-200'],
      ['a comment on the working file in a collapsed gap', onLines('working', 200), 'annotation-additions-200'],
      ['nothing for a comment on the index', onLines('staged', 399), undefined],
    ])('show %s', async (_name, anchor, slot) => {
      const comment = create(ReviewDraftCommentSchema, { id: 'c-1', workspaceId: 'ws-1', body: 'A note', anchor })
      const { container } = render(() => (
        <FileViewerCommentsContext.Provider value={fileViewerComments('head-vs-working', { comments: () => [comment] })}>
          <VersionDiffView
            shown={makeShownDiff(`${lines.join('\n')}\n`, `${lines.with(398, 'changed').join('\n')}\n`)}
            view={view}
            filePath="a.ts"
            readLimit={100_000}
            readiness={createRenderReadinessScope()}
          />
        </FileViewerCommentsContext.Provider>
      ))
      await settleWorkerReplies()
      await waitFor(() => expect(queryComposed(container, 'diffs-container[data-pierre-highlighted="true"]')).not.toBeNull())
      const shadow = container.querySelector('diffs-container')!.shadowRoot!
      expect([...shadow.querySelectorAll<HTMLSlotElement>('slot[name^="annotation-"]')].map(({ name }) => name)).toEqual(slot ? [slot] : [])
      expect(container.textContent!.includes('A note')).toBe(slot !== undefined)
    })
  })

  it('opens a collapsed gap for the editor of a new comment', async () => {
    const lines = Array.from({ length: 400 }, (_, index) => `line ${index + 1}`)
    const newComment = createUnsavedComment<SelectionCommentTarget>()
    newComment.open({
      anchor: create(ReviewCommentAnchorSchema, {
        target: { case: 'fileLines', value: { filePath: 'a.ts', workingDir: '/repo', diffBase: 'working', startLine: 200, endLine: 200 } },
      }),
      quotedHunk: 'line 200',
    } as SelectionCommentTarget, { body: 'Name this limit.' })
    const { container } = render(() => (
      <PreferencesProvider>
        <FileViewerCommentsContext.Provider value={fileViewerComments('head-vs-working', { newComment })}>
          <VersionDiffView
            shown={makeShownDiff(`${lines.join('\n')}\n`, `${lines.with(398, 'changed').join('\n')}\n`)}
            view="unified"
            filePath="a.ts"
            readLimit={100_000}
            readiness={createRenderReadinessScope()}
          />
        </FileViewerCommentsContext.Provider>
      </PreferencesProvider>
    ))
    await settleWorkerReplies()
    await waitFor(() => expect(queryComposed(container, 'diffs-container[data-pierre-highlighted="true"]')).not.toBeNull())
    const host = container.querySelector('diffs-container')!
    expect(host.shadowRoot!.querySelector('slot[name="annotation-additions-200"]')).not.toBeNull()
    expect(host.querySelector('[slot="annotation-additions-200"] [data-testid="inline-comment-composer"]')).not.toBeNull()
  })

  describe('the plain rows without the highlighter', () => {
    const diffAnchor = (line: number) => create(ReviewCommentAnchorSchema, {
      target: { case: 'fileDiff', value: { filePath: 'example.ts', workingDir: '/repo', diffBase: 'head-vs-working', side: ReviewCommentSide.NEW, newStartLine: line, newEndLine: line } },
    })
    const comment = (id: string) => create(ReviewDraftCommentSchema, { id, workspaceId: 'ws-1', body: id, anchor: diffAnchor(99) })
    const sideChat = (id: string, line: number): FileSideChat => ({ id, excerpt: '', baseRef: '', anchor: diffAnchor(line) })
    const originalFile = `${Array.from({ length: 100 }, (_, index) => `line ${index + 1}`).join('\n')}\n`
    const shownAt = (line: number): ShownVersionDiff => ({
      diff: computedPatchDiff({
        kind: 'hunks',
        hunks: [{ oldStart: line, oldLines: 1, newStart: line, newLines: 1, lines: [`-line ${line}`, '+changed'] }],
      }),
      originalFile,
      stopsAtCut: false,
    })
    const mountPlain = () => {
      vi.stubGlobal('Worker', undefined)
      const [drafts, setDrafts] = createSignal<ReviewDraftComment[]>([comment('c-1')])
      const [sideChats, setSideChats] = createSignal<FileSideChat[]>([])
      const [shown, setShown] = createSignal(shownAt(99))
      const f = sideChatsFixture()
      onTestFinished(f.dispose)
      const { container } = render(() => (
        <SideChatsContext.Provider value={f.store}>
          <FileViewerCommentsContext.Provider value={fileViewerComments('merge-base-vs-working', { comments: drafts, sideChats })}>
            <VersionDiffView shown={shown()} view="unified" filePath="example.ts" readLimit={1024} readiness={createRenderReadinessScope()} />
          </FileViewerCommentsContext.Provider>
        </SideChatsContext.Provider>
      ))
      const row = (line: number) => container.querySelector(`[data-plain-line][data-line-num="${line}"]`)
      return { container, row, setDrafts, setSideChats, setShown }
    }

    it.each([
      ['no side chat', []],
      ['a side chat in a gap', [sideChat('chat', 20)]],
    ])('keeps the rows when a comment or a side chat arrives, with %s', (_name, chats) => {
      const { row, setDrafts, setSideChats } = mountPlain()
      setSideChats(chats)
      const first = row(99)
      expect(first).toBeInTheDocument()
      setDrafts(drafts => [...drafts, comment('c-2')])
      expect(row(99)).toBe(first)
      // This chat is about a line that shows already, with the same line twice.
      setSideChats([...chats, sideChat('chat-2', 99)])
      const second = row(99)
      setSideChats([...chats, sideChat('chat-2', 99)])
      expect(row(99)).toBe(second)
      expect(row(99)).toBeInTheDocument()
    })

    it('keeps the card of a comment when another one arrives', () => {
      const { container, setDrafts } = mountPlain()
      const card = container.querySelector('[data-comment-id="c-1"]')
      expect(card).toBeInTheDocument()
      setDrafts(drafts => [...drafts, comment('c-2')])
      expect(container.querySelector('[data-comment-id="c-2"]')).toBeInTheDocument()
      expect(container.querySelector('[data-comment-id="c-1"]')).toBe(card)
    })

    it('shows the line of a side chat also after the diff changes', () => {
      const { row, setSideChats, setShown } = mountPlain()
      expect(row(20)).toBeNull()
      setSideChats([sideChat('chat', 20)])
      expect(row(20)).toBeInTheDocument()
      setShown(shownAt(50))
      expect(row(50)).toBeInTheDocument()
      expect(row(20)).toBeInTheDocument()
    })
  })
})
