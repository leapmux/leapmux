#!/usr/bin/env bun
// Compares the translations of the web site with the English source, and helps an agent to update them.
//
// The site has two kinds of text:
//
// - Pages. The English page is site/content/<page>, and its translation is site/translations/<language>/<page>. The
//   front matter of the translation holds `source_blob`, the Git blob ID of the English page that it translates. A
//   different ID means that the English page changed, and `git diff` can show the change from the old blob.
// - Texts of the layouts and of site/data/. The catalog site/i18n/<language>.yaml holds each translation under its
//   English text, so a changed English text has no translation.
//
// `task test-site` runs the command `check`. The skill .agents/skills/translate-site uses the other commands.

import { Buffer } from 'node:buffer'
import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join, relative, resolve } from 'node:path'
import process from 'node:process'
import { contentPathToRoute, githubHeadingSlug } from './generate-tips.mjs'
import { fontCharacters } from './opentype-cmap.mjs'

const ROOT = resolve(import.meta.dirname, '..')

/** The front matter fields that a reader sees. Every other field is the same in each language. */
const TEXT_FIELDS = new Set(['title', 'linkTitle', 'description'])

/** The shortcode parameters that a reader sees. Every other parameter is the same in each language. */
const TEXT_PARAMS = new Set([
  'alt',
  'caption',
  'label',
  'name',
  'placeholder',
  'subtitle',
  'title',
])

const SHORTCODE_RE = /\{\{[<%]([^{}]*)[>%]\}\}/g
const FENCE_RE = /^\s*(`{3,}|~{3,})/
const HEADING_RE = /^(#{1,6})[ \t]+(\S.*)$/
const ANCHOR_RE = /[ \t]*\{#([^}\s]+)\}[ \t]*$/
const CODE_SPAN_RE = /(`+)(?:(?!\1)[\s\S])+?\1/g
const LINK_RE = /\]\(([^)]*)\)/g
const BOLD_RE = /\*\*([^*\n]+)\*\*/g
const PLACEHOLDER_RE = /\{[a-z_]\w*\}/g
/** A comment line of a code block. The words of a comment are prose, so a translation can change them. */
const COMMENT_RE = /^\s*(?:#|\/\/|--)\s/

/** Replace the inline code of a text without code blocks. */
const withoutCode = text => text.replace(CODE_SPAN_RE, ' ')

const read = path => readFileSync(path, 'utf8').replace(/\r\n/g, '\n')

/** The ID that Git gives a file with this text. .gitattributes stores every text file with LF. */
export function blobId(text) {
  const bytes = Buffer.from(text, 'utf8')
  return createHash('sha1').update(`blob ${bytes.length}\0`).update(bytes).digest('hex')
}

/** Split a page into its front matter, as an object, and its body. */
export function parsePage(text) {
  const match = text.match(/^---\n([\s\S]*?)\n---(?:\n|$)/)
  return match
    ? {
        fields: Bun.YAML.parse(match[1]) ?? {},
        body: text.slice(match[0].length),
      }
    : { fields: {}, body: text }
}

/** The code blocks of a Markdown text, and the text without them. */
function splitFences(markdown) {
  const fences = []
  const prose = []
  let open = null
  for (const line of markdown.split('\n')) {
    const marker = line.match(FENCE_RE)?.[1]
    const info = marker
      ? line.trim().slice(marker.length).trim()
      : ''
    if (open) {
      if (marker && marker[0] === open.marker[0] && marker.length >= open.marker.length && !info)
        open = null
      else
        open.lines.push(line)
    }
    else if (marker) {
      const lines = []
      open = { marker, info, lines }
      fences.push(open)
      prose.push('\u0000')
    }
    else {
      prose.push(line)
    }
  }
  return {
    fences,
    prose: prose.join('\n'),
  }
}

/** The headings of a Markdown text with the anchors that Hugo gives them. */
export function headings(markdown) {
  const used = new Map()
  const found = []
  for (const line of splitFences(markdown).prose.split('\n')) {
    const match = line.match(HEADING_RE)
    if (!match)
      continue
    const explicit = match[2].match(ANCHOR_RE)?.[1] ?? null
    const slug = githubHeadingSlug(match[2].replace(ANCHOR_RE, ''))
    const count = used.get(slug) ?? 0
    used.set(slug, count + 1)
    found.push({
      level: match[1].length,
      text: match[2].replace(ANCHOR_RE, '').trim(),
      explicit,
      anchor: explicit ?? (count
        ? `${slug}-${count}`
        : slug),
    })
  }
  return found
}

/** The English body as a translator gets it: each heading states its anchor, and no tip is left. */
export function sourceBody(body) {
  const anchors = headings(body)
  let index = 0
  let fence = null
  return withoutTips(body).split('\n').map((line) => {
    const marker = line.match(FENCE_RE)?.[1]
    if (marker && (!fence || (marker[0] === fence[0] && marker.length >= fence.length))) {
      fence = fence
        ? null
        : marker
    }
    if (fence || !HEADING_RE.test(line))
      return line
    const { anchor, explicit } = anchors[index++]
    return explicit
      ? line
      : `${line.trimEnd()} {#${anchor}}`
  }).join('\n')
}

/** Remove the tips. A tip shows only in the app, which is in English. */
function withoutTips(markdown) {
  return markdown.replace(/\{\{<\s*tip-of-the-day[^}]*>\}\}[\s\S]*?\{\{<\s*\/tip-of-the-day\s*>\}\}\n*/g, '')
}

/** The lines of a page that hold text, with their numbers. */
function textLines(markdown) {
  return markdown.split('\n').map((text, index) => ({ text, number: index + 1 })).filter(({ text }) => text.trim())
}

/**
 * The lines of a page that hold text, with their numbers and without the recorded blob, which is no text of the page.
 * `isProse` is false for a line of code and for a field of the front matter that no reader sees.
 */
function pageLines(page) {
  const { body } = parsePage(page)
  const { fences, prose } = splitFences(body)
  let fence = 0
  const isProse = [
    ...page.slice(0, page.length - body.length).split('\n').slice(0, -1).map(line => TEXT_FIELDS.has(line.split(':')[0])),
    // A code block has two more lines: the fences around it.
    ...prose.split('\n').flatMap(line => line === '\u0000'
      ? Array.from({ length: fences[fence++].lines.length + 2 }).fill(false)
      : [true]),
  ]
  return textLines(page).filter(({ text }) => !text.startsWith('source_blob: ')).map(line => ({ ...line, isProse: isProse[line.number - 1] }))
}

/** An English page as a translator gets it: the front matter, and the body of `sourceBody`. */
function sourcePage(text) {
  const { body } = parsePage(text)
  return text.slice(0, text.length - body.length) + sourceBody(body)
}

/**
 * The lines of a translation that belong to the changed lines of its English page. A translation has the same lines
 * of text as the English page that it comes from, so the position of a line leads to its translation.
 */
export function staleLines(oldEnglish, newEnglish, translated, file) {
  const body = markdown => textLines(withoutTips(markdown).replace(/^source_blob: .*\n/m, ''))
  const source = body(oldEnglish)
  const current = new Set(textLines(newEnglish).map(({ text }) => text))
  const target = textLines(translated).filter(({ text }) => !text.startsWith('source_blob: '))
  if (source.length !== target.length)
    return `${file} has another number of lines than the old English page, so find the changed passages by their neighbors.`
  const stale = target.filter((_, index) => !current.has(source[index].text))
  return stale.length
    ? `The translation of the changed lines:\n${stale.map(({ text, number }) => `${file}:${number}: ${text}`).join('\n')}`
    : 'English only got new lines.'
}

