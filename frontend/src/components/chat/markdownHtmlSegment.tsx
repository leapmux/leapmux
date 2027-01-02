import type { JSX } from 'solid-js'
import type { ExpandedImage } from './ChatExpansion'
import type { MarkdownLocalLinkContextValue } from './markdownLocalLinks'
import type { SkillMentionPopoverState } from './markdownMentionChips'
import type { MarkdownRenderContext } from './renderContext'
import type { LocalMarkdownImageLease } from '~/lib/localMarkdownImages'
import type {
  MarkdownHtmlSegment,
  MarkdownRichSlot,
} from '~/lib/markdownSegments'
import { createEffect, createMemo, createRenderEffect, createSignal, For, onCleanup, Show, untrack } from 'solid-js'
import { Portal } from 'solid-js/web'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { getOrCreate } from '~/lib/getOrCreate'
import { applyCachedHtml } from '~/lib/htmlFragmentCache'
import {
  activateMarkdownAnchorTarget,
  decodeFragment,
  findMarkdownAnchorElement,
  FRAGMENT_LINK_ATTRIBUTE,
  MARKDOWN_ANCHOR_ATTRIBUTE,
  MARKDOWN_DOCUMENT_ATTRIBUTE,
} from '~/lib/linkFragments'
import {
  classifyLocalLinkKind,
  LOCAL_IMAGE_ALT_ATTRIBUTE,
  LOCAL_IMAGE_ATTRIBUTE,
  LOCAL_IMAGE_CLICKABLE_ATTRIBUTE,
  LOCAL_IMAGE_ERROR_CLASS,
  LOCAL_IMAGE_FALLBACK_CLASS,
  LOCAL_IMAGE_HEIGHT_ATTRIBUTE,
  LOCAL_IMAGE_WIDTH_ATTRIBUTE,
  LOCAL_LINK_ATTRIBUTE,
  tooltipPathForLocalLink,
} from '~/lib/localLinks'
import {
  acquireLocalMarkdownImage,
  localMarkdownImageBlob,
  peekLocalMarkdownImage,
  probeLocalMarkdownImageDimensions,
} from '~/lib/localMarkdownImages'
import { MARKDOWN_DETAILS_ATTRIBUTE, RICH_SLOT_ATTRIBUTE } from '~/lib/markdownSegments'
import { MENTION_CHIP_ATTRIBUTE, MENTION_UNAVAILABLE_ATTRIBUTE } from '~/lib/mentions/mentionUri'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import { useChatImageExpansion } from './ChatExpansion'
import { attachImagePinch } from './imagePinch'
import { syncMarkdownLinkIcon } from './markdownLinkIcons'
import { createMarkdownLinkTooltip } from './markdownLinkTooltip'
import { useMarkdownLocalLinks } from './markdownLocalLinks'
import { formatMentionTooltip, parseMentionChipElement, SkillMentionInfoPopover, syncMentionChipIcon, useMentionActivation } from './markdownMentionChips'
import { useRequestReadiness } from './renderReadiness'

const INTERACTIVE_LOCAL_SELECTOR = `[${LOCAL_LINK_ATTRIBUTE}], [${LOCAL_IMAGE_CLICKABLE_ATTRIBUTE}]`
const INTERACTIVE_FRAGMENT_SELECTOR = `[${FRAGMENT_LINK_ATTRIBUTE}]`
const INTERACTIVE_MENTION_SELECTOR = `[${MENTION_CHIP_ATTRIBUTE}]`
const INTERACTIVE_SPAN_SELECTOR = `${INTERACTIVE_LOCAL_SELECTOR}, ${INTERACTIVE_FRAGMENT_SELECTOR}, ${INTERACTIVE_MENTION_SELECTOR}`
const REMOTE_LINK_SELECTOR = 'a[href]'
const IMAGE_LINK_SELECTOR = `${REMOTE_LINK_SELECTOR}, [${LOCAL_LINK_ATTRIBUTE}], [${FRAGMENT_LINK_ATTRIBUTE}]`
const NESTED_RICH_BOUNDARY_SELECTOR = `[${RICH_SLOT_ATTRIBUTE}], [data-mermaid-block]`

export type MarkdownImageHydrationMode = 'full' | 'premeasure' | 'defer'

interface MarkupFeatures {
  hasLinks: boolean
  hasImages: boolean
  hasInlineImages: boolean
  hasRemote: boolean
  hasFragments: boolean
  hasMentions: boolean
}

const EMPTY_MARKUP_FEATURES: MarkupFeatures = {
  hasLinks: false,
  hasImages: false,
  hasInlineImages: false,
  hasRemote: false,
  hasFragments: false,
  hasMentions: false,
}

/** Return true when a non-collapsed browser text selection starts or ends inside `root`. */
export function hasSelectionInside(root: Element): boolean {
  const selection = window.getSelection()
  if (!selection || selection.isCollapsed)
    return false
  const anchorInside = selection.anchorNode !== null && root.contains(selection.anchorNode)
  const focusInside = selection.focusNode !== null && root.contains(selection.focusNode)
  return anchorInside || focusInside
}

/** Extract the path-resolution fields carried by a `MarkdownLocalLinkContextValue`. */
export function localLinkPathOptions(localLinks: MarkdownLocalLinkContextValue) {
  return {
    baseDir: localLinks.baseDir,
    workingDir: localLinks.workingDir,
    homeDir: localLinks.homeDir,
    flavor: localLinks.flavor,
  }
}

/**
 * Shared delegated click + keyboard (`Enter` / `Space`) link-activation handler
 * used by both HTML Markdown bodies and inline Mermaid SVG stages.
 */
