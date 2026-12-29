import type { AttributeValue, ProjectionNode } from './artifactHtmlProtocol'
import { identityToken, paint } from './artifactHtmlSyntax'

export const maxGradientStops = 32

export function isGradient(tag: string): boolean {
  return tag === 'linearGradient' || tag === 'radialGradient'
}

export function isGradientDefinition(tag: string): boolean {
  return tag === 'defs' || isGradient(tag) || tag === 'stop'
}

export function allowGradientChild(parent: string, tag: string): boolean {
  if (parent === 'defs')
    return isGradient(tag)
  if (isGradient(parent))
    return tag === 'stop'
  if (parent === 'stop')
    return false
  if (tag === 'defs')
    return parent === 'svg'
  return !isGradient(tag) && tag !== 'stop'
}

const unitInterval = /^(?:0(?:\.\d{1,5})?|\.\d{1,5}|1(?:\.0{1,5})?)$/u
const percentage = /^(?:\d{1,3}(?:\.\d{1,5})?|\.\d{1,5})%$/u
const coordinate = /^-?(?:\d{1,5}(?:\.\d{1,5})?|\.\d{1,5})(?:px|%)?$/u

export function allowGradientAttribute(tag: string, name: string, value: string | boolean): boolean {
  if (typeof value !== 'string')
    return false
  if (tag === 'stop') {
    if (name === 'stop-color')
      return paint.test(value)
    if (name === 'offset' && percentage.test(value))
      return Number.parseFloat(value) <= 100
    return (name === 'offset' || name === 'stop-opacity') && unitInterval.test(value)
  }
  if (!isGradient(tag))
    return false
  if (name === 'id')
    return identityToken.test(value)
  if (name === 'gradientUnits')
    return value === 'objectBoundingBox' || value === 'userSpaceOnUse'
  if (tag === 'linearGradient')
    return /^[xy][12]$/u.test(name) && coordinate.test(value)
  if (name === 'r' || name === 'fr')
    return !value.startsWith('-') && coordinate.test(value)
  return /^[cf][xy]$/u.test(name) && coordinate.test(value)
}

/** Only a static SVG paint attribute can point at a gradient. */
export function gradientPaintId(name: string, value: string | boolean): string | undefined {
  if ((name !== 'fill' && name !== 'stroke') || typeof value !== 'string'
    || !value.startsWith('url(#') || !value.endsWith(')')) {
    return undefined
  }
  const id = value.slice(5, -1)
  return identityToken.test(id) ? id : undefined
}

/** A path can precede its gradient. Resolve each reference against its nearest SVG. */
export function invalidGradientPaints(nodes: readonly ProjectionNode[]): AttributeValue[] {
  const owners = new Map<string, string>()
  const gradients = new Map<string, string>()
  const paints: { attribute: AttributeValue, target: string, owner: string }[] = []
  for (const node of nodes) {
    const owner = node.tag === 'svg' ? node.id : node.parentId && owners.get(node.parentId)
    if (!owner)
      continue
    owners.set(node.id, owner)
    for (const attribute of node.attributes) {
      if (isGradient(node.tag) && attribute.name === 'id')
        gradients.set(String(attribute.value), owner)
      const target = gradientPaintId(attribute.name, attribute.value)
      if (target)
        paints.push({ attribute, target, owner })
    }
  }
  return paints.filter(paint => gradients.get(paint.target) !== paint.owner).map(paint => paint.attribute)
}
