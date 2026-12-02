import type { JSX } from 'solid-js'
import type { MarkdownRenderContext } from './renderContext'
import type { LocalMarkdownImageLease } from '~/lib/localMarkdownImages'
import type {
  MarkdownCarouselSegment,
  MarkdownHtmlSegment,
  MarkdownMermaidSegment,
} from '~/lib/markdownSegments'
import { createEffect, createMemo, createRenderEffect, createSignal, For, onCleanup, Show } from 'solid-js'
import { Portal } from 'solid-js/web'
import { applyCachedHtml } from '~/lib/htmlFragmentCache'
import {
  classifyLocalLinkKind,
  LOCAL_IMAGE_ALT_ATTRIBUTE,
  LOCAL_IMAGE_ATTRIBUTE,
  LOCAL_IMAGE_CLICKABLE_ATTRIBUTE,
  LOCAL_IMAGE_ERROR_CLASS,
  LOCAL_IMAGE_FALLBACK_CLASS,
  LOCAL_LINK_ATTRIBUTE,
  tooltipPathForLocalLink,
} from '~/lib/localLinks'
import {
  acquireLocalMarkdownImage,
  peekLocalMarkdownImage,
  probeLocalMarkdownImageDimensions,
} from '~/lib/localMarkdownImages'
import { RICH_SLOT_ATTRIBUTE } from '~/lib/markdownSegments'
import { syncMarkdownLinkIcon } from './markdownLinkIcons'
import { createMarkdownLinkTooltip } from './markdownLinkTooltip'
import { useMarkdownLocalLinks } from './markdownLocalLinks'
import { useRequestReadiness } from './renderReadiness'

const INTERACTIVE_LOCAL_SELECTOR = `[${LOCAL_LINK_ATTRIBUTE}], [${LOCAL_IMAGE_CLICKABLE_ATTRIBUTE}]`
const REMOTE_LINK_SELECTOR = 'a[href]'
const NESTED_RICH_BOUNDARY_SELECTOR = `[${RICH_SLOT_ATTRIBUTE}], [data-mermaid-block]`

export type MarkdownImageHydrationMode = 'full' | 'premeasure' | 'defer'

/** Return true when a non-collapsed browser text selection starts or ends inside `root`. */
export function hasSelectionInside(root: Element): boolean {
  const selection = window.getSelection()
  if (!selection || selection.isCollapsed)
    return false
  const anchorInside = selection.anchorNode !== null && root.contains(selection.anchorNode)
  const focusInside = selection.focusNode !== null && root.contains(selection.focusNode)
  return anchorInside || focusInside
}

/** Return the raw local link or image href attribute carried by `el`, if any. */
export function rawHrefForInteractive(el: Element): string | undefined {
  const linkHref = el.getAttribute(LOCAL_LINK_ATTRIBUTE)
  if (linkHref !== null)
    return linkHref
  const imgSrc = el.getAttribute(LOCAL_IMAGE_ATTRIBUTE)
  if (imgSrc !== null)
    return imgSrc
  return undefined
}

function isInsideNestedRichBlock(el: Element, root: HTMLElement): boolean {
  const boundary = el.closest(NESTED_RICH_BOUNDARY_SELECTOR)
  return boundary !== null && boundary !== root && root.contains(boundary)
}

function startElementInRoot(start: EventTarget | null, root: HTMLElement): Element | undefined {
  if (!(start instanceof Node))
    return undefined
  const startEl = start instanceof Element
    ? start
    : start.parentElement
  if (!startEl || !root.contains(startEl))
    return undefined
  if (isInsideNestedRichBlock(startEl, root))
    return undefined
  return startEl
}

function closestInRoot<T extends Element>(
  startEl: Element,
  root: HTMLElement,
  selector: string,
): T | undefined {
  const matched = startEl.closest<T>(selector)
  if (!matched || !root.contains(matched) || isInsideNestedRichBlock(matched, root))
    return undefined
  return matched
}

function findInteractiveLocalTarget(start: EventTarget | null, root: HTMLElement): HTMLElement | undefined {
  const startEl = startElementInRoot(start, root)
  if (!startEl)
    return undefined
  const interactive = closestInRoot<HTMLElement>(startEl, root, INTERACTIVE_LOCAL_SELECTOR)
  if (!interactive)
    return undefined
  // An external anchor inside the rendered Markdown body takes precedence over
  // any local-image or local-link span it contains or sits inside.
  if (closestInRoot<HTMLAnchorElement>(startEl, root, REMOTE_LINK_SELECTOR))
    return undefined
  return interactive
}