export function createDelegatedLinkHandlers<T extends Element>(opts: {
  rootEl: () => HTMLElement | undefined
  enabled: () => boolean
  findTarget: (start: EventTarget | null, root: HTMLElement) => T | undefined
  onActivate: (target: T) => void
}): {
  handleClick: (event: MouseEvent) => void
  handleKeyDown: (event: KeyboardEvent) => void
} {
  const handleClick = (event: MouseEvent) => {
    if (!opts.enabled())
      return
    if (event.button !== 0 || event.defaultPrevented)
      return
    const el = opts.rootEl()
    if (!el || hasSelectionInside(el))
      return
    const target = opts.findTarget(event.target, el)
    if (!target)
      return
    // Activating a local/fragment link span inside `<summary>` should not also
    // toggle the enclosing `<details>` element.
    if (target.closest('summary') !== null)
      event.preventDefault()
    opts.onActivate(target)
  }

  const handleKeyDown = (event: KeyboardEvent) => {
    if (!opts.enabled())
      return
    if (event.repeat || event.ctrlKey || event.metaKey || event.altKey)
      return
    if (event.key !== 'Enter' && event.key !== ' ')
      return
    if (event.key === ' ' && event.shiftKey)
      return
    const el = opts.rootEl()
    if (!el)
      return
    const target = opts.findTarget(event.target, el)
    if (!target)
      return
    event.preventDefault()
    event.stopPropagation()
    opts.onActivate(target)
  }

  return { handleClick, handleKeyDown }
}

