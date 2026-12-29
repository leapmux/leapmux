import type { CssNode, Rule, Selector } from 'css-tree'
import type { DefaultTreeAdapterTypes } from 'parse5'
import type { AllowedDeclaration, AttributeValue, PreviewDiagnostic, PreviewTreePayload, ProjectionKeyframes, ProjectionNode, ProjectionStyle } from './artifactHtmlProtocol'
import type { StyleTarget } from './artifactHtmlSelectors'
import generate from 'css-tree/generator'
import parseCSS from 'css-tree/parser'
import { tokenize, tokenTypes } from 'css-tree/tokenizer'
import { defaultTreeAdapter, parse } from 'parse5'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import { snapUtf16CutBackward } from '~/lib/utf16Cut'
import { allowProjectionContainerQuery, allowProjectionDeclaration, allowProjectionImportant, allowProjectionMediaQuery, isKnownProjectionProperty, maxStyleValueLength } from './artifactHtmlCss'
import { allowGradientChild, gradientPaintId, invalidGradientPaints, isGradient, isGradientDefinition, maxGradientStops } from './artifactHtmlGradients'
import {
  allowBodyAttribute,
  allowProjectionAttribute,
  booleanAttributes,
  hasBlockingDiagnostic,
  HTML_PREVIEW_LIMITS,
  isGeometryAttribute,
  isProjectionTag,
  isSvgProjectionTag,
  maxStyleDeclarations,
  projectionNodeLimit,
  rasterSource,
  styleDeclarationLimit,
  SvgGeometryBudget,
} from './artifactHtmlProtocol'
import { allowProjectionSelector, styleTarget } from './artifactHtmlSelectors'
import { dataAttributeName, identityToken } from './artifactHtmlSyntax'
import { discardVariableDefinitions, invalidVariableDefinitions } from './artifactHtmlVariables'

type ParseNode = DefaultTreeAdapterTypes.ChildNode

interface ArtifactScript { line: number, source: string }
export interface ParsedArtifactHtml {
  nodes: ProjectionNode[]
  bodyAttributes: AttributeValue[]
  bodyDeclarations: AllowedDeclaration[]
  style: ProjectionStyle[]
  keyframes: ProjectionKeyframes[]
  scripts: ArtifactScript[]
  diagnostics: PreviewDiagnostic[]
  omittedDiagnostics: number
}

export function toPreviewTreePayload(parsed: ParsedArtifactHtml): PreviewTreePayload {
  return {
    nodes: parsed.nodes,
    ...(parsed.bodyDeclarations.length ? { bodyDeclarations: parsed.bodyDeclarations } : {}),
    ...(parsed.bodyAttributes.length > 0
      ? { bodyAttributes: parsed.bodyAttributes }
      : {}),
    style: parsed.style,
    keyframes: parsed.keyframes,
    scripts: parsed.scripts.length > 0,
    ...(parsed.diagnostics.length > 0
      ? {
          diagnostics: { items: parsed.diagnostics, omitted: parsed.omittedDiagnostics },
        }
      : {}),
  }
}

const htmlNamespace = 'http://www.w3.org/1999/xhtml'
const svgNamespace = 'http://www.w3.org/2000/svg'
const transparentTags = new Set(['html', 'head', 'body'])
const booleanNames = booleanAttributes
const classicScriptTypes = new Set(['', 'text/javascript', 'application/javascript'])
const ignoredHeadTags = new Set(['meta', 'title'])
const styleSpace = /\s+/gu
const whitespaceOnly = /^\s+$/u
const hasNewline = /[\r\n]/u
const preserveWhitespaceTags = new Set([
  'pre',
  'textarea',
  'code',
  'text',
  'tspan',
])
const nonTextContainerTags = new Set([
  'defs',
  'linearGradient',
  'radialGradient',
  'stop',
  'svg',
  'g',
  'table',
  'thead',
  'tbody',
  'tfoot',
  'tr',
  'colgroup',
  'ul',
  'ol',
  'dl',
  'select',
  'optgroup',
])
const blockFormattingTags = new Set([
  'html',
  'body',
  'article',
  'section',
  'header',
  'footer',
  'main',
  'nav',
  'aside',
  'div',
  'p',
  'h1',
  'h2',
  'h3',
  'h4',
  'h5',
  'h6',
  'pre',
  'hr',
  'blockquote',
  'ol',
  'ul',
  'li',
  'dl',
  'dt',
  'dd',
  'details',
  'summary',
  'fieldset',
  'legend',
  'figure',
  'figcaption',
  'table',
  'caption',
  'colgroup',
  'col',
  'thead',
  'tbody',
  'tfoot',
  'tr',
  'th',
  'td',
  'svg',
  'g',
])