function findTooltipTarget(
  start: EventTarget | null,
  root: HTMLElement,
  opts: { hasRemote: boolean, localActive: boolean, hasLocal: boolean },
): HTMLElement | undefined {
  const startEl = startElementInRoot(start, root)
  if (!startEl)
    return undefined
  if (opts.hasRemote) {
    const remote = closestInRoot<HTMLAnchorElement>(startEl, root, REMOTE_LINK_SELECTOR)
    if (remote)
      return remote
  }
  if (!opts.localActive || !opts.hasLocal)
    return undefined
  return closestInRoot<HTMLElement>(startEl, root, INTERACTIVE_LOCAL_SELECTOR)
}

function setInteractiveSpanRole(el: HTMLElement, interactive: boolean, premeasure: boolean): void {
  if (!interactive) {
    el.removeAttribute('role')
    el.removeAttribute('tabindex')
    return
  }
  el.setAttribute('role', 'button')
  if (premeasure)
    el.removeAttribute('tabindex')
  else
    el.setAttribute('tabindex', '0')
}

function renderLocalImageFallback(span: HTMLElement, errorReason?: string): void {
  const alt = span.getAttribute(LOCAL_IMAGE_ALT_ATTRIBUTE) ?? ''
  const rawSrc = span.getAttribute(LOCAL_IMAGE_ATTRIBUTE) ?? ''
  const label = alt.trim() || rawSrc

  const fallbackSpan = document.createElement('span')
  fallbackSpan.className = LOCAL_IMAGE_FALLBACK_CLASS
  fallbackSpan.textContent = label

  if (errorReason) {
    const errorSpan = document.createElement('span')
    errorSpan.className = LOCAL_IMAGE_ERROR_CLASS
    errorSpan.textContent = ` — ${errorReason}`
    span.replaceChildren(fallbackSpan, errorSpan)
  }
  else {
    span.replaceChildren(fallbackSpan)
  }
}

function renderLocalImageElement(
  span: HTMLElement,
  url: string,
  alt: string,
  width: number | undefined,
  height: number | undefined,
): void {
  const existingImg = span.childElementCount === 1 && span.firstElementChild instanceof HTMLImageElement
    ? span.firstElementChild
    : undefined
  if (existingImg && existingImg.getAttribute('src') === url) {
    existingImg.alt = alt
    if (width !== undefined)
      existingImg.setAttribute('width', String(width))
    if (height !== undefined)
      existingImg.setAttribute('height', String(height))
    return
  }
  const img = document.createElement('img')
  img.src = url
  img.alt = alt
  img.draggable = false
  if (width !== undefined)
    img.setAttribute('width', String(width))
  if (height !== undefined)
    img.setAttribute('height', String(height))
  span.replaceChildren(img)
}

function renderPremeasureImageBox(span: HTMLElement, width: number, height: number): void {
  const box = document.createElement('span')
  box.setAttribute('data-local-image-premeasure-box', '')
  box.style.display = 'block'
  box.style.width = `${width}px`
  box.style.maxWidth = '100%'
  box.style.maxHeight = '480px'
  box.style.aspectRatio = `${width} / ${height}`
  span.replaceChildren(box)
}

interface ActiveImageEntry {
  controller: AbortController
  spans: HTMLElement[]
  lease?: LocalMarkdownImageLease | undefined
  dims?: { width: number, height: number } | null | undefined
  endReadiness?: (() => void) | undefined
  disposed: boolean
}

function applyImageLeaseToSpans(spans: readonly HTMLElement[], lease: LocalMarkdownImageLease): void {
  for (const span of spans) {
    const alt = span.getAttribute(LOCAL_IMAGE_ALT_ATTRIBUTE) ?? ''
    if (lease.result.kind === 'ok')
      renderLocalImageElement(span, lease.result.url, alt, lease.result.width, lease.result.height)
    else
      renderLocalImageFallback(span, lease.result.reason)
  }
}

function applyPremeasureDimsToSpans(spans: readonly HTMLElement[], dims: { width: number, height: number } | null): void {
  for (const span of spans) {
    if (dims)
      renderPremeasureImageBox(span, dims.width, dims.height)
    else
      renderLocalImageFallback(span)
  }
}

