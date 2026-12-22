import type { SelectedLineRange } from '@pierre/diffs'
import type { JSX } from 'solid-js'
import type { ShownVersionDiff } from './versionDiff'
import type { MarkdownRenderContext } from '~/components/chat/renderContext'
import type { RenderReadinessScope } from '~/components/chat/renderReadiness'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { SelectedLineExcerpt } from '~/components/common/SelectionQuotePopover'
import type { DiffViewPreference } from '~/context/PreferencesContext'
import { createEffect, createMemo, createSignal, on, Show } from 'solid-js'
import { DiffView } from '~/components/chat/diff'
import { diffTruncationNotice } from '~/components/chat/diff/diffStyles.css'
import { SelectionQuotePopover } from '~/components/common/SelectionQuotePopover'
import { formatBytes } from '~/lib/formatBytes'
import { guessLanguage } from '~/lib/languageMap'
import { diffGutterCell, isCodeGutterEventPath } from './codeGutter'
import { diffLineExcerpt, diffRows } from './diffLineSelection'
import { equalVersionsNotice, versionDiffMounting } from './VersionDiffView.css'

/**
 * The diff of two versions of a file in the file viewer's diff mode.
 *
 * It draws every line, because compareVersions sets the line limit of the diff
 * to Infinity. When the diff stops where the read of one version stops, a notice
 * under it says so. A diff that finds no change states that in place of an empty
 * pane.
 *
 * The diff reports `pending` to `readiness` until `DiffView`'s first paint
 * completes, staying invisible until ready so the viewer shows it once at full
 * height. In-place diff replacements keep the previous diff visible and report
 * `replacing`; switching between unified and split updates the `FileDiff`
 * instance in place.
 *
 * A drag down the line numbers selects whole lines, and the selection toolbar
 * quotes them (see diffLineExcerpt). The toolbar shows at the line number where
 * the drag ended. A new diff clears the selection, because its rows differ.
 */
export function VersionDiffView(props: {
  shown: ShownVersionDiff
  view: DiffViewPreference
  filePath: string
  /** The most bytes that the viewer reads of each version. */
  readLimit: number
  /** Where the diff reports that its initial paint is pending. */
  readiness: RenderReadinessScope
  selectionDestination?: SelectionDestination | undefined
}): JSX.Element {
  const readLimitNote = () => `It reads only the first ${formatBytes(props.readLimit)} of each version.`
  const [textSelectionActive, setTextSelectionActive] = createSignal(false)
  const context: MarkdownRenderContext = {
    get readiness() { return props.readiness },
    textSelectionActive,
  }
  let diffRoot: HTMLDivElement | undefined
  const [selectedLines, setSelectedLines] = createSignal<SelectedLineRange | null>(null)
  createEffect(on(() => props.shown, () => setSelectedLines(null), { defer: true }))
  const rows = createMemo(() => diffRows(props.shown.diff.hunks, props.shown.originalFile))
  // Each range builds its own excerpt, so the closures keep the range and the excerpt of their memo run.
  const selectedLineExcerpt = createMemo<SelectedLineExcerpt | undefined>(() => {
    const staticRange = selectedLines()
    if (staticRange === null)
      return undefined
    const staticExcerpt = diffLineExcerpt(rows(), staticRange, guessLanguage(props.filePath) ?? '')
    if (staticExcerpt === undefined)
      return undefined
    const endSide = staticRange.endSide ?? staticRange.side
    return {
      lines: staticExcerpt.lines,
      beforeChange: staticExcerpt.beforeChange,
      getText: () => staticExcerpt.text,
      language: staticExcerpt.language,
      anchorRect: () => diffGutterCell(diffRoot, staticRange.end, endSide)?.getBoundingClientRect() ?? null,
      preserveOnMouseDown: isCodeGutterEventPath,
      onClear: () => setSelectedLines(null),
    }
  })
  return (
    <Show
      when={props.shown.diff.hunks.length > 0}
      fallback={(
        <div class={equalVersionsNotice} data-testid="equal-versions-notice">
          {props.shown.stopsAtCut
            ? `No changes up to where the viewer stops reading one of the versions. ${readLimitNote()}`
            : 'The two versions have the same text.'}
        </div>
      )}
    >
      <div
        ref={diffRoot}
        classList={{
          [versionDiffMounting]: props.readiness.pending(),
        }}
        aria-busy={props.readiness.pending()
          ? 'true'
          : undefined}
      >
        <SelectionQuotePopover
          destination={props.selectionDestination}
          sourceFilePath={props.filePath}
          selectedLineExcerpt={selectedLineExcerpt()}
          onSelectionActiveChange={setTextSelectionActive}
        >
          <DiffView
            diff={props.shown.diff}
            view={props.view}
            filePath={props.filePath}
            originalFile={props.shown.originalFile}
            context={context}
            lineSelection={{
              selected: selectedLines,
              onSelectionEnd: range => setSelectedLines(range),
            }}
          />
        </SelectionQuotePopover>
        <Show when={props.shown.stopsAtCut}>
          <div class={diffTruncationNotice} data-testid="diff-stop-notice">
            {`The diff stops where the viewer stops reading one of the versions. ${readLimitNote()}`}
          </div>
        </Show>
      </div>
    </Show>
  )
}