/** The entries of `expected` that `actual` lacks, and the ones that it has too many, both as multisets. */
function multisetDifference(expected, actual) {
  const counts = new Map()
  for (const value of expected)
    counts.set(value, (counts.get(value) ?? 0) + 1)
  for (const value of actual)
    counts.set(value, (counts.get(value) ?? 0) - 1)
  const pick = sign => [...counts].filter(([, count]) => count * sign > 0).map(([value]) => value)
  return {
    missing: pick(1),
    extra: pick(-1),
  }
}

function compareMultisets(what, expected, actual) {
  const { missing, extra } = multisetDifference(expected, actual)
  const list = values => values.map(value => JSON.stringify(value)).join(', ')
  return [
    ...(missing.length
      ? [`${what} missing or used less often than in English: ${list(missing)}`]
      : []),
    ...(extra.length
      ? [`${what} not in English or used more often: ${list(extra)}`]
      : []),
  ]
}

function all(text, pattern, group = 0) {
  return [
    ...text.matchAll(pattern),
  ].map(match => match[group])
}

const FUNCTION_WORD_RE = /^(?:a|an|another|every|if|in|it|no|nobody|the|this|when|your)\b/i

/** The source of the app and its texts. The check reads it once, and only when a page needs it. */
let appSource = null
function sourceOfApp() {
  appSource ??= [
    [
      'frontend/src',
      ['.ts', '.tsx'],
    ],
    [
      'desktop/rust/src',
      ['.rs'],
    ],
    [
      'contracts',
      ['.json'],
    ],
  ]
    .flatMap(([dir, extensions]) => walk(join(ROOT, dir), extensions))
    .filter(path => !/\.(?:test|spec)\.tsx?$/.test(path))
    .map(path => readFileSync(path, 'utf8'))
    .join('\n')
  return appSource
}

/** A predicate that answers once for each text. The source of the app is large, and every language asks for the same texts. */
function once(predicate) {
  const answers = new Map()
  return (text) => {
    if (!answers.has(text))
      answers.set(text, predicate(text))
    return answers.get(text)
  }
}

/** Whether the app holds a phrase, or each step of a menu path. The app adds the ellipsis of some labels at run time. */
const isInApp = once(phrase => phrase.split('→').every(part => sourceOfApp().includes(part.trim().replace(/…$/, ''))))

/** Whether a text is one complete string of the app, and not a part of a longer one. */
const isStringOfApp = once((text) => {
  const source = sourceOfApp()
  for (let at = source.indexOf(text); at >= 0; at = source.indexOf(text, at + 1)) {
    if ([`''`, '""', '``', '><'].includes(source[at - 1] + source[at + text.length]))
      return true
  }
  return false
})

/**
 * Whether a table cell or a lead-in is a text of the app by its form: a label in title case, or a long text, such as
 * the description of a permission. A short sentence, such as "The Worker is offline.", is ordinary prose.
 */
function looksLikeAppText(text) {
  const words = text.split(/\s+/)
  return words.length >= 8 || (words.length >= 2 && words.every(word => /^\p{Lu}/u.test(word) || word.length < 4))
}

/**
 * The texts of the app that a page shows without a bold label: a phrase in quotation marks, such as "No agents
 * available", a table cell that holds nothing else, such as the name of a shortcut, and a label in front of a colon.
 */
function appQuotations(prose) {
  const cells = prose.split('\n').filter(line => /^\s*\|/.test(line)).flatMap(line => line.split('|').map(cell => cell.trim()))
  const leadIns = all(prose, /\*\*([^*\n]+):\*\*/g, 1)
  const quotes = all(prose.replace(SHORTCODE_RE, ' '), /"([^"\n]+)"/g, 1).map(quote => quote.replace(/[.,]$/, ''))
  return [
    ...new Set([
      ...cells.filter(looksLikeAppText),
      ...leadIns.filter(text => looksLikeAppText(text) && !FUNCTION_WORD_RE.test(text)),
      ...quotes.filter(text => /\s/.test(text)),
    ]),
  ].filter(text => /^\p{Lu}/u.test(text) && !text.includes('**') && isStringOfApp(text))
}

/**
 * The bold phrases that can be a label of the app. These are none:
 *
 * - a lead-in that ends in a punctuation mark
 * - a phrase without a capital letter, and a phrase that is code only
 * - the bold start of a sentence at the start of a line, such as "**An administrator** can…". The app shows no label
 *   that begins with such a word, or it does not show the phrase at all.
 *
 * Any other phrase counts as a label also when the source of the app does not hold it, because the app builds some
 * labels at run time.
 */
function boldLabels(prose) {
  return [
    ...prose.matchAll(BOLD_RE),
  ].filter((match) => {
    const phrase = match[1].trim()
    const startsLine = /(?:^|\n)\s*(?:(?:[-*]|\d+\.)\s+)?$/.test(prose.slice(Math.max(0, match.index - 40), match.index))
    return !/[:.,?!：。、，？！]$/.test(phrase.replace(/\.{3}$/, ''))
      && /\p{Lu}|\p{S}/u.test(phrase.replace(CODE_SPAN_RE, ''))
      && !(startsLine && (FUNCTION_WORD_RE.test(phrase) || !isInApp(phrase)))
  }).map(match => match[1].trim())
}

/** The name of a shortcode, with its closing slash, and its parameters. */
function shortcodeParts(inner) {
  const [name, ...params] = inner.trim().match(/"[^"]*"|[^\s"]+(?:"[^"]*")?/g) ?? ['']
  return { name, params }
}

const isTextParam = param => param.includes('=') && TEXT_PARAMS.has(param.slice(0, param.indexOf('=')))