function disposeImageEntry(entry: ActiveImageEntry): void {
  if (entry.disposed)
    return
  entry.disposed = true
  entry.controller.abort()
  entry.endReadiness?.()
  entry.endReadiness = undefined
  entry.lease?.release()
  entry.lease = undefined
}

export interface MarkdownHtmlBehaviorsOptions {
  bodyEl: () => HTMLElement | undefined
  html: () => string | undefined
  context?: (() => MarkdownRenderContext | undefined) | undefined
  disableLinkTooltips?: (() => boolean) | undefined
  nonInteractive?: (() => boolean) | undefined
  imageHydrationMode?: (() => MarkdownImageHydrationMode) | undefined
  reportImageReadiness?: (() => boolean) | undefined
}

export interface MarkdownHtmlBehaviors {
  localLinksActive: () => boolean
  handleClick: (event: MouseEvent) => void
  handleKeyDown: (event: KeyboardEvent) => void
  onPointerOver: (event: PointerEvent) => void
  onPointerOut: (event: PointerEvent) => void
  onFocusIn: (event: FocusEvent) => void
  onFocusOut: (event: FocusEvent) => void
  Popover: () => JSX.Element
}

/**
 * Shared link-icon, local-link interactivity, delegated link-tooltip, and
 * streaming-safe E2EE local-image hydration behaviors for rendered HTML bodies
 * (both flat `MarkdownText` fast-path bodies and individual `MarkdownHtmlSegment`
 * views inside rich documents and carousel slides).
 */
