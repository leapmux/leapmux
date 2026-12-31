import type { PathFlavor } from '~/lib/paths'
import { join, sep, trimLastSegment } from '~/lib/paths'
import { untrackedDirBasePath } from '~/stores/repoGit'

/**
 * Split `text` into alternating plain and case-insensitive literal-matched
 * segments for highlighting. Treats regex and glob metacharacters (`[`, `]`,
 * `*`, `?`, `+`) as plain characters, and returns a single unhighlighted
 * segment when `query` is blank or matches nothing.
 */
export function splitHighlightSegments(text: string, query: string): { text: string, matched: boolean }[] {
  const needle = query.trim().toLowerCase()
  if (!needle)
    return [{ text, matched: false }]
  const haystack = text.toLowerCase()
  const segments: { text: string, matched: boolean }[] = []
  let cursor = 0
  while (cursor <= haystack.length - needle.length) {
    const idx = haystack.indexOf(needle, cursor)
    if (idx < 0)
      break
    if (idx > cursor)
      segments.push({ text: text.slice(cursor, idx), matched: false })
    segments.push({ text: text.slice(idx, idx + needle.length), matched: true })
    cursor = idx + needle.length
  }
  if (segments.length === 0)
    return [{ text, matched: false }]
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
