import type { CssNode, Rule, Selector } from 'css-tree'
import type { DefaultTreeAdapterTypes } from 'parse5'
import type { AllowedDeclaration, PreviewDiagnostic, ProjectionKeyframes, ProjectionNode, ProjectionStyle } from './artifactHtmlProtocol'
import { generate, parse as parseCSS, tokenize, tokenTypes } from 'css-tree'
import { defaultTreeAdapter, parse } from 'parse5'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import {
  allowProjectionAttribute,
  allowProjectionDeclaration,
  allowProjectionImportant,
  allowProjectionMediaQuery,
  allowProjectionSelector,
  booleanAttributes,
  HTML_PREVIEW_LIMITS,
  identityToken,
  isKnownProjectionProperty,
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
  diagnostics: PreviewDiagnostic[]
  omittedDiagnostics: number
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

function diagnosticSnippet(raw: string, maxLen = 64): string {
  const compact = raw.trim().replaceAll(styleSpace, ' ')
  return compact.length > maxLen
    ? `${compact.slice(0, maxLen - 1)}…`
    : compact
}

function cssLine(baseLine: number, node?: CssNode): number {
  return node?.loc
    ? baseLine + node.loc.start.line - 1
    : baseLine
}

export function parseArtifactHtml(markup: string): ParsedArtifactHtml {
  const result: ParsedArtifactHtml = {
    nodes: [],
    style: [],
    keyframes: [],
    scripts: [],
    diagnostics: [],
    omittedDiagnostics: 0,
  }
  const seenDiagnostics = new Set<string>()
  const diagnostic = (line: number | undefined, reason: string) => {
    const trimmed = reason.slice(0, 240)
    const key = `${line ?? ''}:${trimmed}`
    if (seenDiagnostics.has(key))
      return
    seenDiagnostics.add(key)
    const entry: PreviewDiagnostic = line === undefined
      ? { reason: trimmed }
      : { line, reason: trimmed }
    result.diagnostic ??= entry
    if (result.diagnostics.length < HTML_PREVIEW_LIMITS.maxDiagnostics)
      result.diagnostics.push(entry)
    else
      result.omittedDiagnostics++
  }
  if (markup.length > MAX_ARTIFACT_MARKUP_BYTES || new TextEncoder().encode(markup).length > MAX_ARTIFACT_MARKUP_BYTES) {
    diagnostic(undefined, 'HTML exceeds the preview size limit.')
    return result
  }
  type CssAst = ReturnType<typeof parseCSS>
  const declarations = (css: Iterable<CssAst>, baseLine: number, allowImportant: boolean, contextLabel?: string): AllowedDeclaration[] => {
    const allowed: AllowedDeclaration[] = []
    for (const entry of css) {
      const entryLine = cssLine(baseLine, entry)
      if (allowed.length >= HTML_PREVIEW_LIMITS.declarations) {
        diagnostic(entryLine, contextLabel
          ? `Style rule "${diagnosticSnippet(contextLabel, 48)}" exceeds the ${HTML_PREVIEW_LIMITS.declarations}-declaration limit.`
          : `A style rule exceeds the ${HTML_PREVIEW_LIMITS.declarations}-declaration limit.`)
        break
      }
      if (entry.type !== 'Declaration') {
        if (entry.type === 'Rule')
          diagnostic(entryLine, `Nested CSS rule "${diagnosticSnippet(generate(entry.prelude), 64)}" is not supported.`)
        else if (entry.type === 'Atrule')
          diagnostic(entryLine, `Nested CSS at-rule "@${diagnosticSnippet(entry.name, 48)}" is not supported inside a style block.`)
        else
          diagnostic(entryLine, `Unsupported CSS declaration "${diagnosticSnippet(generate(entry), 64)}".`)
        continue
      }
      const property = entry.property.startsWith('--')
        ? entry.property
        : entry.property.toLowerCase()
      const value = generate(entry.value)
        .trim()
        .replaceAll(/\)(?=[a-z0-9.#-])/giu, ') ')
        .replaceAll(/%(?=[a-z#])/giu, '% ')
        .replaceAll(styleSpace, ' ')
      const isImportant = Boolean(entry.important)
      if (isImportant) {
        if (!allowImportant) {
          diagnostic(entryLine, `!important is not allowed inside @keyframes ("${diagnosticSnippet(property, 48)}: ${diagnosticSnippet(value, 48)} !important").`)
          continue
        }
        if (!allowProjectionImportant(property)) {
          diagnostic(entryLine, `!important is not supported on "${diagnosticSnippet(property, 48)}" ("${diagnosticSnippet(property, 48)}: ${diagnosticSnippet(value, 48)} !important").`)
          continue
        }
      }
      if (!allowProjectionDeclaration(property, value)) {
        if (!isKnownProjectionProperty(property))
          diagnostic(entryLine, `Unsupported style property "${diagnosticSnippet(property, 64)}".`)
        else
          diagnostic(entryLine, `Unsupported value for "${diagnosticSnippet(property, 48)}": "${diagnosticSnippet(value, 64)}".`)
        continue
      }
      allowed.push(isImportant
        ? { property, value, important: true }
        : { property, value })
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
        positions: true,
      })
      if (parsed.type === 'DeclarationList')
        return declarations(parsed.children, baseLine, true)
      if (parsed.type !== 'StyleSheet')
        return []
      const addStyleRule = (rule: Rule, media?: string) => {
        if (rule.prelude.type !== 'SelectorList') {
          diagnostic(cssLine(baseLine, rule.prelude), `Unsupported CSS selector "${diagnosticSnippet(generate(rule.prelude), 64)}".`)
          return
        }
        const selectors: string[] = []
        for (const selected of rule.prelude.children) {
          const selLine = cssLine(baseLine, selected)
          if (selected.type !== 'Selector') {
            diagnostic(selLine, `Unsupported CSS selector "${diagnosticSnippet(generate(selected), 64)}".`)
            continue
          }
          const normalized = normalizeProjectionSelector(selected)
          if (normalized.kind === 'drop')
            continue
          if (allowProjectionSelector(normalized.selector))
            selectors.push(normalized.selector)
          else
            diagnostic(selLine, `Unsupported CSS selector "${diagnosticSnippet(formatCssSelector(selected), 64)}".`)
        }
        if (selectors.length === 0)
          return
        const ruleLabel = generate(rule.prelude)
        const values = declarations(rule.block.children, baseLine, true, ruleLabel)
        const remaining = HTML_PREVIEW_LIMITS.styleRules - result.style.length - result.keyframes.length
        if (selectors.length > remaining)
          diagnostic(cssLine(baseLine, rule), `The stylesheet exceeds the ${HTML_PREVIEW_LIMITS.styleRules}-rule limit.`)
        for (const selector of selectors.slice(0, Math.max(0, remaining))) {
          result.style.push(media === undefined
            ? { selector, declarations: values }
            : { selector, declarations: values, media })
        }
      }
      for (const rule of parsed.children) {
        const ruleLine = cssLine(baseLine, rule)
        if (result.style.length + result.keyframes.length >= HTML_PREVIEW_LIMITS.styleRules) {
          diagnostic(ruleLine, `The stylesheet exceeds the ${HTML_PREVIEW_LIMITS.styleRules}-rule limit.`)
          break
        }
        if (rule.type === 'Rule') {
          addStyleRule(rule)
          continue
        }
        if (rule.type === 'Atrule' && rule.name.toLowerCase() === 'media' && rule.prelude && rule.block) {
          const media = generate(rule.prelude).trim().replaceAll(styleSpace, ' ')
          if (!allowProjectionMediaQuery(media)) {
            diagnostic(ruleLine, `Unsupported @media query "${diagnosticSnippet(media, 64)}".`)
            continue
          }
          for (const inner of rule.block.children) {
            const innerLine = cssLine(baseLine, inner)
            if (result.style.length + result.keyframes.length >= HTML_PREVIEW_LIMITS.styleRules) {
              diagnostic(innerLine, `The stylesheet exceeds the ${HTML_PREVIEW_LIMITS.styleRules}-rule limit.`)
              break
            }
            if (inner.type === 'Rule')
              addStyleRule(inner, media)
            else if (inner.type === 'Atrule')
              diagnostic(innerLine, `Unsupported nested "@${diagnosticSnippet(inner.name, 48)}" rule inside @media.`)
            else
              diagnostic(innerLine, `Unsupported CSS rule inside @media ("${diagnosticSnippet(generate(inner), 64)}").`)
          }
          continue
        }
        if (rule.type === 'Atrule' && rule.name.toLowerCase() === 'keyframes' && rule.prelude && rule.block) {
          const name = generate(rule.prelude).trim()
          if (!identityToken.test(name)) {
            diagnostic(ruleLine, `Unsupported @keyframes name "${diagnosticSnippet(name, 48)}".`)
            continue
          }
          if (result.keyframes.some(existing => existing.name === name)) {
            diagnostic(ruleLine, `Duplicate @keyframes "${diagnosticSnippet(name, 48)}".`)
            continue
          }
          if (rule.block.children.size > 12) {
            diagnostic(ruleLine, `@keyframes "${diagnosticSnippet(name, 48)}" exceeds the 12-step limit.`)
            continue
          }
          const steps: ProjectionKeyframes['steps'] = []
          for (const frame of rule.block.children) {
            const frameLine = cssLine(baseLine, frame)
            if (frame.type !== 'Rule') {
              diagnostic(frameLine, `Invalid keyframe rule inside @keyframes "${diagnosticSnippet(name, 48)}".`)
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
              diagnostic(frameLine, `Unsupported keyframe step "${diagnosticSnippet(selector, 32)}" in @keyframes "${diagnosticSnippet(name, 48)}". Use one percentage for each step.`)
              continue
            }
            steps.push({
              percent,
              declarations: declarations(frame.block.children, baseLine, false, `@keyframes ${name}`),
            })
          }
          result.keyframes.push({ name, steps })
          continue
        }
        if (rule.type === 'Atrule')
          diagnostic(ruleLine, `Unsupported CSS at-rule "@${diagnosticSnippet(rule.name, 48)}".`)
        else
          diagnostic(ruleLine, `Unsupported CSS rule "${diagnosticSnippet(generate(rule), 64)}".`)
      }
    }
    catch (error) {
      if (error === treeLimit) {
        diagnostic(baseLine, 'The stylesheet exceeds the preview structure limit.')
      }
      else {
        const errorLine = typeof (error as { line?: unknown })?.line === 'number'
          ? baseLine + (error as { line: number }).line - 1
          : baseLine
        diagnostic(errorLine, 'The stylesheet could not be parsed.')
      }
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
      if (attribute.namespace !== undefined) {
        diagnostic(attributeLine, `Unsupported namespaced attribute "${diagnosticSnippet(name, 64)}" on <${tag}>.`)
        continue
      }
      if (name === 'id' && ids.has(attribute.value)) {
        diagnostic(attributeLine, `Duplicate id attribute "${diagnosticSnippet(attribute.value, 64)}" on <${tag}>.`)
        continue
      }
      if (!allowProjectionAttribute(tag, name, value)) {
        const valueDetail = typeof value === 'string' && value.length > 0
          ? ` "${diagnosticSnippet(value, 64)}"`
          : ''
        diagnostic(attributeLine, `Unsupported ${diagnosticSnippet(name, 64)} attribute${valueDetail} on <${tag}>.`)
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
    diagnostic(treeDiagnostic.line, treeDiagnostic.reason)
  for (const node of document.childNodes)
    visit(node, null, 0, false, false)
  return result
}
