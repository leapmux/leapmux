import type { MarkdownLocalLinkContextValue } from '~/components/chat/markdownLocalLinks'
import type { AllowedDeclaration, PreviewTreePayload, ProjectionControlValue, ProjectionEvent, ProjectionPatch } from '~/lib/artifactHtmlProtocol'
import type { UntrustedLinkConfirm, UntrustedLinkPolicy } from '~/lib/untrustedLinks'
import { MAX_ARTIFACT_RASTER_PIXELS } from '~/generated/contracts/artifacts'
import { isAnimationKeyword } from '~/lib/artifactHtmlCss'
import { gradientPaintId, isGradient } from '~/lib/artifactHtmlGradients'
import { BODY_PROJECTION_NODE_ID, classifyArtifactHtmlHref, HTML_PREVIEW_LIMITS, isSvgProjectionTag, rasterSource } from '~/lib/artifactHtmlProtocol'
import { base64ToUint8Array } from '~/lib/base64'
import { LOCAL_LINK_ATTRIBUTE, tooltipPathForLocalLink } from '~/lib/localLinks'
import { composedContains, getSelectionComposedRanges, isShadowRoot } from '~/lib/shadowDomSelection'
import { UNTRUSTED_LINK_ATTRIBUTE } from '~/lib/untrustedLinkAttribute'
import { activateUntrustedLink, classifyUntrustedLink, linkLabelFromText, STRICT_UNTRUSTED_LINK_POLICY } from '~/lib/untrustedLinks'
import { inspectArtifactRaster } from './artifactRasterSource'

const namespace = 'http://www.w3.org/2000/svg'
const projectionEvents = ['click', 'input', 'change'] as const
const pausedAnimations = '*, *::before, *::after { animation-play-state: paused !important; transition: none !important; }'
const ARTIFACT_FRAGMENT_ATTRIBUTE = 'data-artifact-fragment'
const baseProjectionStyles = [
  'img { max-width: 100%; height: auto; }',
  `:where(a[${LOCAL_LINK_ATTRIBUTE}][role="link"], a[${ARTIFACT_FRAGMENT_ATTRIBUTE}][role="link"]) { color: LinkText; text-decoration: underline; cursor: pointer; }`,
  '::highlight(leapmux-draft-comment) { background-color: var(--primary-subtle); }',
].join('\n')

type InputHandler = (nodeId: string, event: ProjectionEvent, value?: string, checked?: boolean) => void

export interface ArtifactHtmlProjectionOptions {
  confirmExternal?: UntrustedLinkConfirm | undefined
  readLinkPolicy?: (() => UntrustedLinkPolicy) | undefined
  localLinks?: MarkdownLocalLinkContextValue | undefined
  reducedMotion?: boolean | undefined
  onFragmentNavigation?: (() => void) | undefined
}

const denyExternalLink: UntrustedLinkConfirm = async () => false

function hasSelectionInSurface(surface: HTMLElement): boolean {
  const selection = globalThis.getSelection?.()
  if (!selection)
    return false
  // `surface` lives inside an open ShadowRoot; resolve composed ranges so
  // drag-selection inside the shadow tree suppresses trailing link clicks.
  const root = surface.getRootNode()
  const shadowRoots = isShadowRoot(root)
    ? [root]
    : []
  const composed = getSelectionComposedRanges(selection, shadowRoots)
  if (composed !== null) {
    return composed.some(range => !range.collapsed
      && (composedContains(surface, range.startContainer) || composedContains(surface, range.endContainer)))
  }
  if (selection.isCollapsed)
    return false
  const anchor = selection.anchorNode
  const focus = selection.focusNode
  return (anchor !== null && composedContains(surface, anchor))
    || (focus !== null && composedContains(surface, focus))
}

