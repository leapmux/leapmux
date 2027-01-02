import type { Accessor, ComponentProps, JSX } from 'solid-js'
import type { ImageRenderActions } from '../renderContext'
import type { RenderReadiness } from '../renderReadiness'
import type { ArtifactInlineContext } from '~/components/artifacts/artifactInlineContext'
import type { InspectedArtifactRaster } from '~/components/artifacts/artifactRasterSource'
import type { OpeningPinch } from '~/components/common/panZoomController'
import type { ImageResultSource, ImageSkipReason } from '~/lib/imageBlocks'
import Maximize2 from 'lucide-solid/icons/maximize-2'
import { batch, createEffect, createMemo, createSignal, For, Match, on, onCleanup, Show, Switch } from 'solid-js'
import { artifactViewAddress } from '~/components/artifacts/artifactData'
import { embeddedImageArtifactLocator } from '~/components/artifacts/artifactDiscovery'
import { ArtifactOccurrence } from '~/components/artifacts/ArtifactOccurrence'
import { ArtifactRaster, InvalidAnimation } from '~/components/artifacts/ArtifactRaster'
import { isArtifactRasterMediaType, withinRasterLimits } from '~/components/artifacts/artifactRasterSource'
import { artifactPanZoomInline } from '~/components/artifacts/artifacts.css'
import { artifactViewState } from '~/components/artifacts/artifactViewState'
import { IconButton } from '~/components/common/IconButton'
import { decodeImageBytes, imageRenderInfo, imageSkipPlaceholder, parseDataImageUrl } from '~/lib/imageBlocks'
import { sniffImageDimensionsFromBase64, sniffImageDimensionsFromDataUrl } from '~/lib/imageDimensions'
import { UNTRUSTED_LINK_ATTRIBUTE } from '~/lib/untrustedLinkAttribute'
import { useChatImageExpansion } from '../ChatExpansion'
import { attachImagePinch } from '../imagePinch'
import { useRequestReadiness } from '../renderReadiness'
import { TOOL_IMAGE_MAX_HEIGHT_PX, toolImage, toolImageBox, toolImageBoxFailed, toolImageButton, toolImageRow, toolInputSummary } from '../toolStyles.css'
import { createFileImageHeaderSize } from './fileImageHeaderSize'
import { rowAnimation } from './rowImages'

interface FileImageDisplay {
  path: string | undefined
  source: ImageResultSource
  loading: boolean
  error: string
  decodeError: boolean
}

function openImageResult(
  { index = 0, title, actions, source }: ComponentProps<typeof ImageResultView>,
  preview: string | InspectedArtifactRaster,
  expand: ReturnType<typeof useChatImageExpansion>,
  pinch?: Accessor<OpeningPinch>,
): void {
  const { filePath } = source
  const open = actions?.openImage
  const openInTab = open && (() => open({
    index,
    ...(filePath === undefined ? {} : { filePath }),
    ...(title === undefined ? {} : { title }),
  }))
  if (expand)
    expand({ source: preview, fileName: filePath, alt: source.description || title || 'Image', openInTab }, pinch)
  else
    openInTab?.()
}

/**
 * The shared renderer for an image a tool returned.
 *
 * Every provider that can put pixels in a tool result -- Claude (a `Read` on an
 * image, a `Bash` whose stdout is a data URI, its MCP bridge), Codex (MCP,
 * `dynamicToolCall`, `imageGeneration`), Pi, and the ACP agents (OpenCode,
 * Grok, Devin) -- normalizes to `ImageResultSource` and mounts these
 * components. Nothing here knows which provider it is serving.
 */

/**
 * The render policy (`imageRenderInfo`, `ImageSkipReason`, the MIME allowlist
 * and the size cap) lives in `~/lib/imageBlocks`, beside the parser.
 *
 * It moved because this row is not its only consumer. `imageBlockToMarkdown`
 * feeds every quote, scroll-rail preview and Markdown body, and the IMAGE tab's
 * `decodeImageBytes` builds a Blob from the same source -- neither can import a
 * component module, so while the policy lived here both hand-copied the size cap
 * and neither applied the MIME allowlist. One policy, three destinations.
 */

