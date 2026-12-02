import type { JSX } from 'solid-js'
import type { MarkdownRenderContext } from './renderContext'
import type { ZoomMode } from '~/components/common/panZoomMath'
import type { MermaidRenderResult } from '~/lib/mermaidProtocol'
import Check from 'lucide-solid/icons/check'
import Copy from 'lucide-solid/icons/copy'
import Download from 'lucide-solid/icons/download'
import Maximize2 from 'lucide-solid/icons/maximize-2'
import { createEffect, createMemo, createRenderEffect, createSignal, Match, onCleanup, Show, Switch } from 'solid-js'
import { Portal } from 'solid-js/web'
import { Dialog } from '~/components/common/Dialog'
import { IconButton } from '~/components/common/IconButton'
import { PanZoomViewport } from '~/components/common/PanZoomViewport'
import { PillGroup } from '~/components/common/PillGroup'
import { useUntrustedLinkConfirm } from '~/components/common/untrustedLinkConfirm'
import { useCopyButton } from '~/hooks/useCopyButton'
import { cachedInnerHtml } from '~/lib/htmlFragmentCache'
import { tooltipPathForLocalLink } from '~/lib/localLinks'
import { DIAGRAM_LINK_ATTRIBUTE, DIAGRAM_LOCAL_LINK_ATTRIBUTE } from '~/lib/mermaidProtocol'
import { getCachedMermaidSvg, requestMermaidSvg } from '~/lib/renderMermaid'
import { activateUntrustedLink, linkLabelFromText } from '~/lib/untrustedLinks'
import { hasSelectionInside } from './markdownHtmlSegment'
import { createMarkdownLinkTooltip } from './markdownLinkTooltip'
import { MarkdownLocalLinkProvider, useMarkdownLocalLinks, withMarkdownLocalLinkBeforeActivate } from './markdownLocalLinks'
import * as styles from './MermaidBlock.css'
import { downloadMermaidSvg } from './mermaidExport'
import { useRenderReadiness, useReplacingReadiness } from './renderReadiness'
import { SkeletonLines } from './widgets/ChatRowSkeleton'

type MermaidViewMode = 'diagram' | 'source'

const DIAGRAM_PENDING_SKELETON_HEIGHT_PX = 160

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

interface DiagramStageProps {
  svg: string
  class?: string | undefined
  interactive: boolean
  disableLinkTooltips: boolean
  isDragging?: (() => boolean) | undefined
  naturalSize?: { w: number, h: number } | undefined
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
  const localLinksActive = () => Boolean(localLinks?.workerId)
  const [stageEl, setStageEl] = createSignal<HTMLDivElement | undefined>(undefined)

  const hasLinks = createMemo(() =>
    props.svg.includes(DIAGRAM_LINK_ATTRIBUTE)
    || (localLinksActive() && props.svg.includes(DIAGRAM_LOCAL_LINK_ATTRIBUTE)),
  )

  const linkTooltip = createMarkdownLinkTooltip({
    bodyEl: stageEl,
    html: () => props.svg,
    enabled: () => props.interactive && !props.disableLinkTooltips,
    hasTargets: hasLinks,
    localActive: localLinksActive,
    resolveTarget: (node, root) => findDiagramLinkTarget(node, root, localLinksActive()),
    isLocalTarget: target => target.hasAttribute(DIAGRAM_LOCAL_LINK_ATTRIBUTE),
    getTooltipText: (target) => {
      const external = target.getAttribute(DIAGRAM_LINK_ATTRIBUTE)
      if (external)
        return external
      const localHref = target.getAttribute(DIAGRAM_LOCAL_LINK_ATTRIBUTE)
      if (!localHref || !localLinks?.workerId)
        return undefined
      return tooltipPathForLocalLink(localHref, {
        baseDir: localLinks.baseDir,
        workingDir: localLinks.workingDir,
        homeDir: localLinks.homeDir,
        flavor: localLinks.flavor,
      })
    },
  })

  // Apply natural pixel dimensions when mounted inside PanZoomViewport and sync
  // link accessibility attributes on sanitized `<g data-diagram-*>` wrappers.
  createEffect(() => {
    const el = stageEl()
    void props.svg
    const active = props.interactive
    const localActive = localLinksActive()
    const natural = props.naturalSize
    if (!el)
      return

    const svgEl = el.querySelector<SVGSVGElement>('svg') ?? undefined
    props.onSvgMount?.(svgEl)
    if (svgEl && natural) {
      svgEl.style.maxWidth = 'none'
      svgEl.style.width = `${natural.w}px`
      svgEl.style.height = `${natural.h}px`
    }

    for (const node of el.querySelectorAll(`[${DIAGRAM_LINK_ATTRIBUTE}]`)) {
      if (active) {
        node.setAttribute('role', 'link')
        node.setAttribute('tabindex', '0')
      }
      else {
        node.removeAttribute('role')
        node.removeAttribute('tabindex')
      }
    }

    for (const node of el.querySelectorAll(`[${DIAGRAM_LOCAL_LINK_ATTRIBUTE}]`)) {
      if (active && localActive) {
        node.setAttribute('role', 'link')
        node.setAttribute('tabindex', '0')
      }
      else {
        node.removeAttribute('role')
        node.removeAttribute('tabindex')
      }
    }
  })

