// The strings that the app shows, and the check of its labels (CONTRIBUTING.md, "Capitalization and ellipses").
//
// A person reads a label in one place and looks for it in another one: in a menu, on a button, or in the documentation.
// Two spellings of one label look like two features. No reviewer sees the second spelling, because it is in another
// file, so ui-labels.test.mjs compares all of them.

import { readdirSync, readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { join, relative } from 'node:path'

const require = createRequire(new URL('../frontend/package.json', import.meta.url))
const ts = require('typescript')

/** The words that title case leaves in lower case inside a label. */
const SMALL_WORDS = new Set([
  'a',
  'an',
  'and',
  'as',
  'at',
  'but',
  'by',
  'for',
  'from',
  'in',
  'into',
  'nor',
  'of',
  'on',
  'or',
  'per',
  'than',
  'the',
  'to',
  'via',
  'vs',
  'with',
])

/** The elements whose own text is the label of an action. */
const ACTION_ELEMENTS = new Set(['button', 'ConfirmButton', 'DisabledReasonMenuItem'])

/** The attributes that hold the label of an action or the title of a dialog. */
const ACTION_ATTRIBUTES = new Map([
  [
    'button',
    ['aria-label'],
  ],
  [
    'ConfirmDialog',
    ['title', 'confirmLabel', 'cancelLabel'],
  ],
  [
    'CopyButton',
    ['title'],
  ],
  [
    'Dialog',
    ['title'],
  ],
  [
    'DropdownMenu',
    ['aria-label'],
  ],
  [
    'DropdownMenuItemContent',
    ['label'],
  ],
  [
    'ExpandedViewer',
    ['title'],
  ],
  [
    'HeaderLinkButton',
    ['tooltip'],
  ],
  [
    'IconButton',
    ['title', 'aria-label'],
  ],
  [
    'NavPillButton',
    ['label'],
  ],
  [
    'RefreshButton',
    ['title'],
  ],
  [
    'WorkerDialogShell',
    ['title'],
  ],
])

function parse(source) {
  return ts.createSourceFile('source.tsx', source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX)
}

function normalize(text) {
  return text.replace(/&amp;/g, '&').replace(/\s+/g, ' ').trim()
}

/** One spelling for the labels that differ only in letter case, in the ellipsis, or in the kind of apostrophe. */
export function labelKey(label) {
  return label
    .replace(/\.{3}/g, '…')
    .replace(/[‘’]/g, '\'')
    .replace(/\s+/g, ' ')
    .trim()
    .toLowerCase()
    .replace(/\s*…$/, '')
}

/**
 * The strings that one source file can show, with their lines: its string literals, its JSX text, and the fixed parts of
 * its template literals. The TypeScript parser reads the file, because an apostrophe or a backtick in a comment shifts
 * the matches of a regular expression, and the labels after it disappear.
 */
function locatedStrings(source) {
  const file = parse(source)
  const strings = []
  const add = (node) => {
    const text = normalize(node.text)
    if (/^[A-Z+]/.test(text) && text.length <= 80) {
      // The text of a JSX child starts at the end of the tag before it, which is often on an earlier line.
      const leading = ts.isJsxText(node)
        ? node.text.length - node.text.trimStart().length
        : 0
      const start = (ts.isJsxText(node)
        ? node.getFullStart()
        : node.getStart(file)) + leading
      strings.push({ text, line: file.getLineAndCharacterOfPosition(start).line + 1 })
    }
  }
  const visit = (node) => {
    if (ts.isStringLiteralLike(node) || ts.isJsxText(node) || ts.isTemplateHead(node))
      add(node)
    ts.forEachChild(node, visit)
  }
  visit(file)
  return strings
}

/** The strings that one source file can show. See {@link locatedStrings}. */
export function visibleStrings(source) {
  return locatedStrings(source).map(({ text }) => text)
}

/** The sources of the app below `dir`. Tests and generated files show nothing to a user. */
function appSources(dir) {
  const files = []
  const walk = (current) => {
    for (const entry of readdirSync(current, { withFileTypes: true })) {
      const path = join(current, entry.name)
      if (entry.isDirectory()) {
        if (entry.name !== 'generated' && entry.name !== 'test-support')
          walk(path)
        continue
      }
      if (/\.tsx?$/.test(entry.name) && !/\.(?:test|spec|css|fixtures?|test-support|testkit)\.tsx?$/.test(entry.name))
        files.push(path)
    }
  }
  walk(dir)
  return files.sort()
}

/** Collect the strings of the app below `dir`, by their key. */
export function collectUiLabels(dir) {
  /** @type {Map<string, Set<string>>} */
  const labels = new Map()
  for (const path of appSources(dir)) {
    for (const text of visibleStrings(readFileSync(path, 'utf8'))) {
      const key = labelKey(text)
      if (!labels.has(key))
        labels.set(key, new Set())
      labels.get(key).add(text)
    }
  }
  return labels
}

/**
 * The labels of the app below `dir` that have two spellings, and the ones that write the ellipsis as three dots.
 *
 * A word in capital letters is a constant or an abbreviation and not a spelling of the word, such as `PATH` beside
 * "Path". `allowed` holds the keys of the labels that need two spellings.
 */
export function spellingErrors(dir, allowed = new Set()) {
  /** @type {Map<string, Map<string, string>>} */
  const spellings = new Map()
  const errors = []
  for (const path of appSources(dir)) {
    const rel = relative(dir, path).replace(/\\/g, '/')
    for (const { text, line } of locatedStrings(readFileSync(path, 'utf8'))) {
      const place = `${rel}:${line}`
      if (/[a-z]\.{3}$/i.test(text))
        errors.push(`${place}: write the character "…", not three dots, in ${JSON.stringify(text)}`)
      if (!/[a-z]/.test(text))
        continue
      const key = labelKey(text)
      if (!spellings.has(key))
        spellings.set(key, new Map())
      const spelling = text.replace(/\s*(?:…|\.{3})$/, '')
      if (!spellings.get(key).has(spelling))
        spellings.get(key).set(spelling, place)
    }
  }
  for (const [key, found] of spellings) {
    if (found.size > 1 && !allowed.has(key))
      errors.push(`write one spelling: ${[...found].map(([text, place]) => `${JSON.stringify(text)} (${place})`).join(', ')}`)
  }
  return errors
}

/** The texts that an expression can give. The condition of a ternary, and a value that the app computes, give none. */
function textsOf(node) {
  if (node === undefined)
    return []
  if (ts.isStringLiteralLike(node) || ts.isJsxText(node)) {
    return [
      { node, text: node.text },
    ]
  }
  if (ts.isTemplateExpression(node)) {
    return [
      { node, text: node.head.text + node.templateSpans.map(span => `\${}${span.literal.text}`).join('') },
    ]
  }
  if (ts.isJsxExpression(node) || ts.isParenthesizedExpression(node))
    return textsOf(node.expression)
  if (ts.isConditionalExpression(node)) {
    return [
      ...textsOf(node.whenTrue),
      ...textsOf(node.whenFalse),
    ]
  }
  if (ts.isBinaryExpression(node) && [ts.SyntaxKind.QuestionQuestionToken, ts.SyntaxKind.BarBarToken].includes(node.operatorToken.kind)) {
    return [
      ...textsOf(node.left),
      ...textsOf(node.right),
    ]
  }
  // shortcutHint(label, command) adds the keys of the command to the label.
  if (ts.isCallExpression(node) && node.expression.getText() === 'shortcutHint')
    return textsOf(node.arguments[0])
  return []
}

/** Whether a label is in title case. A part that the app computes (`${}`) counts as correct. */
export function isTitleCase(label) {
  const words = normalize(label).split(' ').filter(word => /[a-z]|\$\{\}/i.test(word))
  return words.every((word, index) => {
    // oxlint-disable-next-line no-template-curly-in-string -- `${}` stands for a hole of the label
    if (word.includes('${}'))
      return true
    const bare = word.replace(/^[^a-z]+/i, '')
    return !/^[a-z]/.test(bare) || (index > 0 && SMALL_WORDS.has(bare.replace(/[^a-z].*$/i, '')))
  })
}

/**
 * Whether a text is a sentence and not a label: a question, a complete sentence, or the progress of an action, such as
 * "Loading more…".
 */
function isSentence(text) {
  return /[.?!]$/.test(text) || /^\w+ing\b.*…$/.test(text)
}

/** The children of an element that start its text. A later child, such as the count in "Save Selection (2 enabled)", continues it. */
function firstTexts(children) {
  const first = children.find(child => !ts.isJsxElement(child) && !ts.isJsxSelfClosingElement(child) && (!ts.isJsxText(child) || normalize(child.text)))
  return first === undefined
    ? []
    : [first]
}

/** The labels of actions and the titles of dialogs in one source file that are not in title case. */
export function actionCaseErrors(source, rel, allowed = new Set()) {
  const file = parse(source)
  const errors = []
  const check = (node) => {
    for (const { node: found, text: raw } of textsOf(node)) {
      const text = normalize(raw)
      if (!text || allowed.has(text) || isSentence(text) || isTitleCase(text))
        continue
      const { line } = file.getLineAndCharacterOfPosition(found.getStart(file))
      errors.push(`${rel}:${line + 1}: write the label ${JSON.stringify(text)} in title case`)
    }
  }
  const visit = (node) => {
    if (ts.isJsxElement(node) && ACTION_ELEMENTS.has(node.openingElement.tagName.getText(file)))
      firstTexts(node.children).forEach(check)
    if (ts.isJsxAttribute(node)) {
      const element = node.parent.parent.tagName.getText(file)
      if (ACTION_ATTRIBUTES.get(element)?.includes(node.name.getText(file)))
        check(node.initializer)
    }
    ts.forEachChild(node, visit)
  }
  visit(file)
  return errors
}

/** {@link actionCaseErrors} for each source of the app below `dir`. */
export function actionCaseErrorsBelow(dir, allowed = new Set()) {
  return appSources(dir).flatMap(path => actionCaseErrors(readFileSync(path, 'utf8'), relative(dir, path).replace(/\\/g, '/'), allowed))
}