export function useMarkdownHtmlBehaviors(opts: MarkdownHtmlBehaviorsOptions): MarkdownHtmlBehaviors {
  const localLinks = useMarkdownLocalLinks()
  const localLinksActive = () => Boolean(localLinks?.workerId)
  const isPremeasure = () => opts.context?.()?.premeasureMode === true
  const isNonInteractive = () => opts.nonInteractive?.() === true
  const isInteractive = () => localLinksActive() && !isPremeasure() && !isNonInteractive()
  const hydrationMode = (): MarkdownImageHydrationMode =>
    opts.imageHydrationMode?.() ?? (isPremeasure()
      ? 'premeasure'
      : 'full')
  const shouldReportImageReadiness = () => opts.reportImageReadiness?.() !== false

  const markupFeatures = createMemo(() => {
    const h = opts.html()
    if (!h)
      return { hasLinks: false, hasImages: false, hasRemote: false }
    return {
      hasLinks: h.includes(LOCAL_LINK_ATTRIBUTE),
      hasImages: h.includes(LOCAL_IMAGE_ATTRIBUTE),
      hasRemote: h.includes('<a '),
    }
  })
  const hasLocalMarkup = () => {
    const features = markupFeatures()
    return features.hasLinks || features.hasImages
  }
  const hasTooltipTargets = () => (localLinksActive() && hasLocalMarkup()) || markupFeatures().hasRemote

  const imageReadiness = useRequestReadiness(() => opts.context?.())

  const linkTooltip = createMarkdownLinkTooltip({
    bodyEl: opts.bodyEl,
    html: opts.html,
    enabled: () => opts.disableLinkTooltips?.() !== true && !isPremeasure() && !isNonInteractive(),
    hasTargets: hasTooltipTargets,
    localActive: localLinksActive,
    resolveTarget: (node, el) => {
      const features = markupFeatures()
      return findTooltipTarget(node, el, {
        hasRemote: features.hasRemote,
        localActive: localLinksActive(),
        hasLocal: features.hasLinks || features.hasImages,
      })
    },
    isLocalTarget: target => !(target instanceof HTMLAnchorElement),
    getTooltipText: (target) => {
      if (target instanceof HTMLAnchorElement)
        return target.href || target.getAttribute('href') || undefined
      if (!localLinks || !localLinks.workerId)
        return undefined
      const rawHref = rawHrefForInteractive(target)
      if (!rawHref)
        return undefined
      return tooltipPathForLocalLink(rawHref, {
        baseDir: localLinks.baseDir,
        workingDir: localLinks.workingDir,
        homeDir: localLinks.homeDir,
        flavor: localLinks.flavor,
      })
    },
  })

  // Effect 1a: prepend remote link icons once per rendered HTML body, decoupled
  // from local-link context and premeasureMode changes.
  createEffect(() => {
    const el = opts.bodyEl()
    const currentHtml = opts.html()
    if (!el || !currentHtml || !markupFeatures().hasRemote)
      return
    for (const anchor of el.querySelectorAll<HTMLAnchorElement>(REMOTE_LINK_SELECTOR)) {
      if (isInsideNestedRichBlock(anchor, el))
        continue
      syncMarkdownLinkIcon(anchor, 'remote')
    }
  })

  // Effect 1b: synchronize local link/image interactivity and local link icons.
  // Separated from async image hydration so `premeasureMode` or link-attribute
  // changes never tear down active image leases.
  createEffect(() => {
    const el = opts.bodyEl()
    const currentHtml = opts.html()
    const { hasLinks, hasImages } = markupFeatures()
    if (!el || !currentHtml || (!hasLinks && !hasImages))
      return

    const active = localLinksActive() && !isNonInteractive()
    const flavor = localLinksActive()
      ? localLinks!.flavor
      : 'posix'
    const premeasure = isPremeasure()

    if (hasLinks) {
      for (const link of el.querySelectorAll<HTMLElement>(`[${LOCAL_LINK_ATTRIBUTE}]`)) {
        if (isInsideNestedRichBlock(link, el))
          continue
        setInteractiveSpanRole(link, active, premeasure)
        syncMarkdownLinkIcon(
          link,
          localLinksActive()
            ? classifyLocalLinkKind(link.getAttribute(LOCAL_LINK_ATTRIBUTE) ?? '', flavor)
            : undefined,
        )
      }
    }

    if (hasImages) {
      for (const span of el.querySelectorAll<HTMLElement>(`[${LOCAL_IMAGE_ATTRIBUTE}]`)) {
        if (isInsideNestedRichBlock(span, el))
          continue
        const clickable = active && !span.closest(`${REMOTE_LINK_SELECTOR}, [${LOCAL_LINK_ATTRIBUTE}]`)
        setInteractiveSpanRole(span, clickable, premeasure)
        if (clickable)
          span.setAttribute(LOCAL_IMAGE_CLICKABLE_ATTRIBUTE, '')
        else
          span.removeAttribute(LOCAL_IMAGE_CLICKABLE_ATTRIBUTE)
      }
    }
  })

  // Effect 2: hydrate local Markdown images with streaming-safe lease persistence.
  const activeImages = new Map<string, ActiveImageEntry>()
  const disposeAllImages = () => {
    for (const entry of activeImages.values())
      disposeImageEntry(entry)
    activeImages.clear()
  }
  onCleanup(disposeAllImages)

  createEffect(() => {
    const el = opts.bodyEl()
    const currentHtml = opts.html()
    const active = localLinksActive()
    const premeasure = isPremeasure()
    const mode = hydrationMode()
    const reportReadiness = shouldReportImageReadiness()
    const workerId = active ? localLinks!.workerId : ''
    const baseDir = active ? localLinks!.baseDir : ''
    const workingDir = active ? localLinks!.workingDir : ''
    const homeDir = active ? localLinks!.homeDir : ''
    const flavor = active ? localLinks!.flavor : 'posix'

    if (!el || !currentHtml || !markupFeatures().hasImages) {
      if (activeImages.size > 0)
        disposeAllImages()
      return
    }

    const spans = [
      ...el.querySelectorAll<HTMLElement>(`[${LOCAL_IMAGE_ATTRIBUTE}]`),
    ]
      .filter(span => !isInsideNestedRichBlock(span, el))

    if (!active || (premeasure && mode === 'defer')) {
      // In premeasure + defer (off-screen carousel slides), render only lightweight
      // fallback spans and skip `peekLocalMarkdownImage` `<img>` injection so
      // `ChatHiddenPremeasure.hasPendingImages()` is never stalled by a collapsed slide.
      disposeAllImages()
      for (const span of spans) {
        const onlyFallback = span.childElementCount === 1
          && span.firstElementChild?.classList.contains(LOCAL_IMAGE_FALLBACK_CLASS)
        if (!onlyFallback)
          renderLocalImageFallback(span)
      }
      return
    }

    const grouped = new Map<string, { rawSrc: string, spans: HTMLElement[] }>()
    for (const span of spans) {
      const rawSrc = span.getAttribute(LOCAL_IMAGE_ATTRIBUTE) ?? ''
      const key = JSON.stringify([
        mode,
        workerId,
        baseDir,
        workingDir,
        homeDir,
        flavor,
        rawSrc,
      ])
      let bucket = grouped.get(key)
      if (!bucket) {
        bucket = { rawSrc, spans: [] }
        grouped.set(key, bucket)
      }
      bucket.spans.push(span)
    }

    // Dispose any prior entries no longer referenced by the current HTML, mode, or context.
    for (const [key, entry] of activeImages) {
      if (!grouped.has(key)) {
        disposeImageEntry(entry)
        activeImages.delete(key)
      }
    }

    for (const [key, { rawSrc, spans: keySpans }] of grouped) {
      const existing = activeImages.get(key)
      if (existing) {
        existing.spans = keySpans
        if (existing.lease) {
          applyImageLeaseToSpans(keySpans, existing.lease)
          continue
        }
        if (existing.dims !== undefined) {
          applyPremeasureDimsToSpans(keySpans, existing.dims)
        }
        else {
          for (const span of keySpans)
            renderLocalImageFallback(span)
        }
        continue
      }

      const req = {
        workerId,
        rawSrc,
        baseDir,
        workingDir,
        homeDir,
        flavor,
      }

      const hit = peekLocalMarkdownImage(req)
      if (hit) {
        const entry: ActiveImageEntry = {
          controller: new AbortController(),
          spans: keySpans,
          lease: hit,
          disposed: false,
        }
        activeImages.set(key, entry)
        applyImageLeaseToSpans(keySpans, hit)
        continue
      }

      if (mode === 'defer') {
        for (const span of keySpans)
          renderLocalImageFallback(span)
        continue
      }

      const entry: ActiveImageEntry = {
        controller: new AbortController(),
        spans: keySpans,
        disposed: false,
      }
      activeImages.set(key, entry)

      for (const span of keySpans)
        renderLocalImageFallback(span)

      const endRequest = reportReadiness
        ? imageReadiness.begin()
        : undefined
      entry.endReadiness = endRequest

      if (mode === 'premeasure') {
        void probeLocalMarkdownImageDimensions(req, entry.controller.signal)
          .then((dims) => {
            if (entry.disposed || entry.controller.signal.aborted)
              return
            entry.dims = dims ?? null
            applyPremeasureDimsToSpans(entry.spans, entry.dims)
          })
          .catch(() => {
            // probeLocalMarkdownImageDimensions resolves undefined on error.
          })
          .finally(() => {
            if (entry.endReadiness === endRequest)
              entry.endReadiness = undefined
            endRequest?.()
          })
      }
      else {
        void acquireLocalMarkdownImage(req, entry.controller.signal)
          .then((lease) => {
            if (entry.disposed || entry.controller.signal.aborted) {
              lease.release()
              return
            }
            if (lease.result.kind === 'ok') {
              entry.lease = lease
              applyImageLeaseToSpans(entry.spans, lease)
            }
            else {
              lease.release()
              applyImageLeaseToSpans(entry.spans, lease)
            }
          })
          .catch(() => {
            // acquireLocalMarkdownImage converts failures into `{ kind: 'error' }`.
          })
          .finally(() => {
            if (entry.endReadiness === endRequest)
              entry.endReadiness = undefined
            endRequest?.()
          })
      }
    }
  })

  const activateTarget = (target: HTMLElement) => {
    const rawHref = rawHrefForInteractive(target)
    if (!rawHref || !localLinks)
      return
    linkTooltip.dismiss()
    localLinks.onActivate(rawHref)
  }

  const handleClick = (event: MouseEvent) => {
    if (!isInteractive() || !hasLocalMarkup())
      return
    if (event.button !== 0 || event.defaultPrevented)
      return
    const el = opts.bodyEl()
    if (!el || hasSelectionInside(el))
      return
    const target = findInteractiveLocalTarget(event.target, el)
    if (!target)
      return
    activateTarget(target)
  }

  const handleKeyDown = (event: KeyboardEvent) => {
    if (!isInteractive() || !hasLocalMarkup())
      return
    if (event.repeat || event.ctrlKey || event.metaKey || event.altKey)
      return
    if (event.key !== 'Enter' && event.key !== ' ')
      return
    if (event.key === ' ' && event.shiftKey)
      return
    const el = opts.bodyEl()
    if (!el)
      return
    const target = findInteractiveLocalTarget(event.target, el)
    if (!target)
      return
    event.preventDefault()
    event.stopPropagation()
    activateTarget(target)
  }

  return {
    localLinksActive,
    handleClick,
    handleKeyDown,
    onPointerOver: linkTooltip.onPointerOver,
    onPointerOut: linkTooltip.onPointerOut,
    onFocusIn: linkTooltip.onFocusIn,
    onFocusOut: linkTooltip.onFocusOut,
    Popover: linkTooltip.Popover,
  }
}

