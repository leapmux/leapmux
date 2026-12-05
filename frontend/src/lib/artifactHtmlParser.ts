import type { DefaultTreeAdapterTypes } from 'parse5'
import type { AllowedDeclaration, PreviewDiagnostic, ProjectionKeyframes, ProjectionNode, ProjectionStyle } from './artifactHtmlProtocol'
import { generate, parse as parseCSS } from 'css-tree'
import { parse } from 'parse5'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import {
  allowProjectionAttribute,
  allowProjectionDeclaration,
  allowProjectionSelector,
  HTML_PREVIEW_LIMITS,
  identityToken,
  isProjectionTag,
  isSvgProjectionTag,
} from './artifactHtmlProtocol'

type ParseNode = DefaultTreeAdapterTypes.ChildNode

interface ArtifactScript { line: number, source: string }
export interface ParsedArtifactHtml {
  nodes: ProjectionNode[]
  style: ProjectionStyle[]
  keyframes: ProjectionKeyframes[]
  scripts: ArtifactScript[]
  diagnostic?: PreviewDiagnostic
}

const htmlNamespace = 'http://www.w3.org/1999/xhtml'
const svgNamespace = 'http://www.w3.org/2000/svg'
const transparentTags = new Set(['html', 'head', 'body'])
const booleanNames = new Set(['open', 'checked', 'disabled'])
const classicScriptTypes = new Set(['', 'text/javascript', 'application/javascript'])
const ignoredHeadTags = new Set(['meta', 'title'])
const styleSpace = /\s+/gu

