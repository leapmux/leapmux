import type { JSX } from 'solid-js'
import type { MarkdownRenderContext } from './renderContext'
import type { PanZoomViewportProps } from '~/components/common/PanZoomViewport'
import type { MermaidRenderResult } from '~/lib/mermaidProtocol'
import Check from 'lucide-solid/icons/check'
import Copy from 'lucide-solid/icons/copy'
import Download from 'lucide-solid/icons/download'
import Maximize2 from 'lucide-solid/icons/maximize-2'
import { createEffect, createMemo, createRenderEffect, createSignal, Match, onCleanup, Show, Switch } from 'solid-js'
import { IconButton } from '~/components/common/IconButton'
import { PanZoomViewport } from '~/components/common/PanZoomViewport'
import { PillGroup } from '~/components/common/PillGroup'
import { useUntrustedLinkConfirm } from '~/components/common/untrustedLinkConfirm'
import { ViewerActions } from '~/components/common/viewerActions'
import { useCopyButton } from '~/hooks/useCopyButton'
import { joinClassNames } from '~/lib/classNames'
import { cachedInnerHtml } from '~/lib/htmlFragmentCache'
import { tooltipPathForLocalLink } from '~/lib/localLinks'
import { DIAGRAM_LINK_ATTRIBUTE, DIAGRAM_LOCAL_LINK_ATTRIBUTE } from '~/lib/mermaidProtocol'
import { getCachedMermaidSvg, requestMermaidSvg } from '~/lib/renderMermaid'
import { activateUntrustedLink, linkLabelFromText } from '~/lib/untrustedLinks'
import { ExpandedViewer, OpenInTabButton } from './ExpandedViewer'
import { createDelegatedLinkHandlers, localLinkPathOptions } from './markdownHtmlSegment'
import { createMarkdownLinkTooltip } from './markdownLinkTooltip'
import { MarkdownLocalLinkProvider, useMarkdownLocalLinks, withMarkdownLocalLinkBeforeActivate } from './markdownLocalLinks'
import * as styles from './MermaidBlock.css'
import { downloadMermaidSvg } from './mermaidExport'
import { useRenderReadiness, useReplacingReadiness } from './renderReadiness'
import * as cardStyles from './richMarkdownCard.css'
import { SkeletonLines } from './widgets/ChatRowSkeleton'

type MermaidViewMode = 'diagram' | 'source'

const DIAGRAM_PENDING_SKELETON_HEIGHT_PX = 160
const INLINE_STAGE_PADDING_FALLBACK_PX = 24

function findDiagramLinkTarget(
  start: EventTarget | null,
  root: HTMLElement,
  localActive: boolean,
): Element | undefined {
  if (!(start instanceof Node))
    return undefined
  const el = start instanceof Element
    ? start
    : start.parentElement
  if (!el || !root.contains(el))
    return undefined
  const external = el.closest(`[${DIAGRAM_LINK_ATTRIBUTE}]`)
  if (external && root.contains(external))
    return external
  if (!localActive)
    return undefined
  const local = el.closest(`[${DIAGRAM_LOCAL_LINK_ATTRIBUTE}]`)
  if (local && root.contains(local))
    return local
  return undefined
}

function syncDiagramLinkAttrs(
  root: HTMLElement,
  attr: string,
  active: boolean,
  isExternal: boolean,
): void {
  for (const node of root.querySelectorAll(`[${attr}]`)) {
    if (active) {
      node.setAttribute('role', 'link')
      node.setAttribute('tabindex', '0')
    }
    else {
      node.removeAttribute('role')
      node.removeAttribute('tabindex')
    }
    if (isExternal) {
      if (active)
        node.setAttribute('data-diagram-link-active', '')
      else
        node.removeAttribute('data-diagram-link-active')
    }
  }
}

function CopySourceButton(props: { copied: boolean, onClick: () => void, size?: 'sm' | 'lg' }): JSX.Element {
  return (
    <IconButton
      icon={props.copied
        ? Check
        : Copy}
      size={props.size ?? 'sm'}
      title={props.copied
        ? 'Copied'
        : 'Copy Source'}
      onClick={props.onClick}
    />
  )
}

function DownloadSvgButton(props: { onClick: () => void, size?: 'sm' | 'lg' }): JSX.Element {
  return (
    <IconButton
      icon={Download}
      size={props.size ?? 'sm'}
      title="Download SVG"
      onClick={props.onClick}
    />
  )
}

