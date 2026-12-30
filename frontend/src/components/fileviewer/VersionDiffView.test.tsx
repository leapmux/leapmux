import type { ShownVersionDiff } from './versionDiff'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import { create } from '@bufbuild/protobuf'
import { render, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it } from 'vitest'
import { computedPatchDiff } from '~/components/chat/diff/diffCompute'
import { createRenderReadinessScope } from '~/components/chat/renderReadiness'
import { ReviewCommentSide, ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { resetPierreWorkerPoolForTests } from '~/lib/pierreWorkerPool'
import { holdWorkerReplies, settleWorkerReplies } from '~/test-support/fakeWorker'
import { composedTextContent, queryComposed } from '~/test-support/shadowDomQueries'
import { VersionDiffView } from './VersionDiffView'
import { versionDiffMounting } from './VersionDiffView.css'

afterEach(() => {
  resetPierreWorkerPoolForTests()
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
      <VersionDiffView
        shown={makeShownDiff('const a = 1', 'const a = 2')}
        view="unified"
        filePath="example.ts"
        readLimit={1024}
        readiness={scope}
        workerId="w-1"
        draftComments={drafts()}
      />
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
})