function rawHrefForInteractive(el: Element): string | undefined {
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

function findInteractiveSpanTarget(
  start: EventTarget | null,
  root: HTMLElement,
  opts: { localInteractive: boolean, fragmentInteractive: boolean, mentionInteractive?: boolean },
): HTMLElement | undefined {
  const startEl = startElementInRoot(start, root)
  if (!startEl)
    return undefined
  const interactive = closestInRoot<HTMLElement>(startEl, root, INTERACTIVE_SPAN_SELECTOR)
  if (!interactive)
    return undefined
  // An external anchor inside the rendered Markdown body takes precedence over
  // any local-image, local-link, fragment-link, or mention-chip span it contains or sits inside.
  if (closestInRoot<HTMLAnchorElement>(startEl, root, REMOTE_LINK_SELECTOR))
    return undefined
  if (interactive.hasAttribute(MENTION_CHIP_ATTRIBUTE)) {
    return opts.mentionInteractive
      ? interactive
      : undefined
  }
  if (interactive.hasAttribute(FRAGMENT_LINK_ATTRIBUTE)) {
    return opts.fragmentInteractive
      ? interactive
      : undefined
  }
  return opts.localInteractive
    ? interactive
    : undefined
}

function findTooltipTarget(
  start: EventTarget | null,
  root: HTMLElement,
  opts: { hasRemote: boolean, localActive: boolean, hasLocal: boolean, hasFragments: boolean, fragmentActive: boolean, hasMentions: boolean, mentionActive: boolean },
): HTMLElement | undefined {
  const startEl = startElementInRoot(start, root)
  if (!startEl)
    return undefined
  if (opts.hasRemote) {
    const remote = closestInRoot<HTMLAnchorElement>(startEl, root, REMOTE_LINK_SELECTOR)
    if (remote)
      return remote
  }
  if (opts.mentionActive && opts.hasMentions) {
    const mention = closestInRoot<HTMLElement>(startEl, root, INTERACTIVE_MENTION_SELECTOR)
    if (mention)
      return mention
  }
  if (opts.fragmentActive && opts.hasFragments) {
    const fragment = closestInRoot<HTMLElement>(startEl, root, INTERACTIVE_FRAGMENT_SELECTOR)
    if (fragment)
      return fragment
  }
  if (!opts.localActive || !opts.hasLocal)
    return undefined
  return closestInRoot<HTMLElement>(startEl, root, INTERACTIVE_LOCAL_SELECTOR)
}

function setInteractiveRole(el: HTMLElement, interactive: boolean, premeasure: boolean): void {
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

function readExplicitImageDim(span: HTMLElement, attr: string): number | undefined {
  const raw = span.getAttribute(attr)
  if (!raw || !/^\d+$/.test(raw))
    return undefined
  const num = Number.parseInt(raw, 10)
  return Number.isSafeInteger(num) && num >= 1 && num <= 4096
    ? num
    : undefined
}

function syncImageAttrs(
  img: HTMLImageElement,
  alt: string,
  width: number | undefined,
  height: number | undefined,
  explicitWidth: number | undefined,
  explicitHeight: number | undefined,
): void {
  img.alt = alt
  const attrWidth = explicitWidth ?? width
  const attrHeight = explicitHeight ?? height
  if (attrWidth !== undefined)
    img.setAttribute('width', String(attrWidth))
  else
    img.removeAttribute('width')
  if (attrHeight !== undefined)
    img.setAttribute('height', String(attrHeight))
  else
    img.removeAttribute('height')
  img.style.width = explicitWidth !== undefined
    ? `${explicitWidth}px`
    : ''
  img.style.height = explicitHeight !== undefined
    ? `${explicitHeight}px`
    : ''
}

function renderLocalImageElement(
  span: HTMLElement,
  url: string,
  alt: string,
  width: number | undefined,
  height: number | undefined,
): void {
  const explicitWidth = readExplicitImageDim(span, LOCAL_IMAGE_WIDTH_ATTRIBUTE)
  const explicitHeight = readExplicitImageDim(span, LOCAL_IMAGE_HEIGHT_ATTRIBUTE)
  const existingImg = span.childElementCount === 1 && span.firstElementChild instanceof HTMLImageElement
    ? span.firstElementChild
    : undefined
  if (existingImg && existingImg.getAttribute('src') === url) {
    syncImageAttrs(existingImg, alt, width, height, explicitWidth, explicitHeight)
    return
  }
  const img = document.createElement('img')
  img.src = url
  img.draggable = false
  syncImageAttrs(img, alt, width, height, explicitWidth, explicitHeight)
  span.replaceChildren(img)
}

function renderPremeasureImageBox(span: HTMLElement, width: number, height: number): void {
  const explicitWidth = readExplicitImageDim(span, LOCAL_IMAGE_WIDTH_ATTRIBUTE)
  const explicitHeight = readExplicitImageDim(span, LOCAL_IMAGE_HEIGHT_ATTRIBUTE)
  let boxWidth = width
  let boxHeight = height
  if (explicitWidth !== undefined && explicitHeight !== undefined) {
    boxWidth = explicitWidth
    boxHeight = explicitHeight
  }
  else if (explicitWidth !== undefined) {
    boxWidth = explicitWidth
    boxHeight = Math.max(1, Math.round((explicitWidth * height) / width))
  }
  else if (explicitHeight !== undefined) {
    boxHeight = explicitHeight
    boxWidth = Math.max(1, Math.round((explicitHeight * width) / height))
  }
  const box = document.createElement('span')
  box.setAttribute('data-local-image-premeasure-box', '')
  box.style.display = 'block'
  box.style.width = `${boxWidth}px`
  box.style.maxWidth = '100%'
  box.style.maxHeight = '480px'
  box.style.aspectRatio = `${boxWidth} / ${boxHeight}`
  span.replaceChildren(box)
}

interface ActiveImageEntry {
  identityKey: string
  controller: AbortController
  spans: HTMLElement[]
  lease?: LocalMarkdownImageLease | undefined
  previousLease?: LocalMarkdownImageLease | undefined
  errorReason?: string | undefined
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
  entry.previousLease?.release()
  entry.previousLease = undefined
}

function useLocalMarkdownImageHydration(opts: {
  bodyEl: () => HTMLElement | undefined
  html: () => string | undefined
  hasImages: () => boolean
  localLinks: MarkdownLocalLinkContextValue | undefined
  localLinksActive: () => boolean
  isPremeasure: () => boolean
  hydrationMode: () => MarkdownImageHydrationMode
  context: () => MarkdownRenderContext | undefined
}): void {
  const imageReadiness = useRequestReadiness(opts.context)

  // Retaining entries keyed by `(mode, imageScope, workerId, baseDir, workingDir, homeDir, flavor, rawSrc)`
  // across `html()` updates keeps in-flight worker ReadFile RPCs alive across streaming
  // chunks instead of aborting and restarting from byte 0 on every chunk.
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
    const active = opts.localLinksActive()
    const premeasure = opts.isPremeasure()
    const mode = opts.hydrationMode()
    const imageScope = opts.context()?.imageScope ?? ''
    const localLinks = opts.localLinks
    const workerId = active && localLinks
      ? localLinks.workerId
      : ''
    const baseDir = active && localLinks
      ? localLinks.baseDir
      : ''
    const workingDir = active && localLinks
      ? localLinks.workingDir
      : ''
    const homeDir = active && localLinks
      ? localLinks.homeDir
      : ''
    const flavor = active && localLinks
      ? localLinks.flavor
      : 'posix'

    if (!el || !currentHtml || !opts.hasImages()) {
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

    // Group spans by full request key so duplicate occurrences and streaming chunks
    // share one live entry and one in-flight RPC. Track the scope-free identity key
    // alongside it so scope-only revalidation can keep the current <img> mounted
    // until the replacement probe settles.
    const grouped = new Map<string, { identityKey: string, rawSrc: string, spans: HTMLElement[] }>()
    const groupedIdentities = new Set<string>()
    for (const span of spans) {
      const rawSrc = span.getAttribute(LOCAL_IMAGE_ATTRIBUTE) ?? ''
      const identityKey = JSON.stringify([
        mode,
        workerId,
        baseDir,
        workingDir,
        homeDir,
        flavor,
        rawSrc,
      ])
      const key = JSON.stringify([
        mode,
        workerId,
        baseDir,
        workingDir,
        homeDir,
        flavor,
        imageScope,
        rawSrc,
      ])
      groupedIdentities.add(identityKey)
      getOrCreate(grouped, key, () => ({ identityKey, rawSrc, spans: [] })).spans.push(span)
    }

    // Dispose any prior entries no longer used by the current HTML, mode, or context.
    // When an entry changes only by `imageScope` in full mode, transfer its rendered
    // lease to the replacement entry so the user sees no fallback flash while
    // revalidation runs.
    const priorLeaseByIdentity = new Map<string, LocalMarkdownImageLease>()
    for (const [key, entry] of activeImages) {
      if (!grouped.has(key)) {
        if (mode === 'full' && groupedIdentities.has(entry.identityKey) && !priorLeaseByIdentity.has(entry.identityKey)) {
          const reusable = entry.lease ?? entry.previousLease
          if (reusable && reusable.result.kind === 'ok') {
            if (entry.lease === reusable)
              entry.lease = undefined
            else
              entry.previousLease = undefined
            priorLeaseByIdentity.set(entry.identityKey, reusable)
          }
        }
        disposeImageEntry(entry)
        activeImages.delete(key)
      }
    }

    for (const [key, { identityKey, rawSrc, spans: keySpans }] of grouped) {
      const existing = activeImages.get(key)
      if (existing) {
        existing.spans = keySpans
        if (existing.lease) {
          applyImageLeaseToSpans(keySpans, existing.lease)
          continue
        }
        if (existing.previousLease) {
          applyImageLeaseToSpans(keySpans, existing.previousLease)
          continue
        }
        if (existing.errorReason !== undefined) {
          for (const span of keySpans)
            renderLocalImageFallback(span, existing.errorReason)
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

      const inheritedLease = priorLeaseByIdentity.get(identityKey)
      if (inheritedLease)
        priorLeaseByIdentity.delete(identityKey)

      const req = {
        workerId,
        rawSrc,
        baseDir,
        workingDir,
        homeDir,
        flavor,
        ...(imageScope
          ? { scope: imageScope }
          : {}),
      }

      const hit = peekLocalMarkdownImage(req)
      if (hit) {
        const entry: ActiveImageEntry = {
          identityKey,
          controller: new AbortController(),
          spans: keySpans,
          lease: hit,
          disposed: false,
        }
        activeImages.set(key, entry)
        applyImageLeaseToSpans(keySpans, hit)
        inheritedLease?.release()
        continue
      }

      if (mode === 'defer') {
        inheritedLease?.release()
        for (const span of keySpans)
          renderLocalImageFallback(span)
        continue
      }

      const entry: ActiveImageEntry = {
        identityKey,
        controller: new AbortController(),
        spans: keySpans,
        ...(inheritedLease
          ? { previousLease: inheritedLease }
          : {}),
        disposed: false,
      }
      activeImages.set(key, entry)

      let finishReadiness = () => {}
      if (inheritedLease) {
        applyImageLeaseToSpans(keySpans, inheritedLease)
      }
      else {
        for (const span of keySpans)
          renderLocalImageFallback(span)

        const endRequest = imageReadiness.begin()
        entry.endReadiness = endRequest
        finishReadiness = () => {
          if (entry.endReadiness === endRequest)
            entry.endReadiness = undefined
          endRequest()
        }
      }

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
          .finally(finishReadiness)
      }
      else {
        void acquireLocalMarkdownImage(req, entry.controller.signal)
          .then((lease) => {
            if (entry.disposed || entry.controller.signal.aborted) {
              lease.release()
              return
            }
            const prevLease = entry.previousLease
            entry.previousLease = undefined
            if (lease.result.kind === 'ok') {
              entry.lease = lease
              applyImageLeaseToSpans(entry.spans, lease)
            }
            else {
              entry.errorReason = lease.result.reason
              lease.release()
              applyImageLeaseToSpans(entry.spans, lease)
            }
            prevLease?.release()
          })
          .catch(() => {
            // acquireLocalMarkdownImage converts failures into `{ kind: 'error' }`.
          })
          .finally(finishReadiness)
      }
    }

    for (const leftover of priorLeaseByIdentity.values())
      leftover.release()
  })
}

export interface MarkdownHtmlBehaviorsOptions {
  bodyEl: () => HTMLElement | undefined
  html: () => string | undefined
  context?: (() => MarkdownRenderContext | undefined) | undefined
  disableLinkTooltips?: (() => boolean) | undefined
  nonInteractive?: (() => boolean) | undefined
  imageHydrationMode?: (() => MarkdownImageHydrationMode | undefined) | undefined
}

export interface MarkdownHtmlBehaviors {
  localLinksActive: () => boolean
  handleClick: (event: MouseEvent) => void
  handleKeyDown: (event: KeyboardEvent) => void
  handleContextMenu: (event: MouseEvent) => void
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
  const mentionActivation = useMentionActivation()
  const expand = useChatImageExpansion()
  const [skillPopover, setSkillPopover] = createSignal<SkillMentionPopoverState | undefined>(undefined)
  const isNonInteractive = () => opts.nonInteractive?.() === true
  const isPremeasure = () => opts.context?.()?.premeasureMode === true
  const localLinksActive = () => Boolean(localLinks?.workerId) && !isNonInteractive()
  const isInteractive = () => localLinksActive() && !isPremeasure()
  const fragmentLinksActive = () => !isNonInteractive()
  const documentInteractive = () => fragmentLinksActive() && !isPremeasure()
  const mentionsActive = () => !isNonInteractive()
  const mentionsInteractive = () => mentionsActive() && !isPremeasure()
  const html = createMemo(() => opts.html())
  const hydrationMode = (): MarkdownImageHydrationMode =>
    opts.imageHydrationMode?.() ?? (isPremeasure()
      ? 'premeasure'
      : 'full')

  const markupFeatures = createMemo<MarkupFeatures>(
    () => {
      const h = html()
      if (!h)
        return EMPTY_MARKUP_FEATURES
      return {
        hasLinks: h.includes(LOCAL_LINK_ATTRIBUTE),
        hasImages: h.includes(LOCAL_IMAGE_ATTRIBUTE),
        hasInlineImages: expand !== undefined && h.includes('<img '),
        hasRemote: h.includes('<a '),
        hasFragments: h.includes(FRAGMENT_LINK_ATTRIBUTE),
        hasMentions: h.includes(MENTION_CHIP_ATTRIBUTE),
      }
    },
    EMPTY_MARKUP_FEATURES,
    {
      equals: (a, b) =>
        a.hasLinks === b.hasLinks
        && a.hasImages === b.hasImages
        && a.hasInlineImages === b.hasInlineImages
        && a.hasRemote === b.hasRemote
        && a.hasFragments === b.hasFragments
        && a.hasMentions === b.hasMentions,
    },
  )
  const hasLocalMarkup = () => {
    const features = markupFeatures()
    return features.hasLinks || features.hasImages
  }
  const hasTooltipTargets = () =>
    (localLinksActive() && hasLocalMarkup())
    || markupFeatures().hasRemote
    || (fragmentLinksActive() && markupFeatures().hasFragments)
    || (mentionsActive() && markupFeatures().hasMentions)

  const linkTooltip = createMarkdownLinkTooltip({
    bodyEl: opts.bodyEl,
    html,
    enabled: () => opts.disableLinkTooltips?.() !== true && !isPremeasure() && !isNonInteractive(),
    hasTargets: hasTooltipTargets,
    localActive: localLinksActive,
    resolveTarget: (node, el) => {
      const features = markupFeatures()
      return findTooltipTarget(node, el, {
        hasRemote: features.hasRemote,
        localActive: localLinksActive(),
        hasLocal: features.hasLinks || features.hasImages,
        hasFragments: features.hasFragments,
        fragmentActive: fragmentLinksActive(),
        hasMentions: features.hasMentions,
        mentionActive: mentionsActive(),
      })
    },
    isLocalTarget: target =>
      !(target instanceof HTMLAnchorElement)
      && !target.hasAttribute(FRAGMENT_LINK_ATTRIBUTE)
      && !target.hasAttribute(MENTION_CHIP_ATTRIBUTE),
    getTooltipText: (target) => {
      if (target instanceof HTMLAnchorElement)
        return target.href || target.getAttribute('href') || undefined
      if (target.hasAttribute(MENTION_CHIP_ATTRIBUTE)) {
        const parsed = parseMentionChipElement(target)
        if (!parsed)
          return undefined
        const meta = mentionActivation()?.resolveMetadata?.(parsed.mention, parsed.label)
        return formatMentionTooltip(parsed.mention, parsed.label, meta)
      }
      const rawFragment = target.getAttribute(FRAGMENT_LINK_ATTRIBUTE)
      if (rawFragment !== null) {
        const decoded = decodeFragment(rawFragment)
        return decoded
          ? `#${decoded}`
          : undefined
      }
      if (!localLinks || !localLinks.workerId)
        return undefined
      const rawHref = rawHrefForInteractive(target)
      if (!rawHref)
        return undefined
      return tooltipPathForLocalLink(rawHref, localLinkPathOptions(localLinks))
    },
  })

  // Effect 1a: prepend remote link icons once per rendered HTML body, decoupled
  // from local-link context and premeasureMode changes.
  createEffect(() => {
    const el = opts.bodyEl()
    const currentHtml = html()
    if (!el || !currentHtml || isNonInteractive() || !markupFeatures().hasRemote)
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
    const currentHtml = html()
    const { hasLinks, hasImages } = markupFeatures()
    if (!el || !currentHtml || (!hasLinks && !hasImages))
      return

    const active = localLinksActive()
    const flavor = active && localLinks
      ? localLinks.flavor
      : 'posix'
    const premeasure = isPremeasure()

    if (hasLinks) {
      for (const link of el.querySelectorAll<HTMLElement>(`[${LOCAL_LINK_ATTRIBUTE}]`)) {
        if (isInsideNestedRichBlock(link, el))
          continue
        setInteractiveRole(link, active, premeasure)
        syncMarkdownLinkIcon(
          link,
          active
            ? classifyLocalLinkKind(link.getAttribute(LOCAL_LINK_ATTRIBUTE) ?? '', flavor)
            : undefined,
        )
      }
    }

    if (hasImages) {
      for (const span of el.querySelectorAll<HTMLElement>(`[${LOCAL_IMAGE_ATTRIBUTE}]`)) {
        if (isInsideNestedRichBlock(span, el))
          continue
        const clickable = active && !span.closest(IMAGE_LINK_SELECTOR)
        setInteractiveRole(span, clickable, premeasure)
        if (clickable)
          span.setAttribute(LOCAL_IMAGE_CLICKABLE_ATTRIBUTE, '')
        else
          span.removeAttribute(LOCAL_IMAGE_CLICKABLE_ATTRIBUTE)
      }
    }
  })

  // Effect 1c: synchronize in-document fragment link interactivity and `#` icon,
  // independent of `MarkdownLocalLinkProvider` so fragment links work everywhere.
  createEffect(() => {
    const el = opts.bodyEl()
    const currentHtml = html()
    if (!el || !currentHtml || !markupFeatures().hasFragments)
      return
    const active = fragmentLinksActive()
    const premeasure = isPremeasure()
    for (const link of el.querySelectorAll<HTMLElement>(INTERACTIVE_FRAGMENT_SELECTOR)) {
      if (isInsideNestedRichBlock(link, el))
        continue
      setInteractiveRole(link, active, premeasure)
      const suppressIcon = !active || link.closest('sup') !== null || link.hasAttribute('data-footnote-backref')
      syncMarkdownLinkIcon(
        link,
        suppressIcon
          ? undefined
          : 'fragment',
      )
    }
  })

  // Effect 1d: hydrate structured `leapmux:` mention chip icons, availability,
  // and interactive button semantics without mutating visible text (keeping
  // virtualized premeasure row heights exact).
  createEffect(() => {
    const el = opts.bodyEl()
    const currentHtml = html()
    if (!el || !currentHtml || !markupFeatures().hasMentions)
      return
    const active = mentionsActive()
    const premeasure = isPremeasure()
    const activation = mentionActivation()
    for (const chip of el.querySelectorAll<HTMLElement>(INTERACTIVE_MENTION_SELECTOR)) {
      if (isInsideNestedRichBlock(chip, el))
        continue
      const parsed = parseMentionChipElement(chip)
      if (!parsed)
        continue
      syncMentionChipIcon(chip, parsed.mention.kind)
      const meta = active ? activation?.resolveMetadata?.(parsed.mention, parsed.label) : undefined
      if (meta && !meta.available)
        chip.setAttribute(MENTION_UNAVAILABLE_ATTRIBUTE, '')
      else
        chip.removeAttribute(MENTION_UNAVAILABLE_ATTRIBUTE)
      const canActivate = active && meta?.available !== false
        && (parsed.mention.kind !== 'branch' || Boolean(parsed.mention.params.dir)) && (
        parsed.mention.kind === 'skill'
        || Boolean(activation)
        || (Boolean(localLinks?.workerId) && (parsed.mention.kind === 'file' || parsed.mention.kind === 'dir'))
      )
      setInteractiveRole(chip, canActivate, premeasure)
    }
  })

  useLocalMarkdownImageHydration({
    bodyEl: opts.bodyEl,
    html,
    hasImages: () => markupFeatures().hasImages,
    localLinks,
    localLinksActive,
    isPremeasure,
    hydrationMode,
    context: () => opts.context?.(),
  })

  // Embedded images already have a data or blob URL. A surrounding link owns
  // activation, just as it does for images that the Worker supplies.
  createEffect(() => {
    const el = opts.bodyEl()
    if (!el || !html() || !markupFeatures().hasInlineImages)
      return
    const enabled = documentInteractive()
    for (const img of el.querySelectorAll('img')) {
      if (isInsideNestedRichBlock(img, el) || img.closest(`[${LOCAL_IMAGE_ATTRIBUTE}], ${IMAGE_LINK_SELECTOR}`))
        continue
      setInteractiveRole(img, enabled, false)
      if (enabled && !img.alt.trim())
        img.setAttribute('aria-label', 'Open Image')
      else
        img.removeAttribute('aria-label')
    }
  })

  function expandableImage(img: HTMLImageElement): ExpandedImage | undefined {
    if (img.getAttribute('role') === 'button')
      return { source: img.src, alt: img.alt || 'Image' }
    const span = img.parentElement
    const path = span?.getAttribute(LOCAL_IMAGE_ATTRIBUTE)
    if (!localLinks || !path || !span?.hasAttribute(LOCAL_IMAGE_CLICKABLE_ATTRIBUTE))
      return undefined
    return {
      source: img.src,
      original: localMarkdownImageBlob(img.src),
      fileName: path,
      alt: img.alt || path,
      openInTab: () => localLinks.onActivate(path),
    }
  }

  createEffect(() => {
    const el = opts.bodyEl()
    const { hasImages, hasInlineImages } = markupFeatures()
    if (!el || !expand || !documentInteractive() || !(hasImages || hasInlineImages))
      return
    attachImagePinch(el, (img) => {
      if (isInsideNestedRichBlock(img, el))
        return undefined
      const image = expandableImage(img)
      return image && (pinch => expand(image, pinch))
    })
  })

  const { handleClick, handleKeyDown } = createDelegatedLinkHandlers<HTMLElement>({
    rootEl: opts.bodyEl,
    enabled: () =>
      (isInteractive() && hasLocalMarkup())
      || (documentInteractive() && (markupFeatures().hasFragments || markupFeatures().hasInlineImages))
      || (mentionsInteractive() && markupFeatures().hasMentions),
    findTarget: (start, root) => {
      if (expand && start instanceof HTMLImageElement && start.getAttribute('role') === 'button' && startElementInRoot(start, root))
        return start
      return findInteractiveSpanTarget(start, root, {
        localInteractive: isInteractive(),
        fragmentInteractive: documentInteractive(),
        mentionInteractive: mentionsInteractive(),
      })
    },
    onActivate: (target) => {
      if (expand) {
        const img = target instanceof HTMLImageElement ? target : target.firstElementChild
        const image = img instanceof HTMLImageElement && expandableImage(img)
        if (image) {
          linkTooltip.dismiss()
          expand(image)
          return
        }
      }
      if (target.hasAttribute(MENTION_CHIP_ATTRIBUTE)) {
        const parsed = parseMentionChipElement(target)
        if (!parsed || target.getAttribute('role') !== 'button')
          return
        linkTooltip.dismiss()
        const activation = mentionActivation()
        if (parsed.mention.kind === 'skill') {
          const meta = activation?.resolveMetadata?.(parsed.mention, parsed.label)
          setSkillPopover({
            anchorEl: target,
            mention: parsed.mention,
            label: parsed.label,
            meta,
          })
          return
        }
        if (activation) {
          activation.activate({
            mention: parsed.mention,
            href: parsed.href,
            label: parsed.label,
            anchorEl: target,
            localLinks,
          })
          return
        }
        if (localLinks?.workerId && (parsed.mention.kind === 'file' || parsed.mention.kind === 'dir')) {
          localLinks.onActivate(parsed.mention.id, {
            literalPath: true,
            workingDir: parsed.mention.params.dir || undefined,
          })
        }
        return
      }
      const rawFragment = target.getAttribute(FRAGMENT_LINK_ATTRIBUTE)
      if (rawFragment !== null) {
        const el = opts.bodyEl()
        const decoded = decodeFragment(rawFragment)
        if (!decoded || !el)
          return
        linkTooltip.dismiss()
        const docRoot = el.closest(`[${MARKDOWN_DOCUMENT_ATTRIBUTE}]`) ?? el
        const anchorEl = findMarkdownAnchorElement(docRoot, decoded)
        if (anchorEl) {
          activateMarkdownAnchorTarget(anchorEl, {
            docRoots: [docRoot],
            clearancePx: opts.context?.()?.anchorScrollClearancePx,
            beforeScroll: () => {
              // Notify host BEFORE scrolling so Split mode can pause scroll sync cleanly.
              opts.context?.()?.onAnchorJump?.(anchorEl.getAttribute(MARKDOWN_ANCHOR_ATTRIBUTE) ?? decoded)
            },
          })
        }
        else {
          opts.context?.()?.onUnresolvedFragment?.(decoded)
        }
        return
      }
      const rawHref = rawHrefForInteractive(target)
      if (!rawHref || !localLinks)
        return
      linkTooltip.dismiss()
      localLinks.onActivate(rawHref)
    },
  })

  const [childMenu, setChildMenu] = createSignal<{ target: HTMLElement, rawHref: string }>()
  const openChildMenu = (start: EventTarget | null) => {
    const root = opts.bodyEl()
    if (!root || !isInteractive() || !localLinks?.canOpenChild)
      return false
    const target = findInteractiveSpanTarget(start, root, {
      localInteractive: true,
      fragmentInteractive: false,
    })
    const rawHref = target && rawHrefForInteractive(target)
    if (!target || !rawHref || classifyLocalLinkKind(rawHref, localLinks.flavor) === 'directory')
      return false
    linkTooltip.dismiss()
    setChildMenu({ target, rawHref })
    return true
  }

  return {
    localLinksActive,
    handleClick,
    handleKeyDown: (event) => {
      if ((event.key === 'ContextMenu' || (event.shiftKey && event.key === 'F10')) && openChildMenu(event.target)) {
        event.preventDefault()
        event.stopPropagation()
        return
      }
      handleKeyDown(event)
    },
    handleContextMenu: (event) => {
      if (openChildMenu(event.target)) {
        event.preventDefault()
        event.stopPropagation()
      }
    },
    onPointerOver: linkTooltip.onPointerOver,
    onPointerOut: linkTooltip.onPointerOut,
    onFocusIn: linkTooltip.onFocusIn,
    onFocusOut: linkTooltip.onFocusOut,
    Popover: () => (
      <>
        <linkTooltip.Popover />
        <SkillMentionInfoPopover
          state={skillPopover}
          onClose={() => setSkillPopover(undefined)}
          onInsert={mentionActivation()?.insertSkillIntoComposer}
        />
        <Show when={localLinks?.canOpenChild && isInteractive() && hasLocalMarkup()}>
          <DropdownMenu
            aria-label="Local File Actions"
            open={() => Boolean(childMenu())}
            anchorRef={() => childMenu()?.target}
            onToggle={(open) => {
              if (!open)
                setChildMenu(undefined)
            }}
          >
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                const selected = childMenu()
                setChildMenu(undefined)
                if (selected?.target.isConnected)
                  localLinks?.onActivate(selected.rawHref, { placement: 'child' })
              }}
            >
              Open as Child Tab…
            </button>
          </DropdownMenu>
        </Show>
      </>
    ),
  }
}

