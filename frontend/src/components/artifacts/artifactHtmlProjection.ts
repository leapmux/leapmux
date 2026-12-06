import type { AllowedDeclaration, ProjectionControlValue, ProjectionEvent, ProjectionKeyframes, ProjectionNode, ProjectionPatch, ProjectionStyle } from '~/lib/artifactHtmlProtocol'
import { MAX_ARTIFACT_RASTER_DIMENSION, MAX_ARTIFACT_RASTER_PIXELS } from '~/generated/contracts/artifacts'
import { HTML_PREVIEW_LIMITS, isAnimationKeyword, isSvgProjectionTag, rasterSource } from '~/lib/artifactHtmlProtocol'
import { base64ToUint8Array } from '~/lib/base64'
import { sniffImageDimensionsFromBytes } from '~/lib/imageDimensions'

const namespace = 'http://www.w3.org/2000/svg'
const pngHeader = [137, 80, 78, 71, 13, 10, 26, 10]
const projectionEvents = ['click', 'input', 'change'] as const
const pausedAnimations = '* { animation-play-state: paused !important; transition: none !important; }'

type InputHandler = (nodeId: string, event: ProjectionEvent, value?: string, checked?: boolean) => void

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
  if (mediaType === 'image/png') {
    if (!pngHeader.every((value, index) => bytes[index] === value))
      return undefined
    const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength)
    let imageData = false
    for (let cursor = 8; cursor + 12 <= view.byteLength;) {
      const tag = view.getUint32(cursor + 4)
      const following = cursor + 12 + view.getUint32(cursor)
      if (following > view.byteLength || tag === 0x6163_544C)
        return undefined
      if (tag === 0x4944_4154)
        imageData = true
      cursor = following
    }
    if (!imageData)
      return undefined
  }
  else if (mediaType !== 'image/jpeg' || bytes[0] !== 255 || bytes[1] !== 216) {
    return undefined
  }
  const dimensions = sniffImageDimensionsFromBytes(bytes)
  if (dimensions === null || dimensions.width < 1 || dimensions.height < 1 || dimensions.width > MAX_ARTIFACT_RASTER_DIMENSION || dimensions.height > MAX_ARTIFACT_RASTER_DIMENSION)
    return undefined
  const pixels = dimensions.width * dimensions.height
  if (pixels > MAX_ARTIFACT_RASTER_PIXELS)
    return undefined
  return {
    blob: new Blob([
      Uint8Array.from(bytes),
    ], { type: mediaType }),
    pixels,
  }
}

function writeAttribute(node: Element, name: string, value: string | number | boolean | null) {
  if (name === 'value' && node instanceof HTMLInputElement) {
    node.value = value === null
      ? ''
      : String(value)
    return
  }
  if (name === 'checked' && node instanceof HTMLInputElement) {
    node.checked = value === true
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
  tree: { nodes: readonly ProjectionNode[], style: readonly ProjectionStyle[], keyframes: readonly ProjectionKeyframes[] },
  scope: string,
  sendInput: InputHandler,
) {
  const surface = document.createElement('div')
  const stylesheet = document.createElement('style')
  const motion = document.createElement('style')
  const nodes = new Map<string, Node>()
  const elementIds = new WeakMap<Element, string>()
  const urls: string[] = []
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
  const cssDeclarations = (values: readonly AllowedDeclaration[]) => values.map(rule => `${rule.property}:${cssValue(rule)}`).join(';')
  const cssRules = tree.style.map(rule => `${rule.selector}{${cssDeclarations(rule.declarations)}}`)
  const steps = tree.keyframes.map(rule => `@keyframes ${keyframes.get(rule.name)}{${rule.steps.map(step => `${step.percent}%{${cssDeclarations(step.declarations)}}`).join('')}}`)
  stylesheet.textContent = `img { max-width: 100%; height: auto; }\n${cssRules.join('\n')}\n${steps.join('\n')}`
  motion.textContent = pausedAnimations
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
    for (const attribute of item.attributes) {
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
      writeStaticAttribute(element, attribute.name, attribute.value)
    }
    if (element instanceof HTMLInputElement) {
      const authoredValue = element.getAttribute('value')
      // Set the live value after type, min, max and step. An empty range value
      // lets the browser compute its default from all of those attributes.
      if (authoredValue !== null || element.type === 'range')
        element.value = authoredValue ?? ''
    }
    for (const declaration of item.declarations)
      element.style.setProperty(declaration.property, cssValue(declaration))
    parent.appendChild(element)
    nodes.set(item.id, element)
    elementIds.set(element, item.id)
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
      const input = element instanceof HTMLInputElement
        ? element
        : undefined
      sendInput(id, type, input?.value.slice(0, HTML_PREVIEW_LIMITS.stringLength), input?.checked)
      // The preview dispatches the target event. There is no host-level event bridge.
      break
    }
  }
  for (const event of projectionEvents)
    surface.addEventListener(event, onInput)
  shadow.replaceChildren(stylesheet, motion, surface)
  return {
    imageUnavailable,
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
      }
      return controls
    },
    patch(patches: readonly ProjectionPatch[]) {
      for (const patch of patches) {
        const element = nodes.get(patch.nodeId)
        if (!(element instanceof Element) || !surface.contains(element))
          continue
        if ('text' in patch) {
          if (element.childElementCount > 0)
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
    setMotion(running: boolean, reduced: boolean) {
      scriptsRunning = running
      motion.textContent = running && !reduced
        ? ''
        : pausedAnimations
    },
    dispose() {
      for (const event of projectionEvents)
        surface.removeEventListener(event, onInput)
      for (const url of urls)
        URL.revokeObjectURL(url)
      shadow.replaceChildren()
    },
  }
}