function isFormattingWhitespaceNode(
  siblings: readonly ParseNode[],
  index: number,
  parentTag: string,
  preserveWhitespace: boolean,
): boolean {
  const node = siblings[index]!
  if (preserveWhitespace || !('value' in node) || node.nodeName !== '#text' || !whitespaceOnly.test(node.value))
    return false
  if (nonTextContainerTags.has(parentTag))
    return true
  if (!hasNewline.test(node.value) || !blockFormattingTags.has(parentTag))
    return false
  const isFormattingBoundary = (sibling: ParseNode | undefined): boolean => {
    if (sibling === undefined)
      return true
    if (sibling.nodeName === '#comment')
      return true
    if ('tagName' in sibling)
      return blockFormattingTags.has(sibling.tagName) || sibling.tagName === 'style' || sibling.tagName === 'script'
    return false
  }
  return isFormattingBoundary(siblings[index - 1]) || isFormattingBoundary(siblings[index + 1])
}

function formatCssSelector(selected: Selector): string {
  let out = ''
  for (const child of selected.children) {
    if (child.type === 'WhiteSpace')
      continue
    if (child.type === 'Combinator') {
      const comb = child.name.trim() || ' '
      out += comb === ' '
        ? ' '
        : ` ${comb} `
      continue
    }
    out += generate(child)
  }
  return out.trim().replaceAll(styleSpace, ' ')
}

function serializeCssValueList(children: Iterable<CssNode>): string {
  let out = ''
  let prevWasComma = false
  for (const child of children) {
    if (child.type === 'WhiteSpace')
      continue
    if (child.type === 'Operator') {
      const op = child.value.trim()
      if (op === ',') {
        out += ', '
        prevWasComma = true
      }
      else {
        if (out.length > 0 && !out.endsWith(' '))
          out += ' '
        out += `${op} `
        prevWasComma = false
      }
      continue
    }
    if (out.length > 0 && !prevWasComma && !out.endsWith(' '))
      out += ' '
    out += serializeCssValueNode(child)
    prevWasComma = false
  }
  return out.trim()
}