interface DiagramStageProps {
  svg: string
  class?: string | undefined
  interactive: boolean
  disableLinkTooltips: boolean
  naturalSize?: { w: number, h: number } | undefined
  /** Intrinsic dimensions of an inline stage SVG so tall diagrams scale to fit without creating an inner scrollbar. */
  inlineFitSize?: { w: number, h: number } | undefined
  onSvgMount?: ((el: SVGSVGElement | undefined) => void) | undefined
}

/**
 * Interactive sanitized-SVG host shared by the inline chat stage and the
 * expanded `<PanZoomViewport>` dialog. Wires diagram external/local link roles,
 * click/auxclick/keyboard activation, and delegated link tooltips.
 */
function MermaidSvgStage(props: DiagramStageProps): JSX.Element {
  const localLinks = useMarkdownLocalLinks()
  const confirmLink = useUntrustedLinkConfirm()
  const localLinksActive = () => props.interactive && Boolean(localLinks?.workerId)
  const [stageEl, setStageEl] = createSignal<HTMLDivElement | undefined>(undefined)
  const svg = createMemo(() => props.svg)

  const hasExternalLinks = createMemo(() => svg().includes(DIAGRAM_LINK_ATTRIBUTE))
  const hasLocalLinks = createMemo(() => svg().includes(DIAGRAM_LOCAL_LINK_ATTRIBUTE))
  const hasLinks = createMemo(() => hasExternalLinks() || (localLinksActive() && hasLocalLinks()))

  const linkTooltip = createMarkdownLinkTooltip({
    bodyEl: stageEl,
    html: svg,
    enabled: () => props.interactive && !props.disableLinkTooltips,
    hasTargets: hasLinks,
    localActive: localLinksActive,
    resolveTarget: (node, root) => findDiagramLinkTarget(node, root, localLinksActive()),
    isLocalTarget: target => target.hasAttribute(DIAGRAM_LOCAL_LINK_ATTRIBUTE),
    getTooltipText: (target) => {
      const external = target.getAttribute(DIAGRAM_LINK_ATTRIBUTE)
      if (external)
        return external
      const local = target.getAttribute(DIAGRAM_LOCAL_LINK_ATTRIBUTE)
      if (!local || !localLinks?.workerId)
        return undefined
      return tooltipPathForLocalLink(local, localLinkPathOptions(localLinks))
    },
  })

  // Apply natural pixel dimensions when mounted inside PanZoomViewport, mark
  // the inline `<svg>` selectable for selection/quote traversal, and sync
  // interactive link roles/tabindex attributes.
  createEffect(() => {
    const el = stageEl()
    void svg()
    const size = props.naturalSize
    const fitSize = props.inlineFitSize
    const interactive = props.interactive
    const localActive = localLinksActive()
    if (!el)
      return

    const svgEl = el.querySelector('svg') as SVGSVGElement | null
    if (svgEl) {
      svgEl.setAttribute('data-selectable-svg', '')
      if (size) {
        svgEl.style.width = `${size.w}px`
        svgEl.style.height = `${size.h}px`
        svgEl.style.maxWidth = 'none'
      }
      else if (fitSize && fitSize.w > 0 && fitSize.h > 0) {
        const cs = getComputedStyle(el)
        const padY = Number.parseFloat(cs.paddingTop) + Number.parseFloat(cs.paddingBottom)
        const verticalPad = Number.isFinite(padY) && padY > 0
          ? padY
          : INLINE_STAGE_PADDING_FALLBACK_PX
        const maxH = Math.max(1, cardStyles.MAX_RICH_BLOCK_HEIGHT_PX - verticalPad)
        if (fitSize.h > maxH) {
          svgEl.style.width = `${fitSize.w * (maxH / fitSize.h)}px`
          svgEl.style.height = 'auto'
          svgEl.style.maxWidth = '100%'
        }
      }
    }
    props.onSvgMount?.(svgEl ?? undefined)

    if (hasExternalLinks())
      syncDiagramLinkAttrs(el, DIAGRAM_LINK_ATTRIBUTE, interactive, true)
    if (hasLocalLinks())
      syncDiagramLinkAttrs(el, DIAGRAM_LOCAL_LINK_ATTRIBUTE, localActive, false)
  })

  onCleanup(() => {
    props.onSvgMount?.(undefined)
  })

  const activateTarget = (target: Element, externalOnly = false) => {
    const externalUri = target.getAttribute(DIAGRAM_LINK_ATTRIBUTE)
    if (externalUri) {
      linkTooltip.dismiss()
      void activateUntrustedLink(
        externalUri,
        linkLabelFromText(target.textContent ?? ''),
        confirmLink.confirm,
        confirmLink.policy(),
      )
      return
    }
    if (externalOnly)
      return
    const localHref = target.getAttribute(DIAGRAM_LOCAL_LINK_ATTRIBUTE)
    if (localHref && localLinks?.workerId) {
      linkTooltip.dismiss()
      localLinks.onActivate(localHref)
    }
  }

  const { handleClick, handleKeyDown } = createDelegatedLinkHandlers<Element>({
    rootEl: stageEl,
    enabled: () => props.interactive && hasLinks(),
    findTarget: (start, root) => findDiagramLinkTarget(start, root, localLinksActive()),
    onActivate: target => activateTarget(target),
  })

  const handleAuxClick = (event: MouseEvent) => {
    if (!props.interactive || !hasLinks())
      return
    if (event.button !== 1 || event.defaultPrevented)
      return
    const el = stageEl()
    if (!el)
      return
    const target = findDiagramLinkTarget(event.target, el, false)
    if (!target)
      return
    event.preventDefault()
    activateTarget(target, true)
  }

  return (
    <>
      <div
        class={props.class}
        data-mermaid-block=""
        data-local-links-active={localLinksActive()
          ? ''
          : undefined}
        ref={(el) => {
          cachedInnerHtml(svg)(el)
          setStageEl(el)
          onCleanup(() => setStageEl(prev => (prev === el
            ? undefined
            : prev)))
        }}
        onClick={handleClick}
        onAuxClick={handleAuxClick}
        on:keydown={handleKeyDown}
        onPointerOver={linkTooltip.onPointerOver}
        onPointerOut={linkTooltip.onPointerOut}
        onFocusIn={linkTooltip.onFocusIn}
        onFocusOut={linkTooltip.onFocusOut}
      />
      <linkTooltip.Popover />
    </>
  )
}