export interface MarkdownHtmlBodyProps {
  html: () => string
  class?: string | undefined
  outputPreview?: boolean | undefined
  context?: MarkdownRenderContext | undefined
  /** Prefix for persisted `<details>` toggle keys (`${detailsKeyPrefix}d:${index}`). Defaults to `context.blockKeyPrefix`. */
  detailsKeyPrefix?: string | undefined
  disableLinkTooltips?: boolean | undefined
  nonInteractive?: boolean | undefined
  isDocumentRoot?: boolean | undefined
  imageHydrationMode?: (() => MarkdownImageHydrationMode) | undefined
  onHtmlApplied?: ((el: HTMLDivElement, html: string) => void) | undefined
  onHostCleanup?: (() => void) | undefined
}

type PersistedDetailsState = 'open' | 'closed'

function parseDetailsState(value: string | undefined): PersistedDetailsState | undefined {
  if (value === 'open' || value === 'closed')
    return value
  return undefined
}

function syncDetailsOpenState(
  root: HTMLElement,
  prefix: string,
  readState: (key: string) => PersistedDetailsState | undefined,
): void {
  for (const detailsEl of root.querySelectorAll<HTMLDetailsElement>(`details[${MARKDOWN_DETAILS_ATTRIBUTE}]`)) {
    if (isInsideNestedRichBlock(detailsEl, root))
      continue
    const id = detailsEl.getAttribute(MARKDOWN_DETAILS_ATTRIBUTE)
    if (!id)
      continue
    const stored = readState(`${prefix}d:${id}`)
    if (stored === 'open' && !detailsEl.open)
      detailsEl.open = true
    else if (stored === 'closed' && detailsEl.open)
      detailsEl.open = false
  }
}

