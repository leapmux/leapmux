import { Buffer } from 'node:buffer'
import { appendFileSync, mkdirSync } from 'node:fs'
import { isAbsolute, resolve } from 'node:path'
import { registerRootHelper, requireRenovate } from './renovate-engine.mjs'

const contentFields = [
  'header',
  'table',
  'warnings',
  'notes',
  'changelogs',
]
export const DETAIL_FIELDS = ['warnings', 'notes', 'changelogs']
export const COMMENT_MARKER = '<!-- leapmux-renovate-details:v1 part='

// GitHub stores each C0 control character except tab, line feed, and carriage return, and
// DEL, in caret notation: the ESC of a terminal color code reads back as "^[". A body that
// holds one never reads back as written, so the publisher rejects the comment. A terminal
// escape sequence only colors a build log in release notes, so the renderer removes it whole.
// The ECMA-48 forms, in order: a control sequence, a control string that BEL or ST ends, a
// sequence with intermediate bytes, and a sequence of one final byte.
// oxlint-disable-next-line no-control-regex
const TERMINAL_ESCAPE = /\x1B(?:\[[\x30-\x3F]*[\x20-\x2F]*[\x40-\x7E]|[\]PX^_][^\x07\x1B]*(?:\x07|\x1B\\)|[\x20-\x2F]+[\x30-\x7E]|[\x30-\x7E])/g
// oxlint-disable-next-line no-control-regex
const CONTROL_CHARACTER = /[\x00-\x08\v\f\x0E-\x1F\x7F]/g

/** Return the text as GitHub stores it unchanged: no control character, and LF line endings. */
function storableText(text) {
  return text.toWellFormed().replace(TERMINAL_ESCAPE, '').replace(/\r\n?/g, '\n').replace(CONTROL_CHARACTER, '')
}

export function validateDetailRecord(record) {
  if (!record || record.version !== 1 || record.repository !== 'leapmux/leapmux'
    || typeof record.branchName !== 'string' || record.branchName.length > 240
    || !/^renovate\/[a-z0-9][a-z0-9./_-]*$/.test(record.branchName) || record.branchName.includes('..')
    || record.branchName.includes('//') || /[/.]$/.test(record.branchName)) {
    throw new Error('PR details require a Renovate branch in leapmux/leapmux.')
  }
  for (const field of DETAIL_FIELDS) {
    if (typeof record[field] !== 'string')
      throw new TypeError(`PR details require a string ${field} field.`)
  }
  return record
}

/** Capture the renderer's complete fragments before GitHub truncates the PR body. */
export function configureDetailsCapture(trusted, template, { write = record => appendFileSync(resolve(trusted, '.tmp/renovate-pr-details.jsonl'), `${JSON.stringify(record)}\n`) } = {}) {
  if (!isAbsolute(trusted) || typeof template !== 'string')
    throw new Error('PR detail capture requires an absolute trusted checkout and a body template.')
  // Renovate renders one body several times: first with the complete fragments, to measure
  // it, and then with `notes` and `changelogs` cut when the body exceeds the limit of the
  // platform. The publisher keeps the last record of a branch, so record only the first.
  let captured
  const rendersAgain = root => captured !== undefined
    && ['header', 'table', 'warnings'].every(field => root[field] === captured[field])
    && ['notes', 'changelogs'].every(field => root[field].length <= captured[field].length)
  const dispose = registerRootHelper('leapmuxPrDetails', {
    // Advisory notes are also compiled as templates. They must not invoke this writer.
    accepts: root => contentFields.every(field => Object.hasOwn(root ?? {}, field) && typeof root[field] === 'string'),
    rejection: 'PR details can only be captured from the PR body renderer.',
  }, (root) => {
    if (rendersAgain(root))
      return ''
    const identity = JSON.parse(root.header.trim())
    const record = validateDetailRecord({
      version: 1,
      repository: identity.repository,
      branchName: identity.branchName,
      ...Object.fromEntries(DETAIL_FIELDS.map(field => [field, root[field]])),
    })
    mkdirSync(resolve(trusted, '.tmp'), { recursive: true })
    write(record)
    captured = Object.fromEntries(contentFields.map(field => [field, root[field]]))
    return ''
  })
  return {
    prHeader: '{"repository":"leapmux/leapmux","branchName":{{{toJSON branchName}}} }',
    prBodyTemplate: `${template}\n{{{leapmuxPrDetails}}}`,
    dispose,
  }
}

