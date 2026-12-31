import type { CompletionItem, CompletionMatch, CompletionSourceResult } from '../types'
import type { CharacterDataset, EntityDataset, UnicodeNamesDataset } from '../unicodeLoader'
import { KEY_COMPLETION_ENTITY_FRECENCY } from '~/lib/browserStorage'
import { showHiddenInCode } from '~/lib/hiddenCharacters'
import { frecencyBoost, readFrecency, recentByUsage, recordUsage } from '../frecency'
import { fuzzyRank } from '../fuzzyRank'
import { loadEntityDataset, loadUnicodeNamesDataset, peekEntityDataset } from '../unicodeLoader'

export function recordEntityUsage(key: string, now = Date.now()): void {
  recordUsage(KEY_COMPLETION_ENTITY_FRECENCY, key, now)
}

export function formatCodepoint(cp: number): string {
  return `U+${cp.toString(16).toUpperCase().padStart(4, '0')}`
}

export function characterPreview(text: string): string {
  return showHiddenInCode(text).replaceAll('\t', '\\t').replaceAll('\n', '\\n')
}

// Extending a query can only remove subsequences. Retain all candidates
// for the last query, including those outside the displayed results.
type Entries = UnicodeNamesDataset['entries']
const previousSearch = new WeakMap<UnicodeNamesDataset, { query: string, entries: Entries }>()

function unicodeCandidates(dataset: UnicodeNamesDataset, query: string): Entries {
  const last = previousSearch.get(dataset)
  const source = last && query.startsWith(last.query) ? last.entries : dataset.entries
  const entries = source.filter(([, name]) => {
    let start = 0
    for (let i = 0; i < query.length; i++) {
      const position = name.indexOf(query[i]!, start)
      if (position < 0)
        return false
      start = position + 1
    }
    return true
  })
  previousSearch.set(dataset, { query, entries })
  return entries
}

