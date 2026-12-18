import type { FileEditDiff } from '../../../model/fileEditDiff'
import type { NumberedFileLine, ReadFileResult } from '../../../model/readFileResult'
import type { SearchMatch, SearchResult } from '../../../model/searchResult'
import type { HermesToolAnswer } from '../toolAnswer'
import { isObject, pickNumber, pickString } from '~/lib/jsonPick'
import { fileEditDiffFromUnifiedPatch } from '../../../model/fileEditDiff'

const NUMBERED_LINE = /^(\d+)\|(.*)$/

/** The lines of `1|text` rows. A text with any other row is no numbered file. */
function numberedLines(content: string): NumberedFileLine[] | null {
  const rows = content.split('\n')
  if (rows.at(-1) === '')
    rows.pop()
  const lines = rows.map((row) => {
    const match = NUMBERED_LINE.exec(row)
    return match
      ? {
          num: Number(match[1]),
          text: match[2] ?? '',
        }
      : null
  })
  return lines.length > 0 && lines.every(line => line !== null)
    ? lines
    : null
}

/** The lines of a file, or the entries of a directory. */
export function hermesReadResult(answer: HermesToolAnswer): ReadFileResult {
  const value = answer.value
  if (!value)
    return { lines: null, fallbackContent: answer.text }
  const content = pickString(value, 'content')
  const hint = pickString(value, 'hint')
  return {
    lines: value.is_directory === true
      ? null
      : numberedLines(content),
    fallbackContent: content,
    ...(hint
      ? {
          trailing: [
            { label: 'Hint', text: hint },
          ],
        }
      : {}),
  }
}

/** The edit that Hermes applied, from the unified diff of its answer. */
export function hermesAppliedPatch(answer: HermesToolAnswer, requested: readonly FileEditDiff[]): FileEditDiff[] | null {
  const path = pickString(answer.value, 'resolved_path') || (requested[0]?.filePath ?? '')
  const applied = path
    ? fileEditDiffFromUnifiedPatch(path, pickString(answer.value, 'diff'))
    : null
  return applied
    ? [applied]
    : null
}

function searchResult(answer: HermesToolAnswer, facts: Pick<SearchResult, 'filenames'> & Partial<SearchResult>): SearchResult {
  const matchCount = pickNumber(answer.value, 'total_count', undefined)
  const listed = facts.lines?.length ?? facts.filenames.length
  return {
    content: '',
    numFiles: facts.filenames.length,
    numLines: facts.lines?.length ?? 0,
    ...(matchCount !== undefined
      ? { matchCount }
      : {}),
    truncated: answer.value?.truncated === true || (matchCount !== undefined && matchCount > listed && facts.mode !== 'count'),
    fallbackContent: answer.text,
    empty: listed === 0,
    ...facts,
  }
}

/** The matches, the files or the counts of `search_files`, whichever the call asked for. */
export function hermesSearchResult(answer: HermesToolAnswer): SearchResult | null {
  const value = answer.value
  if (!value)
    return null
  if (Array.isArray(value.matches)) {
    const lines: SearchMatch[] = value.matches.filter(isObject).flatMap((match) => {
      const filePath = pickString(match, 'path')
      const lineNumber = pickNumber(match, 'line', undefined)
      return filePath
        ? [
            {
              filePath,
              ...(lineNumber !== undefined
                ? { lineNumber }
                : {}),
              text: pickString(match, 'content'),
            },
          ]
        : []
    })
    return searchResult(answer, {
      filenames: [
        ...new Set(lines.map(line => line.filePath)),
      ],
      lines,
      mode: 'content',
    })
  }
  if (Array.isArray(value.files)) {
    const filenames = value.files.filter((file): file is string => typeof file === 'string' && file !== '')
    return searchResult(answer, { filenames, mode: 'files_with_matches' })
  }
  if (isObject(value.counts)) {
    const counts = Object.entries(value.counts)
    return searchResult(answer, {
      filenames: counts.map(([path]) => path),
      content: counts.map(([path, count]) => `${path}: ${String(count)}`).join('\n'),
      mode: 'count',
    })
  }
  // An empty search states a count and no list.
  return value.total_count === 0
    ? searchResult(answer, { filenames: [] })
    : null
}

/** A search over a corpus that is not the file tree. Each match is one line of text. */
function corpusResult(answer: HermesToolAnswer, lines: string[]): SearchResult {
  return {
    filenames: [],
    content: lines.join('\n'),
    numFiles: 0,
    numLines: lines.length,
    matchCount: lines.length,
    truncated: false,
    fallbackContent: answer.text,
    empty: lines.length === 0,
  }
}

/** The past conversations that `session_search` found. */
export function hermesSessionSearchResult(answer: HermesToolAnswer): SearchResult | null {
  const results = answer.value?.results
  return Array.isArray(results)
    ? corpusResult(answer, results.filter(isObject).map((result) => {
        const title = pickString(result, 'title') || pickString(result, 'session_id')
        const when = pickString(result, 'when')
        const snippet = pickString(result, 'snippet').replace(/\s+/g, ' ').trim()
        return [when, title, snippet].filter(Boolean).join(' · ')
      }))
    : null
}

/** The tools that `tool_search` found, or that `tool_describe` described. */
export function hermesToolSearchResult(answer: HermesToolAnswer): SearchResult | null {
  const value = answer.value
  if (isObject(value?.tools))
    return corpusResult(answer, Object.keys(value.tools))
  if (!Array.isArray(value?.results))
    return null
  const names = value.results.filter(isObject).flatMap(result => Array.isArray(result.matches)
    ? result.matches.filter((name): name is string => typeof name === 'string')
    : [])
  return corpusResult(answer, [
    ...new Set(names),
  ])
}