/**
 * Shared HTML Markdown host element wiring parsed-fragment application,
 * `data-local-links-active`, delegated click/keyboard/tooltip handlers,
 * persisted `<details>` toggle state, and E2EE local-image hydration for both
 * flat fast-path bodies and rich segments.
 */
export function MarkdownHtmlBody(props: MarkdownHtmlBodyProps): JSX.Element {
  const [bodyEl, setBodyEl] = createSignal<HTMLDivElement | undefined>(undefined)
  const html = createMemo(() => props.html())
  const hasDetails = createMemo(() => html().includes(MARKDOWN_DETAILS_ATTRIBUTE))
  const detailsKeyPrefix = () => props.detailsKeyPrefix ?? props.context?.blockKeyPrefix ?? ''
  // Component-local fallback so `<details>` toggle state survives theme/streaming
  // DOM replacements even in hosts that supply no `getBlockUiState` store.
  const localDetailsState = new Map<string, PersistedDetailsState>()

  const readDetailsState = (key: string): PersistedDetailsState | undefined => {
    const getState = props.context?.getBlockUiState
    if (getState)
      return parseDetailsState(getState(key))
    return localDetailsState.get(key)
  }

  const writeDetailsState = (key: string, open: boolean): void => {
    if (props.context?.premeasureMode === true || props.nonInteractive === true)
      return
    const next: PersistedDetailsState = open
      ? 'open'
      : 'closed'
    const setState = props.context?.setBlockUiState
    if (setState)
      setState(key, next)
    else
      localDetailsState.set(key, next)
  }

  const behaviors = useMarkdownHtmlBehaviors({
    bodyEl,
    html,
    context: () => props.context,
    disableLinkTooltips: () => props.disableLinkTooltips === true,
    nonInteractive: () => props.nonInteractive === true,
    imageHydrationMode: () => props.imageHydrationMode?.(),
  })

  // Keep DOM `<details open>` in sync with external `getBlockUiState` changes.
  createEffect(() => {
    const el = bodyEl()
    if (!el || !hasDetails() || !props.context?.getBlockUiState)
      return
    syncDetailsOpenState(el, detailsKeyPrefix(), readDetailsState)
  })

  // Persist user (and anchor-jump) `<details>` toggles via capture-phase
  // `toggle` listener because native `toggle` events do not bubble.
  createEffect(() => {
    const el = bodyEl()
    if (!el || !hasDetails() || props.context?.premeasureMode === true || props.nonInteractive === true)
      return
    const handleToggle = (event: Event) => {
      const target = event.target
      if (!(target instanceof HTMLDetailsElement) || !el.contains(target) || isInsideNestedRichBlock(target, el))
        return
      const id = target.getAttribute(MARKDOWN_DETAILS_ATTRIBUTE)
      if (!id)
        return
      writeDetailsState(`${detailsKeyPrefix()}d:${id}`, target.open)
    }
    el.addEventListener('toggle', handleToggle, true)
    onCleanup(() => el.removeEventListener('toggle', handleToggle, true))
  })

  return (
    <>
      <div
        class={props.class}
        data-markdown-document={props.isDocumentRoot === true
          ? ''
          : undefined}
        data-tool-output-preview={props.outputPreview === true
          ? ''
          : undefined}
        data-local-links-active={behaviors.localLinksActive()
          ? ''
          : undefined}
        ref={(el) => {
          let applied: string | undefined
          createRenderEffect(() => {
            const next = html()
            if (next === applied)
              return
            applied = next
            applyCachedHtml(el, next)
            if (next.includes(MARKDOWN_DETAILS_ATTRIBUTE))
              untrack(() => syncDetailsOpenState(el, detailsKeyPrefix(), readDetailsState))
            props.onHtmlApplied?.(el, next)
          })
          setBodyEl(el)
          onCleanup(() => {
            setBodyEl(prev => (prev === el
              ? undefined
              : prev))
            props.onHostCleanup?.()
          })
        }}
        onClick={behaviors.handleClick}
        on:contextmenu={behaviors.handleContextMenu}
        on:keydown={behaviors.handleKeyDown}
        onPointerOver={behaviors.onPointerOver}
        onPointerOut={behaviors.onPointerOut}
        onFocusIn={behaviors.onFocusIn}
        onFocusOut={behaviors.onFocusOut}
      />
      <behaviors.Popover />
    </>
  )
}

