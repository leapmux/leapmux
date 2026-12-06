import type { HtmlPreviewAnchorHandle } from '~/components/artifacts/ArtifactHtmlPreview'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { FileNavigationTarget } from '~/lib/linkFragments'
import { createEffect, createMemo, createRenderEffect, createSignal, Show } from 'solid-js'
import { ArtifactHtmlPreview } from '~/components/artifacts/ArtifactHtmlPreview'
import { PillGroup } from '~/components/common/PillGroup'
import { showWarnToast } from '~/components/common/Toast'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import { formatBytes } from '~/lib/formatBytes'
import { parseLineFragment } from '~/lib/linkFragments'
import { floatingToolbarClearancePx } from '~/styles/tokens'
import * as styles from './FileViewer.css'
import { splitNumberedLines, TextFileView } from './TextFileView'

const LOADING_HANDLE: HtmlPreviewAnchorHandle = {
  status: 'loading',
  scrollToId: () => false,
}

// Require a non-attribute-name character before `id`/`name` so custom attributes
// like `data-id="..."` or `aria-name="..."` are never mistaken for real anchors.
const HTML_ANCHOR_ATTR_RE = /(?<![\w:-])(?:id|name)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+))/gi

function findHtmlSourceAnchorLine(text: string, fragment: string): number | null {
  if (!fragment)
    return null
  const lines = splitNumberedLines(text)
  for (const line of lines) {
    if (line.num === null)
      continue
    HTML_ANCHOR_ATTR_RE.lastIndex = 0
    for (let match = HTML_ANCHOR_ATTR_RE.exec(line.text); match !== null; match = HTML_ANCHOR_ATTR_RE.exec(line.text)) {
      const value = match[1] ?? match[2] ?? match[3] ?? ''
      if (value === fragment)
        return line.num
    }
  }
  return null
}

export function HtmlFileView(props: {
  bytes: Uint8Array
  totalSize: number
  filePath: string
  visible: boolean
  isTruncated?: boolean | undefined
  navigationTarget?: FileNavigationTarget | undefined
  onNavigationConsumed?: ((nonce: number) => void) | undefined
  selectionDestination?: SelectionDestination | undefined
}) {
  const [mode, setMode] = createSignal<'source' | 'preview'>('source')
  const [anchorHandle, setAnchorHandle] = createSignal<HtmlPreviewAnchorHandle>(LOADING_HANDLE)
  const eligible = () => props.totalSize <= MAX_ARTIFACT_MARKUP_BYTES && props.bytes.length === props.totalSize
  const previewActive = () => mode() === 'preview' && eligible() && props.visible
  const decodedText = createMemo(() => new TextDecoder().decode(props.bytes))

  // Reset synchronously before downstream effects whenever preview is hidden or
  // inactive so a batched tab activation + navigationTarget never reads a stale
  // `'ready'` handle pointing at a disposed ShadowRoot.
  createRenderEffect(() => {
    if (!previewActive())
      setAnchorHandle(LOADING_HANDLE)
  })

  // Preview-mode navigation: wait for handle readiness, jump to matching `#id`,
  // switch to Source without consuming on line targets, else warn & consume.
  createEffect(() => {
    if (!previewActive())
      return
    const target = props.navigationTarget
    if (!target)
      return
    const handle = anchorHandle()
    if (handle.status === 'loading')
      return
    if (target.fragment && handle.status === 'ready' && handle.scrollToId(target.fragment, floatingToolbarClearancePx)) {
      props.onNavigationConsumed?.(target.nonce)
      return
    }
    const lineRange = target.lineRange ?? (target.fragment
      ? parseLineFragment(target.fragment)
      : null)
    if (lineRange !== null) {
      setMode('source')
      return
    }
    showWarnToast(`Anchor "#${target.fragment ?? ''}" not found`)
    props.onNavigationConsumed?.(target.nonce)
  })

  // Source-mode navigation: real `id`/`name` attributes beat line-range fallback.
  const sourceNavigationTarget = createMemo<FileNavigationTarget | undefined>(() => {
    if (mode() === 'preview' && eligible())
      return undefined
    const target = props.navigationTarget
    if (!target)
      return undefined
    if (target.fragment) {
      const anchorLine = findHtmlSourceAnchorLine(decodedText(), target.fragment)
      if (anchorLine !== null) {
        return {
          lineRange: { startLine: anchorLine, endLine: anchorLine },
          nonce: target.nonce,
        }
      }
    }
    return target
  })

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
          <TextFileView
            content={props.bytes}
            totalSize={props.totalSize}
            filePath={props.filePath}
            visible={props.visible}
            isTruncated={props.isTruncated}
            navigationTarget={sourceNavigationTarget()}
            onNavigationConsumed={props.onNavigationConsumed}
            selectionDestination={props.selectionDestination}
          />
        )}
      >
        <ArtifactHtmlPreview
          bytes={props.bytes}
          visible={props.visible}
          onAnchorHandle={setAnchorHandle}
        />
      </Show>
    </div>
  )
}