function serializeCssValueNode(node: CssNode): string {
  if (node.type === 'Value')
    return serializeCssValueList(node.children)
  if (node.type === 'Function')
    return `${node.name}(${serializeCssValueList(node.children)})`
  if (node.type === 'Parentheses')
    return `(${serializeCssValueList(node.children)})`
  if (node.type === 'Raw')
    return node.value.trim().replaceAll(styleSpace, ' ')
  return generate(node).trim()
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

function isBodyTypeSelector(node: CssNode): boolean {
  return node.type === 'TypeSelector' && node.name.toLowerCase() === 'body'
}

function isBodyQualifier(node: CssNode, allowFunctional: boolean): boolean {
  if (node.type === 'ClassSelector')
    return true
  if (node.type === 'AttributeSelector')
    return dataAttributeName.test(node.name.name.toLowerCase())
  if (allowFunctional && node.type === 'PseudoClassSelector' && node.children !== null) {
    const name = node.name.toLowerCase()
    if (name !== 'not' && name !== 'is' && name !== 'where')
      return false
    let hasSelector = false
    for (const child of node.children) {
      if (child.type !== 'SelectorList')
        return false
      for (const sel of child.children) {
        if (sel.type !== 'Selector')
          return false
        let hasPart = false
        for (const part of sel.children) {
          if (part.type === 'WhiteSpace')
            continue
          if (!isBodyQualifier(part, false))
            return false
          hasPart = true
        }
        if (!hasPart)
          return false
        hasSelector = true
      }
    }
    return hasSelector
  }
  return false
}

/**
 * Normalize a parsed CSS `Selector` AST for Shadow DOM projection:
 * - Bare leading `html`/`body`/`:root` chains (`html`, `body`, `:root`,
 *   `html body`, `html > body`, `:root > body`) fold to `:host`.
 * - A child combinator immediately after the folded root (`body > X`,
 *   `html > body > X`) maps across the Shadow DOM surface `<div>` as
 *   `:host > div > X`.
 * - Qualified `body` selectors matching forwarded `class`/`data-*` attributes
 *   (`body.dark`, `body[data-theme="dark"] > X`, `body:not(.dark) X`) map onto
 *   the Shadow DOM surface `<div>` as `:host > div.dark ...`.
 * - Other qualified root selectors (`html.dark`, `:root.dark`, `body:hover`,
 *   etc.) and root sibling combinators (`body + X`, `body ~ X`) are dropped
 *   uniformly without blocking the preview.
 */
function normalizeProjectionSelector(selected: Selector): { kind: 'keep', selector: string, original: string } | { kind: 'drop' } {
  const compounds: CssNode[][] = []
  const combinators: string[] = []
  let current: CssNode[] = []

  for (const child of selected.children) {
    if (child.type === 'WhiteSpace')
      continue
    if (child.type === 'Combinator') {
      if (current.length === 0) {
        const formatted = formatCssSelector(selected)
        return {
          kind: 'keep',
          selector: formatted,
          original: formatted,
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
    const formatted = formatCssSelector(selected)
    return {
      kind: 'keep',
      selector: formatted,
      original: formatted,
    }
  }
  compounds.push(current)

  if (!compounds[0]!.some(isRootSelectorPart)) {
    const formatted = formatCssSelector(selected)
    return {
      kind: 'keep',
      selector: formatted,
      original: formatted,
    }
  }

  let idx = 0
  let bodyQualifiers = ''
  while (idx < compounds.length && compounds[idx]!.some(isRootSelectorPart)) {
    const compound = compounds[idx]!
    if (idx > 0) {
      const comb = combinators[idx - 1]!
      if (comb !== ' ' && comb !== '>')
        return { kind: 'drop' }
    }
    if (compound.length === 1 && isRootSelectorPart(compound[0]!)) {
      idx++
      continue
    }
    if (isBodyTypeSelector(compound[0]!) && compound.slice(1).every(part => isBodyQualifier(part, true))) {
      bodyQualifiers = compound.slice(1).map(part => generate(part)).join('').trim()
      idx++
      if (idx < compounds.length && compounds[idx]!.some(isRootSelectorPart))
        return { kind: 'drop' }
      break
    }
    return { kind: 'drop' }
  }

  if (idx === compounds.length) {
    return {
      kind: 'keep',
      selector: bodyQualifiers
        ? `:host > div${bodyQualifiers}`
        : ':host',
      original: formatCssSelector(selected),
    }
  }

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
  const normalizedTail = tail.trim().replaceAll(styleSpace, ' ')
  if (bodyQualifiers) {
    return {
      kind: 'keep',
      selector: joinComb === '>'
        ? `:host > div${bodyQualifiers} > ${normalizedTail}`
        : `:host > div${bodyQualifiers} ${normalizedTail}`,
      original: formatCssSelector(selected),
    }
  }
  return {
    kind: 'keep',
    selector: joinComb === '>'
      ? `:host > div > ${normalizedTail}`
      : `:host ${normalizedTail}`,
    original: formatCssSelector(selected),
  }
}

const maxHtmlTreeNodes = HTML_PREVIEW_LIMITS.nodes * 4
const maxHtmlTreeDepth = HTML_PREVIEW_LIMITS.nodeDepth + 8
const maxCssTokens = maxStyleDeclarations * 12
/** Thrown to stop the tree construction. The catch compares its identity. */
const treeLimit = new Error('The markup exceeds the limit of the preview tree.')

/** Cap tree construction separately from the smaller projection budget. */
function parseHtmlTree(markup: string) {
  const document = defaultTreeAdapter.createDocument()
  // Decide the projection budget before visiting nodes, even for a trailing script.
  let hasScript = false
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
      if (args[0] === 'script')
        hasScript = true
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
      const last = parent.childNodes.at(-1)
      if (!last || !defaultTreeAdapter.isTextNode(last)) {
        addEntry()
        checkDepth(parent)
      }
      defaultTreeAdapter.insertText(parent, text)
    },
    insertTextBefore(parent, text, reference) {
      const idx = parent.childNodes.indexOf(reference)
      const prev = idx > 0
        ? parent.childNodes[idx - 1]
        : undefined
      if (!prev || !defaultTreeAdapter.isTextNode(prev)) {
        addEntry()
        checkDepth(parent)
      }
      defaultTreeAdapter.insertTextBefore(parent, text, reference)
    },
  }
  try {
    parse(markup, { sourceCodeLocationInfo: true, treeAdapter })
    return { document, hasScript }
  }
  catch (error) {
    if (error !== treeLimit)
      throw error
    return {
      document,
      hasScript,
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

function diagnosticSnippet(raw: string, maxLen = 64): string {
  const compact = raw.trim().replaceAll(styleSpace, ' ')
  if (compact.length <= maxLen)
    return compact
  return `${compact.slice(0, snapUtf16CutBackward(compact, maxLen - 1))}…`
}

function cssLine(baseLine: number, node?: CssNode): number {
  return node?.loc
    ? baseLine + node.loc.start.line - 1
    : baseLine
}

// Only explicitly recognized presentation hints can be skipped without blocking scripts.
// Keep functions that can load resources, escapes and unclassified syntax blocking.
const cosmeticStyles = new Set([
  'backdrop-filter',
  '-webkit-backdrop-filter',
  'filter',
  'mix-blend-mode',
  'font',
  'font-family',
  'font-size',
  'font-weight',
  'font-style',
  'font-stretch',
  'font-variant',
  'font-variant-numeric',
  'font-feature-settings',
  'font-variation-settings',
  'font-optical-sizing',
  '-webkit-font-smoothing',
  '-moz-osx-font-smoothing',
  'scrollbar-width',
  'scrollbar-gutter',
  'scrollbar-color',
  'text-decoration',
  'text-underline-offset',
  'text-shadow',
  'box-shadow',
  'print-color-adjust',
  '-webkit-print-color-adjust',
  'break-after',
  'page-break-after',
  'text-wrap',
  'color',
  'background-color',
  'border-color',
  'letter-spacing',
  'line-height',
])
const svgPresentation = new Set([
  'shape-rendering',
  'text-rendering',
  'paint-order',
  'vector-effect',
  'clip-rule',
  'fill-rule',
  'fill-opacity',
  'stroke-opacity',
  'stroke-linecap',
  'stroke-linejoin',
  'stroke-miterlimit',
  'dominant-baseline',
  'text-anchor',
])
const cosmeticLiteral = /^[a-z0-9 #.,%+'"-]+$/iu
const cosmeticFilter = /^(?:blur|contrast|brightness|saturate|grayscale)\([\d.]+(?:px|em|rem|%)?\)$/iu

function isCosmeticOmission(property: string, value: string, svgAttribute = false): boolean {
  if (value.length > maxStyleValueLength)
    return false
  // Never apply a reset that also affects containment and motion.
  if (!svgAttribute && property === 'all' && value === 'unset')
    return true
  if (svgPresentation.has(property) || (!svgAttribute && cosmeticStyles.has(property))) {
    if (cosmeticLiteral.test(value))
      return true
    if (!svgAttribute && (property === 'filter' || property.endsWith('backdrop-filter')))
      return value.split(' ').every(part => cosmeticFilter.test(part))
  }
  return false
}

const maxSeenDiagnostics = HTML_PREVIEW_LIMITS.maxDiagnostics * 8
const cssNewline = /[\n\r\f]/u

export function parseArtifactHtml(markup: string): ParsedArtifactHtml {
  const result: ParsedArtifactHtml = {
    nodes: [],
    bodyAttributes: [],
    bodyDeclarations: [],
    style: [],
    keyframes: [],
    scripts: [],
    diagnostics: [],
    omittedDiagnostics: 0,
  }
  const seenDiagnostics = new Set<string>()
  const diagnostic = (line: number | undefined, reason: string, warning = false) => {
    const safeLine = line !== undefined && Number.isSafeInteger(line) && line >= 1 && line <= MAX_ARTIFACT_MARKUP_BYTES
      ? line
      : undefined
    const trimmed = reason.length > HTML_PREVIEW_LIMITS.maxDiagnosticLength
      ? reason.slice(0, snapUtf16CutBackward(reason, HTML_PREVIEW_LIMITS.maxDiagnosticLength))
      : reason
    const key = `${warning}:${safeLine ?? ''}:${trimmed}`
    if (seenDiagnostics.has(key))
      return
    if (seenDiagnostics.size < maxSeenDiagnostics)
      seenDiagnostics.add(key)
    const item: PreviewDiagnostic = { reason: trimmed }
    if (safeLine !== undefined)
      item.line = safeLine
    if (warning)
      item.warning = true
    if (result.diagnostics.length === HTML_PREVIEW_LIMITS.maxDiagnostics) {
      result.omittedDiagnostics++
      // The UI and the Worker must see a blocker even when earlier warnings filled the list.
      if (warning || hasBlockingDiagnostic(result.diagnostics))
        return
      result.diagnostics.pop()
    }
    result.diagnostics.push(item)
  }
  if (markup.length > MAX_ARTIFACT_MARKUP_BYTES || new TextEncoder().encode(markup).length > MAX_ARTIFACT_MARKUP_BYTES) {
    diagnostic(undefined, 'HTML exceeds the preview size limit.')
    return result
  }
  const variableLines = new Map<AllowedDeclaration, number>()
  let remainingDeclarations = maxStyleDeclarations
  type CssAst = ReturnType<typeof parseCSS>
  const declarations = (css: Iterable<CssAst>, baseLine: number, inKeyframes: boolean, getContextLabel?: () => string, target: StyleTarget = 'element'): AllowedDeclaration[] => {
    const limit = styleDeclarationLimit(target)
    const allowed: AllowedDeclaration[] = []
    for (const entry of css) {
      const entryLine = cssLine(baseLine, entry)
      if (allowed.length >= limit) {
        const contextLabel = getContextLabel?.()
        diagnostic(entryLine, contextLabel
          ? `Style rule "${diagnosticSnippet(contextLabel, 48)}" exceeds the ${limit}-declaration limit.`
          : `A style rule exceeds the ${limit}-declaration limit.`)
        break
      }
      if (entry.type !== 'Declaration') {
        if (entry.type === 'Rule')
          diagnostic(entryLine, `Nested CSS rule "${diagnosticSnippet(generate(entry.prelude))}" is not supported.`)
        else if (entry.type === 'Atrule')
          diagnostic(entryLine, `Nested CSS at-rule "@${diagnosticSnippet(entry.name, 48)}" is not supported inside a style block.`)
        else
          diagnostic(entryLine, `Unsupported CSS declaration "${diagnosticSnippet(generate(entry))}".`)
        continue
      }
      const property = entry.property.startsWith('--')
        ? entry.property
        : entry.property.toLowerCase()
      const value = serializeCssValueNode(entry.value)
      const hasPriority = entry.important !== false && entry.important !== ''
      const isImportant = entry.important === true
        || (typeof entry.important === 'string' && entry.important.toLowerCase() === 'important')
      if (hasPriority && !isImportant) {
        diagnostic(entryLine, `Unsupported CSS priority "!${diagnosticSnippet(String(entry.important), 48)}" on "${diagnosticSnippet(property, 48)}".`)
        continue
      }
      if (isImportant) {
        const propSnippet = diagnosticSnippet(property, 48)
        const declSnippet = `${propSnippet}: ${diagnosticSnippet(value, 48)} !important`
        if (inKeyframes) {
          diagnostic(entryLine, `!important is not allowed inside @keyframes ("${declSnippet}").`)
          continue
        }
        if (!allowProjectionImportant(property)) {
          diagnostic(entryLine, `!important is not supported on "${propSnippet}" ("${declSnippet}").`)
          continue
        }
      }
      if (!allowProjectionDeclaration(property, value, target)) {
        const reason = isKnownProjectionProperty(property)
          ? `Unsupported value for "${diagnosticSnippet(property, 48)}": "${diagnosticSnippet(value)}".`
          : `Unsupported style property "${diagnosticSnippet(property)}".`
        diagnostic(entryLine, reason, isCosmeticOmission(property, value))
        continue
      }
      const declaration = isImportant
        ? { property, value, important: true }
        : { property, value }
      if (property.startsWith('--') && value.includes('var('))
        variableLines.set(declaration, entryLine)
      allowed.push(declaration)
    }
    return allowed
  }

  let cssTokens = 0
  const readCss = (source: string, baseLine: number, inline: boolean): AllowedDeclaration[] => {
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
        positions: cssNewline.test(source),
      })
      if (parsed.type === 'DeclarationList')
        return declarations(parsed.children, baseLine, false)
      if (parsed.type !== 'StyleSheet')
        return []
      const remainingStyleRules = () => HTML_PREVIEW_LIMITS.styleRules - result.style.length - result.keyframes.length
      const reportStyleRuleLimit = (line: number) => {
        diagnostic(line, `The stylesheet exceeds the ${HTML_PREVIEW_LIMITS.styleRules}-rule limit.`)
      }
      const addStyleRule = (rule: Rule, condition?: Pick<ProjectionStyle, 'media' | 'container'>) => {
        if (rule.prelude.type !== 'SelectorList') {
          diagnostic(cssLine(baseLine, rule.prelude), `Unsupported CSS selector "${diagnosticSnippet(generate(rule.prelude))}".`)
          return
        }
        const selectors: string[] = []
        for (const selected of rule.prelude.children) {
          const selLine = cssLine(baseLine, selected)
          if (selected.type !== 'Selector') {
            diagnostic(selLine, `Unsupported CSS selector "${diagnosticSnippet(generate(selected))}".`)
            continue
          }
          const normalized = normalizeProjectionSelector(selected)
          if (normalized.kind === 'drop')
            continue
          if (allowProjectionSelector(normalized.selector))
            selectors.push(normalized.selector)
          else
            diagnostic(selLine, `Unsupported CSS selector "${diagnosticSnippet(normalized.original)}".`)
        }
        if (selectors.length === 0)
          return
        // The whole selector list must qualify for a larger rule or generated content.
        const first = styleTarget(selectors[0]!)
        const target = selectors.every(selector => styleTarget(selector) === first) ? first : 'element'
        const values = declarations(rule.block.children, baseLine, false, () => generate(rule.prelude), target)
        const remaining = remainingStyleRules()
        if (selectors.length > remaining)
          reportStyleRuleLimit(cssLine(baseLine, rule))
        for (const selector of selectors.slice(0, Math.max(0, remaining))) {
          if (values.length > remainingDeclarations) {
            diagnostic(cssLine(baseLine, rule), `The stylesheet exceeds the ${maxStyleDeclarations}-declaration limit.`)
            break
          }
          remainingDeclarations -= values.length
          result.style.push({ selector, declarations: values, ...condition })
        }
      }
      for (const rule of parsed.children) {
        const ruleLine = cssLine(baseLine, rule)
        if (remainingStyleRules() <= 0) {
          reportStyleRuleLimit(ruleLine)
          break
        }
        if (rule.type === 'Rule') {
          addStyleRule(rule)
          continue
        }
        const atRule = rule.type === 'Atrule' ? rule.name.toLowerCase() : undefined
        if (rule.type === 'Atrule' && (atRule === 'media' || atRule === 'container')) {
          if (!rule.prelude || !rule.block) {
            diagnostic(ruleLine, !rule.block
              ? `Incomplete @${atRule} rule: missing block.`
              : `Incomplete @${atRule} rule: missing ${atRule} query.`)
            continue
          }
          const query = generate(rule.prelude).trim().replaceAll(styleSpace, ' ')
          const allowed = atRule === 'media' ? allowProjectionMediaQuery(query) : allowProjectionContainerQuery(query)
          if (!allowed) {
            diagnostic(ruleLine, `Unsupported @${atRule} query "${diagnosticSnippet(query)}".`)
            continue
          }
          for (const inner of rule.block.children) {
            const innerLine = cssLine(baseLine, inner)
            if (remainingStyleRules() <= 0) {
              reportStyleRuleLimit(innerLine)
              break
            }
            if (inner.type === 'Rule')
              addStyleRule(inner, atRule === 'media' ? { media: query } : { container: query })
            else if (inner.type === 'Atrule')
              diagnostic(innerLine, `Unsupported nested "@${diagnosticSnippet(inner.name, 48)}" rule inside @${atRule}.`)
            else
              diagnostic(innerLine, `Unsupported CSS rule inside @${atRule} ("${diagnosticSnippet(generate(inner))}").`)
          }
          continue
        }
        if (rule.type === 'Atrule' && atRule === 'keyframes') {
          if (!rule.prelude || !rule.block) {
            diagnostic(ruleLine, !rule.block
              ? 'Incomplete @keyframes rule: missing block.'
              : 'Incomplete @keyframes rule: missing animation name.')
            continue
          }
          const name = generate(rule.prelude).trim()
          const nameSnippet = diagnosticSnippet(name, 48)
          if (!identityToken.test(name)) {
            diagnostic(ruleLine, `Unsupported @keyframes name "${nameSnippet}".`)
            continue
          }
          if (result.keyframes.some(existing => existing.name === name)) {
            diagnostic(ruleLine, `Duplicate @keyframes "${nameSnippet}".`)
            continue
          }
          const steps: ProjectionKeyframes['steps'] = []
          let exceededStepLimit = false
          for (const frame of rule.block.children) {
            const frameLine = cssLine(baseLine, frame)
            if (frame.type !== 'Rule') {
              diagnostic(frameLine, `Invalid keyframe rule inside @keyframes "${nameSnippet}".`)
              continue
            }
            const selector = generate(frame.prelude)
            const rawSteps = selector.split(',')
            const percents: number[] = []
            let validSteps = rawSteps.length > 0
            for (const rawStep of rawSteps) {
              const token = rawStep.trim().toLowerCase()
              const percentage = /^(\d{1,3})%$/u.exec(token)?.[1]
              const percent = token === 'from'
                ? 0
                : token === 'to'
                  ? 100
                  : percentage !== undefined
                    ? Number(percentage)
                    : Number.NaN
              if (!Number.isInteger(percent) || percent < 0 || percent > 100) {
                validSteps = false
                break
              }
              percents.push(percent)
            }
            if (!validSteps) {
              diagnostic(frameLine, `Unsupported keyframe step "${diagnosticSnippet(selector, 32)}" in @keyframes "${nameSnippet}". Use percentages from 0% to 100%, "from", or "to".`)
              continue
            }
            if (steps.length + percents.length > 12) {
              exceededStepLimit = true
              diagnostic(ruleLine, `@keyframes "${nameSnippet}" exceeds the 12-step limit.`)
              break
            }
            const frameDeclarations = declarations(frame.block.children, baseLine, true, () => `@keyframes ${name}`)
            for (const percent of percents) {
              steps.push({
                percent,
                declarations: [...frameDeclarations],
              })
            }
          }
          if (!exceededStepLimit)
            result.keyframes.push({ name, steps })
          continue
        }
        if (rule.type === 'Atrule') {
          // Page dimensions and margins do not apply to a screen preview.
          const printLayout = atRule === 'page' && !rule.prelude && !!rule.block
            && rule.block.children.toArray().every(entry => entry.type === 'Declaration'
              && (entry.property === 'size' || entry.property === 'margin')
              && cosmeticLiteral.test(serializeCssValueNode(entry.value)))
          diagnostic(ruleLine, `Unsupported CSS at-rule "@${diagnosticSnippet(rule.name, 48)}".`, printLayout)
        }
        else {
          diagnostic(ruleLine, `Unsupported CSS rule "${diagnosticSnippet(generate(rule))}".`)
        }
      }
    }
    catch (error) {
      if (error === treeLimit) {
        diagnostic(baseLine, 'The stylesheet exceeds the preview structure limit.')
      }
      else {
        const rawLine = (error as { line?: unknown })?.line
        const computedLine = typeof rawLine === 'number' && Number.isSafeInteger(rawLine) && rawLine >= 1
          ? baseLine + rawLine - 1
          : baseLine
        const errorLine = computedLine >= 1 && computedLine <= MAX_ARTIFACT_MARKUP_BYTES
          ? computedLine
          : baseLine
        diagnostic(errorLine, 'The stylesheet could not be parsed.')
      }
    }
    return []
  }

  const { document, hasScript, diagnostic: treeDiagnostic } = parseHtmlTree(markup)
  const nodeLimit = projectionNodeLimit(hasScript)
  const geometry = new SvgGeometryBudget()
  const ids = new Set<string>()
  const paintLines = new Map<AttributeValue, number>()
  let limitReported = false
  function canProject(line: number | undefined, depth: number) {
    if (depth <= HTML_PREVIEW_LIMITS.nodeDepth && result.nodes.length < nodeLimit)
      return true
    diagnostic(line, 'The HTML exceeds the preview structure limit.')
    limitReported = true
    return false
  }

  function visitChildren(
    siblings: readonly ParseNode[],
    parentId: string | null,
    parentTag: string,
    depth: number,
    inSvg: boolean,
    inHead: boolean,
    preserveWhitespace: boolean,
  ) {
    let stops = 0
    for (let i = 0; i < siblings.length; i++) {
      if (limitReported)
        return
      if (isFormattingWhitespaceNode(siblings, i, parentTag, preserveWhitespace))
        continue
      const child = siblings[i]!
      if (inSvg && child.nodeName !== '#comment') {
        if (!allowGradientChild(parentTag, child.nodeName)) {
          diagnostic(child.sourceCodeLocation?.startLine, `Unsupported child of <${parentTag}> in SVG.`)
          continue
        }
        if (isGradient(parentTag) && ++stops > maxGradientStops) {
          diagnostic(child.sourceCodeLocation?.startLine, `A gradient exceeds the ${maxGradientStops}-stop limit.`)
          return
        }
      }
      visit(child, parentId, depth, inSvg, inHead, preserveWhitespace)
    }
  }

  function visit(node: ParseNode, parentId: string | null, depth: number, inSvg: boolean, inHead: boolean, preserveWhitespace: boolean) {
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
      const seenBodyAttrs = new Set(result.bodyAttributes.map(attr => attr.name))
      for (const { name, namespace, value } of node.attrs.slice(0, 24)) {
        if (namespace === undefined && tag === 'body' && name === 'style') {
          result.bodyDeclarations = readCss(value, node.sourceCodeLocation?.attrs?.style?.startLine ?? lineNumber, true)
          continue
        }
        if (namespace === undefined && tag === 'body' && (name === 'class' || name.startsWith('data-'))) {
          if (allowBodyAttribute(name, value)) {
            if (!seenBodyAttrs.has(name) && result.bodyAttributes.length < 24) {
              seenBodyAttrs.add(name)
              result.bodyAttributes.push({ name, value })
            }
            continue
          }
          const attributeLine = node.sourceCodeLocation?.attrs?.[name]?.startLine ?? lineNumber
          diagnostic(attributeLine, `Unsupported ${name.slice(0, 64)} attribute on <${tag}>.`)
          continue
        }
        if (namespace !== undefined || !allowedWrapperAttribute(tag, name, value)) {
          const attributeLine = node.sourceCodeLocation?.attrs?.[name]?.startLine ?? lineNumber
          diagnostic(attributeLine, `Unsupported ${name.slice(0, 64)} attribute on <${tag}>.`)
        }
      }
      visitChildren(node.childNodes, parentId, tag, depth, inSvg, inHead || tag === 'head', preserveWhitespace)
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
        const styleBaseLine = node.sourceCodeLocation?.startTag?.endLine ?? node.childNodes[0]?.sourceCodeLocation?.startLine ?? lineNumber
        readCss(contents, styleBaseLine, false)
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
      if (name === 'style' && attribute.namespace === undefined && !isGradientDefinition(tag)) {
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
      // The renderer already creates SVG elements in this namespace.
      if (tag === 'svg' && name === 'xmlns' && attribute.namespace === 'http://www.w3.org/2000/xmlns/' && value === svgNamespace)
        continue
      if (attribute.namespace !== undefined) {
        diagnostic(attributeLine, `Unsupported namespaced attribute "${diagnosticSnippet(name)}" on <${tag}>.`)
        continue
      }
      if (name === 'id' && ids.has(attribute.value)) {
        diagnostic(attributeLine, `Duplicate id attribute "${diagnosticSnippet(attribute.value)}" on <${tag}>.`)
        continue
      }
      if (isGeometryAttribute(name) && typeof value === 'string' && value.length > HTML_PREVIEW_LIMITS.svgGeometryLength) {
        diagnostic(attributeLine, `The SVG ${name} attribute exceeds the ${HTML_PREVIEW_LIMITS.svgGeometryLength}-character limit.`)
        continue
      }
      if (tag === 'img' && name === 'src' && typeof value === 'string' && value.length > HTML_PREVIEW_LIMITS.maxImageCharacters && rasterSource.test(value)) {
        diagnostic(attributeLine, `The embedded image src attribute on <img> exceeds the ${HTML_PREVIEW_LIMITS.maxImageCharacters}-character limit.`)
        continue
      }
      if (!allowProjectionAttribute(tag, name, value)) {
        const valueDetail = typeof value === 'string' && value.length > 0
          ? ` "${diagnosticSnippet(value)}"`
          : ''
        const warning = isSvgProjectionTag(tag) && typeof value === 'string' && isCosmeticOmission(name, value, true)
        diagnostic(attributeLine, `Unsupported ${diagnosticSnippet(name)} attribute${valueDetail} on <${tag}>.`, warning)
        continue
      }
      if (!geometry.tryApply(projected.id, name, value)) {
        diagnostic(attributeLine, `SVG geometry exceeds the ${HTML_PREVIEW_LIMITS.totalSvgGeometryLength}-character document limit.`)
        continue
      }
      if (name === 'id')
        ids.add(attribute.value)
      const entry = { name, value }
      if (gradientPaintId(name, value))
        paintLines.set(entry, attributeLine)
      projected.attributes.push(entry)
    }
    result.nodes.push(projected)
    visitChildren(node.childNodes, projected.id, tag, depth + 1, isSvgProjectionTag(tag), inHead, preserveWhitespace || preserveWhitespaceTags.has(tag))
  }
  if (treeDiagnostic)
    diagnostic(treeDiagnostic.line, treeDiagnostic.reason)
  visitChildren(document.childNodes, null, 'body', 0, false, false, false)
  if (paintLines.size) {
    const invalid = new Set(invalidGradientPaints(result.nodes))
    for (const attribute of invalid)
      diagnostic(paintLines.get(attribute), `The ${attribute.name} must refer to a gradient in the same SVG.`)
    if (invalid.size) {
      for (const node of result.nodes)
        node.attributes = node.attributes.filter(attribute => !invalid.has(attribute))
    }
  }
  if (variableLines.size) {
    const invalid = invalidVariableDefinitions(result)
    for (const [declaration, reason] of invalid)
      diagnostic(variableLines.get(declaration), reason)
    if (invalid.size)
      discardVariableDefinitions(result, invalid)
  }
  return result
}