/** The part of a text that is prose: no code, no link target, no shortcode, and no HTML tag. */
function proseOf(text) {
  return withoutCode(text)
    .replace(SHORTCODE_RE, (_, inner) => shortcodeParts(inner).params.filter(isTextParam).join(' '))
    .replace(LINK_RE, ']')
    .replace(/<[^>]*>/g, ' ')
    .replace(/[ \t]\{#[^}\s]+\}/g, '')
}

function wordPattern(term) {
  // Korean, Japanese, and Chinese can put a letter directly beside a Latin word: "サーバーでHubを".
  // A plural has an "s", and a German dative plural an "n": "den Workern".
  // A capital letter tells the name of a component from an ordinary word, such as "Hub".
  return new RegExp(`(?<![\\p{Script=Latin}\\p{N}])${term}(?:e?s|n)?(?![a-z])`, /\p{Lu}/u.test(term)
    ? 'u'
    : 'iu')
}

/** The targets of the links of a text, without their titles. */
const linkTargets = text => all(withoutCode(text), LINK_RE, 1).map(target => target.trim().split(/\s/)[0])

/**
 * The bold phrases that Markdown shows with their asterisks. CommonMark does not open or close bold text between a
 * letter and a punctuation mark, as in the Korean "**New Agent…**를". Korean, Japanese, and Chinese put no space there,
 * so the text needs `\\ `, an invisible separator (`cjk.escapedSpace` in site/hugo.yaml).
 */
function unrenderedBold(text) {
  return [
    ...text.matchAll(BOLD_RE),
  ].filter((match) => {
    const [before, after] = [text[match.index - 1] ?? ' ', text[match.index + match[0].length] ?? ' ']
    const isLetter = character => /[\p{L}\p{N}]/u.test(character)
    const isMark = character => /[\p{P}\p{S}]/u.test(character)
    return (isMark(match[1].at(-1)) && isLetter(after)) || (isMark(match[1][0]) && isLetter(before))
  }).map(match => match[0])
}

/**
 * The labels of the app that a translation lost, and the number of bold phrases that it added. An added phrase itself
 * says nothing: German writes every noun with a capital letter, so its translation of an emphasized word, such as
 * "**workspace**", looks like a label.
 */
function labelErrors(english, translated) {
  const actual = all(translated, BOLD_RE, 1).map(phrase => phrase.trim())
  const { missing } = multisetDifference(boldLabels(english), actual)
  const count = all(english, BOLD_RE).length
  return [
    ...(missing.length
      ? [`UI label in bold missing or used less often than in English: ${missing.map(label => JSON.stringify(label)).join(', ')}`]
      : []),
    ...(actual.length > count
      ? [`${actual.length} bold phrases, and English has ${count}`]
      : []),
  ]
}

/** The errors for the wrong forms of a term in a text. */
function avoidedForms(text, english, term, forms = []) {
  // The right form can contain a wrong one: "archivo de claves" and "archivo de clave".
  const rest = forms.length
    ? text.replace(new RegExp(RegExp.escape(term), 'giu'), ' ')
    : text
  return forms.filter((form) => {
    // A form can be a part of another word, such as "Arbeiter" in "Bearbeiter", or 타일 in 스타일.
    const pattern = /^[\p{Script=Latin} ]+$/u.test(form)
      ? wordPattern(form)
      : new RegExp(`(?<![\\p{Script=Katakana}\\p{Script=Hangul}])${form}`, 'u')
    // An English text of the app stays as it is: "your email address". Its form stands between the same words in English.
    return [
      ...rest.matchAll(new RegExp(pattern, `${pattern.flags}g`)),
    ]
      .some(({ 0: found, index }) => !english.includes(rest.slice(Math.max(0, index - 5), index + found.length + 5)))
  }).map(form => `write "${term}", not "${form}"`)
}

// Remove all bilingual definitions before checking any term. Otherwise the check for
// "artifact" flags the English half of "Artifact group (grupo de artefactos)".
function withoutDefinitions(text, terms, language) {
  if (!/[（(]/u.test(text))
    return text
  for (const { term, [language]: form } of terms) {
    if (!form)
      continue
    const original = `${RegExp.escape(term)}s?`
    const translated = RegExp.escape(form)
    text = text.replace(new RegExp(`${translated} ?[（(]${original}[)）]|${original} ?[（(]${translated}[)）]`, 'giu'), ' ')
  }
  return text
}

/**
 * The error for a product term that stands in English although the language has its own form. English text of the app
 * stays: the word beside it is then the same as in English, as in "Artifacts Library" or "Read your workspaces".
 */
function untranslatedTerm(rest, english, term, form) {
  const pattern = wordPattern(term)
  const found = [
    ...rest.matchAll(new RegExp(pattern, `${pattern.flags}g`)),
  ].some(({ 0: word, index }) => {
    const isCapital = /^\p{Lu}/u.test(word)
    // In the middle of a sentence, English writes only a label with a capital letter: "the Workspaces section".
    if (isCapital && new RegExp(`(?:\\p{Ll}|[,&]) ${word}(?!\\p{L})`, 'u').test(english))
      return false
    // The words beside it are short. A search through the whole page before each hit takes minutes.
    const before = rest.slice(Math.max(0, index - 40), index).match(/(?<!\p{Script=Latin})\p{Script=Latin}+ $/u)?.[0] ?? ''
    const after = rest.slice(index + word.length, index + word.length + 40).match(/^ \p{Script=Latin}+/u)?.[0] ?? ''
    if (before && after && english.includes(before + word + after))
      return false
    // One word beside it is enough when both have a capital letter, or when it is a longer word in lowercase. "Git
    // worktree" is no text of the app, and two languages can share a short word.
    const isTelling = neighbor => (isCapital
      ? /^ ?\p{Lu}/u
      : /^ ?\p{Ll}{3}/u).test(neighbor)
    return !(isTelling(before) && english.includes(before + word)) && !(isTelling(after) && english.includes(word + after))
  })
  return found
    ? [`write "${form}", not "${term}"`]
    : []
}

/** A `copy-prompt` with its text, which the reader sends to an agent. */
const PROMPT_RE = /(\{\{<\s*copy-prompt\b[^}]*>\}\})([\s\S]*?)\{\{<\s*\/copy-prompt\s*>\}\}/g
const QUOTATION_RE = /[“„«「]([^“”„«»「」]+)[“”»」]/g

/**
 * The rules that hold for each translated text, from one label to a whole page. `isPrompt` tells that the whole text
 * is a prompt that the reader sends to an agent.
 */
export function textErrors(english, translated, language, glossary, { isPrompt = false } = {}) {
  const errors = [
    ...compareMultisets('code', all(english, CODE_SPAN_RE), all(translated, CODE_SPAN_RE)),
    ...compareMultisets('link target', linkTargets(english), linkTargets(translated)),
    ...labelErrors(withoutCode(english), withoutCode(translated)),
  ]
  errors.push(...unrenderedBold(translated).map(phrase => `Markdown does not render the bold text ${phrase}. Write "\\ " between it and the letter beside it`))
  const [source, target] = [
    proseOf(english),
    proseOf(translated),
  ]
  // A label or a quoted text of the app is English text, whatever its words are.
  const spokenOf = prose => prose
    .replace(BOLD_RE, (whole, phrase) => source.includes(whole)
      ? ' '
      : phrase)
    .replace(QUOTATION_RE, (whole, quoted) => source.includes(quoted.trim())
      ? ' '
      : whole)
    .replace(/"([^"]+)"/g, (whole, quoted) => source.includes(quoted)
      ? ' '
      : whole)
  const spoken = spokenOf(target)
  const withoutPairs = withoutDefinitions(spoken, glossary.product_terms, language)
  for (const { term, avoid, [language]: form } of glossary.product_terms) {
    if (form)
      errors.push(...untranslatedTerm(withoutPairs, source, term, form))
    else if (wordPattern(term).test(source) && !wordPattern(term).test(target))
      errors.push(`the product term "${term}" must stay in English`)
    errors.push(...avoidedForms(spoken, source, form ?? term, avoid?.[language]))
  }
  for (const { avoid, [language]: term } of glossary.terms)
    errors.push(...avoidedForms(spoken, source, term, avoid?.[language]))
  // Korean, Japanese, and Chinese have no capital letters, so a sentence there does not change a Latin word.
  if (/^(?:ko|ja|zh)/.test(language)) {
    for (const { term } of glossary.product_terms.filter(({ term, [language]: form }) => !form && /^[a-z]/.test(term))) {
      const capital = term[0].toUpperCase() + term.slice(1)
      if (new RegExp(`(?:[。！？]|(?<!\\d)\\. |\\n\\n)${capital}(?![a-z])`).test(translated))
        errors.push(`"${term}" keeps its small letter at the start of a sentence`)
    }
  }
  // A button of the app can contain such a name: **Open System Settings**.
  const names = english.replace(BOLD_RE, (whole, phrase) => glossary.system.some(({ en }) => en === phrase)
    ? phrase
    : ' ')
  for (const { en, [language]: name } of glossary.system) {
    if (names.includes(en) && !translated.toLowerCase().includes(name.toLowerCase()))
      errors.push(`the operating system shows "${en}" as "${name}"`)
  }
  // A language can address an agent in another way than the reader. A sentence quotes a short prompt.
  const toReader = isPrompt
    ? ''
    : spokenOf(proseOf(translated.replace(PROMPT_RE, '$1'))).replace(QUOTATION_RE, ' ')
  for (const { not, pattern, prompts } of glossary.register?.[language] ?? []) {
    // A system writes its labels by its own rules, such as 选取App without a space.
    const text = glossary.system.reduce((rest, { [language]: label }) => label ? rest.replaceAll(label, ' ') : rest, prompts
      ? toReader
      : spoken)
    const found = text.match(new RegExp(`.{0,12}(?:${pattern})`, 'iu'))?.[0]
    if (found)
      errors.push(`${JSON.stringify(found.trim())} breaks the style of the language: do not write ${not}`)
  }
  return errors
}

