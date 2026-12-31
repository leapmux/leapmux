import type { JSX } from 'solid-js'
import type { ArtifactBody } from './artifactData'
import type { RenderReadiness } from '~/components/chat/renderReadiness'
import type { ZoomMode } from '~/components/common/panZoomMath'
import { fromBinary, fromJsonString } from '@bufbuild/protobuf'
import { createMemo, createUniqueId, Match, Show, Switch } from 'solid-js'
import { createMarkdownLocalLinkWorkingDir, MarkdownLocalLinkProvider, useMarkdownLocalLinks } from '~/components/chat/markdownLocalLinks'
import { MarkdownText } from '~/components/chat/MarkdownText'
import { readArtifactChart } from '~/components/chat/model/artifactChart'
import { chartHasData } from '~/components/chat/model/chartResult'
import { ChartResultBody } from '~/components/chat/results/chartResult'
import { PanZoomImage } from '~/components/common/PanZoomImage'
import { ArtifactChartSnapshotSchema, ArtifactKind, ArtifactTableDataSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { formatBytes } from '~/lib/formatBytes'
import { ArtifactDelimitedTable } from './ArtifactDelimited'
import { ArtifactHtmlPreview } from './ArtifactHtmlPreview'
import { ArtifactPdf } from './ArtifactPdf'
import { ArtifactRaster } from './ArtifactRaster'
import { inspectArtifactRaster } from './artifactRasterSource'
import { artifactPanZoomInline, artifactPanZoomTab, artifactSource } from './artifacts.css'
import { artifactFamilyViewState, artifactViewState } from './artifactViewState'

const decoder = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true })

export function artifactSourceText(bytes: Uint8Array): string {
  return decoder.decode(bytes)
}

// Pick a fence longer than any sequence in the source so the document remains
// one diagram or carousel even when its text includes an example fence.
export function fencedArtifactMarkdown(language: 'mermaid' | 'carousel', source: string): string {
  if (/^\s*(?:`{3,}|~{3,})/.test(source))
    return source
  let length = 3
  for (const marker of source.matchAll(/`+/g))
    length = Math.max(length, marker[0].length + 1)
  const fence = '`'.repeat(length)
  return [fence + language, source, fence].join('\n')
}

function documentValue(body: ArtifactBody) {
  switch (body.revision.kind) {
    case ArtifactKind.CHART:
      return {
        kind: 'chart',
        value: readArtifactChart(fromJsonString(ArtifactChartSnapshotSchema, artifactSourceText(body.bytes))),
      } as const
    case ArtifactKind.CSV:
    case ArtifactKind.TSV:
      return {
        kind: 'table',
        value: fromBinary(ArtifactTableDataSchema, body.bytes),
      } as const
    case ArtifactKind.MERMAID:
    case ArtifactKind.CAROUSEL: {
      const source = artifactSourceText(body.bytes)
      const lang = body.revision.kind === ArtifactKind.MERMAID
        ? 'mermaid'
        : 'carousel'
      return {
        kind: 'markdown',
        value: fencedArtifactMarkdown(lang, source),
      } as const
    }
    case ArtifactKind.TABLE:
    case ArtifactKind.MARKDOWN:
      return {
        kind: 'markdown',
        value: artifactSourceText(body.bytes),
      } as const
    case ArtifactKind.HTML:
      return { kind: 'html' } as const
    case ArtifactKind.BINARY:
      if (isValidUtf8TextArtifact(body.bytes)) {
        return { kind: 'binary-text', text: artifactSourceText(body.bytes) } as const
      }
      return { kind: 'binary' } as const
    case ArtifactKind.IMAGE:
      return { kind: 'image' } as const
    case ArtifactKind.SVG:
      return { kind: 'svg' } as const
    case ArtifactKind.PDF:
      return { kind: 'pdf' } as const
    default:
      throw new Error('Unsupported artifact type')
  }
}

type ArtifactDocumentValue = ReturnType<typeof documentValue>

const MAX_UTF8_BINARY_TEXT_BYTES = 2 * 1024 * 1024
const PRINTABLE_SAMPLE_BYTES = 8192
const MIN_PRINTABLE_TEXT_RATIO = 0.85
const PRINTABLE_CHAR_RE = /^[\p{L}\p{M}\p{N}\p{P}\p{S}]$/u

/**
 * Validate whether an `ArtifactKind.BINARY` payload is NUL-free, valid,
 * mostly printable (>= 85%) UTF-8 text within the 2 MiB text-artifact cap
 * (matching Go docindex/artifact_extract.go).
 */