/**
 * Inline style reserving an image's exact final box before it decodes, so
 * the decode is layout-neutral and the row's measured height never changes:
 *   height = min(h, h/w * containerWidth, MAX) is what auto layout yields
 *   after load; `aspect-ratio` + this width reproduces it exactly.
 */
export function imageReservationStyle(dims: { width: number, height: number }): Record<string, string> {
  const widthAtMaxHeight = (TOOL_IMAGE_MAX_HEIGHT_PX * dims.width / dims.height).toFixed(2)
  return {
    'aspect-ratio': `${dims.width} / ${dims.height}`,
    'width': `min(${dims.width}px, 100%, ${widthAtMaxHeight}px)`,
  }
}

export function imageReservationMatchesDecoded(
  dims: { width: number, height: number },
  decoded: { naturalWidth: number, naturalHeight: number },
): boolean {
  return decoded.naturalWidth === dims.width && decoded.naturalHeight === dims.height
}

/**
 * One image: the `<img>` when it is renderable, else the placeholder.
 *
 * ChatView expands the displayed image. Hosts that only support tabs open one
 * directly. Without either action the image takes no tab stop.
 */
export function ImageResultView(props: {
  source: ImageResultSource
  /** Index of this image within its message, for the tab reference. */
  index?: number
  /**
   * Display name for the tab this image opens into. Supplied by the renderer
   * that mounted it, which is the layer that already has one: an MCP body
   * knows "Playwright · screenshot", an ACP row knows its `description`, and
   * only a bare Claude tool result has nothing better than its span type --
   * which the bubble fills in when this is absent.
   */
  title?: string
  /** Loading and opening, assembled where the message and the agent are in scope. */
  actions?: ImageRenderActions | undefined
  /**
   * Hold the display geometry: a scroll-critical pass or an active text selection
   * must not replace the shown picture mid-pass. Absent means never hold.
   */
  holdDisplay?: () => boolean
  /**
   * The readiness scope of the row copy that draws the image, from its render context.
   * The view reports there while it does not know the height of its picture: while its
   * size read runs, and while it reads an image whose size no source gives. So no reader
   * measures the copy before the box is reserved, or before that image shows. Undefined
   * outside a chat row.
   */
  readiness?: RenderReadiness | undefined
}): JSX.Element {
  const [loaded, setLoaded] = createSignal<ImageResultSource>()
  const [loading, setLoading] = createSignal(false)
  const [loadError, setLoadError] = createSignal('')
  const [decodeError, setDecodeError] = createSignal(false)
  // Whether the reader started the last read with the Retry button.
  const [retrying, setRetrying] = createSignal(false)
  const filePath = () => !props.source.data && !props.source.url
    ? props.source.filePath
    : undefined

  // The size that the header of the file gives (see createFileImageHeaderSize). The wait
  // for it is `heightUnknown` below. It is created before `canLoad`, which reads it.
  const headerSize = createFileImageHeaderSize({
    path: filePath,
    stated: () => props.source.dimensions !== undefined,
    files: () => props.actions?.files,
  })
  /**
   * Whether only the image itself gives the height of this view: neither the source nor
   * the header of the file states a size.
   *
   * Every copy of the row then reads the whole image at once, whatever `deferLoad` says,
   * and reports no height while that read runs (see `heightUnknown`). So each copy draws
   * the same content: the image, or the error of its read. A copy that waited for its row
   * to come near the view would draw one line where another copy measured that content,
   * and the row would change its height when the reader reaches it.
   */
  const needsImageForHeight = (): boolean =>
    props.source.dimensions === undefined && headerSize().kind === 'none'
  /**
   * Whether a read of the file can start at all.
   *
   * `loadFile` and the display model below read the SAME accessor, so they
   * cannot disagree. They did: a premeasure pass and an offscreen row both
   * refuse the read, while the display still reported `loading`. The row then
   * said "Loading image..." for a read nobody started, and Retry stays hidden
   * for as long as `loading` holds -- so the row offered no way out.
   *
   * The answer does not depend on what the resolver holds. The view asks for an image
   * that the resolver holds also: the resolver answers with no request, and the view
   * then keeps the image when the resolver drops it at its limit.
   */
  // A memo, so that its readers run again only when the answer changes. `deferLoad` runs
  // again at each geometry change and at each end of a scroll, and the effect below starts
  // the read again each time it runs.
  const canLoad = createMemo((): boolean => Boolean(filePath())
    && props.actions !== undefined
    && (!props.actions.deferLoad() || needsImageForHeight()))
  let generation = 0
  const loadFile = (refresh = false): void => {
    const path = filePath()
    const files = props.actions?.files
    if (!canLoad() || !path || !files)
      return
    const current = ++generation
    // One update: a reader of these signals must never see a retry as a first read.
    batch(() => {
      if (refresh) {
        setLoaded(undefined)
        setDecodeError(false)
      }
      setRetrying(refresh)
      setLoading(true)
      setLoadError('')
    })
    void (refresh
      ? files.load(path, { refresh: true })
      : files.load(path)).then((source) => {
      if (current === generation)
        setLoaded(source)
    }).catch((error: unknown) => {
      if (current === generation) {
        setLoadError(error instanceof Error
          ? error.message
          : String(error))
      }
    }).finally(() => {
      if (current === generation)
        setLoading(false)
    })
  }
  createEffect(on(
    () => [
      filePath(),
      props.actions?.files,
      canLoad(),
    ] as const,
    () => {
      generation++
      setLoaded(undefined)
      setLoadError('')
      setLoading(false)
      setRetrying(false)
      loadFile()
      onCleanup(() => {
        generation++
      })
    },
  ))
  const display = createMemo<FileImageDisplay>((previous) => {
    const path = filePath()
    const paused = !props.actions?.deferLoad() && (props.holdDisplay?.() ?? false)
    // Keep the current geometry while a scroll or a text selection holds the display.
    if (path && paused && previous?.path === path)
      return previous
    const resolved = loaded() ?? (path
      ? props.actions?.files.peek(path)
      : undefined)
    const error = loadError()
    // The resolved copy's description fills an absent one; absent stays absent
    // rather than an explicitly undefined key.
    const description = resolved
      ? props.source.description ?? resolved.description
      : undefined
    return {
      path,
      source: resolved
        ? {
            ...props.source,
            ...resolved,
            ...(description !== undefined
              ? { description }
              : {}),
          }
        : props.source,
      // The view has no image to show, and a read runs or starts in the effect above.
      loading: !resolved && (loading() || (canLoad() && !error)),
      error,
      decodeError: decodeError(),
    }
  })
  const source = () => display().source
  const info = createMemo(() => imageRenderInfo(source()))
  createEffect(on(() => info().src, () => setDecodeError(false)))
  const dims = createMemo(() => {
    const stated = source().dimensions
    if (stated)
      return stated
    const src = info().src
    const sniffed = src
      ? sniffImageDimensionsFromDataUrl(src)
      : null
    if (sniffed)
      return sniffed
    // Last, the size from the header of the file: it is all that a view knows before
    // it read the image.
    const header = headerSize()
    return header.kind === 'known'
      ? header.size
      : null
  })
  // Flips when the decoded image disagrees with the sniffed dimensions
  // (sniffer bug / exotic file): the reservation is dropped and layout falls
  // back to natural sizing, so a wrong sniff can never permanently distort
  // the box — it just degrades to today's measure-on-load behavior.
  const [reservationBroken, setReservationBroken] = createSignal(false)
  createEffect(on(() => info().src, () => setReservationBroken(false)))
  const reserved = () => (reservationBroken()
    ? null
    : dims())

  const sizeStyle = () => {
    const d = reserved()
    return d
      ? imageReservationStyle(d)
      : undefined
  }

  const verifyReservation = (img: HTMLImageElement) => {
    if (img.getAttribute('src') !== info().src)
      return
    const d = dims()
    if (!d || reservationBroken())
      return
    const { naturalWidth: nw, naturalHeight: nh } = img
    // naturalWidth/naturalHeight are post-EXIF-orientation in modern
    // browsers, matching the sniffer's own orientation handling.
    if (nw > 0 && nh > 0 && !imageReservationMatchesDecoded(d, { naturalWidth: nw, naturalHeight: nh }))
      setReservationBroken(true)
  }

  /**
   * Whether the view does not know the height of its picture yet:
   *
   * - No source gives a size, and its size read runs: no answer exists for the path, and
   *   a reader exists to give one.
   * - Only the image gives the height (see `needsImageForHeight`), and the view has no
   *   image to show while its first read runs. That holds also when the cache gave the
   *   "no size" answer at once.
   *
   * The second state follows the first one with no gap for a size read that gives no
   * size, because `display().loading` is true from the update that settles the size.
   *
   * A read that the reader started with Retry is no such state. The row shows its status
   * during that read, as it showed the error before: a row that reports a wait is hidden,
   * and the press of a button must not hide the row that holds the button.
   */
  const heightUnknown = createMemo((): boolean => {
    if (!filePath() || dims() !== null)
      return false
    if (headerSize().kind === 'unknown')
      return props.actions !== undefined
    return display().loading && !retrying()
  })
  // The wait that this view reports to the readiness scope of its row copy: no reader
  // measures the copy while the view does not know the height of its picture. One wait
  // covers the size read and the read of the whole image that follows it, so both end at
  // one limit (see useRequestReadiness).
  const requests = useRequestReadiness(() => props)
  createEffect(on(
    () => [
      filePath(),
      heightUnknown(),
    ] as const,
    ([, unknown]) => {
      // Each path has its own wait, with its own limit. The cleanup ends the wait before
      // the next run of this effect, and when the view unmounts.
      if (unknown)
        onCleanup(requests.begin())
    },
  ))

  const expand = useChatImageExpansion()
  const open = (pinch?: Accessor<OpeningPinch>) => {
    const src = info().src
    if (src)
      openImageResult({ ...props, source: source() }, src, expand, pinch)
  }
  const openable = () => Boolean(expand || props.actions?.openImage)

  // What the image is, for a reader who cannot see it.
  const imageLabel = () => source().description || source().mimeType || 'image'

  const image = () => (
    <img
      class={toolImage}
      style={sizeStyle()}
      src={info().src}
      alt={imageLabel()}
      loading={props.actions?.premeasurePass()
        ? 'eager'
        : 'lazy'}
      decoding="async"
      referrerpolicy="no-referrer"
      data-size-reserved={reserved()
        ? '1'
        : undefined}
      onLoad={e => verifyReservation(e.currentTarget)}
      onError={(event) => {
        if (event.currentTarget.getAttribute('src') === info().src)
          setDecodeError(true)
      }}
    />
  )

  // What the view says in place of an image that does not show: that its read runs, or
  // why it failed, with a way to try again. Nothing while the image only waits for its
  // row to come near the view.
  const failed = () => !display().loading && Boolean(display().error || display().decodeError)
  const hasStatus = () => display().loading || failed()
  const status = () => (
    <>
      <div class={toolInputSummary}>
        {display().loading
          ? 'Loading image…'
          : display().error || 'The image could not be decoded'}
      </div>
      <Show when={filePath() && failed()}>
        <div><button type="button" class="small outline" onClick={() => loadFile(true)}>Retry Image</button></div>
      </Show>
    </>
  )
  // The description sits below the box as it sits below the image, so the image replaces
  // the box and the row keeps its height.
  const description = () => (
    <Show when={props.source.description}>
      <div class={toolInputSummary}>{props.source.description}</div>
    </Show>
  )

  return (
    <Switch
      fallback={(
        <ImageResultPlaceholder
          source={source()}
          {...(info().reason !== undefined
            ? { reason: info().reason }
            : {})}
        />
      )}
    >
      <Match when={info().src && !display().decodeError}>
        <div class={toolImageRow}>
          <Show when={openable()} fallback={image()}>
            <button
              type="button"
              class={toolImageButton}
              onClick={() => open()}
              aria-label="Open Image"
              ref={(el) => {
                if (expand)
                  attachImagePinch(el, () => open)
              }}
            >
              {image()}
            </button>
          </Show>
          {description()}
        </div>
      </Match>
      {/* The size of a file image is known, so the row holds its box in every state:
          while the image waits, while it loads, and when its read failed. The image
          then replaces the box, and the row keeps its height. Only a file image takes
          the box. No read gives an image with no file, so no image can replace its box:
          such an image shows its label, and the link of an external image. */}
      <Match when={filePath() && reserved()}>
        <div class={toolImageRow}>
          {/* A box with no status stands for the image, and states it to a reader who
              cannot see it. A box with a status holds text and a button, which the
              image role would hide from that reader. */}
          <div
            class={toolImageBox}
            classList={{
              [toolImageBoxFailed]: failed(),
            }}
            style={sizeStyle()}
            data-size-reserved="1"
            role={hasStatus()
              ? undefined
              : 'img'}
            aria-label={hasStatus()
              ? undefined
              : imageLabel()}
          >
            <Show when={hasStatus()}>{status()}</Show>
          </div>
          {description()}
        </div>
      </Match>
      <Match when={hasStatus()}>
        <div class={toolImageRow}>{status()}</div>
      </Match>
    </Switch>
  )
}

