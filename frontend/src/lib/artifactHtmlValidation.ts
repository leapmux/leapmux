import type { AllowedDeclaration, AttributeValue, PreviewDiagnostic, PreviewDiagnosticsSummary, PreviewTreePayload, ProjectionKeyframes, ProjectionNode, ProjectionPatch, ProjectionStyle, projectionUpdateTargets } from './artifactHtmlProtocol'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import { isObject } from '~/lib/jsonPick'
import { allowProjectionContainerQuery, allowProjectionDeclaration, allowProjectionImportant, allowProjectionMediaQuery } from './artifactHtmlCss'
import { allowGradientChild, invalidGradientPaints, isGradientDefinition, maxGradientStops } from './artifactHtmlGradients'
import {
  allowBodyAttribute,
  allowBodyPatch,
  allowProjectionAttribute,
  allowProjectionPatch,
  HTML_PREVIEW_LIMITS,
  isProjectionNodeID,
  isProjectionPatchNodeID,
  isProjectionTag,
  isSvgProjectionTag,
  maxStyleDeclarations,
  projectionNodeLimit,
  styleDeclarationLimit,
  SvgGeometryBudget,
} from './artifactHtmlProtocol'
import { allowProjectionSelector, styleTarget } from './artifactHtmlSelectors'
import { identityToken } from './artifactHtmlSyntax'
import { invalidVariableDefinitions } from './artifactHtmlVariables'

function readDeclarations(value: unknown, allowImportant = true, selector = ''): value is AllowedDeclaration[] {
  const target = styleTarget(selector)
  return Array.isArray(value) && value.length <= styleDeclarationLimit(target)
    && value.every(rule => isObject(rule) && typeof rule.property === 'string' && typeof rule.value === 'string'
      && (rule.important === undefined || (typeof rule.important === 'boolean' && (!rule.important || (allowImportant && allowProjectionImportant(rule.property)))))
      && allowProjectionDeclaration(rule.property, rule.value, target))
}

function readStyles(value: unknown): value is ProjectionStyle[] {
  if (!Array.isArray(value) || value.length > HTML_PREVIEW_LIMITS.styleRules)
    return false
  let remaining = maxStyleDeclarations
  for (const rule of value) {
    if (!isObject(rule) || typeof rule.selector !== 'string' || !allowProjectionSelector(rule.selector)
      || (rule.media !== undefined && (typeof rule.media !== 'string' || !allowProjectionMediaQuery(rule.media)))
      || (rule.container !== undefined && (rule.media !== undefined || typeof rule.container !== 'string' || !allowProjectionContainerQuery(rule.container)))
      || !readDeclarations(rule.declarations, true, rule.selector)) {
      return false
    }
    remaining -= rule.declarations.length
    if (remaining < 0)
      return false
  }
  return true
}

function readKeyframes(value: unknown): value is ProjectionKeyframes[] {
  return Array.isArray(value) && value.length <= HTML_PREVIEW_LIMITS.styleRules
    && value.every(rule => isObject(rule) && typeof rule.name === 'string' && identityToken.test(rule.name)
      && Array.isArray(rule.steps) && rule.steps.length <= 12 && rule.steps.every(step => isObject(step)
        && typeof step.percent === 'number' && Number.isInteger(step.percent) && step.percent >= 0 && step.percent <= 100
        && readDeclarations(step.declarations, false)))
}

function readNodes(value: unknown, scripts: boolean): value is ProjectionNode[] {
  if (!Array.isArray(value) || value.length > projectionNodeLimit(scripts))
    return false
  const geometry = new SvgGeometryBudget()
  const ids = new Set<string>()
  const stops = new Map<string, number>()
  const tags = new Map<string, ProjectionNode['tag']>()
  const depths = new Map<string, number>()
  let length = 0
  for (const node of value) {
    if (!isObject(node) || !isProjectionNodeID(node.id) || tags.has(node.id) || typeof node.tag !== 'string' || !isProjectionTag(node.tag)
      || (node.parentId !== null && (!isProjectionNodeID(node.parentId) || !tags.has(node.parentId)))
      || !Array.isArray(node.attributes) || node.attributes.length > 24 || !readDeclarations(node.declarations)) {
      return false
    }
    if (node.tag === '#text'
      ? typeof node.text !== 'string' || node.text.length > HTML_PREVIEW_LIMITS.stringLength
      : node.text !== undefined) {
      return false
    }
    const parent = node.parentId === null
      ? undefined
      : tags.get(node.parentId)
    if (!allowGradientChild(parent ?? '', node.tag) || (isGradientDefinition(node.tag) && node.declarations.length))
      return false
    if (node.tag === 'stop' && node.parentId !== null) {
      const count = (stops.get(node.parentId) ?? 0) + 1
      if (count > maxGradientStops)
        return false
      stops.set(node.parentId, count)
    }
    if (parent === '#text' || (node.tag !== '#text' && (isSvgProjectionTag(parent ?? '')
      ? !isSvgProjectionTag(node.tag)
      : isSvgProjectionTag(node.tag) && node.tag !== 'svg'))) {
      return false
    }
    const depth = node.parentId === null
      ? 0
      : (depths.get(node.parentId) ?? 0) + 1
    if (depth > HTML_PREVIEW_LIMITS.nodeDepth)
      return false
    if (typeof node.text === 'string')
      length += node.text.length
    const names = new Set<string>()
    for (const attribute of node.attributes) {
      if (!isObject(attribute) || typeof attribute.name !== 'string' || names.has(attribute.name)
        || (typeof attribute.value !== 'string' && typeof attribute.value !== 'boolean')
        || !allowProjectionAttribute(node.tag, attribute.name, attribute.value)
        || !geometry.tryApply(node.id, attribute.name, attribute.value)) {
        return false
      }
      if (attribute.name === 'id') {
        const id = String(attribute.value)
        if (ids.has(id))
          return false
        ids.add(id)
      }
      names.add(attribute.name)
      length += String(attribute.value).length
    }
    if (length > MAX_ARTIFACT_MARKUP_BYTES * 2)
      return false
    tags.set(node.id, node.tag)
    depths.set(node.id, depth)
  }
  return true
}