export function parseArtifactHtml(markup: string): ParsedArtifactHtml {
  const result: ParsedArtifactHtml = {
    nodes: [],
    style: [],
    keyframes: [],
    scripts: [],
  }
  if (markup.length > MAX_ARTIFACT_MARKUP_BYTES || new TextEncoder().encode(markup).length > MAX_ARTIFACT_MARKUP_BYTES) {
    result.diagnostic = { reason: 'HTML exceeds the preview size limit.' }
    return result
  }
  const diagnostic = (line: number | undefined, reason: string) => {
    result.diagnostic ??= line === undefined
      ? { reason }
      : { line, reason }
  }
  type CssAst = ReturnType<typeof parseCSS>
  const declarations = (css: Iterable<CssAst>, line: number): AllowedDeclaration[] => {
    const allowed: AllowedDeclaration[] = []
    for (const entry of css) {
      if (allowed.length >= HTML_PREVIEW_LIMITS.declarations) {
        diagnostic(line, 'A style rule exceeds the declaration limit.')
        break
      }
      if (entry.type !== 'Declaration' || entry.important) {
        diagnostic(line, 'A style rule contains an unsupported declaration.')
        continue
      }
      const property = entry.property.toLowerCase()
      const value = generate(entry.value).trim().replaceAll(styleSpace, ' ')
      if (!allowProjectionDeclaration(property, value)) {
        diagnostic(line, `Unsupported style property or value for ${property.slice(0, 64)}.`)
        continue
      }
      allowed.push({ property, value })
    }
    return allowed
  }

  const readCss = (source: string, line: number, inline: boolean): AllowedDeclaration[] => {
    try {
      const parsed = parseCSS(source, {
        context: inline ? 'declarationList' : 'stylesheet',
      })
      if (parsed.type === 'DeclarationList')
        return declarations(parsed.children, line)
      if (parsed.type !== 'StyleSheet')
        return []
      for (const rule of parsed.children) {
        if (result.style.length + result.keyframes.length >= HTML_PREVIEW_LIMITS.styleRules) {
          diagnostic(line, 'The HTML exceeds the style rule limit.')
          break
        }
        if (rule.type === 'Rule' && rule.prelude.type === 'SelectorList') {
          const selectors = []
          for (const selected of rule.prelude.children) {
            const selector = generate(selected).replaceAll(/ *> */gu, ' > ')
            if (allowProjectionSelector(selector))
              selectors.push(selector)
            else
              diagnostic(line, 'A stylesheet selector is outside the preview profile.')
          }
          const values = declarations(rule.block.children, line)
          for (const selector of selectors.slice(0, HTML_PREVIEW_LIMITS.styleRules - result.style.length - result.keyframes.length))
            result.style.push({ selector, declarations: values })
          continue
        }
        if (rule.type === 'Atrule' && rule.name.toLowerCase() === 'keyframes' && rule.prelude && rule.block) {
          const name = generate(rule.prelude).trim()
          if (identityToken.test(name) && !result.keyframes.some(existing => existing.name === name) && rule.block.children.size <= 12) {
            const steps: ProjectionKeyframes['steps'] = []
            for (const frame of rule.block.children) {
              if (frame.type !== 'Rule') {
                diagnostic(line, 'Invalid keyframe rule.')
                continue
              }
              const selector = generate(frame.prelude)
              const percentage = /^(\d{1,3})%$/u.exec(selector)?.[1]
              const percent = selector === 'from'
                ? 0
                : selector === 'to'
                  ? 100
                  : Number(percentage)
              if (!Number.isInteger(percent) || percent < 0 || percent > 100) {
                diagnostic(line, 'Use one percentage for each keyframe step.')
                continue
              }
              steps.push({
                percent,
                declarations: declarations(frame.block.children, line),
              })
            }
            result.keyframes.push({ name, steps })
            continue
          }
        }
        diagnostic(line, 'The stylesheet contains an unsupported rule.')
      }
    }
    catch {
      diagnostic(line, 'The stylesheet could not be parsed.')
    }
    return []
  }

  const ids = new Set<string>()
  let limitReported = false
  function visit(node: ParseNode, parentId: string | null, depth: number, inSvg: boolean, inHead: boolean) {
    if (limitReported)
      return
    const line = node.sourceCodeLocation?.startLine
    if (depth > HTML_PREVIEW_LIMITS.nodeDepth || result.nodes.length >= HTML_PREVIEW_LIMITS.nodes) {
      diagnostic(line, 'The HTML exceeds the preview structure limit.')
      limitReported = true
      return
    }
    if ('value' in node && node.nodeName === '#text') {
      if (inHead || node.value === '')
        return
      for (let offset = 0; offset < node.value.length; offset += HTML_PREVIEW_LIMITS.stringLength) {
        if (result.nodes.length >= HTML_PREVIEW_LIMITS.nodes) {
          diagnostic(line, 'The HTML exceeds the preview structure limit.')
          limitReported = true
          return
        }
        result.nodes.push({
          id: `n${result.nodes.length}`,
          parentId,
          tag: '#text',
          attributes: [],
          declarations: [],
          text: node.value.slice(offset, offset + HTML_PREVIEW_LIMITS.stringLength),
        })
      }
      return
    }
    if (!('tagName' in node))
      return
    const tag = node.tagName
    const lineNumber = line ?? 1
    if (node.namespaceURI === htmlNamespace && transparentTags.has(tag)) {
      for (const child of node.childNodes)
        visit(child, parentId, depth + 1, inSvg, inHead || tag === 'head')
      return
    }
    if (inHead && ignoredHeadTags.has(tag)) {
      if (tag === 'meta' && node.attrs.some(attr => attr.name === 'http-equiv'))
        diagnostic(line, 'Meta directives are outside the preview profile.')
      return
    }
    if (node.namespaceURI === htmlNamespace && (tag === 'script' || tag === 'style')) {
      const contents = node.childNodes.map(child => 'value' in child && child.nodeName === '#text'
        ? child.value
        : '').join('')
      if (tag === 'style' && node.attrs.length === 0) {
        readCss(contents, lineNumber, false)
      }
      else if (tag === 'script' && node.attrs.every(attr => attr.name === 'type' && classicScriptTypes.has(attr.value.toLowerCase().trim())) && result.scripts.length < 32) {
        result.scripts.push({ line: lineNumber, source: contents })
      }
      else {
        diagnostic(line, `Only inline ${tag === 'script'
          ? 'classic scripts'
          : 'stylesheets'} are available in this preview.`)
      }
      return
    }
    if (!isProjectionTag(tag) || tag === '#text' || (isSvgProjectionTag(tag)
      ? node.namespaceURI !== svgNamespace || (!inSvg && tag !== 'svg')
      : node.namespaceURI !== htmlNamespace || inSvg)) {
      diagnostic(line, `The <${tag.slice(0, 64)}> element is outside the preview profile.`)
      return
    }
    const projected: ProjectionNode = {
      id: `n${result.nodes.length}`,
      parentId,
      tag,
      attributes: [],
      declarations: [],
    }
    if (node.attrs.length > 24)
      diagnostic(line, 'An element exceeds the attribute limit.')
    for (const attribute of node.attrs.slice(0, 24)) {
      const { name } = attribute
      const attributeLine = node.sourceCodeLocation?.attrs?.[name]?.startLine ?? lineNumber
      if (name === 'style' && attribute.namespace === undefined) {
        projected.declarations = readCss(attribute.value, attributeLine, true)
        continue
      }
      const value = booleanNames.has(name)
        ? true
        : name === 'class'
          ? attribute.value.trim().replaceAll(styleSpace, ' ')
          : attribute.value
      if (attribute.namespace !== undefined || !allowProjectionAttribute(tag, name, value) || (name === 'id' && ids.has(attribute.value))) {
        diagnostic(attributeLine, `Unsupported or duplicate ${name.slice(0, 64)} attribute.`)
        continue
      }
      if (name === 'id')
        ids.add(attribute.value)
      projected.attributes.push({ name, value })
    }
    result.nodes.push(projected)
    for (const child of node.childNodes)
      visit(child, projected.id, depth + 1, isSvgProjectionTag(tag), inHead)
  }
  const document = parse(markup, { sourceCodeLocationInfo: true })
  for (const node of document.childNodes)
    visit(node, null, 0, false, false)
  return result
}
