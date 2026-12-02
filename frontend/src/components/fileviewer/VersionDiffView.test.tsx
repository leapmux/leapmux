import type { ShownVersionDiff } from './versionDiff'
import { render, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it } from 'vitest'
import { computedPatchDiff } from '~/components/chat/diff/diffCompute'
import { createRenderReadinessScope } from '~/components/chat/renderReadiness'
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
})