function parseShortcodes(text) {
  return all(text, SHORTCODE_RE, 1).map((inner) => {
    const { name, params } = shortcodeParts(inner)
    const fixed = params.map(param => isTextParam(param)
      ? `${param.slice(0, param.indexOf('='))}=…`
      : param)
    return `${name} ${fixed.join(' ')}`.trim()
  })
}

function fenceErrors(english, translated) {
  if (english.length !== translated.length)
    return [`${translated.length} code blocks, and English has ${english.length}`]
  return english.flatMap((block, index) => {
    const other = translated[index]
    const where = `code block ${index + 1}`
    if (block.info !== other.info || block.lines.length !== other.lines.length)
      return [`${where} has another language or another number of lines`]
    // The labels of a diagram are prose. Its type and its number of lines stay.
    const changed = block.info.startsWith('mermaid')
      ? Number(block.lines[0] !== other.lines[0]) - 1
      : block.lines.findIndex((line, row) => line !== other.lines[row] && !(COMMENT_RE.test(line) && COMMENT_RE.test(other.lines[row])))
    return changed < 0
      ? []
      : [`${where} differs in line ${changed + 1}: ${JSON.stringify(other.lines[changed])}`]
  })
}

/** The number of blocks of each kind. A different number shows a paragraph, a row, or an item that is gone. */
function blockCounts(prose) {
  const lines = prose.split('\n')
  return {
    'list items': lines.filter(line => /^\s*(?:[-*+]|\d+\.)\s/.test(line)).length,
    'table rows': lines.filter(line => /^\s*\|/.test(line)).length,
    'blocks of text': prose.split(/\n\s*\n/).filter(block => block.trim()).length,
  }
}

/** The errors of one translated page against its English page, without `source_blob`. */
export function pageErrors(englishText, translatedText, language, glossary) {
  const english = parsePage(englishText)
  const translated = parsePage(translatedText)
  const errors = []

  const { source_blob: _, ...fields } = translated.fields
  errors.push(...compareMultisets('front matter field', Object.keys(english.fields), Object.keys(fields)))
  for (const [name, value] of Object.entries(english.fields)) {
    if (!TEXT_FIELDS.has(name) && name in fields && JSON.stringify(value) !== JSON.stringify(fields[name]))
      errors.push(`the front matter field "${name}" must be the same as in English`)
    if (TEXT_FIELDS.has(name) && typeof fields[name] === 'string') {
      if (!fields[name].trim())
        errors.push(`the front matter field "${name}" is empty`)
      errors.push(...textErrors(value, fields[name], language, glossary).map(error => `${name}: ${error}`))
    }
  }
  // site/WRITING.md, "Front matter": a search engine cuts a longer description.
  if ([
    ...(fields.description ?? ''),
  ].length > 160) {
    errors.push(`the description has ${[...fields.description].length} characters, and at most 160 are allowed`)
  }

  if (/\{\{<\s*tip-of-the-day/.test(translated.body))
    errors.push('a translation holds no tip-of-the-day, because the app shows the tips in English')
  const englishParts = splitFences(withoutTips(english.body))
  const parts = splitFences(translated.body)
  errors.push(...fenceErrors(englishParts.fences, parts.fences))
  errors.push(...compareMultisets('shortcode', parseShortcodes(englishParts.prose), parseShortcodes(parts.prose)))

  const wanted = headings(english.body).map(({ level, anchor }) => `${'#'.repeat(level)} {#${anchor}}`)
  const actual = headings(translated.body).map(({ level, explicit }) => `${'#'.repeat(level)} {#${explicit ?? ''}}`)
  if (wanted.join('\n') !== actual.join('\n')) {
    const index = wanted.findIndex((heading, i) => heading !== actual[i])
    errors.push(index < 0
      ? `${actual.length} headings, and English has ${wanted.length}`
      : `heading ${index + 1} must be "${wanted[index]}", and it is ${JSON.stringify(actual[index] ?? 'missing')}`)
  }
  const counts = blockCounts(parts.prose)
  for (const [kind, count] of Object.entries(blockCounts(englishParts.prose))) {
    if (counts[kind] !== count)
      errors.push(`${counts[kind]} ${kind}, and English has ${count}`)
  }
  const lost = appQuotations(englishParts.prose).filter(text => !parts.prose.includes(text))
  if (lost.length)
    errors.push(`these texts of the app must stay in English, and a translation in parentheses may follow: ${lost.map(text => JSON.stringify(text)).join(', ')}`)
  errors.push(...textErrors(englishParts.prose, parts.prose, language, glossary))
  return errors
}

/** The errors of one entry of a catalog. */
export function stringErrors(english, translated, language, glossary, options) {
  const errors = textErrors(english, translated, language, glossary, options)
  if (!translated.trim())
    errors.push('the translation is empty')
  errors.push(...compareMultisets('placeholder', all(english, PLACEHOLDER_RE), all(translated, PLACEHOLDER_RE)))
  if (english.split('\n').length !== translated.split('\n').length)
    errors.push('the translation must have the same number of lines')
  if (translated.includes('{{'))
    errors.push('Hugo reads "{{" in a translation as a template')
  // Hugo replaces the words "January" and "Jan" of a date layout with the month. Any other month name stays as it is.
  if (/^(?:January|Jan)(?: 2,)? 2006$/.test(english) && !/January|Jan\b|(?<!\d)1(?!\d)/.test(translated))
    errors.push('a date layout keeps the word "January" or "Jan", or writes the month as the number 1')
  // A layout puts HTML in place of the brackets that belong to no link (t.html, "open" and "close").
  const brackets = text => (withoutCode(text).replace(/\[[^\]]*\]\([^)]*\)/g, '').match(/[[\]]/g) ?? []).join('')
  if (brackets(english) !== brackets(translated))
    errors.push('the brackets differ from English')
  return errors
}

const CATALOG_ENTRY_RE = /^\? (".*")\n: (".*")$/gm