export function isValidUtf8TextArtifact(bytes: Uint8Array): boolean {
  if (bytes.byteLength === 0 || bytes.byteLength > MAX_UTF8_BINARY_TEXT_BYTES)
    return false
  for (let i = 0; i < bytes.byteLength; i++) {
    if (bytes[i] === 0)
      return false
  }
  let fullText: string
  try {
    fullText = decoder.decode(bytes)
  }
  catch {
    return false
  }
  let sampleText = fullText
  if (bytes.byteLength > PRINTABLE_SAMPLE_BYTES) {
    let sampleEnd = PRINTABLE_SAMPLE_BYTES
    while (sampleEnd > 0 && ((bytes[sampleEnd] ?? 0) & 0xC0) === 0x80) {
      sampleEnd--
    }
    try {
      sampleText = decoder.decode(bytes.subarray(0, sampleEnd))
    }
    catch {
      return false
    }
  }
  let total = 0
  let printable = 0
  for (const ch of sampleText) {
    total++
    const cp = ch.codePointAt(0)!
    if (cp === 0x20 || cp === 0x09 || cp === 0x0A || cp === 0x0D || PRINTABLE_CHAR_RE.test(ch)) {
      printable++
    }
  }
  if (total === 0)
    return false
  return printable / total >= MIN_PRINTABLE_TEXT_RATIO
}

export function readArtifactDocument(body: ArtifactBody): ArtifactDocumentValue | undefined {
  try {
    return documentValue(body)
  }
  catch {
    return undefined
  }
}

export function artifactDocumentHasData(document: ArtifactDocumentValue | undefined): boolean {
  return document?.kind === 'chart' && chartHasData(document.value)
}

