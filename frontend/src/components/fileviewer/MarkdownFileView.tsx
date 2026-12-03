import type { JSX } from 'solid-js'
import type { NumberedFileLine } from '../chat/model/readFileResult'
import type { MarkdownRenderContext } from '~/components/chat/renderContext'
import type { FileDisplayMode } from '~/stores/tab.types'
import { createMemo, createSignal, Show } from 'solid-js'
import { markdownContent } from '~/components/chat/markdownEditor/markdownContent.css'
import { MarkdownText } from '~/components/chat/MarkdownText'
import { ReadResultView } from '~/components/chat/results/ReadResultView'
import { SelectionQuotePopover } from '~/components/common/SelectionQuotePopover'
import * as styles from './FileViewer.css'
import { TextFileView } from './TextFileView'

export function MarkdownFileView(props: {
  content: Uint8Array
  filePath: string
  totalSize: number
  /** Controlled view mode (render / source / split). */
  mode: FileDisplayMode
  onInsertSelection?: ((markdown: string) => void) | undefined
  formatSelectionPath?: ((path: string) => string) | undefined
}): JSX.Element {
  const [renderedSelectionActive, setRenderedSelectionActive] = createSignal(false)
  const renderedContext: MarkdownRenderContext = { textSelectionActive: renderedSelectionActive }
  const [sourceSelectionActive, setSourceSelectionActive] = createSignal(false)
  const sourceReadContext: MarkdownRenderContext = { textSelectionActive: sourceSelectionActive }
  const text = createMemo(() => new TextDecoder().decode(props.content))

  const lines = createMemo((): NumberedFileLine[] => {
    const raw = text()
    if (!raw)
      return []
    const split = raw.split('\n')
    if (split.length > 0 && split.at(-1) === '')
      split.pop()
    return split.map((line, i) => ({ num: i + 1, text: line }))
  })

  // Proportional scroll sync for side-by-side view
  let leftRef!: HTMLDivElement
  let rightRef!: HTMLDivElement
  let ignoreScroll = false

  const syncScroll = (source: HTMLDivElement, target: HTMLDivElement) => {
    if (ignoreScroll)
      return
    ignoreScroll = true
    const max = source.scrollHeight - source.clientHeight
    const ratio = max > 0
      ? source.scrollTop / max
      : 0
    target.scrollTop = ratio * (target.scrollHeight - target.clientHeight)
    requestAnimationFrame(() => {
      ignoreScroll = false
    })
  }

  return (
    <div class={styles.toggleViewContainer}>
      <Show when={props.mode === 'render'}>
        <div class={styles.markdownContainer}>
          <SelectionQuotePopover
            onInsert={props.onInsertSelection}
            sourceFilePath={props.filePath}
            formatSourcePath={props.formatSelectionPath}
            onSelectionActiveChange={setRenderedSelectionActive}
          >
            <MarkdownText text={text()} context={renderedContext} />
          </SelectionQuotePopover>
        </div>
      </Show>
      <Show when={props.mode === 'split'}>
        <div class={styles.splitContainer}>
          <div
            class={styles.splitPane}
            ref={leftRef}
            onScroll={() => syncScroll(leftRef, rightRef)}
          >
            <SelectionQuotePopover
              onInsert={props.onInsertSelection}
              sourceFilePath={props.filePath}
              formatSourcePath={props.formatSelectionPath}
              onSelectionActiveChange={setRenderedSelectionActive}
            >
              <MarkdownText text={text()} class={`${styles.splitPaneMarkdown} ${markdownContent}`} context={renderedContext} />
            </SelectionQuotePopover>
          </div>
          <div class={styles.splitDivider} />
          <div
            class={`${styles.splitPane} ${styles.splitPaneSource}`}
            ref={rightRef}
            onScroll={() => syncScroll(rightRef, leftRef)}
          >
            <SelectionQuotePopover
              onInsert={props.onInsertSelection}
              sourceFilePath={props.filePath}
              formatSourcePath={props.formatSelectionPath}
              onSelectionActiveChange={setSourceSelectionActive}
            >
              <ReadResultView
                lines={lines()}
                filePath={props.filePath}
                context={sourceReadContext}
              />
            </SelectionQuotePopover>
          </div>
        </div>
      </Show>
      <Show when={props.mode === 'source'}>
        <TextFileView
          content={props.content}
          filePath={props.filePath}
          totalSize={props.totalSize}
          onInsertSelection={props.onInsertSelection}
          formatSelectionPath={props.formatSelectionPath}
        />
      </Show>
    </div>
  )
}