export interface MarkdownHtmlSegmentViewProps<TSlot extends MarkdownRichSlot = MarkdownRichSlot> {
  segment: MarkdownHtmlSegment<TSlot>
  class?: string | undefined
  context?: MarkdownRenderContext | undefined
  disableLinkTooltips?: boolean | undefined
  nonInteractive?: boolean | undefined
  imageHydrationMode?: (() => MarkdownImageHydrationMode) | undefined
  blockKeyPrefix: string
  /** Document-scoped prefix for `<details>` UI state keys (stable across flat/rich segment splits). */
  detailsKeyPrefix?: string | undefined
  renderNestedSlot?: ((slot: () => TSlot, blockKey: () => string) => JSX.Element) | undefined
}

/**
 * Render one `MarkdownHtmlSegment` through the parsed-fragment cache, wiring
 * shared link/image behaviors and synchronously mounting any `nestedSlots`
 * (`mermaid` / `carousel` blocks nested inside `<li>` / `<blockquote>` / `<details>`) into
 * their `<div data-md-rich-slot="i">` anchors via SolidJS `<Portal>`.
 */
export function MarkdownHtmlSegmentView<TSlot extends MarkdownRichSlot = MarkdownRichSlot>(
  props: MarkdownHtmlSegmentViewProps<TSlot>,
): JSX.Element {
  const [slotElements, setSlotElements] = createSignal<Map<string, HTMLElement>>(new Map())

  const nestedSlotIds = createMemo(
    () => Object.keys(props.segment.nestedSlots ?? {}),
    [],
    { equals: shallowEqualArrays },
  )

  return (
    <>
      <MarkdownHtmlBody
        html={() => props.segment.html}
        class={props.class}
        context={props.context}
        detailsKeyPrefix={props.detailsKeyPrefix}
        disableLinkTooltips={props.disableLinkTooltips}
        nonInteractive={props.nonInteractive}
        imageHydrationMode={props.imageHydrationMode}
        onHtmlApplied={(el, next) => {
          if (!next.includes(RICH_SLOT_ATTRIBUTE)) {
            if (untrack(slotElements).size > 0)
              setSlotElements(new Map())
            return
          }
          const nextSlots = new Map<string, HTMLElement>()
          for (const slotEl of el.querySelectorAll<HTMLElement>(`[${RICH_SLOT_ATTRIBUTE}]`)) {
            const id = slotEl.getAttribute(RICH_SLOT_ATTRIBUTE)
            if (id !== null && !nextSlots.has(id))
              nextSlots.set(id, slotEl)
          }
          setSlotElements(nextSlots)
        }}
        onHostCleanup={() => {
          if (untrack(slotElements).size > 0)
            setSlotElements(new Map())
        }}
      />
      <For each={nestedSlotIds()}>
        {(slotId) => {
          let lastSlot: TSlot | undefined
          const slotAccessor = () => {
            const current = props.segment.nestedSlots?.[slotId]
            if (current !== undefined)
              lastSlot = current
            return lastSlot!
          }
          return (
            <Show when={slotElements().get(slotId)}>
              {mount => (
                <Portal mount={mount()}>
                  {props.renderNestedSlot?.(slotAccessor, () => `${props.blockKeyPrefix}n:${slotId}:`)}
                </Portal>
              )}
            </Show>
          )
        }}
      </For>
    </>
  )
}
