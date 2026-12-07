import type { CssNode, Selector } from 'css-tree'
import type { DefaultTreeAdapterTypes } from 'parse5'
import type { AllowedDeclaration, PreviewDiagnostic, ProjectionKeyframes, ProjectionNode, ProjectionStyle } from './artifactHtmlProtocol'
import { generate, parse as parseCSS, tokenize, tokenTypes } from 'css-tree'
import { defaultTreeAdapter, parse } from 'parse5'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import {
  allowProjectionAttribute,
  allowProjectionDeclaration,
  allowProjectionSelector,
  booleanAttributes,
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
const booleanNames = booleanAttributes
const classicScriptTypes = new Set(['', 'text/javascript', 'application/javascript'])
const ignoredHeadTags = new Set(['meta', 'title'])
const styleSpace = /\s+/gu

function formatCssSelector(node: CssNode): string {
  return generate(node).trim().replaceAll(/\s*([>+~])\s*/gu, ' $1 ').replaceAll(styleSpace, ' ')
}

function isRootSelectorPart(node: CssNode): boolean {
  if (node.type === 'TypeSelector') {
    const name = node.name.toLowerCase()
    return name === 'html' || name === 'body'
  }
  return node.type === 'PseudoClassSelector'
    && node.name.toLowerCase() === 'root'
    && node.children === null
}

/**
 * Normalize a parsed CSS `Selector` AST for Shadow DOM projection:
 * - Bare leading `html`/`body`/`:root` chains (`html`, `body`, `:root`,
 *   `html body`, `html > body`, `:root > body`) fold to `:host`.
 * - A child combinator immediately after the folded root (`body > X`,
 *   `html > body > X`) maps across the Shadow DOM surface `<div>` as
 *   `:host > div > X`.
 * - Qualified root selectors (`html.dark`, `body.dark`, `:root.dark`, etc.)
 *   and root sibling combinators (`body + X`, `body ~ X`) are dropped
 *   uniformly without blocking the preview.
 */
function normalizeProjectionSelector(selected: Selector): { kind: 'keep', selector: string } | { kind: 'drop' } {
  const compounds: CssNode[][] = []
  const combinators: string[] = []
  let current: CssNode[] = []

  for (const child of selected.children) {
    if (child.type === 'WhiteSpace')
      continue
    if (child.type === 'Combinator') {
      if (current.length === 0) {
        return {
          kind: 'keep',
          selector: formatCssSelector(selected),
        }
      }
      compounds.push(current)
      combinators.push(child.name.trim() || ' ')
      current = []
      continue
    }
    current.push(child)
  }
  if (current.length === 0) {
    return {
      kind: 'keep',
      selector: formatCssSelector(selected),
    }
  }
  compounds.push(current)

  if (!compounds[0]!.some(isRootSelectorPart)) {
    return {
      kind: 'keep',
      selector: formatCssSelector(selected),
    }
  }

  let idx = 0
  while (idx < compounds.length && compounds[idx]!.some(isRootSelectorPart)) {
    const compound = compounds[idx]!
    if (compound.length !== 1 || !isRootSelectorPart(compound[0]!))
      return { kind: 'drop' }
    if (idx > 0) {
      const comb = combinators[idx - 1]!
      if (comb !== ' ' && comb !== '>')
        return { kind: 'drop' }
    }
    idx++
  }

  if (idx === compounds.length)
    return { kind: 'keep', selector: ':host' }

  const joinComb = combinators[idx - 1]!
  if (joinComb !== ' ' && joinComb !== '>')
    return { kind: 'drop' }

  let tail = ''
  for (let i = idx; i < compounds.length; i++) {
    if (i > idx) {
      const comb = combinators[i - 1]!
      tail += comb === ' '
        ? ' '
        : ` ${comb} `
    }
    tail += compounds[i]!.map(part => generate(part)).join('').trim()
  }
  const normalizedTail = tail.trim().replaceAll(/\s*([>+~])\s*/gu, ' $1 ').replaceAll(styleSpace, ' ')
  return {
    kind: 'keep',
    selector: joinComb === '>'
      ? `:host > div > ${normalizedTail}`
      : `:host ${normalizedTail}`,
  }
}

const maxHtmlTreeNodes = HTML_PREVIEW_LIMITS.nodes * 4
const maxHtmlTreeDepth = HTML_PREVIEW_LIMITS.nodeDepth + 8
const maxCssTokens = HTML_PREVIEW_LIMITS.styleRules * HTML_PREVIEW_LIMITS.declarations * 12
const treeLimit = Symbol('preview tree limit')

/** Cap tree construction separately from the smaller projection budget. */
function parseHtmlTree(markup: string) {
  const document = defaultTreeAdapter.createDocument()
  let entries = 0
  let limitLine: number | undefined
  function addEntry() {
    if (++entries > maxHtmlTreeNodes)
      throw treeLimit
  }
  function checkDepth(parent: DefaultTreeAdapterTypes.ParentNode, line?: number) {
    let depth = 0
    for (let ancestor: DefaultTreeAdapterTypes.ParentNode | null = parent; ancestor !== null; ancestor = defaultTreeAdapter.getParentNode(ancestor) ?? null) {
      if (++depth > maxHtmlTreeDepth) {
        limitLine = line
        throw treeLimit
      }
    }
  }
  const treeAdapter: typeof defaultTreeAdapter = {
    ...defaultTreeAdapter,
    createDocument: () => document,
    createDocumentFragment() {
      addEntry()
      return defaultTreeAdapter.createDocumentFragment()
    },
    createElement(...args) {
      addEntry()
      return defaultTreeAdapter.createElement(...args)
    },
    createCommentNode(data) {
      addEntry()
      return defaultTreeAdapter.createCommentNode(data)
    },
    appendChild(parent, node) {
      checkDepth(parent, node.sourceCodeLocation?.startLine)
      defaultTreeAdapter.appendChild(parent, node)
    },
    insertBefore(parent, node, reference) {
      checkDepth(parent, node.sourceCodeLocation?.startLine)
      defaultTreeAdapter.insertBefore(parent, node, reference)
    },
    insertText(parent, text) {
      addEntry()
      checkDepth(parent)
      defaultTreeAdapter.insertText(parent, text)
    },
    insertTextBefore(parent, text, reference) {
      addEntry()
      checkDepth(parent)
      defaultTreeAdapter.insertTextBefore(parent, text, reference)
    },
  }
  try {
    parse(markup, { sourceCodeLocationInfo: true, treeAdapter })
    return { document }
  }
  catch (error) {
    if (error !== treeLimit)
      throw error
    return {
      document,
      diagnostic: { line: limitLine, reason: 'The HTML tree exceeds the preview structure limit.' },
    }
  }
}

const cssOpenTokens: ReadonlySet<number> = new Set([
  tokenTypes.Function,
  tokenTypes.LeftSquareBracket,
  tokenTypes.LeftParenthesis,
  tokenTypes.LeftCurlyBracket,
])
const cssCloseTokens: ReadonlySet<number> = new Set([
  tokenTypes.RightSquareBracket,
  tokenTypes.RightParenthesis,
  tokenTypes.RightCurlyBracket,
])

function allowedWrapperAttribute(tag: string, name: string, value: string) {
  if (tag === 'head')
    return false
  if (name === 'lang')
    return value === '' || /^[a-z]{2,8}(?:-[a-z0-9]{1,8}){0,8}$/iu.test(value)
  return name === 'dir' && /^(?:ltr|rtl|auto)$/iu.test(value)
}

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
      const property = entry.property.startsWith('--')
        ? entry.property
        : entry.property.toLowerCase()
      const value = generate(entry.value)
        .trim()
        .replaceAll(/\)(?=[a-z0-9.#-])/giu, ') ')
        .replaceAll(styleSpace, ' ')
      if (!allowProjectionDeclaration(property, value)) {
        diagnostic(line, `Unsupported style property or value for ${property.slice(0, 64)}.`)
        continue
      }
      allowed.push({ property, value })
    }
    return allowed
  }

  let cssTokens = 0
  const readCss = (source: string, line: number, inline: boolean): AllowedDeclaration[] => {
    try {
      let depth = 0
      tokenize(source, (token) => {
        if (++cssTokens > maxCssTokens)
          throw treeLimit
        if (cssOpenTokens.has(token))
          depth++
        else if (cssCloseTokens.has(token))
          depth = Math.max(0, depth - 1)
        if (depth > HTML_PREVIEW_LIMITS.nodeDepth)
          throw treeLimit
      })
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
            if (selected.type !== 'Selector') {
              diagnostic(line, 'A stylesheet selector is outside the preview profile.')
              continue
            }
            const normalized = normalizeProjectionSelector(selected)
            if (normalized.kind === 'drop')
              continue
            if (allowProjectionSelector(normalized.selector))
              selectors.push(normalized.selector)
            else
              diagnostic(line, 'A stylesheet selector is outside the preview profile.')
          }
          if (selectors.length === 0)
            continue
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
    catch (error) {
      diagnostic(line, error === treeLimit
        ? 'The stylesheet exceeds the preview structure limit.'
        : 'The stylesheet could not be parsed.')
    }
    return []
  }

  const ids = new Set<string>()
  let limitReported = false
  function canProject(line: number | undefined, depth: number) {
    if (depth <= HTML_PREVIEW_LIMITS.nodeDepth && result.nodes.length < HTML_PREVIEW_LIMITS.nodes)
      return true
    diagnostic(line, 'The HTML exceeds the preview structure limit.')
    limitReported = true
    return false
  }

  function visit(node: ParseNode, parentId: string | null, depth: number, inSvg: boolean, inHead: boolean) {
    if (limitReported)
      return
    const line = node.sourceCodeLocation?.startLine
    if ('value' in node && node.nodeName === '#text') {
      if (inHead || node.value === '')
        return
      for (let offset = 0; offset < node.value.length; offset += HTML_PREVIEW_LIMITS.stringLength) {
        if (!canProject(line, depth))
          return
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
      if (node.attrs.length > 24)
        diagnostic(line, 'An element exceeds the attribute limit.')
      for (const { name, namespace, value } of node.attrs.slice(0, 24)) {
        if (namespace !== undefined || !allowedWrapperAttribute(tag, name, value)) {
          const attributeLine = node.sourceCodeLocation?.attrs?.[name]?.startLine ?? lineNumber
          diagnostic(attributeLine, `Unsupported ${name.slice(0, 64)} attribute on <${tag}>.`)
        }
      }
      for (const child of node.childNodes)
        visit(child, parentId, depth, inSvg, inHead || tag === 'head')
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
    if (!canProject(line, depth))
      return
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
          : tag === 'a' && name === 'href'
            ? attribute.value.trim()
            : tag === 'a' && name === 'rel'
              ? attribute.value.trim().toLowerCase().replaceAll(styleSpace, ' ')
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
  const { document, diagnostic: treeDiagnostic } = parseHtmlTree(markup)
  if (treeDiagnostic)
    result.diagnostic = treeDiagnostic
  for (const node of document.childNodes)
    visit(node, null, 0, false, false)
  return result
}