export function ArtifactImageResultView(props: ComponentProps<typeof ImageResultView> & {
  artifact?: ArtifactInlineContext | undefined
  premeasure?: boolean | undefined
}): JSX.Element {
  const expand = useChatImageExpansion()
  const source = createMemo(() => props.source)
  const locator = createMemo(() => embeddedImageArtifactLocator(source(), props.index))
  const savedView = createMemo(() => {
    const key = locator()
    if (key === undefined)
      return undefined
    const result = props.artifact?.lookup(key)?.result
    return result?.case === 'view'
      ? result.value
      : undefined
  })
  const workerId = createMemo(() => props.artifact?.workerId)
  const playbackView = () => {
    const revision = savedView()?.revision?.ref?.revisionId
    const worker = workerId()
    return worker && revision
      ? artifactViewState(worker, revision)
      : undefined
  }
  const visible = createMemo(() => !props.premeasure && props.artifact?.visible() === true)
  const animation = () => rowAnimation(source())
  const hiddenRaster = createMemo(() => {
    if (props.artifact === undefined || locator() === undefined || visible())
      return undefined
    const playback = animation()
    if (playback)
      return { playback, dimensions: undefined }
    const inline = parseDataImageUrl(imageRenderInfo(props.source).src)
    if (!inline || !isArtifactRasterMediaType(inline.mimeType))
      return undefined
    // Hidden copies reserve the raster's box without decoding its payload or scanning animation frames.
    const dimensions = props.source.dimensions ?? sniffImageDimensionsFromBase64(inline.base64)
    return {
      playback: undefined,
      dimensions: dimensions && withinRasterLimits(dimensions.width, dimensions.height)
        ? dimensions
        : undefined,
    }
  })
  const useRasterViewer = createMemo(() => {
    if (!visible() || locator() === undefined)
      return undefined
    const playback = animation()
    if (!playback)
      return undefined
    const image = decodeImageBytes(source())
    return image
      ? { ...playback, bytes: image.content }
      : undefined
  })
  const fallbackActions = createMemo((): ImageRenderActions | undefined => {
    const actions = props.actions
    const saved = savedView()
    if (!actions || !saved?.revision?.ref)
      return actions
    const address = artifactViewAddress(saved)
    const open = props.artifact?.open
    if (expand && address && open)
      return { ...actions, openImage: () => open(address) }
    const { openImage: _openImage, ...remaining } = actions
    return remaining
  })

  return (
    <ArtifactOccurrence context={props.artifact} locator={locator()} measure={props.premeasure}>
      <Show
        when={hiddenRaster()}
        fallback={(
          <Show when={useRasterViewer()} fallback={<ImageResultView {...props} actions={fallbackActions()} />}>
            {image => (
              <ArtifactRaster
                source={image()}
                title={props.source.description || props.title || 'Generated image'}
                visible
                inline
                view={playbackView()}
                readiness={props.readiness}
                extraActions={expand || fallbackActions()?.openImage
                  ? (
                      <IconButton
                        icon={Maximize2}
                        size="sm"
                        title="Open Image"
                        onClick={() => openImageResult({ ...props, actions: fallbackActions() }, image(), expand)}
                      />
                    )
                  : undefined}
              />
            )}
          </Show>
        )}
      >
        {raster => (
          <Show
            when={raster().playback}
            fallback={(
              <div class={toolImageRow}>
                <Show when={raster().dimensions}>
                  {dimensions => <div class={toolImageBox} aria-hidden="true" style={imageReservationStyle(dimensions())} />}
                </Show>
                <Show when={props.source.description}>
                  <div class={toolInputSummary}>{props.source.description}</div>
                </Show>
              </div>
            )}
          >
            {playback => (
              <>
                <div class={artifactPanZoomInline} aria-hidden="true" />
                <Show when={!playback().canPlay}><InvalidAnimation /></Show>
              </>
            )}
          </Show>
        )}
      </Show>
    </ArtifactOccurrence>
  )
}

