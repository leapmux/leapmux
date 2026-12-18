import type { NumberedFileLine, ReadFileResult } from '../../../model/readFileResult'
import type { SearchMatch, SearchResult } from '../../../model/searchResult'
import type { ToolResultByKind } from '../../../model/tools'
import type { ACPToolFacts } from '../../acp/extractors/toolCall'
import type { ImageResultSource } from '~/lib/imageBlocks'
import { DEVIN_STORED_IMAGE, DEVIN_STORED_RESULT, DEVIN_SUPPLEMENT, DEVIN_TERMINAL_EXIT } from '~/generated/contracts/devin-protocol'
import { isObject, pickObject, pickString } from '~/lib/jsonPick'
import { searchOutputMode } from '../../../model/searchOutputMode'
import { acpSupplementRawOutput } from '../../acp/toolSupplement'

/**
 * The text that the model read as the result of one call, or undefined when the Worker has not read it yet.
 *
 * The closing update of a call states a summary, such as `3 lines`. The Worker adds the text from the session store of
 * Devin a moment later.
 */
export function devinStoredText(facts: ACPToolFacts): string | undefined {
  const content = acpSupplementRawOutput(facts.extra)?.[DEVIN_STORED_RESULT.Content]
  return typeof content === 'string' && content !== ''
    ? content
    : undefined
}

/** The pictures that one call loaded. Only the session store holds them. */
export function devinStoredImages(facts: ACPToolFacts, filePath: string | undefined): ImageResultSource[] {
  const images = acpSupplementRawOutput(facts.extra)?.[DEVIN_STORED_RESULT.Images]
  if (!Array.isArray(images))
    return []
  return images.filter(isObject).flatMap((image) => {
    const data = pickString(image, DEVIN_STORED_IMAGE.Data)
    const mimeType = pickString(image, DEVIN_STORED_IMAGE.MimeType)
    return data && mimeType.startsWith('image/')
      ? [
          {
            data,
            mimeType,
            ...(filePath
              ? { filePath }
              : {}),
          },
        ]
      : []
  })
}

const FILE_VIEW = /^<file-view [^\n]*>\n([\s\S]*)<\/file-view>\s*$/
const FILE_VIEW_LINE = /^\s*(\d+)\|(.*)$/

/**
 * The file that a read returned.
 *
 * Devin numbers each line as `  2|text` inside one `<file-view>` block. An empty file has a block with one blank line. A text
 * of another form, such as a notebook, stays as it is.
 */
export function devinFileView(text: string): ReadFileResult {
  const body = FILE_VIEW.exec(text)?.[1]
  if (body === undefined)
    return { lines: null, fallbackContent: text }
  if (body.trim() === '')
    return { lines: [], fallbackContent: '' }
  const lines: NumberedFileLine[] = []
  for (const line of body.replace(/\n$/, '').split('\n')) {
    const match = FILE_VIEW_LINE.exec(line)
    if (match?.[1] === undefined || match[2] === undefined)
      return { lines: null, fallbackContent: text }
    lines.push({
      num: Number.parseInt(match[1], 10),
      text: match[2],
    })
  }
  return { lines, fallbackContent: text }
}

const GREP_MATCHES = /^Found (\d+) match\(es\)( \(limited by max_results\))? for pattern /
const GREP_FILES = /^Found \d+ file\(s\) with matches for pattern /
const GREP_NOTHING = /^No matches found for pattern /
const GREP_FILE_HEADING = /^-- \d+ matches in (.+)$/
const GREP_FILE_ENTRY = /^(.+) \(\d+ matches at lines: [\d, ]+\)$/
/** A line of the match, with the mark `>` when the search also printed the lines around it. */
const GREP_LINE = /^([ >]?)\s*(\d+)\|(.*)$/

/**
 * The matches that one `grep` returned, or null for a text of another form.
 *
 * Devin prints each file under a heading, and the output mode decides what follows: the lines, the list of the files, or the
 * count alone.
 */
