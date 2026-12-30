import type { PathFlavor } from '~/lib/paths'
import { join, sep, trimLastSegment } from '~/lib/paths'
import { untrackedDirBasePath } from '~/stores/repoGit'

export interface MatchSpan {
  start: number
  end: number
}

/**
 * Find every non-overlapping case-insensitive literal substring match of `query`
 * inside `text`. Treats regex and glob metacharacters (`[`, `]`, `*`, `?`, `+`)
 * as plain characters.
 */
export function findSubstringSpans(text: string, query: string): MatchSpan[] {
  const needle = query.trim().toLowerCase()
  if (!needle)
    return []
  const haystack = text.toLowerCase()
  const spans: MatchSpan[] = []
  let from = 0
  while (from <= haystack.length - needle.length) {
    const idx = haystack.indexOf(needle, from)
    if (idx < 0)
      break
    spans.push({ start: idx, end: idx + needle.length })
    from = idx + needle.length
  }
  return spans
}

/**
 * Split `text` into alternating plain and matched segments for highlighting.
 * Returns a single unhighlighted segment when `query` is blank or absent.
 */
export function splitHighlightSegments(text: string, query: string): { text: string, matched: boolean }[] {
  const spans = findSubstringSpans(text, query)
  if (spans.length === 0)
    return [{ text, matched: false }]
  const segments: { text: string, matched: boolean }[] = []
  let cursor = 0
  for (const span of spans) {
    if (span.start > cursor)
      segments.push({ text: text.slice(cursor, span.start), matched: false })
    segments.push({ text: text.slice(span.start, span.end), matched: true })
    cursor = span.end
  }
  if (cursor < text.length)
    segments.push({ text: text.slice(cursor), matched: false })
  return segments
}

/**
 * Case-insensitive literal substring filter over entries carrying a `path`.
 * Returns `entries` unchanged when `query` is blank.
 */
export function filterFiles<T extends { path: string }>(entries: readonly T[], query: string): readonly T[] {
  const needle = query.trim().toLowerCase()
  if (!needle)
    return entries
  return entries.filter(entry => entry.path.toLowerCase().includes(needle))
}

/**
 * Build the set of absolute ancestor directory paths under `root` needed to
 * display every matched relative path inside `DirectoryTree`.
 */
export function buildMatchingAncestorPaths(
  relativePaths: readonly string[],
  root: string,
  flavor: PathFlavor,
): Set<string> {
  const ancestors = new Set<string>()
  if (!root || relativePaths.length === 0)
    return ancestors
  const s = sep(flavor)
  for (const raw of relativePaths) {
    const rel = untrackedDirBasePath(raw)
    if (!rel)
      continue
    let dir = trimLastSegment(join([root, rel], flavor), s)
    while (dir && dir !== root && !ancestors.has(dir)) {
      ancestors.add(dir)
      dir = trimLastSegment(dir, s)
    }
  }
  return ancestors
}