/** Read a catalog. Each entry has two lines, `? "English"` and `: "translation"`, which YAML reads as one pair. */
export function parseCatalog(text) {
  const entries = new Map()
  let rest = text
  for (const [whole, english, translated] of text.matchAll(CATALOG_ENTRY_RE)) {
    entries.set(JSON.parse(english), JSON.parse(translated))
    rest = rest.replace(whole, '')
  }
  const stray = rest.split('\n').find(line => line.trim() && !line.startsWith('#'))
  if (stray)
    throw new Error(`a catalog entry has two lines, \`? "English"\` and \`: "translation"\`. This line belongs to none: ${stray}`)
  return entries
}

/** Write a catalog in the order of the English texts, with the source of each group as a comment. */
export function formatCatalog(strings, entries) {
  const lines = [
    '# The texts of the layouts and of site/data/ in this language, by their English text.',
    '# Do not edit the English lines. `bun scripts/site-translations.mjs add-strings` writes this file.',
  ]
  let group = ''
  for (const [english, source] of strings) {
    if (!entries.has(english))
      continue
    if (source !== group) {
      lines.push('', `# ${source}`)
      group = source
    }
    lines.push(`? ${JSON.stringify(english)}`, `: ${JSON.stringify(entries.get(english))}`)
  }
  return `${lines.join('\n')}\n`
}

/**
 * The strings of a value of site/data/ under the keys that hold text. A key in `keys` selects the strings below it, and
 * a list of strings counts as one value.
 */
export function dataStrings(value, keys, selected = false) {
  if (typeof value === 'string') {
    return selected && value.trim()
      ? [value]
      : []
  }
  if (Array.isArray(value))
    return value.flatMap(entry => dataStrings(entry, keys, selected))
  if (value && typeof value === 'object')
    return Object.entries(value).flatMap(([key, entry]) => dataStrings(entry, keys, keys === null || keys.has(key)))
  return []
}

/** The files of site/data/ that hold text, and the keys of that text. `null` selects every string. */
const DATA_TEXT = [
  [
    'home',
    new Set([
      'alt',
      'answer',
      'body',
      'caption',
      'cast_caption',
      'cells',
      'columns',
      'eyebrow',
      'fallback',
      'headline',
      'label',
      'meta',
      'note',
      'points',
      'question',
      'subtitle',
      'text',
      'title',
    ]),
  ],
  [
    'footer',
    new Set(['label', 'title']),
  ],
  [
    'download',
    new Set([
      'body',
      'intro',
      'label',
      'note',
      'script_note',
      'title',
    ]),
  ],
  ['agent_command_notes', null],
  [
    'agent_notes',
    new Set([
      'does',
      'more',
      'smart',
      'starts_in',
      'text',
      'title',
    ]),
  ],
  [
    'changelog',
    new Set([
      'highlights',
      'items',
      'summary',
      'title',
    ]),
  ],
  ['script_text', null],
]

const LAYOUT_TEXT_RE = /partial\s+"(?:t|agent-page-heading)\.html"\s+(?:\(dict(?:\s+"level"\s+"#+")?\s+"text"\s+)?("(?:[^"\\]|\\.)*")/g

function walk(dir, extensions) {
  if (!existsSync(dir))
    return []
  return readdirSync(dir, { withFileTypes: true })
    .sort((a, b) => a.name.localeCompare(b.name, 'en'))
    .flatMap((entry) => {
      const path = join(dir, entry.name)
      if (entry.isDirectory())
        return walk(path, extensions)
      return extensions.some(extension => entry.name.endsWith(extension))
        ? [path]
        : []
    })
}

/** Everything that the commands read, from the repository at `root`. */
export function loadSite(root = ROOT) {
  const site = join(root, 'site')
  const yaml = path => Bun.YAML.parse(read(path))
  const config = yaml(join(site, 'hugo.yaml'))
  const { pages: exemptPages, strings: exemptStrings } = yaml(join(site, 'translations/english-only.yaml'))
  const pages = walk(join(site, 'content'), ['.md']).map(path => relative(join(site, 'content'), path).replace(/\\/g, '/'))
  const isExempt = page => exemptPages.some(({ path }) => path.endsWith('/')
    ? page.startsWith(path)
    : page === path)
  return {
    root,
    site,
    config,
    languages: Object.keys(config.languages).filter(language => language !== config.defaultContentLanguage),
    glossary: yaml(join(site, 'translations/glossary.yaml')),
    exemptPages,
    pages: pages.filter(page => !isExempt(page)),
    unusedExemptions: exemptPages.filter(({ path }) => !pages.some(page => page === path || (path.endsWith('/') && page.startsWith(path)))).map(({ path }) => path),
    strings: siteStrings(root, config, new Set(exemptStrings)),
    // The landing page repeats a prompt of the manual.
    prompts: new Set(pages.flatMap(page => all(read(join(site, 'content', page)), PROMPT_RE, 2)).map(text => text.trim())),
    english: page => read(join(site, 'content', page)),
    pagePath: (language, page) => join(site, 'translations', language, page),
    catalogPath: language => join(site, 'i18n', `${language}.yaml`),
  }
}

/** Each English text outside the pages, with the file that holds it first. */
export function siteStrings(root, config, exempt = new Set()) {
  const site = join(root, 'site')
  const strings = new Map()
  const add = (source, texts) => {
    for (const text of texts) {
      if (!exempt.has(text) && !strings.has(text))
        strings.set(text, source)
    }
  }
  add('hugo.yaml', [
    ...config.menu.main.map(entry => entry.identifier).filter(Boolean),
    config.params.tagline,
    config.params.description,
    ...config.params.page.contextMenu.links.map(link => link.name),
    ...Object.values(config.params.durations).flatMap(Object.values),
  ])
  for (const path of [
    ...walk(join(site, 'layouts'), ['.html', '.md', '.txt']),
    ...walk(join(site, 'content'), ['.gotmpl']),
    ...walk(join(site, 'assets/js'), ['.js']),
  ])
    add(relative(site, path).replace(/\\/g, '/'), all(read(path), LAYOUT_TEXT_RE, 1).map(literal => JSON.parse(literal)))
  for (const [name, keys] of DATA_TEXT)
    add(`data/${name}.yaml`, dataStrings(Bun.YAML.parse(read(join(site, `data/${name}.yaml`))), keys, keys === null).filter(text => text !== 'none'))
  const { tools, leapmux, rows } = Bun.YAML.parse(read(join(site, 'data/compare.yaml')))
  add('data/compare.yaml', [
    ...[...tools, leapmux].flatMap(({ kind, license }) => [kind, license]),
    ...dataStrings(rows, null),
  ])

  const matrix = join(root, 'frontend/tests/e2e/feature-matrix')
  const { groups, features } = JSON.parse(read(join(matrix, 'features.json')))
  const { supportStates, providerGroups, cells } = JSON.parse(read(join(matrix, 'checklist.json')))
  const shown = features.filter(feature => feature.showInMatrix)
  add('frontend/tests/e2e/feature-matrix/features.json', [
    ...groups.map(group => group.label),
    ...shown.flatMap(({ label, description }) => [label, description]),
  ])
  add('frontend/tests/e2e/feature-matrix/checklist.json', [
    ...supportStates.map(state => state.label),
    ...providerGroups.flat().map(provider => provider.userNote),
    ...shown.flatMap(({ id }) => Object.values(cells[id]).map(cell => cell.userNote)),
  ].filter(Boolean))
  return strings
}

