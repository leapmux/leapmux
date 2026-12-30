import type { JSX } from 'solid-js'
import type { InlineLinesComposerState } from './TextFileView'
import type { RenderReadiness } from '~/components/chat/renderReadiness'
import type { PanState } from '~/components/common/panZoomController'
import type { ZoomMode } from '~/components/common/panZoomMath'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { ViewerPositionController } from '~/components/common/viewerPosition'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { FileNavigationTarget } from '~/lib/linkFragments'
import type { FileDisplayMode } from '~/stores/tab.types'
import { createEffect, createSignal, Match, Switch, untrack } from 'solid-js'
import { PanZoomImage } from '~/components/common/PanZoomImage'
import { showWarnToast } from '~/components/common/Toast'
import { isSvgExtension, sniffImageMime } from '~/lib/fileType'
import { formatAnchorNotFoundMessage, resolveNavigationLineRange } from '~/lib/linkFragments'
import { basename } from '~/lib/paths'
import * as styles from './FileViewer.css'
import { TextFileView } from './TextFileView'

export function createImageViewport() {
  const [zoom, setZoom] = createSignal<ZoomMode>('fit')
  const panState: PanState = {}
  return { zoom, setZoom, panState }
}

export function ImageFileView(props: {
  imageViewport?: ReturnType<typeof createImageViewport> | undefined
  position?: ViewerPositionController | undefined
  viewerReadiness?: RenderReadiness | undefined
  content: Uint8Array
  filePath: string
  totalSize?: number
  /**
   * Controlled view mode for the SVG render/source/split toggle. Ignored
   * for raster images (which have no toggle and always render the image
   * directly).
   */
  mode: FileDisplayMode
  visible?: boolean | undefined
  isTruncated?: boolean | undefined
  navigationTarget?: FileNavigationTarget | undefined
  onRequestDisplayMode?: ((mode: FileDisplayMode) => void) | undefined
  onNavigationConsumed?: ((nonce: number) => void) | undefined
  selectionDestination?: SelectionDestination | undefined
  workerId?: string | undefined
  draftComments?: readonly ReviewDraftComment[] | undefined
  activeLinesComposer?: InlineLinesComposerState | undefined
  highlightedCommentId?: string | undefined
  commentsDisabled?: boolean | undefined
}): JSX.Element {
  const isSvg = () => isSvgExtension(props.filePath)
  const { zoom, setZoom, panState } = untrack(() => props.imageViewport) ?? createImageViewport()
  let lastHandledNonce = 0

  // In SVG render mode, switch to Source without consuming on line targets so
  // TextFileView scrolls & consumes; warn & consume for non-line fragments.
  createEffect(() => {
    if (!isSvg() || props.mode !== 'render')
      return
    const target = props.navigationTarget
    if (!target || target.nonce === lastHandledNonce)
      return
    const range = resolveNavigationLineRange(target)
    if (range !== null) {
      if (props.onRequestDisplayMode) {
        props.onRequestDisplayMode('source')
      }
      else {
        lastHandledNonce = target.nonce
        props.onNavigationConsumed?.(target.nonce)
      }
      return
    }
    showWarnToast(formatAnchorNotFoundMessage(target.fragment))
    lastHandledNonce = target.nonce
    props.onNavigationConsumed?.(target.nonce)
  })

  const renderImage = () => (
    <PanZoomImage
      content={props.content}
      mimeType={sniffImageMime(props.filePath, props.content)}
      name={basename(props.filePath)}
      fileName={props.filePath}
      panState={panState}
      zoom={zoom()}
      onZoomChange={setZoom}
    />
  )

  const renderSource = () => (
    <TextFileView
      position={props.position}
      viewerReadiness={props.viewerReadiness}
      content={props.content}
      filePath={props.filePath}
      totalSize={props.totalSize ?? props.content.length}
      visible={props.visible}
      isTruncated={props.isTruncated}
      navigationTarget={props.navigationTarget && props.navigationTarget.nonce !== lastHandledNonce
        ? props.navigationTarget
        : undefined}
      onNavigationConsumed={(nonce) => {
        lastHandledNonce = nonce
        props.onNavigationConsumed?.(nonce)
      }}
      selectionDestination={props.selectionDestination}
      workerId={props.workerId}
      draftComments={props.draftComments}
      activeComposer={props.activeLinesComposer}
      highlightedCommentId={props.highlightedCommentId}
      commentsDisabled={props.commentsDisabled}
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
                  {renderSource()}
                </div>
              </div>
            </Match>
            <Match when={props.mode === 'source'}>
              {renderSource()}
            </Match>
          </Switch>
        </div>
      </Match>
    </Switch>
  )
}