function readLocalRaster(source: string): { blob: Blob, pixels: number } | undefined {
  if (!rasterSource.test(source))
    return undefined
  const comma = source.indexOf(',')
  const mediaType = source.slice(5, source.indexOf(';')).toLowerCase()
  let bytes: Uint8Array
  try {
    bytes = base64ToUint8Array(source.slice(comma + 1))
  }
  catch {
    return undefined
  }
  const inspected = inspectArtifactRaster(bytes, mediaType)
  if (!inspected || (inspected.animated && !inspected.canPlay))
    return undefined
  return {
    blob: new Blob([
      Uint8Array.from(bytes),
    ], { type: inspected.mediaType }),
    pixels: inspected.dimensions.width * inspected.dimensions.height,
  }
}

function writeAttribute(node: Element, name: string, value: string | number | boolean | null) {
  if (name === 'value' && (node instanceof HTMLInputElement || node instanceof HTMLTextAreaElement || node instanceof HTMLSelectElement)) {
    node.value = value === null
      ? ''
      : String(value)
    return
  }
  if (name === 'checked' && node instanceof HTMLInputElement) {
    node.checked = value === true
    return
  }
  if (name === 'selected' && node instanceof HTMLOptionElement) {
    node.selected = value === true
    writeStaticAttribute(node, name, value)
    return
  }
  writeStaticAttribute(node, name, value)
}

function writeStaticAttribute(node: Element, name: string, value: string | number | boolean | null) {
  if (value === null || value === false) {
    node.removeAttribute(name)
    return
  }
  node.setAttribute(name, value === true
    ? ''
    : String(value))
}