function catalogOf(site, language) {
  const path = site.catalogPath(language)
  return existsSync(path)
    ? parseCatalog(read(path))
    : new Map()
}

/** The state of each page of a language: `missing`, `stale`, or `current`. */
export function pageStates(site, language) {
  return site.pages.map((page) => {
    const path = site.pagePath(language, page)
    if (!existsSync(path))
      return { page, state: 'missing' }
    const blob = parsePage(read(path)).fields.source_blob
    return {
      page,
      blob,
      state: blob === blobId(site.english(page))
        ? 'current'
        : 'stale',
    }
  })
}

/** The text of the titles on the social cards of a language, which one font must hold. */
function cardTitles(site, language, catalog) {
  const titles = site.pages
    .filter(page => existsSync(site.pagePath(language, page)))
    .map(page => String(parsePage(read(site.pagePath(language, page))).fields.title ?? ''))
  const { hero } = Bun.YAML.parse(read(join(site.site, 'data/home.yaml')))
  return [...titles, catalog.get(hero.headline) ?? '', catalog.get('{agent} in LeapMux') ?? '']
}

/** The errors of one page of a language, whether `source_blob` is current or not. */
function translatedPageErrors(site, language, page) {
  const file = `site/translations/${language}/${page}`
  const path = site.pagePath(language, page)
  const messages = existsSync(path)
    ? pageErrors(site.english(page), read(path), language, site.glossary)
    : ['the page has no translation']
  return messages.map(message => ({ file, message }))
}