export type MermaidViewportOptions = Pick<PanZoomViewportProps, 'class' | 'panState' | 'zoom' | 'onZoomChange'>

export interface MermaidBlockProps {
  viewport?: MermaidViewportOptions | undefined
  source: string
  sourceHtml: string
  open: boolean
  blockKey: string
  context?: MarkdownRenderContext | undefined
  disableLinkTooltips?: boolean | undefined
  nonInteractive?: boolean | undefined
  defer?: (() => boolean) | undefined
  extraHeaderActions?: JSX.Element
  openInTab?: (() => void) | undefined
}

/**
 * Render a `mermaid` fenced code block using the dedicated lazy Pele worker:
 * streaming source while unclosed, Warm Precision Diagram/Source card once
 * closed, error banner with source fallback, SVG export with resolved CSS
 * variables, active diagram links, and an expanded `<PanZoomViewport>` dialog.
 */
export function MermaidBlock(props: MermaidBlockProps): JSX.Element {
  const localLinks = useMarkdownLocalLinks()
  const isPremeasure = () => props.context?.premeasureMode === true
  const isNonInteractive = () => props.nonInteractive === true
  const isDeferred = () => props.defer?.() === true
  const open = createMemo(() => props.open)
  const source = createMemo(() => props.source)
  const sourceHtml = createMemo(() => props.sourceHtml)

  const [localView, setLocalView] = createSignal<MermaidViewMode>('diagram')
  const [expanded, setExpanded] = createSignal(false)
  const [hasPainted, setHasPainted] = createSignal(false)
  const [lastPainted, setLastPainted] = createSignal<{ source: string, result: MermaidRenderResult } | undefined>(undefined)

  let cardEl: HTMLDivElement | undefined
  let inlineSvgEl: SVGSVGElement | undefined

  const selectedView = (): MermaidViewMode => {
    const stored = props.context?.getBlockUiState?.(props.blockKey)
    if (stored === 'diagram' || stored === 'source')
      return stored
    return localView()
  }

  const setView = (next: MermaidViewMode) => {
    setLocalView(next)
    props.context?.setBlockUiState?.(props.blockKey, next)
  }

  const renderResult = createMemo<MermaidRenderResult | undefined>(() => {
    if (open())
      return undefined
    if (isDeferred())
      return getCachedMermaidSvg(source(), props.context?.createdAt)
    return requestMermaidSvg(source(), {
      createdAt: props.context?.createdAt,
      ...(props.context?.rowOffscreen !== undefined
        ? { isLowPriority: props.context.rowOffscreen }
        : {}),
    })
  })

  createRenderEffect(() => {
    if (open()) {
      setHasPainted(true)
      return
    }
    const next = renderResult()
    if (next !== undefined) {
      setLastPainted({
        source: source(),
        result: next,
      })
      setHasPainted(true)
    }
  })

  const isWaitingForWorker = () => !open() && !isDeferred() && renderResult() === undefined
  const pendingBeforeFirstPaint = () => !hasPainted() && isWaitingForWorker()
  const replacingAfterFirstPaint = () => hasPainted() && isWaitingForWorker()

  const drawsOwnSkeleton = useRenderReadiness(() => props.context, pendingBeforeFirstPaint)
  useReplacingReadiness(() => props.context, replacingAfterFirstPaint)

  const displayResult = createMemo<MermaidRenderResult | undefined>(() => {
    if (open())
      return undefined
    const live = renderResult()
    if (live !== undefined)
      return live
    const prev = lastPainted()
    return prev?.source === source()
      ? prev.result
      : undefined
  })

  const okResult = createMemo(() => {
    const res = displayResult()
    return res?.ok ? res : undefined
  })

  const errorResult = createMemo(() => {
    const res = displayResult()
    return res && !res.ok
      ? res
      : undefined
  })

  // Close the expanded modal if the diagram leaves the rendered `ok` state so
  // it never auto-reopens unexpectedly when `okResult` recovers later.
  createEffect(() => {
    if (!okResult() && expanded())
      setExpanded(false)
  })

  const { copied, copy } = useCopyButton(() => (isPremeasure()
    ? undefined
    : source()))

  const handleDownload = () => {
    downloadMermaidSvg({
      svgEl: inlineSvgEl,
      svgMarkup: okResult()?.svg,
      hostParent: cardEl,
    })
  }

  const openExpanded = () => setExpanded(true)
  const closeExpanded = () => setExpanded(false)
  const dialogLocalLinks = withMarkdownLocalLinkBeforeActivate(localLinks, closeExpanded)

  const formatErrorMessage = (err: Extract<MermaidRenderResult, { ok: false }>) => {
    const loc = err.line !== undefined
      ? ` (line ${err.line}${err.column !== undefined
        ? `, column ${err.column}`
        : ''})`
      : ''
    return `Mermaid diagram failed to render${loc}: ${err.message}`
  }

  const pillOptions = createMemo(() => [
    {
      key: 'diagram' as const,
      label: 'Diagram',
      ...(errorResult() !== undefined
        ? { disabledReason: 'Diagram failed to render' }
        : {}),
    },
    {
      key: 'source' as const,
      label: 'Source',
    },
  ] as const)

  const renderSourceBlock = () => (
    <div
      class={styles.sourceWrap}
      data-no-code-copy=""
      ref={cachedInnerHtml(sourceHtml)}
    />
  )

  const renderInlineCard = () => (
    <div ref={cardEl} class={cardStyles.card} data-mermaid-card="">
      <Show when={!isNonInteractive()}>
        <Show
          when={!isPremeasure()}
          fallback={(
            <div class={cardStyles.header} aria-hidden="true" data-selection-skip="">
              <span class={styles.headerLabel}>Mermaid</span>
            </div>
          )}
        >
          <div class={cardStyles.header} data-selection-skip="">
            <Show when={props.context?.sourceViewInParent !== true}>
              <div class={cardStyles.headerLeft}>
                <Show
                  when={!open()}
                  fallback={<span class={styles.headerLabel}>Mermaid</span>}
                >
                  <PillGroup<MermaidViewMode>
                    small
                    label="Mermaid display"
                    options={pillOptions()}
                    selectedKey={errorResult() !== undefined
                      ? 'source'
                      : selectedView()}
                    onSelect={setView}
                  />
                </Show>
              </div>
            </Show>
            <div class={cardStyles.headerRight}>
              <CopySourceButton copied={copied()} onClick={copy} />
              <Show when={!open() && okResult() !== undefined}>
                <DownloadSvgButton onClick={handleDownload} />
                <IconButton
                  icon={Maximize2}
                  size="sm"
                  title="Expand Diagram"
                  onClick={openExpanded}
                />
              </Show>
              {props.extraHeaderActions}
            </div>
          </div>
        </Show>
      </Show>
      <Switch fallback={renderSourceBlock()}>
        <Match when={errorResult()}>
          {err => (
            <>
              <div class={styles.errorBanner} role="alert" data-selection-skip="">
                {formatErrorMessage(err())}
              </div>
              {renderSourceBlock()}
            </>
          )}
        </Match>
        <Match when={okResult() && selectedView() === 'diagram'
          ? okResult()
          : undefined}
        >
          {ok => (
            <MermaidSvgStage
              svg={ok().svg}
              class={styles.stage}
              interactive={!isPremeasure() && !isNonInteractive()}
              disableLinkTooltips={props.disableLinkTooltips === true}
              inlineFitSize={{ w: ok().width, h: ok().height }}
              onSvgMount={(el) => { inlineSvgEl = el }}
            />
          )}
        </Match>
      </Switch>
    </div>
  )

  return (
    <Show
      when={!pendingBeforeFirstPaint()}
      fallback={drawsOwnSkeleton
        ? (
            <SkeletonLines
              height={DIAGRAM_PENDING_SKELETON_HEIGHT_PX}
              seed={`mermaid:${props.blockKey}`}
              testId="mermaid-pending"
            />
          )
        : null}
    >
      <Show when={props.viewport} fallback={renderInlineCard()}>
        {viewport => (
          <Show
            when={okResult()}
            fallback={(
              <>
                <ViewerActions><CopySourceButton size="lg" copied={copied()} onClick={copy} /></ViewerActions>
                <Show when={errorResult()}>
                  {err => <div class={styles.errorBanner} role="alert">{formatErrorMessage(err())}</div>}
                </Show>
                {renderSourceBlock()}
              </>
            )}
          >
            {ok => (
              <MermaidViewport
                {...viewport()}
                result={ok()}
                source={source()}
                disableLinkTooltips={props.disableLinkTooltips}
                extraActions={<IconButton icon={Maximize2} size="lg" title="Expand Diagram" onClick={openExpanded} />}
              />
            )}
          </Show>
        )}
      </Show>
      <Show when={expanded() && okResult()}>
        {ok => (
          <ExpandedViewer title="Mermaid diagram" onClose={closeExpanded} testId="mermaid-expand-dialog">
            <MarkdownLocalLinkProvider value={dialogLocalLinks}>
              <MermaidViewport
                result={ok()}
                source={source()}
                disableLinkTooltips={props.disableLinkTooltips}
                extraActions={(
                  <Show when={props.openInTab} keyed>
                    {open => <OpenInTabButton close={closeExpanded} open={open} />}
                  </Show>
                )}
              />
            </MarkdownLocalLinkProvider>
          </ExpandedViewer>
        )}
      </Show>
    </Show>
  )
}