export function ArtifactDocument(props: {
  workerId: string
  body: ArtifactBody
  document: ArtifactDocumentValue | undefined
  visible: boolean
  carouselTabActive?: boolean
  dataOnly?: boolean
  inline?: boolean | undefined
  premeasureMode?: boolean | undefined
  readiness?: RenderReadiness | undefined
  onStaticMount?: ((element: HTMLElement | undefined) => void) | undefined
  onContentApplied?: (() => void) | undefined
  openMermaidInTab?: (() => void) | undefined
  onFragmentNavigation?: ((anchor?: string) => void) | undefined
  onOpenInOfflineBrowserTab?: (() => void) | undefined
}): JSX.Element {
  const revisionId = () => props.body.revision.ref?.revisionId ?? ''
  const artifactId = () => props.body.revision.ref?.artifactId ?? ''
  const fallbackScopeId = createUniqueId()
  const view = () => artifactViewState(props.workerId, revisionId())
  const familyView = () => {
    const id = artifactId()
    return !props.inline && id
      ? artifactFamilyViewState(props.workerId, id)
      : undefined
  }
  const setRasterZoom = (mode: ZoomMode) => {
    const family = familyView()
    if (family)
      family.setState('rasterZoom', mode)
    else
      view().setState('rasterZoom', mode)
  }
  const rasterView = createMemo(() => {
    const family = familyView()
    const revision = view()
    if (!family)
      return revision
    return {
      state: family.state,
      previewPan: family.previewPan,
      setState: (_key: 'rasterZoom', value: ZoomMode) => setRasterZoom(value),
      playback: revision.playback,
    }
  })
  // Chat can recompute visibility while this same revision stays on screen.
  // Only a different body should restart inspection and playback.
  const visibleRaster = createMemo(() => props.visible && props.body.revision.kind === ArtifactKind.IMAGE
    ? props.body
    : undefined)
  const raster = createMemo(() => {
    const body = visibleRaster()
    return body && inspectArtifactRaster(body.bytes, body.revision.mediaType)
  })
  const chartDocument = () => {
    const current = props.document
    return current?.kind === 'chart'
      ? current.value
      : undefined
  }
  const tableDocument = () => {
    const current = props.document
    return current?.kind === 'table'
      ? current.value
      : undefined
  }
  const markdownDocument = () => {
    const current = props.document
    return current?.kind === 'markdown'
      ? current.value
      : undefined
  }
  const documentLocalLinks = createMarkdownLocalLinkWorkingDir(
    useMarkdownLocalLinks(),
    () => props.body.revision.workingDir,
  )
  return (
    <Show when={props.document !== undefined} fallback={<p role="status">The saved artifact could not be read.</p>}>
      {/* The relative links of a version belong to the checkout that it came from,
          both in a standalone viewer tab and when rendered inline in a chat card. */}
      <MarkdownLocalLinkProvider value={documentLocalLinks}>
        <Switch>
          <Match when={chartDocument()}>
            {chart => (
              <ChartResultBody
                source={chart()}
                sectionTitle={props.body.revision.title}
                dataOnly={props.dataOnly}
                animationKey={props.inline && revisionId()
                  ? `${props.workerId}:${revisionId()}`
                  : undefined}
                premeasureMode={props.premeasureMode}
                visible={props.visible}
                readiness={props.readiness}
              />
            )}
          </Match>
          <Match when={tableDocument()}>
            {table => (
              <ArtifactDelimitedTable table={table()} workerId={props.workerId} revisionId={revisionId()} inline={props.inline} />
            )}
          </Match>
          <Match when={markdownDocument() !== undefined}>
            <MarkdownText
              text={markdownDocument() ?? ''}
              diagramViewport={!props.inline && props.body.revision.kind === ArtifactKind.MERMAID
                ? {
                    class: artifactPanZoomTab,
                    panState: (familyView() ?? view()).previewPan,
                    get zoom() { return (familyView() ?? view()).state.rasterZoom },
                    onZoomChange: setRasterZoom,
                  }
                : undefined}
              context={{
                blockKeyPrefix: 'document:',
                get carouselTabActive() {
                  return props.body.revision.kind === ArtifactKind.CAROUSEL && props.visible && props.carouselTabActive
                },
                imageScope: revisionId()
                  ? `artifact:${revisionId()}`
                  : `artifact-instance:${fallbackScopeId}`,
                getBlockUiState: key => view().getMarkdownBlockState(key),
                setBlockUiState: (key, value) => view().setMarkdownBlockState(key, value),
                readiness: props.readiness,
                sourceViewInParent: props.body.revision.kind === ArtifactKind.MERMAID,
                get openMermaidInTab() { return props.openMermaidInTab },
                keepPreviousWhileRendering: props.inline !== true,
                get onContentApplied() { return props.onContentApplied },
                onAnchorJump: props.onFragmentNavigation
                  ? anchor => props.onFragmentNavigation?.(anchor)
                  : undefined,
              }}
            />
          </Match>
          <Match when={props.document?.kind === 'html'}>
            <ArtifactHtmlPreview
              bytes={props.body.bytes}
              visible={props.visible}
              readiness={props.readiness}
              onStaticMount={props.onStaticMount}
              onFragmentNavigation={props.onFragmentNavigation}
              onOpenInOfflineBrowserTab={props.onOpenInOfflineBrowserTab}
            />
          </Match>
          <Match when={props.document?.kind === 'image'}>
            <ArtifactRaster
              downloadInHeader
              source={raster()}
              title={props.body.revision.title}
              visible={props.visible}
              inline={props.inline}
              view={rasterView()}
              readiness={props.readiness}
            />
          </Match>
          <Match when={props.document?.kind === 'svg'}>
            <PanZoomImage
              downloadInHeader
              panState={(familyView() ?? view()).previewPan}
              content={props.body.bytes}
              mimeType="image/svg+xml"
              name={props.body.revision.title}
              zoom={(familyView() ?? view()).state.rasterZoom}
              onZoomChange={setRasterZoom}
              inline={props.inline}
              class={props.inline
                ? artifactPanZoomInline
                : artifactPanZoomTab}
            />
          </Match>
          <Match when={props.document?.kind === 'pdf'}>
            <ArtifactPdf
              bytes={props.body.bytes}
              title={props.body.revision.title}
              visible={props.visible}
              view={props.inline
                ? undefined
                : (familyView() ?? view())}
            />
          </Match>
          <Match when={props.document?.kind === 'binary-text'}>
            <pre class={artifactSource} data-testid="artifact-binary-text">
              {props.document?.kind === 'binary-text' ? props.document.text : ''}
            </pre>
          </Match>
          <Match when={props.document?.kind === 'binary'}>
            <p>
              {props.body.revision.fileName || props.body.revision.title}
              {' '}
              ·
              {' '}
              {props.body.revision.mediaType}
              {' '}
              ·
              {' '}
              {formatBytes(props.body.bytes.byteLength)}
            </p>
          </Match>
        </Switch>
      </MarkdownLocalLinkProvider>
    </Show>
  )
}