/** The lines of prose of a page, without blank lines, table rules, shortcodes, and anchors. */
function proseLines(text) {
  return splitFences(withoutTips(parsePage(text).body)).prose.split('\n').map(line => line.trim().replace(ANCHOR_RE, '')).filter(line => line && !/^[|:\- ]+$/.test(line) && !/^(?:\{\{|<|\0)/.test(line))
}

/** The headers of the columns of each table of a page. */
function tableHeaders(text) {
  const lines = splitFences(parsePage(text).body).prose.split('\n').map(line => line.trim())
  return lines.filter((line, index) => line.startsWith('|') && /^\|[ :|]*-[- :|]*$/.test(lines[index + 1] ?? ''))
    .flatMap(line => line.slice(1, -1).split('|').map(cell => cell.trim()))
    .filter(Boolean)
}

/**
 * The places where a language translates the same English in two ways: a line that two pages share, the title of a page
 * or a section as the text of a link to it, and the title of a page as a text of the layouts. A heading or a column header of
 * `phrases` in the glossary has one fixed translation. For another repeated line, the translation of most pages counts.
 */
export function consistencyErrors(site, language) {
  const errors = []
  const add = (file, message) => errors.push({ file, message })
  const pages = site.pages.filter(page => existsSync(site.pagePath(language, page)))
    .map(page => ({
      page,
      file: `site/translations/${language}/${page}`,
      english: site.english(page),
      translated: read(site.pagePath(language, page)),
    }))
  const titles = new Map(pages.map(({ page, english, translated }) => [
    contentPathToRoute(page),
    { english: parsePage(english).fields.title, translated: parsePage(translated).fields.title },
  ]))

  const phrases = new Map(site.glossary.phrases.map(phrase => [phrase.en, phrase[language]]))
  const uses = new Map()
  for (const { file, english, translated } of pages) {
    const [source, target] = [
      proseLines(english),
      proseLines(translated),
    ]
    // The check of the page itself reports a different structure.
    if (source.length !== target.length)
      continue
    const addUses = (from, to, key = text => text) => from.forEach((line, index) => uses.set(key(line), [
      ...uses.get(key(line)) ?? [],
      {
        file,
        text: key(to[index]),
      },
    ]))
    addUses(source, target)
    // Another header can have two meanings: "Use" is a noun in one table and a verb in the next.
    const headers = [english, translated].map(tableHeaders)
    addUses(...headers.map(texts => texts.filter((_, index) => phrases.has(headers[0][index]))), header => `| ${header} |`)
  }
  for (const [line, places] of uses) {
    const [, start, heading, end] = line.match(/^(#+ |\| )([^|]*)( \|)?$/) ?? []
    const counts = Map.groupBy(places, ({ text }) => text)
    const expected = phrases.has(heading)
      ? `${start}${phrases.get(heading)}${end ?? ''}`
      : [...counts].sort((a, b) => b[1].length - a[1].length)[0][0]
    for (const { file, text } of places) {
      // The glossary page sorts its entries by the English word, so its headings keep it: "### Effort（推論強度）".
      if (text !== expected && !(heading && text.startsWith(line)))
        add(file, `${JSON.stringify(line)} is ${JSON.stringify(expected)} on the other pages, and ${JSON.stringify(text)} here`)
    }
  }

  // The text that a link has when English repeats the title of the page or the heading of the section there.
  const targets = new Map(titles)
  for (const { page, english, translated } of pages) {
    const theirs = new Map(headings(translated).map(({ anchor, text }) => [anchor, text]))
    for (const { anchor, text } of headings(english)) {
      // The glossary page keeps the English word in its headings.
      if (theirs.has(anchor) && !theirs.get(anchor).startsWith(text)) {
        targets.set(`${contentPathToRoute(page)}#${anchor}`, {
          english: text,
          translated: theirs.get(anchor),
        })
      }
    }
  }
  for (const { page, file, english, translated } of pages) {
    const links = text => [
      ...withoutCode(splitFences(text).prose).matchAll(/\[([^\]]+)\]\(([^)\s]+)\)/g),
    ].map(([, label, target]) => ({
      label,
      target: target.startsWith('#')
        ? contentPathToRoute(page) + target
        : target,
    }))
    const found = links(translated)
    const wanted = links(english).filter(({ label, target }) => targets.get(target)?.english === label)
    for (const [target, { length }] of Map.groupBy(wanted, link => link.target)) {
      const text = targets.get(target).translated
      // A section can stand in the middle of a sentence, with a small first letter.
      const same = label => label.toLowerCase() === text.toLowerCase()
      if (found.filter(link => link.target === target && same(link.label)).length < length)
        add(file, `the link to ${target} must have the title of that page or section as its text: ${JSON.stringify(text)}`)
    }
  }

  const catalog = catalogOf(site, language)
  for (const { english: title, translated: expected } of titles.values()) {
    if (catalog.has(title) && catalog.get(title) !== expected)
      add(`site/i18n/${language}.yaml`, `${JSON.stringify(title)} is the title of a page, ${JSON.stringify(expected)}, and ${JSON.stringify(catalog.get(title))} here`)
  }
  return errors
}

/** Every difference between the translations of a language and English, as `{ file, message }`. */
export function languageErrors(site, language) {
  const errors = []
  const add = (file, messages) => errors.push(...messages.map(message => ({ file, message })))
  for (const { page, state } of pageStates(site, language)) {
    const file = `site/translations/${language}/${page}`
    if (state === 'missing') {
      add(file, ['the page has no translation'])
      continue
    }
    if (state === 'stale')
      add(file, ['the English page changed after this translation'])
    else
      add(file, pageErrors(site.english(page), read(join(site.root, file)), language, site.glossary))
  }
  const translations = join(site.site, 'translations', language)
  const known = new Set(site.pages)
  for (const path of walk(translations, [''])) {
    const page = relative(translations, path).replace(/\\/g, '/')
    if (!known.has(page))
      add(`site/translations/${language}/${page}`, ['no English page needs this translation (it moved, or english-only.yaml lists it)'])
  }

  const file = `site/i18n/${language}.yaml`
  const catalog = catalogOf(site, language)
  for (const [english, source] of site.strings) {
    const label = JSON.stringify(english.length > 70
      ? `${english.slice(0, 70)}…`
      : english)
    add(file, catalog.has(english)
      ? stringErrors(english, catalog.get(english), language, site.glossary, {
          isPrompt: site.prompts.has(english),
        }).map(error => `${label}: ${error}`)
      : [`${label} has no translation (${source})`])
  }
  add(file, [
    ...catalog.keys(),
  ].filter(english => !site.strings.has(english)).map(english => `no English text needs the translation of ${JSON.stringify(english)}`))

  errors.push(...consistencyErrors(site, language))

  const font = `site/assets/${site.config.languages[language].params?.card_font ?? site.config.params.card_font}`
  const characters = fontCharacters(readFileSync(join(site.root, font)))
  for (const title of cardTitles(site, language, catalog)) {
    const lacking = [
      ...new Set(title),
    ].filter(character => !characters.has(character.codePointAt(0)))
    if (lacking.length)
      add(font, [`the font lacks ${lacking.map(character => JSON.stringify(character)).join(', ')} of the title ${JSON.stringify(title)}`])
  }
  return errors
}

/** The errors that belong to no language: the glossary, the exemptions, and the list of the script texts. */
export function sharedErrors(site) {
  const errors = site.unusedExemptions.map(path => ({ file: 'site/translations/english-only.yaml', message: `no English page matches ${path}` }))
  for (const { en, means, ...forms } of [
    ...site.glossary.terms,
    ...site.glossary.system,
    ...site.glossary.phrases,
  ]) {
    for (const language of site.languages.filter(language => !forms[language]))
      errors.push({ file: 'site/translations/glossary.yaml', message: `the term "${en}" has no form in ${language}` })
  }
  for (const language of site.languages.filter(language => !site.glossary.register[language]))
    errors.push({ file: 'site/translations/glossary.yaml', message: `\`register\` gives no forms for ${language}` })
  const sources = [
    ...walk(join(site.site, 'assets/js'), ['.js']).filter(path => !/[\\/]generated[\\/]/.test(path)).map(path => all(read(path), /\btext\((['"])(.+?)\1\)/g, 2)),
    ...walk(join(site.root, 'frontend/src/site'), ['.ts']).filter(path => !path.endsWith('.test.ts')).map(path => all(read(path), /\bsiteText\('(.+?)'\)/g, 1)),
  ].flat()
  const { missing, extra } = multisetDifference(new Set(sources), Bun.YAML.parse(read(join(site.site, 'data/script_text.yaml'))))
  for (const text of missing)
    errors.push({ file: 'site/data/script_text.yaml', message: `add ${JSON.stringify(text)}, which a script shows` })
  for (const text of extra)
    errors.push({ file: 'site/data/script_text.yaml', message: `remove ${JSON.stringify(text)}, which no script shows` })
  return errors
}

/**
 * The texts of a language that differ from a commit, each with its English text, as Markdown. The reviewer of a
 * rewrite compares only these with English, and not the pages around them. Returns null when no text differs.
 */
function changedTexts(site, language, commit) {
  const committed = (path) => {
    const { status, stdout } = spawnSync('git', ['show', `${commit}:${path}`], { cwd: site.root, encoding: 'utf8', maxBuffer: 1 << 26 })
    return status === 0
      ? stdout.replaceAll('\r\n', '\n')
      : null
  }
  const entry = (english, before, after) => `EN:  ${english}\nOLD: ${before}\nNEW: ${after}`
  const sections = []
  let count = 0

  const catalogPath = `site/i18n/${language}.yaml`
  const before = parseCatalog(committed(catalogPath) ?? '')
  const texts = [
    ...catalogOf(site, language),
  ].filter(([english, translated]) => before.get(english) !== translated).map(([english, translated]) => entry(english, before.get(english) ?? '(new)', translated))
  if (texts.length)
    sections.push(`# ${catalogPath}`, ...texts)
  count += texts.length

  const lines = page => pageLines(page).map(({ text }) => text)
  for (const page of site.pages) {
    const path = `site/translations/${language}/${page}`
    if (!existsSync(join(site.root, path)))
      continue
    const old = committed(path)
    const now = lines(read(join(site.root, path)))
    const compareAll = reason => sections.push(`# ${path}`, `${reason} Compare the whole page with \`source ${page}\`.`)
    if (old === null) {
      compareAll('The page is new.')
      count++
      continue
    }
    const past = lines(old)
    if (past.join('\n') === now.join('\n'))
      continue
    const english = lines(sourcePage(site.english(page)))
    if (past.length !== now.length || english.length !== now.length) {
      compareAll('The lines do not match.')
      count++
      continue
    }
    const changed = now.flatMap((text, index) => text === past[index]
      ? []
      : [
          entry(english[index], past[index], text),
        ])
    sections.push(`# ${path}`, ...changed)
    count += changed.length
  }
  return count
    ? [...sections, `${count} texts of ${language} differ from ${commit}.`].join('\n\n')
    : null
}

/** Whether a text has words besides code, link targets, and labels of the app, which are the same in each language. */
const hasWords = text => /\p{L}{2}/u.test(proseOf(text).replace(BOLD_RE, ' '))

/**
 * Each English line of a page with its translation and the line number of the translation, or null when the two pages
 * have another number of lines, so that no line has a sure partner. It leaves out a line that no translator writes. An
 * English sentence without a translation stays in, because a reviewer must see it.
 */
function linePairs(englishText, translatedText) {
  const english = pageLines(sourcePage(englishText))
  const translated = pageLines(translatedText)
  return english.length === translated.length
    ? english.map(({ text, isProse }, index) => ({
        english: text,
        translated: translated[index].text,
        number: translated[index].number,
        isProse,
      })).filter(pair => pair.english !== pair.translated || (pair.isProse && hasWords(pair.english)))
    : null
}

/**
 * Each text of a language beside its English text, as Markdown for a reviewer: of the given pages, or of the catalog
 * and every page. A pair that several pages repeat appears once, at its first place.
 */
function pairedTexts(site, language, pages) {
  const sections = []
  const seen = new Set()
  const add = (path, pairs) => {
    const entries = []
    for (const { english, translated, number } of pairs) {
      const key = JSON.stringify([english, translated])
      if (seen.has(key))
        continue
      seen.add(key)
      const place = number
        ? `${number} `
        : ''
      entries.push(`${place}EN: ${english}\n${place}TR: ${translated}`)
    }
    if (entries.length)
      sections.push(`# ${path}`, ...entries)
  }
  if (!pages.length) {
    add(`site/i18n/${language}.yaml`, [
      ...catalogOf(site, language),
    ].map(([english, translated]) => ({ english, translated })))
  }
  for (const page of pages.length ? pages : site.pages) {
    const path = `site/translations/${language}/${page}`
    if (!existsSync(join(site.root, path))) {
      sections.push(`# ${path}`, 'The page has no translation.')
      continue
    }
    const pairs = linePairs(site.english(page), read(join(site.root, path)))
    if (pairs)
      add(path, pairs)
    else
      sections.push(`# ${path}`, `The lines do not match. Compare the whole page with \`source ${page}\`.`)
  }
  return [...sections, `${seen.size} texts of ${language}.`].join('\n\n')
}

/** Set `source_blob` in the front matter of a translated page. */
export function stampPage(translatedText, blob) {
  return translatedText.replace(/^---\n([\s\S]*?)\n---(?=\n|$)/, (_, fields) => {
    const others = fields.split('\n').filter(line => !line.startsWith('source_blob:'))
    return [
      '---',
      ...others,
      `source_blob: ${blob}`,
      '---',
    ].join('\n')
  })
}

const USAGE = `Usage: bun scripts/site-translations.mjs <command>

  check [<language>...]              compare the translations with English. Without a language: each language that the site builds
  check <language> <page>...         compare these pages only, also before they are recorded
  todo <language>                    list the pages and the texts that need work
  source <page>                      print an English page as a translator needs it: each heading with its anchor, and no tips
  diff <language> <page>             show how the English page changed since its translation
  pairs <language> [<page>...]       print each English text with its translation, for a review. Without a page: the catalog and every page
  changes <language> [<commit>]      show each text that differs from a commit (HEAD without one), with its English text
  stamp <language> <page>...         record that each page translates the current English page. It refuses a page with an error
  strings <language>                 print the English texts without a translation, as JSON
  add-strings <language> <file>      add the translations of a JSON file, {"English": "translation"}, to the catalog

A <page> is a path below site/content/, such as docs/workspace/tabs.md.`

/** Run one command. Returns its output and its exit code. */
export function run(args, site) {
  const [command, language, ...rest] = args
  const result = (out, status = 0) => ({ out, status })
  const print = errors => errors.map(({ file, message }) => `${file}: ${message}`).join('\n')
  const needsLanguage = !['check', 'source', undefined].includes(command)
  if (needsLanguage && !site.languages.includes(language))
    return result(`unknown language ${JSON.stringify(language)}. The languages of site/hugo.yaml: ${site.languages.join(', ')}`, 2)
  const unknown = (command === 'source'
    ? [language]
    : [
        'diff',
        'pairs',
        'stamp',
      ].includes(command)
        ? rest
        : []).find(page => !site.pages.includes(page))
  if (unknown !== undefined)
    return result(`site/content/${unknown} is no page with a translation`, 2)

  switch (command) {
    case 'check': {
      const chosen = args.slice(1)
      if (site.languages.includes(language) && rest.length > 0 && rest.every(page => site.pages.includes(page))) {
        const files = new Set(rest.map(page => `site/translations/${language}/${page}`))
        const errors = [
          ...rest.flatMap(page => translatedPageErrors(site, language, page)),
          ...consistencyErrors(site, language).filter(({ file }) => files.has(file)),
        ]
        return errors.length
          ? result(print(errors), 1)
          : result(`${rest.length} pages match English.`)
      }
      const wrong = chosen.find(name => !site.languages.includes(name))
      if (wrong)
        return result(`${JSON.stringify(wrong)} is no language and no page with a translation`, 2)
      const languages = chosen.length
        ? chosen
        : site.languages.filter(name => !site.config.languages[name].disabled)
      const errors = [
        ...sharedErrors(site),
        ...languages.flatMap(name => languageErrors(site, name)),
      ]
      return errors.length
        ? result(`${print(errors)}\n\n${errors.length} errors. The skill translate-site (.agents/skills/translate-site/SKILL.md) corrects them.`, 1)
        : result(`${languages.length} languages match English: ${languages.join(', ') || 'none is enabled'}.`)
    }
    case 'todo': {
      const states = pageStates(site, language)
      const catalog = catalogOf(site, language)
      const missing = [
        ...site.strings.keys(),
      ].filter(english => !catalog.has(english))
      const pages = state => states.filter(entry => entry.state === state).map(({ page }) => `  ${page}`)
      return result(['missing', 'stale'].flatMap(state => [
        `${pages(state).length} ${state} pages`,
        ...pages(state),
      ]).concat(`${missing.length} texts without a translation`).join('\n'))
    }
    case 'source': {
      return result(sourcePage(site.english(language)))
    }
    case 'diff': {
      const { blob } = pageStates(site, language).find(({ page }) => page === rest[0])
      const known = blob && spawnSync('git', ['cat-file', '-e', blob], { cwd: site.root }).status === 0
      if (!known)
        return result(`Git has no blob ${blob ?? '(no source_blob)'}. Compare the translation with the whole English page.`, 1)
      const old = spawnSync('git', ['cat-file', 'blob', blob], { cwd: site.root, encoding: 'utf8' }).stdout
      const diff = spawnSync('git', [
        'diff',
        '--no-index',
        '--no-ext-diff',
        '--no-color',
        '-U2',
        '-',
        `site/content/${rest[0]}`,
      ], { cwd: site.root, input: old, encoding: 'utf8' })
      if (!diff.stdout)
        return result('The English page did not change.')
      return result(`${diff.stdout}\n${staleLines(old, site.english(rest[0]), read(site.pagePath(language, rest[0])), relative(site.root, site.pagePath(language, rest[0])))}`)
    }
    case 'pairs': {
      return result(pairedTexts(site, language, rest))
    }
    case 'changes': {
      const commit = rest[0] ?? 'HEAD'
      if (spawnSync('git', [
        'rev-parse',
        '--verify',
        '--quiet',
        `${commit}^{commit}`,
      ], { cwd: site.root }).status !== 0) {
        return result(`Git has no commit ${JSON.stringify(commit)}`, 2)
      }
      return result(changedTexts(site, language, commit) ?? `No text of ${language} differs from ${commit}.`)
    }
    case 'stamp': {
      const errors = rest.flatMap((page) => {
        const found = translatedPageErrors(site, language, page)
        const path = site.pagePath(language, page)
        if (!found.length)
          writeFileSync(path, stampPage(read(path), blobId(site.english(page))))
        return found
      })
      return errors.length
        ? result(print(errors), 1)
        : result(`${rest.length} pages recorded.`)
    }
    case 'strings': {
      const catalog = catalogOf(site, language)
      return result(JSON.stringify(Object.fromEntries([
        ...site.strings.keys(),
      ].filter(english => !catalog.has(english)).map(english => [english, ''])), null, 2))
    }
    case 'add-strings': {
      const added = Object.entries(JSON.parse(read(resolve(rest[0]))))
      const errors = added.flatMap(([english, translated]) => {
        const messages = site.strings.has(english)
          ? stringErrors(english, translated, language, site.glossary, {
              isPrompt: site.prompts.has(english),
            })
          : ['this is no English text of the site']
        return messages.map(message => ({
          file: JSON.stringify(english),
          message,
        }))
      })
      if (errors.length)
        return result(`${print(errors)}\n\nNothing was written.`, 1)
      const entries = new Map([
        ...catalogOf(site, language),
        ...added,
      ])
      mkdirSync(dirname(site.catalogPath(language)), { recursive: true })
      writeFileSync(site.catalogPath(language), formatCatalog(site.strings, entries))
      return result(`${added.length} texts added to site/i18n/${language}.yaml.`)
    }
    default:
      return result(USAGE, command
        ? 2
        : 0)
  }
}

if (import.meta.main) {
  const { out, status } = run(process.argv.slice(2), loadSite())
  process.stdout.write(`${out}\n`)
  process.exitCode = status
}