/** The same zoomable, interactive diagram in the expanded viewer and in a tab. */
export function MermaidViewport(props: MermaidViewportOptions & {
  result: Extract<MermaidRenderResult, { ok: true }>
  source: string
  disableLinkTooltips?: boolean | undefined
  extraActions?: JSX.Element
}) {
  let svgEl: SVGSVGElement | undefined
  const { copied, copy } = useCopyButton(() => props.source)
  const size = createMemo(() => ({ w: props.result.width, h: props.result.height }))
  return (
    <>
      <ViewerActions>
        <CopySourceButton size="lg" copied={copied()} onClick={copy} />
        <DownloadSvgButton size="lg" onClick={() => downloadMermaidSvg({ svgEl, svgMarkup: props.result.svg })} />
        {props.extraActions}
      </ViewerActions>
      <PanZoomViewport
        allowTextSelection
        contentSize={size()}
        class={joinClassNames(styles.diagramViewport, props.class)}
        panState={props.panState}
        zoom={props.zoom}
        onZoomChange={props.onZoomChange}
      >
        <MermaidSvgStage
          svg={props.result.svg}
          class={styles.expandedSvgStage}
          interactive
          disableLinkTooltips={props.disableLinkTooltips === true}
          naturalSize={size()}
          onSvgMount={(el) => { svgEl = el }}
        />
      </PanZoomViewport>
    </>
  )
}