function parseDirectCodepoint(query: string): number | null {
  let cp: number | null = null
  if (/^U\+[0-9a-f]{1,6}$/i.test(query))
    cp = Number.parseInt(query.slice(2), 16)
  else if (/^#x[0-9a-f]{1,6}$/i.test(query))
    cp = Number.parseInt(query.slice(2), 16)
  else if (/^#[0-9]{1,7}$/.test(query))
    cp = Number.parseInt(query.slice(1), 10)

  if (cp === null || !Number.isFinite(cp) || cp < 0x20 || cp > 0x10FFFF || (cp >= 0xD800 && cp <= 0xDFFF))
    return null
  return cp
}

/**
 * Resolve an exact visible HTML5 entity for closing-delimiter auto-replace (`&middot;` -> `·`).
 * Returns `null` for invisible/BiDi entities (`&nbsp;`, `&rlm;`, `&zwj;`, etc.) so they
 * ALWAYS require explicit popup selection.
 */
export function resolveExactVisibleEntitySync(name: string): string | null {
  const dataset = peekEntityDataset()
  if (!dataset)
    return null
  const idx = dataset.byName[name]
  if (idx === undefined)
    return null
  const rec = dataset.records[idx]
  if (!rec || characterPreview(rec.c) !== rec.c)
    return null
  return rec.c
}

const MAX_CHARACTER_RESULTS = 24
const TIER2_FALLBACK_THRESHOLD = 8

function characterMatches(entityDataset: EntityDataset, query: string, directCp = parseDirectCodepoint(query)) {
  const results: Array<{ item: CompletionItem, score: number }> = []

  // 0. Direct codepoint syntax (`&U+2192`, `&#x2192`, `&#8594`).
  if (directCp !== null) {
    const ch = String.fromCodePoint(directCp)
    const hex = formatCodepoint(directCp)
    const visible = characterPreview(ch)
    const isInvisible = visible !== ch
    results.push({
      score: 20000,
      item: {
        id: `char:cp:${hex}`,
        trigger: 'character',
        label: hex,
        detail: isInvisible ? `Invisible character (${visible})` : `Unicode code point ${hex}`,
        badge: isInvisible ? 'Invisible' : hex,
        iconKind: 'character',
        glyph: isInvisible ? visible : ch,
        insertText: ch,
        invisibleOrBidi: isInvisible,
        score: 20000,
      },
    })
  }

  // 1. Tier-1 WHATWG HTML5 named entities + curated keyboard/symbol aliases.
  const frecency = readFrecency(KEY_COMPLETION_ENTITY_FRECENCY)
  const now = Date.now()
  const seenCodepoints = new Set<number>()
  if (directCp !== null)
    seenCodepoints.add(directCp)

  for (let i = 0; i < entityDataset.records.length; i++) {
    const rec = entityDataset.records[i]!
    const nameRank = fuzzyRank(query, rec.n)
    const unicodeRank = rec.u ? fuzzyRank(query, rec.u) : null
    if (!nameRank && !unicodeRank)
      continue

    const baseScore = nameRank
      ? nameRank.score + 600
      : unicodeRank!.score
    const totalScore = baseScore + frecencyBoost(frecency[rec.n], now)
    const hex = formatCodepoint(rec.cp)
    const glyph = characterPreview(rec.c)
    const isInvisible = glyph !== rec.c

    seenCodepoints.add(rec.cp)
    results.push({
      score: totalScore,
      item: {
        id: `char:entity:${rec.n}`,
        trigger: 'character',
        label: `&${rec.n};`,
        detail: rec.u || hex,
        badge: isInvisible ? 'Invisible' : hex,
        iconKind: 'character',
        glyph,
        insertText: rec.c,
        invisibleOrBidi: isInvisible,
        score: totalScore,
        matchIndices: nameRank?.indices,
      },
    })
  }

  return { results, seenCodepoints, directCp, frecency, now }
}

function addUnicodeMatches(
  matches: ReturnType<typeof characterMatches>,
  unicodeDataset: UnicodeNamesDataset,
  query: string,
  limit: number,
) {
  const { results, seenCodepoints, frecency, now } = matches
  const tier2Matches: Array<{ cp: number, name: string, score: number }> = []
  const qUpper = query.toUpperCase()
  const suffix = /-([A-F0-9]{4,6})$/.exec(qUpper)
  if (suffix) {
    const cp = Number.parseInt(suffix[1]!, 16)
    for (const [first, last, prefix] of unicodeDataset.ranges) {
      const name = prefix + cp.toString(16).toUpperCase()
      if (cp >= first && cp <= last && name.includes(qUpper))
        tier2Matches.push({ cp, name, score: 10000 })
    }
  }
  for (const [cp, name] of unicodeCandidates(unicodeDataset, qUpper.trim())) {
    if (seenCodepoints.has(cp))
      continue
    if (name === qUpper) {
      tier2Matches.push({ cp, name, score: 10000 })
    }
    else if (name.includes(qUpper)) {
      const idx = name.indexOf(qUpper)
      tier2Matches.push({ cp, name, score: 1500 - idx * 3 - name.length })
    }
    else if (tier2Matches.length < limit) {
      const rank = fuzzyRank(qUpper, name)
      if (rank)
        tier2Matches.push({ cp, name, score: rank.score })
    }
  }
  const boosts = new Map<number, number>()
  for (const [key, entry] of Object.entries(frecency)) {
    const cp = parseDirectCodepoint(key)
    if (cp !== null)
      boosts.set(cp, frecencyBoost(entry, now))
  }
  for (const entry of tier2Matches)
    entry.score += boosts.get(entry.cp) ?? 0
  tier2Matches.sort((a, b) => b.score - a.score || a.cp - b.cp)
  for (const entry of tier2Matches.slice(0, limit)) {
    const ch = String.fromCodePoint(entry.cp)
    const hex = formatCodepoint(entry.cp)
    const visible = characterPreview(ch)
    const isInvisible = visible !== ch
    results.push({
      score: entry.score,
      item: {
        id: `char:ucd:${hex}`,
        trigger: 'character',
        label: entry.name.toLowerCase(),
        detail: hex,
        badge: isInvisible ? 'Invisible' : hex,
        iconKind: 'character',
        glyph: isInvisible ? visible : ch,
        insertText: ch,
        invisibleOrBidi: isInvisible,
        score: entry.score,
      },
    })
  }
}

function rankedItems(matches: ReturnType<typeof characterMatches>) {
  return matches.results.sort((a, b) => b.score - a.score || a.item.label.localeCompare(b.item.label))
}

export function recentCharacters(dataset: CharacterDataset): string[] {
  return recentByUsage(KEY_COMPLETION_ENTITY_FRECENCY, (code) => {
    const cp = parseDirectCodepoint(code)
    return cp === null
      ? dataset.entities.records[dataset.entities.byName[code]!]?.c
      : String.fromCodePoint(cp)
  })
}

export function describeCharacter(dataset: CharacterDataset, text: string) {
  const codes = Array.from(text, c => c.codePointAt(0)!)
  const code = codes.map(formatCodepoint).join(' ')
  const entity = dataset.primaryEntity.get(text)
  const label = codes.map((cp) => {
    const name = dataset.byCodepoint.get(cp)
    if (name)
      return name
    const range = dataset.names.ranges.find(([start, end]) => cp >= start && cp <= end)
    return range ? range[2] + cp.toString(16).toUpperCase() : formatCodepoint(cp)
  }).join(' + ')
  const visible = characterPreview(text)
  return {
    text,
    label,
    invisible: text === ' ' || visible !== text,
    detail: entity ? `${code}  &${entity};` : code,
    usageKey: entity ?? code,
  }
}

export function searchCharacters(dataset: CharacterDataset, input: string, limit: number): string[] {
  const raw = input.trim()
  const query = raw.replace(/^&|;$/g, '')
  if (!query || limit <= 0)
    return []
  // A bare hex string such as "face" can also be part of a Unicode name.
  const bareHex = /^[0-9a-f]{4,6}$/i.test(raw)
  const matches = characterMatches(dataset.entities, query, parseDirectCodepoint(bareHex ? `U+${raw}` : query))
  if (bareHex || matches.directCp === null)
    addUnicodeMatches(matches, dataset.names, query, limit)
  const glyphs = new Set<string>()
  for (const { item } of rankedItems(matches)) {
    glyphs.add(item.insertText)
    if (glyphs.size >= limit)
      break
  }
  return [...glyphs]
}

export async function resolveCharacterCompletions(
  match: CompletionMatch,
  signal?: AbortSignal,
): Promise<CompletionSourceResult> {
  const query = match.query
  const entities = await loadEntityDataset()
  if (signal?.aborted)
    return { items: [] }
  const matches = characterMatches(entities, query)
  // Inline completion loads the full name index only for sparse results.
  if (query.length >= 3 && matches.results.length < TIER2_FALLBACK_THRESHOLD && matches.directCp === null) {
    const names = await loadUnicodeNamesDataset()
    if (signal?.aborted)
      return { items: [] }
    addUnicodeMatches(matches, names, query, MAX_CHARACTER_RESULTS)
  }
  return { items: rankedItems(matches).slice(0, MAX_CHARACTER_RESULTS).map(r => r.item) }
}
