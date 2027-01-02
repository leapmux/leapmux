import type { JSX } from 'solid-js'
import type { ArtifactGroupFolderNode, ArtifactGroupLeafNode } from './artifactGroupData'
import type { ChartResult } from '~/components/chat/model/chartResult'
import type { ArtifactAddress, ArtifactRevision } from '~/generated/proto/leapmux/v1/artifact_pb'
import { fromJsonString } from '@bufbuild/protobuf'
import ExternalLink from 'lucide-solid/icons/external-link'
import Folder from 'lucide-solid/icons/folder'
import { createEffect, createMemo, createSignal, For, Match, onCleanup, Show, Switch } from 'solid-js'
import { readArtifactChart } from '~/components/chat/model/artifactChart'
import { chartHasData, chartSeriesName, seriesPoints, seriesValues } from '~/components/chat/model/chartResult'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { ArtifactChartSnapshotSchema, ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { createRevealed } from '~/hooks/createRevealed'
import { createAccountScopedCache } from '~/lib/accountScopedCache'
import { formatBytes } from '~/lib/formatBytes'
import { lruSet } from '~/lib/mapLru'
import { pluralize } from '~/lib/plural'
import { extractUrlHost } from '~/lib/url'
import { formatArtifactAge } from './artifactCatalog'
import { artifactViewAddress, readArtifactGallerySource, readArtifactTextPreview, sameArtifactAddress } from './artifactData'
import { artifactGroupLeaves, groupContentLabel, groupEntryName } from './artifactGroupData'
import * as styles from './artifactGroupTab.css'
import { artifactKindCountLabel, artifactKindIcon, artifactKindLabel, hasArtifactThumbnail } from './artifactKind'
import { markdownPreviewLines, markdownTableRows } from './artifactPreviewText'
import { artifactGroupFolderIcon } from './artifacts.css'
import { ArtifactThumbnail } from './ArtifactThumbnail'
import { parseDelimitedTable } from './parseDelimitedTable'

const PROSE_PREVIEW_BYTES = 2048
const TABLE_PREVIEW_BYTES = 4096
const MAX_CHART_PREVIEW_BYTES = 64 * 1024
const PROSE_PREVIEW_LINES = 5
const DIAGRAM_PREVIEW_LINES = 4
const TABLE_PREVIEW_ROWS = 4
const TABLE_PREVIEW_COLUMNS = 4
const MOSAIC_CELLS = 4
const MAX_CACHED_PREVIEWS = 200

/** What a card shows of the file, after its first bytes arrived. */
type PreviewContent
  = | { kind: 'prose', lines: ReturnType<typeof markdownPreviewLines> }
    | { kind: 'table', rows: string[][] }
    | { kind: 'code', label: string, lines: string[] }
    | { kind: 'chart', chart: ChartResult }

/** The previews of the last galleries, so that the way back from an artifact draws them at once. */
const previews = new Map<string, PreviewContent>()
const previewAccount = createAccountScopedCache(() => previews.clear())

/** Read the preview of a kind that has one. The other kinds draw from the metadata alone. */
function previewReader(revision: ArtifactRevision): ((workerId: string, address: ArtifactAddress, signal: AbortSignal) => Promise<PreviewContent | undefined>) | undefined {
  switch (revision.kind) {
    case ArtifactKind.MARKDOWN:
      return async (workerId, address, signal) => ({
        kind: 'prose',
        lines: markdownPreviewLines((await readArtifactTextPreview(workerId, address, PROSE_PREVIEW_BYTES, signal)).text, PROSE_PREVIEW_LINES),
      })
    case ArtifactKind.CSV:
    case ArtifactKind.TSV:
      return async (workerId, address, signal) => {
        const { text } = await readArtifactTextPreview(workerId, address, TABLE_PREVIEW_BYTES, signal)
        const table = parseDelimitedTable(revision.kind === ArtifactKind.TSV
          ? 'tsv'
          : 'csv', text)
        return table && { kind: 'table', rows: [table.columns, ...table.rows.map(row => row.cells)].slice(0, TABLE_PREVIEW_ROWS) }
      }
    case ArtifactKind.TABLE:
      return async (workerId, address, signal) => ({
        kind: 'table',
        rows: markdownTableRows((await readArtifactTextPreview(workerId, address, TABLE_PREVIEW_BYTES, signal)).text, TABLE_PREVIEW_ROWS),
      })
    case ArtifactKind.MERMAID:
    case ArtifactKind.CAROUSEL:
      return async (workerId, address, signal) => {
        const { text } = await readArtifactTextPreview(workerId, address, PROSE_PREVIEW_BYTES, signal)
        const lines = text.split(/\r?\n/u).filter(line => line.trim() && !/^(?:`{3,}|~{3,})/u.test(line.trim()))
        return {
          kind: 'code',
          label: revision.kind === ArtifactKind.MERMAID
            ? 'Diagram'
            : 'Carousel',
          lines: lines.slice(0, DIAGRAM_PREVIEW_LINES),
        }
      }
    case ArtifactKind.CHART:
      // A part of a JSON file has no meaning, so a large chart shows its metadata only.
      return revision.sourceSize > BigInt(MAX_CHART_PREVIEW_BYTES)
        ? undefined
        : async (workerId, address, signal) => {
          const body = await readArtifactGallerySource(workerId, address, signal)
          const chart = readArtifactChart(fromJsonString(ArtifactChartSnapshotSchema, new TextDecoder().decode(body.bytes)))
          return chartHasData(chart)
            ? { kind: 'chart', chart }
            : undefined
        }
    default:
      return undefined
  }
}

/** The first series of a chart in a few strokes. The card shows the shape of the data and no scale. */
function Sparkline(props: { chart: ChartResult }): JSX.Element {
  const values = createMemo(() => {
    const [series] = props.chart.series
    if (!series)
      return []
    const all = seriesValues(series)
    return (all.length > 0
      ? all
      : seriesPoints(series).map(point => point.y)).slice(0, 48)
  })
  const scaled = createMemo(() => {
    const list = values()
    const low = Math.min(0, ...list)
    const range = Math.max(...list, 0) - low || 1
    return list.map(value => 38 - ((value - low) / range) * 36)
  })
  const bars = () => props.chart.shape !== 'line' && props.chart.shape !== 'area' && props.chart.shape !== 'scatter'
  const step = () => 100 / Math.max(1, scaled().length)
  return (
    <svg class={styles.previewChart} viewBox="0 0 100 40" preserveAspectRatio="none" aria-hidden="true">
      <Show
        when={bars()}
        fallback={(
          <polyline
            points={scaled().map((y, index) => `${(index + 0.5) * step()},${y}`).join(' ')}
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            vector-effect="non-scaling-stroke"
          />
        )}
      >
        <For each={scaled()}>
          {(y, index) => <rect x={(index() + 0.15) * step()} y={y} width={step() * 0.7} height={40 - y} fill="currentColor" />}
        </For>
      </Show>
    </svg>
  )
}

function PreviewTable(props: { rows: string[][] }): JSX.Element {
  return (
    <span class={styles.previewTable}>
      <For each={props.rows}>
        {(row, index) => (
          <span class={styles.previewTableRow}>
            <For each={row.slice(0, TABLE_PREVIEW_COLUMNS)}>
              {cell => (
                <span class={index() === 0
                  ? `${styles.previewTableCell} ${styles.previewTableHeader}`
                  : styles.previewTableCell}
                >
                  {cell}
                </span>
              )}
            </For>
          </span>
        )}
      </For>
    </span>
  )
}

/** A kind without a content preview: a page for HTML, and a sheet for a document or a file. */
function MetadataPreview(props: { revision: ArtifactRevision }): JSX.Element {
  const host = () => {
    const source = props.revision.provenance?.source
    return source?.case === 'browser'
      ? extractUrlHost(source.value.sanitizedUrl)
      : ''
  }
  return (
    <span class={`${styles.previewSheet} ${styles.previewFade}`}>
      <Show when={props.revision.kind === ArtifactKind.HTML}>
        <span class={styles.previewChrome}>
          <span class={styles.previewChromeDot} />
          <span class={styles.previewChromeDot} />
          <span class={styles.previewChromeDot} />
          <span>{host() || 'HTML'}</span>
        </span>
      </Show>
      <Icon icon={artifactKindIcon(props.revision.kind)} size="lg" aria-hidden="true" />
      <span class={styles.previewHeading}>{props.revision.title}</span>
      <span class={styles.previewLine}>{props.revision.summary || props.revision.fileName || formatBytes(props.revision.sourceSize)}</span>
    </span>
  )
}

/**
 * The preview of one artifact.
 *
 * It reads a few kilobytes when the card comes near the viewport, and never mounts a
 * document viewer. A gallery can hold 200 cards, and one HTML worker or one PDF worker
 * for each card would exhaust the browser.
 */
function LeafPreview(props: { workerId: string, address: ArtifactAddress, revision: ArtifactRevision }): JSX.Element {
  const { revealed, observe } = createRevealed({ waitForViewport: true })
  // A version never changes, so its address stands for it, also after a live change.
  const request = createMemo(() => ({ workerId: props.workerId, address: props.address, revision: props.revision }), undefined, {
    equals: (a, b) => a.workerId === b.workerId && sameArtifactAddress(a.address, b.address),
  })
  const [content, setContent] = createSignal<PreviewContent>()
  createEffect(() => {
    const { workerId, address, revision } = request()
    const read = previewReader(revision)
    const key = JSON.stringify([workerId, address.ref?.artifactId, address.ref?.revisionId])
    previewAccount.sync()
    const cached = previews.get(key)
    setContent(cached)
    if (cached || !read || !revealed())
      return
    const controller = new AbortController()
    onCleanup(() => controller.abort())
    read(workerId, address, controller.signal).then((loaded) => {
      if (controller.signal.aborted || !loaded)
        return
      previewAccount.sync()
      lruSet(previews, key, loaded, MAX_CACHED_PREVIEWS)
      setContent(loaded)
    }, () => {
      // The metadata stays. The artifact itself still opens and reports the failure.
    })
  })
  const of = <K extends PreviewContent['kind']>(kind: K) => {
    const loaded = content()
    return loaded?.kind === kind
      ? loaded as Extract<PreviewContent, { kind: K }>
      : undefined
  }
  return (
    <span ref={observe} class={styles.previewMat} aria-hidden="true">
      <Switch fallback={<MetadataPreview revision={props.revision} />}>
        <Match when={hasArtifactThumbnail(props.revision.kind)}>
          <ArtifactThumbnail workerId={props.workerId} address={props.address} kind={props.revision.kind} />
        </Match>
        <Match when={of('prose')}>
          {preview => (
            <span class={`${styles.previewSheet} ${styles.previewFade}`}>
              <For each={preview().lines}>
                {line => <span class={line.heading ? styles.previewHeading : styles.previewLine}>{line.text}</span>}
              </For>
            </span>
          )}
        </Match>
        <Match when={of('table')}>
          {preview => <span class={styles.previewSheet}><PreviewTable rows={preview().rows} /></span>}
        </Match>
        <Match when={of('code')}>
          {preview => (
            <span class={`${styles.previewSheet} ${styles.previewFade}`}>
              <span class={`badge compact ${styles.previewBadge}`} data-variant="secondary">{preview().label}</span>
              <For each={preview().lines}>{line => <span class={styles.previewCode}>{line}</span>}</For>
            </span>
          )}
        </Match>
        <Match when={of('chart')}>
          {preview => (
            <span class={styles.previewSheet}>
              <Sparkline chart={preview().chart} />
              <span class={styles.previewLine}>{preview().chart.series.map(chartSeriesName).slice(0, 3).join(' · ')}</span>
            </span>
          )}
        </Match>
      </Switch>
    </span>
  )
}

/** The text below the name of an artifact. `folder` precedes it when the gallery mixes several subgroups. */
export function leafMetaText(node: ArtifactGroupLeafNode, folder: string): string {
  const revision = node.entry.value.latest?.revision
  if (!revision)
    return ''
  const age = formatArtifactAge(revision.createdAt)
  const provenance = revision.provenance?.source
  const dimensions = provenance?.case === 'browser' && provenance.value.imageWidth > 0 && provenance.value.imageHeight > 0
    ? `${provenance.value.imageWidth}×${provenance.value.imageHeight}`
    : ''
  return [
    folder
      ? `${folder}/`
      : artifactKindLabel(revision.kind),
    dimensions,
    formatBytes(revision.sourceSize),
    age && !folder
      ? `updated ${age} ago`
      : '',
  ].filter(Boolean).join(' · ')
}

export function folderMetaText(node: ArtifactGroupFolderNode): string {
  const group = node.entry.value
  const age = formatArtifactAge(group.updatedAt)
  return [
    groupContentLabel(group.kindCounts, group.totalSize),
    age
      ? `updated ${age} ago`
      : '',
  ].filter(Boolean).join(' · ')
}

export function ArtifactGroupLeafCard(props: {
  workerId: string
  node: ArtifactGroupLeafNode
  /** The path of the subgroup, when the gallery shows several subgroups at once. */
  folder: string
  onOpen: () => void
}): JSX.Element {
  const view = () => props.node.entry.value.latest
  const name = () => groupEntryName(props.node.relativePath)
  return (
    <Show when={view()?.revision}>
      {revision => (
        <button type="button" class={styles.card} data-artifact-group-leaf={revision().ref?.artifactId} onClick={() => props.onOpen()}>
          <Show when={artifactViewAddress(view())}>
            {address => <LeafPreview workerId={props.workerId} address={address()} revision={revision()} />}
          </Show>
          <span class={styles.cardFooter}>
            <span class={styles.cardFooterRow}>
              <span class={styles.cardName}>
                <Icon icon={artifactKindIcon(revision().kind)} size="sm" aria-hidden="true" class={styles.entryIcon} />
                <ClippedText text={name()} />
              </span>
              <span class="badge compact" data-variant="secondary">{`v${revision().ordinal}`}</span>
            </span>
            <span class={styles.cardMeta}><ClippedText text={leafMetaText(props.node, props.folder)} /></span>
          </span>
        </button>
      )}
    </Show>
  )
}

/** Up to four images or SVGs of a subgroup, taken from the tree that is loaded already. */
function FolderMosaic(props: { workerId: string, node: ArtifactGroupFolderNode }): JSX.Element {
  const media = createMemo(() => artifactGroupLeaves(props.node.children).filter(leaf => hasArtifactThumbnail(leaf.entry.value.latest?.revision?.kind ?? ArtifactKind.UNSPECIFIED)))
  const mediaSummary = createMemo(() => {
    let images = 0
    let svgs = 0
    for (const { kind, count } of props.node.entry.value.kindCounts) {
      if (kind === ArtifactKind.IMAGE)
        images += count
      else if (kind === ArtifactKind.SVG)
        svgs += count
    }
    const total = images + svgs
    const label = svgs > 0 && images === 0
      ? artifactKindCountLabel(ArtifactKind.SVG, svgs)
      : images > 0 && svgs === 0
        ? artifactKindCountLabel(ArtifactKind.IMAGE, images)
        : pluralize(total, 'item')
    return { total, label }
  })
  // The last cell states how many media items there are, unless four fill the mosaic.
  const cells = () => media().slice(0, mediaSummary().total === MOSAIC_CELLS
    ? MOSAIC_CELLS
    : MOSAIC_CELLS - 1)
  return (
    <Show
      when={cells().length > 0}
      fallback={<Icon icon={Folder} size="xl" class={artifactGroupFolderIcon} />}
    >
      <span class={styles.mosaic}>
        <For each={cells()}>
          {leaf => (
            <Show when={artifactViewAddress(leaf.entry.value.latest)}>
              {address => (
                <span class={styles.mosaicCell}>
                  <ArtifactThumbnail workerId={props.workerId} address={address()} kind={leaf.entry.value.latest!.revision!.kind} />
                </span>
              )}
            </Show>
          )}
        </For>
        <Show when={cells().length < MOSAIC_CELLS}>
          <span class={cells().length % 2 === 0
            ? `${styles.mosaicLabel} ${styles.mosaicWide}`
            : styles.mosaicLabel}
          >
            {mediaSummary().label}
          </span>
        </Show>
      </span>
    </Show>
  )
}

export function ArtifactGroupFolderCard(props: {
  workerId: string
  node: ArtifactGroupFolderNode
  onOpen: () => void
  onOpenInTab?: (() => void) | undefined
}): JSX.Element {
  const group = () => props.node.entry.value
  return (
    <>
      <button type="button" class={styles.card} data-artifact-group-folder={group().groupId} onClick={() => props.onOpen()}>
        <span class={styles.previewMat} aria-hidden="true">
          <FolderMosaic workerId={props.workerId} node={props.node} />
        </span>
        <span class={styles.cardFooter}>
          <span class={styles.cardFooterRow}>
            <span class={styles.cardName}>
              <Icon icon={Folder} size="sm" aria-hidden="true" class={artifactGroupFolderIcon} />
              <ClippedText text={groupEntryName(props.node.relativePath)} />
            </span>
            <span class={styles.entryListDetail}>{pluralize(group().itemCount, 'item')}</span>
          </span>
          <span class={styles.cardMeta}><ClippedText text={folderMetaText(props.node)} /></span>
        </span>
      </button>
      <Show when={props.onOpenInTab}>
        <IconButton
          class={styles.cardAction}
          icon={ExternalLink}
          size="md"
          title="Open Group in Tab"
          onClick={() => props.onOpenInTab?.()}
        />
      </Show>
    </>
  )
}