export function mountArtifactHtmlProjection(
  shadow: ShadowRoot,
  tree: Pick<PreviewTreePayload, 'nodes' | 'bodyAttributes' | 'bodyDeclarations' | 'style' | 'keyframes'>,
  scope: string,
  sendInput: InputHandler,
  options: ArtifactHtmlProjectionOptions = {},
) {
  const surface = document.createElement('div')
  for (const attribute of tree.bodyAttributes ?? [])
    writeStaticAttribute(surface, attribute.name, attribute.value)
  const stylesheet = document.createElement('style')
  const motion = document.createElement('style')
  const nodes = new Map<string, Node>([
    [BODY_PROJECTION_NODE_ID, surface],
  ])
  const elementIds = new WeakMap<Element, string>()
  const elementsByAuthoredId = new Map<string, Element>()
  const localAnchors: Array<{ element: HTMLAnchorElement, href: string, authoredTitle: boolean }> = []
  const urls: string[] = []
  const confirmExternal = options.confirmExternal ?? denyExternalLink
  const readLinkPolicy = options.readLinkPolicy ?? (() => STRICT_UNTRUSTED_LINK_POLICY)
  let currentLocalLinks = options.localLinks
  const keyframes = new Map(tree.keyframes.map(frame => [frame.name, `${scope}-${frame.name}`]))
  const cssValue = ({ property, value }: AllowedDeclaration) => {
    if (property === 'animation-name')
      return keyframes.get(value) ?? 'none'
    if (property === 'animation' && value !== 'none') {
      return value.split(' ').map(token => isAnimationKeyword(token)
        ? token
        : (keyframes.get(token) ?? 'none')).join(' ')
    }
    return value
  }
  // Authored IDs cannot start with a hyphen. Keep these IDs private to each mount.
  const gradientId = (id: string) => `-${scope}-gradient-${id}`
  // Use a private name so a container outside the preview cannot match a query.
  const containerName = `${scope}-container`
  const applyInlineStyle = (element: HTMLElement | SVGElement, declarations: readonly AllowedDeclaration[]) => {
    for (const declaration of declarations) {
      element.style.setProperty(declaration.property, cssValue(declaration), declaration.important ? 'important' : '')
      if (declaration.property === 'container-type')
        element.style.containerName = containerName
    }
  }
  if (tree.bodyDeclarations)
    applyInlineStyle(surface, tree.bodyDeclarations)
  const cssDeclarations = (values: readonly AllowedDeclaration[]) => values.map((rule) => {
    const declaration = `${rule.property}:${cssValue(rule)}${rule.important ? ' !important' : ''}`
    return rule.property === 'container-type' ? `${declaration};container-name:${containerName}` : declaration
  }).join(';')
  const cssRules: string[] = []
  let activeCondition: string | undefined
  let blocks: string[] = []
  const flushBlocks = () => {
    if (activeCondition !== undefined)
      cssRules.push(`${activeCondition}{${blocks.join('')}}`)
    blocks = []
  }
  for (const rule of tree.style) {
    const condition = rule.container !== undefined
      ? `@container ${containerName} ${rule.container}`
      : rule.media !== undefined
        ? `@media ${rule.media}`
        : undefined
    if (condition !== activeCondition) {
      flushBlocks()
      activeCondition = condition
    }
    const block = `${rule.selector}{${cssDeclarations(rule.declarations)}}`
    if (condition === undefined)
      cssRules.push(block)
    else
      blocks.push(block)
  }
  flushBlocks()
  const steps = tree.keyframes.map(rule => `@keyframes ${keyframes.get(rule.name)}{${rule.steps.map(step => `${step.percent}%{${cssDeclarations(step.declarations)}}`).join('')}}`)
  stylesheet.textContent = `${baseProjectionStyles}\n${cssRules.join('\n')}\n${steps.join('\n')}`
  motion.textContent = options.reducedMotion
    ? pausedAnimations
    : ''
  let imagePixels = 0
  let imageUnavailable = false
  let scriptsRunning = false
  for (const item of tree.nodes) {
    const parent = item.parentId === null
      ? surface
      : nodes.get(item.parentId)
    if (parent === undefined)
      continue
    if (item.tag === '#text') {
      const text = document.createTextNode(item.text ?? '')
      parent.appendChild(text)
      nodes.set(item.id, text)
      continue
    }
    const element = isSvgProjectionTag(item.tag)
      ? document.createElementNS(namespace, item.tag)
      : document.createElement(item.tag)
    if (element instanceof HTMLButtonElement)
      element.type = 'button'
    let authoredTitle = false
    for (const attribute of item.attributes) {
      if (attribute.name === 'id' && typeof attribute.value === 'string')
        elementsByAuthoredId.set(attribute.value, element)
      if (attribute.name === 'title')
        authoredTitle = true
      if (item.tag === 'a' && (attribute.name === 'href' || attribute.name === 'target' || attribute.name === 'rel')) {
        if (attribute.name === 'href' && typeof attribute.value === 'string' && element instanceof HTMLAnchorElement) {
          const classified = classifyArtifactHtmlHref(attribute.value)
          if (classified?.kind === 'external') {
            element.setAttribute('href', classified.href)
            element.setAttribute('target', '_blank')
            element.setAttribute('rel', 'noopener noreferrer nofollow')
            element.setAttribute(UNTRUSTED_LINK_ATTRIBUTE, '')
          }
          else if (classified?.kind === 'local') {
            element.setAttribute(LOCAL_LINK_ATTRIBUTE, classified.href)
            localAnchors.push({ element, href: classified.href, authoredTitle: false })
          }
          else if (classified?.kind === 'fragment') {
            element.setAttribute(ARTIFACT_FRAGMENT_ATTRIBUTE, classified.targetId)
            element.setAttribute('role', 'link')
            element.setAttribute('tabindex', '0')
          }
        }
        continue
      }
      if (attribute.name === 'src' && typeof attribute.value === 'string') {
        const decoded = readLocalRaster(attribute.value)
        if (decoded === undefined || imagePixels + decoded.pixels > MAX_ARTIFACT_RASTER_PIXELS) {
          imageUnavailable = true
          continue
        }
        imagePixels += decoded.pixels
        const url = URL.createObjectURL(decoded.blob)
        urls.push(url)
        element.setAttribute('src', url)
        continue
      }
      if (attribute.name === 'id' && isGradient(item.tag)) {
        element.id = gradientId(String(attribute.value))
        continue
      }
      const gradient = gradientPaintId(attribute.name, attribute.value)
      writeStaticAttribute(element, attribute.name, gradient ? `url(#${gradientId(gradient)})` : attribute.value)
    }
    if (authoredTitle && localAnchors.length > 0 && localAnchors.at(-1)?.element === element)
      localAnchors.at(-1)!.authoredTitle = true
    if (element instanceof HTMLInputElement) {
      const authoredValue = element.getAttribute('value')
      // Set the live value after type, min, max and step. An empty range value
      // lets the browser compute its default from all of those attributes.
      if (authoredValue !== null || element.type === 'range')
        element.value = authoredValue ?? ''
    }
    if (element instanceof HTMLOptionElement && element.hasAttribute('selected'))
      element.selected = true
    applyInlineStyle(element, item.declarations)
    parent.appendChild(element)
    nodes.set(item.id, element)
    elementIds.set(element, item.id)
  }

  function syncLocalLinks(nextLocalLinks: MarkdownLocalLinkContextValue | undefined) {
    currentLocalLinks = nextLocalLinks
    const active = Boolean(nextLocalLinks?.workerId)
    const pathOpts = active && nextLocalLinks
      ? {
          baseDir: nextLocalLinks.baseDir,
          workingDir: nextLocalLinks.workingDir,
          homeDir: nextLocalLinks.homeDir,
          flavor: nextLocalLinks.flavor,
        }
      : undefined
    for (const entry of localAnchors) {
      if (active) {
        entry.element.setAttribute('role', 'link')
        entry.element.setAttribute('tabindex', '0')
        if (!entry.authoredTitle && pathOpts) {
          const tip = tooltipPathForLocalLink(entry.href, pathOpts)
          if (tip)
            entry.element.setAttribute('title', tip)
          else
            entry.element.removeAttribute('title')
        }
      }
      else {
        entry.element.removeAttribute('role')
        entry.element.removeAttribute('tabindex')
        if (!entry.authoredTitle)
          entry.element.removeAttribute('title')
      }
    }
  }
  syncLocalLinks(currentLocalLinks)

  const findAnchor = (target: EventTarget | null): HTMLAnchorElement | null => {
    if (!(target instanceof Node))
      return null
    const start = target instanceof Element
      ? target
      : target.parentElement
    if (!start || !surface.contains(start))
      return null
    const anchor = start.closest('a')
    return anchor && surface.contains(anchor)
      ? anchor
      : null
  }

  const activateNonExternalAnchor = (anchor: HTMLAnchorElement): boolean => {
    const localHref = anchor.getAttribute(LOCAL_LINK_ATTRIBUTE)
    if (localHref !== null) {
      if (currentLocalLinks?.workerId)
        currentLocalLinks.onActivate(localHref)
      return true
    }
    const fragment = anchor.getAttribute(ARTIFACT_FRAGMENT_ATTRIBUTE)
    if (fragment !== null) {
      const target = elementsByAuthoredId.get(fragment)
      if (target) {
        options.onFragmentNavigation?.()
        target.scrollIntoView?.({ block: 'nearest' })
      }
      return true
    }
    return false
  }

  const onLinkClick = (event: MouseEvent) => {
    if (event.defaultPrevented)
      return
    const anchor = findAnchor(event.target)
    if (!anchor)
      return
    if (anchor.hasAttribute(UNTRUSTED_LINK_ATTRIBUTE)) {
      if (event.type === 'auxclick' && event.button !== 1)
        return
      const uri = anchor.href
      const label = linkLabelFromText(anchor.textContent ?? '')
      const policy = readLinkPolicy()
      if (classifyUntrustedLink(uri, label, policy).kind === 'open')
        return
      event.preventDefault()
      void activateUntrustedLink(uri, label, confirmExternal, policy)
      return
    }
    if (event.type !== 'click' || event.button !== 0 || hasSelectionInSurface(surface))
      return
    if (activateNonExternalAnchor(anchor))
      event.preventDefault()
  }

  const onLinkKeyDown = (event: KeyboardEvent) => {
    if (event.defaultPrevented || event.repeat || event.ctrlKey || event.metaKey || event.altKey)
      return
    if (event.key !== 'Enter' && event.key !== ' ')
      return
    if (event.key === ' ' && event.shiftKey)
      return
    const anchor = findAnchor(event.target)
    if (!anchor || anchor.hasAttribute(UNTRUSTED_LINK_ATTRIBUTE))
      return
    if (activateNonExternalAnchor(anchor)) {
      event.preventDefault()
      event.stopPropagation()
    }
  }

  const onInput = (event: Event) => {
    if (!scriptsRunning)
      return
    const type = projectionEvents.find(candidate => candidate === event.type)
    if (type === undefined)
      return
    const target = event.target
    if (!(target instanceof Element))
      return
    for (let element: Element | null = target; element !== null && element !== surface; element = element.parentElement) {
      const id = elementIds.get(element)
      if (id === undefined)
        continue
      const control = element instanceof HTMLInputElement || element instanceof HTMLTextAreaElement || element instanceof HTMLSelectElement
        ? element
        : undefined
      const checked = element instanceof HTMLInputElement
        ? element.checked
        : undefined
      sendInput(id, type, control?.value.slice(0, HTML_PREVIEW_LIMITS.stringLength), checked)
      // The preview dispatches the target event. There is no host-level event bridge.
      break
    }
  }
  surface.addEventListener('click', onLinkClick)
  surface.addEventListener('auxclick', onLinkClick)
  surface.addEventListener('keydown', onLinkKeyDown)
  for (const event of projectionEvents)
    surface.addEventListener(event, onInput)
  shadow.replaceChildren(stylesheet, motion, surface)
  return {
    imageUnavailable,
    syncLocalLinks,
    setPreparing(preparing: boolean) {
      surface.toggleAttribute('inert', preparing)
    },
    controlValues(): ProjectionControlValue[] {
      const controls: ProjectionControlValue[] = []
      for (const [nodeId, node] of nodes) {
        if (node instanceof HTMLInputElement) {
          controls.push({
            nodeId,
            value: node.value.slice(0, HTML_PREVIEW_LIMITS.stringLength),
            checked: node.checked,
          })
        }
        else if (node instanceof HTMLTextAreaElement || node instanceof HTMLSelectElement) {
          controls.push({
            nodeId,
            value: node.value.slice(0, HTML_PREVIEW_LIMITS.stringLength),
            checked: false,
          })
        }
      }
      return controls
    },
    patch(patches: readonly ProjectionPatch[]) {
      for (const patch of patches) {
        const element = nodes.get(patch.nodeId)
        if (!(element instanceof Element) || !surface.contains(element))
          continue
        if ('text' in patch) {
          if (patch.nodeId === BODY_PROJECTION_NODE_ID || element.childElementCount > 0)
            continue
          const first = element.firstChild
          if (first === null) {
            element.appendChild(document.createTextNode(patch.text))
          }
          else {
            first.nodeValue = patch.text
            for (let sibling = first.nextSibling; sibling !== null; sibling = sibling.nextSibling)
              sibling.nodeValue = ''
          }
        }
        else {
          writeAttribute(element, patch.attribute, patch.value)
        }
      }
    },
    setRunning(running: boolean) {
      scriptsRunning = running
    },
    setReducedMotion(reduced: boolean) {
      motion.textContent = reduced
        ? pausedAnimations
        : ''
    },
    dispose() {
      surface.removeEventListener('click', onLinkClick)
      surface.removeEventListener('auxclick', onLinkClick)
      surface.removeEventListener('keydown', onLinkKeyDown)
      for (const event of projectionEvents)
        surface.removeEventListener(event, onInput)
      for (const url of urls)
        URL.revokeObjectURL(url)
      shadow.replaceChildren()
    },
  }
}