export interface MarkdownHtmlSegmentViewProps {
  segment: MarkdownHtmlSegment
  class?: string | undefined
  context?: MarkdownRenderContext | undefined
  disableLinkTooltips?: boolean | undefined
  nonInteractive?: boolean | undefined
  imageHydrationMode?: (() => MarkdownImageHydrationMode) | undefined
  reportImageReadiness?: (() => boolean) | undefined
  blockKeyPrefix: string
  renderNestedSlot?: ((slot: () => MarkdownMermaidSegment | MarkdownCarouselSegment, blockKey: string) => JSX.Element) | undefined
}

/**
 * Render one `MarkdownHtmlSegment` through the parsed-fragment cache, wiring
 * shared link/image behaviors and synchronously mounting any `nestedSlots`
 * (`mermaid` / `carousel` blocks nested inside `<li>` / `<blockquote>`) into
 * their `<div data-md-rich-slot="i">` anchors via SolidJS `<Portal>`.
 */
export function MarkdownHtmlSegmentView(props: MarkdownHtmlSegmentViewProps): JSX.Element {
  const [bodyEl, setBodyEl] = createSignal<HTMLDivElement | undefined>(undefined)
  const [slotElements, setSlotElements] = createSignal<Map<string, HTMLElement>>(new Map())

  const html = () => props.segment.html
  const behaviors = useMarkdownHtmlBehaviors({
    bodyEl,
    html,
    context: () => props.context,
    disableLinkTooltips: () => props.disableLinkTooltips === true,
    nonInteractive: () => props.nonInteractive === true,
    imageHydrationMode: () =>
      props.imageHydrationMode?.() ?? (props.context?.premeasureMode === true
        ? 'premeasure'
        : 'full'),
    reportImageReadiness: () => props.reportImageReadiness?.() !== false,
  })

  const nestedSlotIds = createMemo(
    () => Object.keys(props.segment.nestedSlots ?? {}),
    [],
    {
      equals: (prev, next) =>
        prev.length === next.length && prev.every((id, index) => id === next[index]),
    },
  )

  return (
    <>
      <div
        class={props.class}
        ref={(el) => {
          let applied: string | undefined
          createRenderEffect(() => {
            const next = props.segment.html
            if (next === applied)
              return
            applied = next
            applyCachedHtml(el, next)
            const nextSlots = new Map<string, HTMLElement>()
            for (const slotEl of el.querySelectorAll<HTMLElement>(`[${RICH_SLOT_ATTRIBUTE}]`)) {
              const id = slotEl.getAttribute(RICH_SLOT_ATTRIBUTE)
              if (id !== null && !nextSlots.has(id))
                nextSlots.set(id, slotEl)
            }
            setSlotElements(nextSlots)
          })
          setBodyEl(el)
          onCleanup(() => {
            setBodyEl(prev => (prev === el
              ? undefined
              : prev))
            setSlotElements(new Map())
          })
        }}
        onClick={behaviors.handleClick}
        on:keydown={behaviors.handleKeyDown}
        onPointerOver={behaviors.onPointerOver}
        onPointerOut={behaviors.onPointerOut}
        onFocusIn={behaviors.onFocusIn}
        onFocusOut={behaviors.onFocusOut}
      />
      <behaviors.Popover />
      <For each={nestedSlotIds()}>
        {(slotId) => {
          let lastSlot: MarkdownMermaidSegment | MarkdownCarouselSegment | undefined
          const slotAccessor = () => {
            const current = props.segment.nestedSlots?.[slotId]
            if (current !== undefined)
              lastSlot = current
            return lastSlot!
          }
          return (
            <Show when={slotElements().get(slotId)} keyed>
              {mount => (
                <Portal mount={mount}>
                  {props.renderNestedSlot?.(slotAccessor, `${props.blockKeyPrefix}n:${slotId}:`)}
                </Portal>
              )}
            </Show>
          )
        }}
      </For>
    </>
  )
}