export function devinGrepResult(text: string, outputMode: unknown): SearchResult | null {
  const [heading = '', ...rest] = text.trimEnd().split('\n')
  const mode = searchOutputMode(outputMode)
  const base = {
    content: '',
    truncated: false,
    fallbackContent: text,
    ...(mode !== undefined
      ? { mode }
      : {}),
  }
  if (GREP_NOTHING.test(heading)) {
    return {
      ...base,
      filenames: [],
      numFiles: 0,
      numLines: 0,
      empty: true,
    }
  }

  if (GREP_FILES.test(heading)) {
    const filenames = rest.flatMap(line => GREP_FILE_ENTRY.exec(line)?.[1] ?? [])
    return {
      ...base,
      filenames,
      numFiles: filenames.length,
      numLines: 0,
      empty: false,
    }
  }

  const found = GREP_MATCHES.exec(heading)
  if (!found)
    return null
  const matchCount = Number.parseInt(found[1] ?? '', 10)
  const filenames: string[] = []
  const lines: SearchMatch[] = []
  // With lines of context, only the lines with the mark matched.
  const marked = rest.some(line => line.startsWith('>'))
  for (const line of rest) {
    const file = GREP_FILE_HEADING.exec(line)?.[1]
    if (file !== undefined) {
      filenames.push(file)
      continue
    }
    const match = GREP_LINE.exec(line)
    const filePath = filenames.at(-1)
    if (match?.[2] === undefined || match[3] === undefined || filePath === undefined || (marked && match[1] !== '>'))
      continue
    lines.push({
      filePath,
      lineNumber: Number.parseInt(match[2], 10),
      text: match[3],
    })
  }
  return {
    ...base,
    filenames,
    lines,
    content: rest.join('\n'),
    numFiles: filenames.length,
    numLines: lines.length,
    matchCount,
    truncated: found[2] !== undefined,
    empty: false,
  }
}

/** The sentence of a file search that found nothing. */
const GLOB_NOTHING = 'No files found'

/** The files that one `find_file_by_name` returned, one path for each line. */
export function devinGlobResult(text: string): SearchResult {
  const body = text.trim()
  const filenames = body === GLOB_NOTHING
    ? []
    : body.split('\n').map(line => line.trim()).filter(Boolean)
  return {
    filenames,
    content: '',
    numFiles: filenames.length,
    numLines: 0,
    truncated: false,
    fallbackContent: text,
    empty: filenames.length === 0,
  }
}

/** The heading that repeats the query above the results of a web search. */
const WEB_SEARCH_HEADING = /^# Web Search Results for [^\n]*\n+/
const WEB_SEARCH_ENTRY = /^## \d+\. (.*)\nURL: (\S+)$/gm

/** The pages that one web search found, and the text that the model read about them. */
export function devinWebSearchResult(text: string, urls: readonly string[]): ToolResultByKind['web_search'] {
  const links = [
    ...text.matchAll(WEB_SEARCH_ENTRY),
  ].map(([, title = '', url = '']) => ({ title: title.trim() || url, url }))
  return {
    links: links.length > 0
      ? links
      : urls.map(url => ({ title: url, url })),
    summary: text.replace(WEB_SEARCH_HEADING, '').trim(),
  }
}

/**
 * How one command ended, from the exit that an earlier update of the call stated.
 *
 * The Worker keeps that exit beside the row, because the closing update omits it.
 */
export function devinCommandExit(facts: ACPToolFacts): { exitCode: number } | { signal: string } | undefined {
  const exit = pickObject(facts.extra, DEVIN_SUPPLEMENT.TerminalExit)
  const exitCode = exit?.[DEVIN_TERMINAL_EXIT.ExitCode]
  if (typeof exitCode === 'number' && Number.isSafeInteger(exitCode))
    return { exitCode }
  const signal = pickString(exit, DEVIN_TERMINAL_EXIT.Signal)
  return signal
    ? { signal }
    : undefined
}

/** The text that Devin shows in place of the output of a command that printed nothing. */
const SILENT_COMMAND = /^Exited with code -?\d+$/

/** The output of one command, or `''` for a command that printed nothing. */
export function devinCommandOutput(text: string): string {
  return SILENT_COMMAND.test(text.trim())
    ? ''
    : text
}
