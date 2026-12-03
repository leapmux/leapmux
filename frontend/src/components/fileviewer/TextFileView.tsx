import type { JSX } from 'solid-js'
import type { NumberedFileLine } from '../chat/model/readFileResult'
import type { MarkdownRenderContext } from '~/components/chat/renderContext'
import { createMemo, createSignal } from 'solid-js'
import { ReadResultView } from '~/components/chat/results/ReadResultView'
import { SelectionQuotePopover } from '~/components/common/SelectionQuotePopover'
import * as styles from './FileViewer.css'

export function TextFileView(props: {
  content: Uint8Array
  filePath: string
  totalSize: number
  onInsertSelection?: ((markdown: string) => void) | undefined
  formatSelectionPath?: ((path: string) => string) | undefined
}): JSX.Element {
  const [textSelectionActive, setTextSelectionActive] = createSignal(false)
  const readContext: MarkdownRenderContext = { textSelectionActive }
  const text = createMemo(() => new TextDecoder().decode(props.content))

  const lines = createMemo((): NumberedFileLine[] => {
    const raw = text()
    if (!raw)
      return []
    const split = raw.split('\n')
    // Remove trailing empty line from split
    if (split.length > 0 && split.at(-1) === '')
      split.pop()
    return split.map((line, i) => ({ num: i + 1, text: line }))
  })

  return (
    <div class={styles.textViewContainer}>
      <SelectionQuotePopover
        onInsert={props.onInsertSelection}
        sourceFilePath={props.filePath}
        formatSourcePath={props.formatSelectionPath}
        onSelectionActiveChange={setTextSelectionActive}
      >
        <ReadResultView
          lines={lines()}
          filePath={props.filePath}
          context={readContext}
        />
      </SelectionQuotePopover>
    </div>
  )
}