function readBodyAttributes(value: unknown): value is AttributeValue[] {
  if (!Array.isArray(value) || value.length > 24)
    return false
  const names = new Set<string>()
  for (const attribute of value) {
    if (!isObject(attribute) || typeof attribute.name !== 'string' || names.has(attribute.name)
      || typeof attribute.value !== 'string' || !allowBodyAttribute(attribute.name, attribute.value)) {
      return false
    }
    names.add(attribute.name)
  }
  return true
}

export function readPreviewTree(value: Record<string, unknown>): PreviewTreePayload | undefined {
  const { nodes, bodyAttributes, bodyDeclarations, style, keyframes, scripts } = value
  if (typeof scripts !== 'boolean' || !readNodes(nodes, scripts)
    || (bodyDeclarations !== undefined && !readDeclarations(bodyDeclarations))
    || (bodyAttributes !== undefined && !readBodyAttributes(bodyAttributes))
    || !readStyles(style) || !readKeyframes(keyframes) || style.length + keyframes.length > HTML_PREVIEW_LIMITS.styleRules) {
    return undefined
  }
  if (invalidGradientPaints(nodes).length || invalidVariableDefinitions({ nodes, bodyDeclarations, style, keyframes }).size)
    return undefined
  let diagnostics: PreviewDiagnosticsSummary | undefined
  if (value.diagnostics !== undefined) {
    if (!isObject(value.diagnostics) || !Array.isArray(value.diagnostics.items)
      || value.diagnostics.items.length === 0 || value.diagnostics.items.length > HTML_PREVIEW_LIMITS.maxDiagnostics) {
      return undefined
    }
    const items: PreviewDiagnostic[] = []
    for (const item of value.diagnostics.items) {
      const entry = readPreviewDiagnostic(item)
      if (entry === undefined)
        return undefined
      items.push(entry)
    }
    const omitted = value.diagnostics.omitted
    if (typeof omitted !== 'number' || !Number.isSafeInteger(omitted)
      || omitted < 0 || omitted > MAX_ARTIFACT_MARKUP_BYTES) {
      return undefined
    }
    if (omitted > 0 && items.length < HTML_PREVIEW_LIMITS.maxDiagnostics)
      return undefined
    diagnostics = { items, omitted }
  }
  return {
    nodes,
    ...(bodyDeclarations !== undefined && bodyDeclarations.length > 0 ? { bodyDeclarations } : {}),
    ...(bodyAttributes !== undefined && bodyAttributes.length > 0
      ? { bodyAttributes }
      : {}),
    style,
    keyframes,
    scripts,
    diagnostics,
  }
}

export function readPreviewDiagnostic(value: unknown): PreviewDiagnostic | undefined {
  if (!isObject(value) || typeof value.reason !== 'string' || value.reason.length === 0 || value.reason.length > HTML_PREVIEW_LIMITS.maxDiagnosticLength
    || (value.line !== undefined && (typeof value.line !== 'number' || !Number.isSafeInteger(value.line) || value.line < 1 || value.line > MAX_ARTIFACT_MARKUP_BYTES))) {
    return undefined
  }
  if (value.warning !== undefined && value.warning !== true)
    return undefined
  const result: PreviewDiagnostic = { line: value.line, reason: value.reason }
  if (value.warning)
    result.warning = true
  return result
}

export function readProjectionPatches(value: unknown, { elements, geometry }: ReturnType<typeof projectionUpdateTargets>): ProjectionPatch[] | undefined {
  if (!Array.isArray(value) || value.length > HTML_PREVIEW_LIMITS.maxPatches)
    return undefined
  geometry.beginBatch()
  const patches: ProjectionPatch[] = []
  for (const patch of value) {
    if (!isObject(patch) || !isProjectionPatchNodeID(patch.nodeId))
      return undefined
    const target = elements.get(patch.nodeId)
    if (target === undefined)
      return undefined
    if ('text' in patch) {
      if (!target.acceptsText || typeof patch.text !== 'string' || patch.text.length > HTML_PREVIEW_LIMITS.stringLength || patch.attribute !== undefined)
        return undefined
      patches.push({ nodeId: patch.nodeId, text: patch.text })
      continue
    }
    const attribute = patch.attribute
    const attributeValue = patch.value
    if (typeof attribute !== 'string' || (attributeValue !== null && typeof attributeValue !== 'string' && typeof attributeValue !== 'boolean' && typeof attributeValue !== 'number')
      || (typeof attributeValue === 'number' && !Number.isFinite(attributeValue))) {
      return undefined
    }
    const allowedPatch = target.isBody
      ? allowBodyPatch(attribute, attributeValue)
      : allowProjectionPatch(target.tag, attribute, attributeValue)
    if (!allowedPatch || !geometry.tryApply(patch.nodeId, attribute, attributeValue))
      return undefined
    patches.push({ nodeId: patch.nodeId, attribute, value: attributeValue })
  }
  return patches
}
