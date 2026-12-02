import type { JSX } from 'solid-js'
import type { ZoomMode } from '~/components/common/panZoomMath'
import type { FileDisplayMode } from '~/stores/tab.types'
import { createSignal, Match, Switch } from 'solid-js'
import { PanZoomImage } from '~/components/common/PanZoomImage'
import { isSvgExtension, sniffImageMime } from '~/lib/fileType'
import { basename } from '~/lib/paths'
import * as styles from './FileViewer.css'
import { TextFileView } from './TextFileView'

export function ImageFileView(props: {
  content: Uint8Array
  filePath: string
  totalSize?: number
  /**
   * Controlled view mode for the SVG render/source/split toggle. Ignored
   * for raster images (which have no toggle and always render the image
   * directly).
   */
  mode: FileDisplayMode
  onQuote?: (text: string, startLine?: number, endLine?: number) => void
}): JSX.Element {
  const isSvg = () => isSvgExtension(props.filePath)
  const [zoom, setZoom] = createSignal<ZoomMode>('fit')

  const renderImage = () => (
    <PanZoomImage
      content={props.content}
      mimeType={sniffImageMime(props.filePath, props.content)}
      name={basename(props.filePath)}
      zoom={zoom()}
      onZoomChange={setZoom}
    />
  )

  return (
    <Switch>
      <Match when={!isSvg()}>
        {renderImage()}
      </Match>
      <Match when={isSvg()}>
        <div class={styles.toggleViewContainer}>
          <Switch>
            <Match when={props.mode === 'render'}>
              {renderImage()}
            </Match>
            <Match when={props.mode === 'split'}>
              <div class={styles.splitContainer}>
                <div class={styles.splitPane}>
                  {renderImage()}
                </div>
                <div class={styles.splitDivider} />
                <div class={styles.splitPane}>
                  <TextFileView
                    content={props.content}
                    filePath={props.filePath}
                    totalSize={props.totalSize ?? props.content.length}
                    {...(props.onQuote !== undefined
                      ? { onQuote: props.onQuote }
                      : {})}
                  />
                </div>
              </div>
            </Match>
            <Match when={props.mode === 'source'}>
              <TextFileView
                content={props.content}
                filePath={props.filePath}
                totalSize={props.totalSize ?? props.content.length}
                {...(props.onQuote !== undefined
                  ? { onQuote: props.onQuote }
                  : {})}
              />
            </Match>
          </Switch>
        </div>
      </Match>
    </Switch>
  )
}