/** Every image a tool result carries, in wire order. */
export function ImageResultList(props: {
  sources: readonly ImageResultSource[]
  /** Number of images that the message renders before this list. */
  indexOffset?: number
  /** See {@link ImageResultView}'s own `title`. */
  title?: string
  actions?: ImageRenderActions
  holdDisplay?: () => boolean
  /** See {@link ImageResultView}'s own `readiness`. */
  readiness?: RenderReadiness | undefined
  artifact?: ArtifactInlineContext | undefined
  premeasure?: boolean | undefined
}): JSX.Element {
  return (
    <For each={props.sources}>
      {(source, index) => (
        <ArtifactImageResultView
          source={source}
          index={(props.indexOffset ?? 0) + index()}
          {...(props.title === undefined
            ? {}
            : { title: props.title })}
          {...(props.actions === undefined
            ? {}
            : { actions: props.actions })}
          {...(props.holdDisplay === undefined
            ? {}
            : { holdDisplay: props.holdDisplay })}
          readiness={props.readiness}
          artifact={props.artifact}
          premeasure={props.premeasure}
        />
      )}
    </For>
  )
}

function ImageResultPlaceholder(props: {
  source: ImageResultSource
  reason?: ImageSkipReason
}): JSX.Element {
  const externalUrl = () => {
    const url = props.source.url ?? ''
    return url.startsWith('http://') || url.startsWith('https://')
      ? url
      : ''
  }
  // The same wording the Markdown path emits, from the one helper -- a reader
  // who meets the same refused image in a quote reads the same sentence.
  const label = () => imageSkipPlaceholder(props.reason, props.source.mimeType)
  return (
    <div class={toolImageRow}>
      <Show
        when={externalUrl()}
        fallback={<div class={toolInputSummary}>{label()}</div>}
      >
        {url => (
          <div class={toolInputSummary}>
            {label()}
            {' — '}
            <a
              href={url()}
              target="_blank"
              rel="noopener noreferrer nofollow"
              referrerpolicy="no-referrer"
              {...{ [UNTRUSTED_LINK_ATTRIBUTE]: '' }}
            >
              Open ↗
            </a>
          </div>
        )}
      </Show>
    </div>
  )
}
