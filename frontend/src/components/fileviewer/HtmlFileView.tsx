import type { SelectionDestination } from '~/components/common/selectionDestination'
import { createSignal, Show } from 'solid-js'
import { ArtifactHtmlPreview } from '~/components/artifacts/ArtifactHtmlPreview'
import { PillGroup } from '~/components/common/PillGroup'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import { formatBytes } from '~/lib/formatBytes'
import * as styles from './FileViewer.css'
import { TextFileView } from './TextFileView'

export function HtmlFileView(props: {
  bytes: Uint8Array
  totalSize: number
  filePath: string
  visible: boolean
  selectionDestination?: SelectionDestination | undefined
}) {
  const [mode, setMode] = createSignal<'source' | 'preview'>('source')
  const eligible = () => props.totalSize <= MAX_ARTIFACT_MARKUP_BYTES && props.bytes.length === props.totalSize
  return (
    <div>
      <div class={styles.htmlControls}>
        <PillGroup
          label="HTML file view"
          options={[
            { key: 'source', label: 'Source' },
            {
              key: 'preview',
              label: 'Preview',
              ...(eligible()
                ? {}
                : { disabledReason: 'The file exceeds the preview size limit' }),
            },
          ]}
          selectedKey={mode()}
          onSelect={setMode}
          small
        />
        <Show when={!eligible()}>
          <span role="status">{`HTML preview requires a complete file of ${formatBytes(MAX_ARTIFACT_MARKUP_BYTES)} or less.`}</span>
        </Show>
      </div>
      <Show
        when={mode() === 'preview' && eligible()}
        fallback={(
          <TextFileView content={props.bytes} totalSize={props.totalSize} filePath={props.filePath} selectionDestination={props.selectionDestination} />
        )}
      >
        <ArtifactHtmlPreview bytes={props.bytes} visible={props.visible} />
      </Show>
    </div>
  )
}