function findDetailMarkup(text) {
  // Use Markdown source positions so examples and HTML comments cannot change the container stack.
  const { remark } = requireRenovate('remark')
  const tags = []
  const spans = []
  const visit = (node) => {
    const start = node.position.start.offset
    const end = node.position.end.offset
    if (node.type === 'html') {
      const source = text.slice(start, end)
      for (const match of source.matchAll(/<!--[\s\S]*?(?:-->|$)|<\/?([a-z][\w-]*)\b(?:[^"'<>]|"[^"]*"|'[^']*')*>/gi)) {
        if (['details', 'summary'].includes(match[1]?.toLowerCase())) {
          tags.push({
            start: start + match.index,
            end: start + match.index + match[0].length,
            kind: match[1].toLowerCase(),
            opening: !match[0].startsWith('</'),
          })
        }
      }
    }
    else if (node.type === 'code') {
      const source = text.slice(start, end)
      const marker = /^ {0,3}(`{3,}|~{3,})/.exec(source)?.[1]
      if (marker) {
        const newline = source.indexOf('\n')
        const openingEnd = newline < 0
          ? source.length
          : newline + 1
        const firstLine = source.slice(0, openingEnd).trimEnd()
        spans.push({
          start,
          end: start + openingEnd,
          kind: 'fence',
          opening: true,
          prefix: `${firstLine}\n`,
          suffix: `\n${marker}`,
        })
        const last = /(?:^|\n) {0,3}(`{3,}|~{3,})[ \t]*$/.exec(source)
        if (last && last.index >= firstLine.length && last[1][0] === marker[0] && last[1].length >= marker.length) {
          spans.push({
            start: start + last.index + (source[last.index] === '\n'
              ? 1
              : 0),
            end,
            kind: 'fence',
            opening: false,
          })
        }
      }
    }
    for (const child of node.children ?? []) visit(child)
  }
  visit(remark().parse(text))
  for (let index = 0; index < tags.length; index++) {
    const tag = tags[index]
    if (tag.kind !== 'details')
      continue
    if (tag.opening) {
      const summary = tags[index + 1]
      let end = tag.end
      if (summary?.kind === 'summary' && summary.opening && !text.slice(tag.end, summary.start).trim()) {
        const closing = tags[index + 2]
        if (closing?.kind !== 'summary' || closing.opening)
          throw new Error('PR detail markup contains an incomplete summary.')
        end = closing.end
        index += 2
      }
      const header = text.slice(tag.start, end)
      const fallbackSummary = end === tag.end
        ? '\n<summary>More information</summary>'
        : ''
      spans.push({
        ...tag,
        end,
        prefix: `${header}${fallbackSummary}\n\n`,
        suffix: '\n\n</details>',
      })
    }
    else {
      spans.push(tag)
    }
  }
  spans.sort((a, b) => a.start - b.start)
  const stack = []
  for (const [index, span] of spans.entries()) {
    if (span.opening) {
      stack.push(index)
    }
    else {
      const opening = spans[stack.pop()]
      if (opening?.kind !== span.kind)
        throw new Error('PR detail markup contains an unmatched closing tag.')
      opening.closingIndex = index
    }
  }
  return spans
}

/** Split losslessly, and close and reopen Markdown containers within each comment's byte limit. */
export function splitDetailText(text, limit = 46000) {
  if (typeof text !== 'string' || !Number.isSafeInteger(limit) || limit < 100 || limit > 46000)
    throw new Error('Comment chunks require text and a byte limit from 100 through 46000.')
  const chunks = []
  const spans = findDetailMarkup(text)
  let containers = []
  let raw = ''
  let rawBytes = 0
  let prefix = ''
  const opening = () => containers.map(container => container.prefix).join('')
  const closing = (values = containers) => values.toReversed().map(container => container.suffix).join('')
  const flush = () => {
    if (!raw)
      return
    chunks.push({
      raw,
      prefix,
      suffix: closing(),
    })
    raw = ''
    rawBytes = 0
    prefix = opening()
  }
  const fits = (value, next = containers) => Buffer.byteLength(prefix) + rawBytes + Buffer.byteLength(value) + Buffer.byteLength(closing(next)) <= limit
  const appendMarkup = (value, next) => {
    if (!fits(value, next))
      flush()
    if (!fits(value, next))
      throw new Error('PR detail markup cannot fit in one comment without losing text.')
    raw += value
    rawBytes += Buffer.byteLength(value)
    containers = next
  }
  const appendText = (value) => {
    for (const line of value.match(/[^\n]*\n|[^\n]+$/g) ?? []) {
      if (raw && !fits(line))
        flush()
      for (const character of line) {
        if (!fits(character))
          flush()
        if (!fits(character))
          throw new Error('PR detail markup leaves no room for the next text character.')
        raw += character
        rawBytes += Buffer.byteLength(character)
      }
    }
  }
  let position = 0
  for (let index = 0; index < spans.length; index++) {
    const span = spans[index]
    appendText(text.slice(position, span.start))
    if (span.opening && span.closingIndex !== undefined) {
      const end = spans[span.closingIndex].end
      const complete = text.slice(span.start, end)
      // Keep a complete section or example intact when it fits in a fresh comment.
      if (fits(complete) || Buffer.byteLength(opening()) + Buffer.byteLength(complete) + Buffer.byteLength(closing()) <= limit) {
        appendMarkup(complete, containers)
        position = end
        index = span.closingIndex
        continue
      }
    }
    appendMarkup(text.slice(span.start, span.end), span.opening
      ? [...containers, span]
      : containers.slice(0, -1))
    position = span.end
  }
  appendText(text.slice(position))
  flush()
  return chunks
}

export function renderDetailComments(record) {
  validateDetailRecord(record)
  const text = DETAIL_FIELDS.map(field => storableText(record[field]).trim()).filter(Boolean).join('\n\n---\n\n')
  return splitDetailText(text).map((chunk, index, chunks) => {
    const part = chunks.length > 1
      ? ` (${index + 1}/${chunks.length})`
      : ''
    const body = `${COMMENT_MARKER}${index + 1} -->\n## Renovate update details${part}\n\n${chunk.prefix}${chunk.raw}${chunk.suffix}`
    if (Buffer.byteLength(body) > 50000)
      throw new Error('A PR detail comment exceeds the safe GitHub comment limit.')
    return body
  })
}

/** Separate the update table and details in a description from the previous template. */
export function partitionLegacyBody(body) {
  const headings = [
    ...body.matchAll(/^## (Motivation|Modifications|Result)[ \t]*$/gm),
  ]
  if (!headings.length && body.trimStart().startsWith('This PR contains the following updates:\n\n|'))
    return null
  if (headings.map(match => match[1]).join(',') !== 'Motivation,Modifications,Result')
    throw new Error('The existing PR must contain the three sections from the previous Renovate template.')
  const [motivation, modifications, result] = headings
  const motivationText = body.slice(motivation.index + motivation[0].length, modifications.index).trim()
  const resultText = '- Dependency changes remain subject to human review and required CI.'
  const tail = body.slice(result.index + result[0].length).trimStart()
  if (motivationText !== '- Keep dependencies current and address reported vulnerabilities.'
    || (tail !== resultText && !tail.startsWith(`${resultText}\n`))) {
    throw new Error('The existing PR text differs from the previous Renovate template.')
  }
  const table = body.slice(modifications.index + modifications[0].length, result.index).trim()
  const prefix = body.slice(0, motivation.index).trim()
  const suffix = tail.slice(resultText.length).trim()
  const debug = suffix.match(/<!--renovate-debug:[\s\S]*?-->/g) ?? []
  const details = suffix.replace(/<!--renovate-debug:[\s\S]*?-->/g, '').trim()
  return {
    body: `${table}${debug.length
      ? `\n${debug.join('\n')}`
      : ''}\n`,
    details: [prefix, details].filter(Boolean).join('\n\n'),
  }
}