  const activateTarget = (target: Element, externalOnly = false) => {
    const externalUri = target.getAttribute(DIAGRAM_LINK_ATTRIBUTE)
    if (externalUri) {
      linkTooltip.dismiss()
      void activateUntrustedLink(
        externalUri,
        linkLabelFromText(target.textContent ?? ''),
        confirmLink,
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

  const handleClick = (event: MouseEvent) => {
    if (!props.interactive || !hasLinks())
      return
    if (event.button !== 0 || event.defaultPrevented)
      return
    if (props.isDragging?.())
      return
    const el = stageEl()
    if (!el || hasSelectionInside(el))
      return
    const target = findDiagramLinkTarget(event.target, el, localLinksActive())
    if (!target)
      return
    activateTarget(target)
  }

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

  const handleKeyDown = (event: KeyboardEvent) => {
    if (!props.interactive || !hasLinks())
      return
    if (event.repeat || event.ctrlKey || event.metaKey || event.altKey)
      return
    if (event.key !== 'Enter' && event.key !== ' ')
      return
    if (event.key === ' ' && event.shiftKey)
      return
    const el = stageEl()
    if (!el)
      return
    const target = findDiagramLinkTarget(event.target, el, localLinksActive())
    if (!target)
      return
    event.preventDefault()
    event.stopPropagation()
    activateTarget(target)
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
          cachedInnerHtml(() => props.svg)(el)
          setStageEl(el)
          onCleanup(() => {
            props.onSvgMount?.(undefined)
            setStageEl(prev => (prev === el
              ? undefined
              : prev))
          })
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

export interface MermaidBlockProps {
  source: string
  sourceHtml: string
  open: boolean
  blockKey: string
  context?: MarkdownRenderContext | undefined
  disableLinkTooltips?: boolean | undefined
  nonInteractive?: boolean | undefined
  defer?: (() => boolean) | undefined
  reportReadiness?: (() => boolean) | undefined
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

  const [localView, setLocalView] = createSignal<MermaidViewMode>('diagram')
  const [expanded, setExpanded] = createSignal(false)
  const [dialogZoom, setDialogZoom] = createSignal<ZoomMode>('fit')
  const [dialogDragging, setDialogDragging] = createSignal(false)
  const [hasPainted, setHasPainted] = createSignal(false)
  const [lastPainted, setLastPainted] = createSignal<{ source: string, result: MermaidRenderResult } | undefined>(undefined)

  let inlineSvgEl: SVGSVGElement | undefined
  let dialogSvgEl: SVGSVGElement | undefined

  const selectedView = (): MermaidViewMode => {
    const stored = props.context?.getBlockUiState?.(props.blockKey)
    if (stored === 'diagram' || stored === 'source')
      return stored
    return localView()
  }

  const setView = (next: MermaidViewMode) => {
    setLocalView(next)
    props.context?.setBlockUiState?.(props.blockKey, next, { affectsHeight: true })
  }

  const renderResult = createMemo<MermaidRenderResult | undefined>(() => {
    if (props.open)
      return undefined
    if (isDeferred())
      return getCachedMermaidSvg(props.source, props.context?.createdAt)
    return requestMermaidSvg(props.source, {
      createdAt: props.context?.createdAt,
      ...(props.context?.rowOffscreen !== undefined
        ? { isLowPriority: props.context.rowOffscreen }
        : {}),
    })
  })

  createRenderEffect(() => {
    if (props.open) {
      setHasPainted(true)
      return
    }
    const next = renderResult()
    if (next !== undefined) {
      setLastPainted({ source: props.source, result: next })
      setHasPainted(true)
    }
  })

  const isWaitingForWorker = () => !props.open && !isDeferred() && renderResult() === undefined
  const shouldReportReadiness = () => props.reportReadiness?.() !== false
  const pendingBeforeFirstPaint = () => shouldReportReadiness() && !hasPainted() && isWaitingForWorker()
  const replacingAfterFirstPaint = () => shouldReportReadiness() && hasPainted() && isWaitingForWorker()

  const drawsOwnSkeleton = useRenderReadiness(() => props.context, pendingBeforeFirstPaint)
  useReplacingReadiness(() => props.context, replacingAfterFirstPaint)

  const displayResult = createMemo<MermaidRenderResult | undefined>(() => {
    if (props.open)
      return undefined
    const live = renderResult()
    if (live !== undefined)
      return live
    const prev = lastPainted()
    return prev?.source === props.source
      ? prev.result
      : undefined
  })

  const okResult = () => {
    const res = displayResult()
    return res?.ok ? res : undefined
  }

  const errorResult = () => {
    const res = displayResult()
    return res && !res.ok
      ? res
      : undefined
  }

  const { copied, copy } = useCopyButton(() => (isPremeasure()
    ? undefined
    : props.source))

  const handleDownload = () => {
    const svgEl = dialogSvgEl ?? inlineSvgEl
    if (svgEl) {
      downloadMermaidSvg(svgEl)
      return
    }
    const ok = okResult()
    if (!ok)
      return
    const host = document.createElement('div')
    host.style.position = 'fixed'
    host.style.left = '-99999px'
    host.style.visibility = 'hidden'
    host.innerHTML = ok.svg
    document.body.appendChild(host)
    try {
      const offscreenSvg = host.querySelector<SVGSVGElement>('svg')
      if (offscreenSvg)
        downloadMermaidSvg(offscreenSvg)
    }
    finally {
      host.remove()
    }
  }

  const openExpanded = () => {
    setDialogZoom('fit')
    setDialogDragging(false)
    setExpanded(true)
  }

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

  const renderHeader = () => {
    if (isNonInteractive())
      return null

    if (isPremeasure()) {
      return (
        <div class={styles.header} aria-hidden="true">
          <span class={styles.headerLabel}>Mermaid</span>
        </div>
      )
    }

    if (props.open) {
      return (
        <div class={styles.header}>
          <div class={styles.headerLeft}>
            <span class={styles.headerLabel}>Mermaid</span>
          </div>
          <div class={styles.headerRight}>
            <IconButton
              icon={copied()
                ? Check
                : Copy}
              size="sm"
              title={copied()
                ? 'Copied'
                : 'Copy source'}
              onClick={copy}
            />
          </div>
        </div>
      )
    }

    const failed = errorResult() !== undefined
    const ready = okResult() !== undefined
    return (
      <div class={styles.header}>
        <div class={styles.headerLeft}>
          <PillGroup<MermaidViewMode>
            small
            label="Mermaid display"
            options={[
              {
                key: 'diagram',
                label: 'Diagram',
                ...(failed
                  ? { disabledReason: 'Diagram failed to render' }
                  : {}),
              },
              {
                key: 'source',
                label: 'Source',
              },
            ]}
            selectedKey={failed
              ? 'source'
              : selectedView()}
            onSelect={setView}
          />
        </div>
        <div class={styles.headerRight}>
          <IconButton
            icon={copied()
              ? Check
              : Copy}
            size="sm"
            title={copied()
              ? 'Copied'
              : 'Copy source'}
            onClick={copy}
          />
          <Show when={ready}>
            <IconButton
              icon={Download}
              size="sm"
              title="Download SVG"
              onClick={handleDownload}
            />
            <IconButton
              icon={Maximize2}
              size="sm"
              title="Expand diagram"
              onClick={openExpanded}
            />
          </Show>
        </div>
      </div>
    )
  }

  const renderSourceBlock = () => (
    <div
      class={styles.sourceWrap}
      data-no-code-copy=""
      ref={cachedInnerHtml(() => props.sourceHtml)}
    />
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
      <div class={styles.card} data-mermaid-card="">
        {renderHeader()}
        <Switch fallback={renderSourceBlock()}>
          <Match when={props.open}>
            {renderSourceBlock()}
          </Match>
          <Match when={errorResult()}>
            {err => (
              <>
                <div class={styles.errorBanner} role="alert">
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
                onSvgMount={(el) => { inlineSvgEl = el }}
              />
            )}
          </Match>
        </Switch>
      </div>
      <Show when={expanded() && okResult()}>
        {ok => (
          <Portal>
            <Dialog huge title="Mermaid diagram" onClose={closeExpanded} data-testid="mermaid-expand-dialog">
              <div class={styles.expandedBody}>
                <MarkdownLocalLinkProvider value={dialogLocalLinks}>
                  <PanZoomViewport
                    allowTextSelection
                    contentSize={{ w: ok().width, h: ok().height }}
                    zoom={dialogZoom()}
                    onZoomChange={setDialogZoom}
                    onDragStateChange={setDialogDragging}
                    extraActions={(
                      <>
                        <IconButton
                          icon={copied()
                            ? Check
                            : Copy}
                          size="sm"
                          title={copied()
                            ? 'Copied'
                            : 'Copy source'}
                          onClick={copy}
                        />
                        <IconButton
                          icon={Download}
                          size="sm"
                          title="Download SVG"
                          onClick={handleDownload}
                        />
                      </>
                    )}
                  >
                    <MermaidSvgStage
                      svg={ok().svg}
                      class={styles.expandedSvgStage}
                      interactive
                      disableLinkTooltips={props.disableLinkTooltips === true}
                      isDragging={dialogDragging}
                      naturalSize={{ w: ok().width, h: ok().height }}
                      onSvgMount={(el) => { dialogSvgEl = el }}
                    />
                  </PanZoomViewport>
                </MarkdownLocalLinkProvider>
              </div>
            </Dialog>
          </Portal>
        )}
      </Show>
    </Show>
  )
}
