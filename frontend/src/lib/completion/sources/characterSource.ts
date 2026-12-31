import type { CompletionItem, CompletionMatch, CompletionSourceResult } from '../types'
import { KEY_COMPLETION_ENTITY_FRECENCY, localStorageGet, localStorageSet } from '~/lib/browserStorage'
import { showHiddenInCode } from '~/lib/hiddenCharacters'
import { fuzzyRank } from '../fuzzyRank'
import { loadEntityDataset, loadUnicodeNamesDataset, peekEntityDataset } from '../unicodeLoader'

interface FrecencyEntry {
  count: number
  lastUsed: number
}

type FrecencyMap = Record<string, FrecencyEntry>

const HALF_LIFE_MS = 14 * 24 * 60 * 60 * 1000
const MAX_FRECENCY_ENTRIES = 128

function readFrecency(): FrecencyMap {
  return localStorageGet<FrecencyMap>(KEY_COMPLETION_ENTITY_FRECENCY) ?? {}
}

export function recordEntityUsage(name: string, now = Date.now()): void {
  const map = { ...readFrecency() }
  const prev = map[name]
  const decayed = prev ? prev.count * 0.5 ** (Math.max(0, now - prev.lastUsed) / HALF_LIFE_MS) : 0
  map[name] = { count: decayed + 1, lastUsed: now }
  const entries = Object.entries(map)
  if (entries.length > MAX_FRECENCY_ENTRIES) {
    entries.sort((a, b) => b[1].lastUsed - a[1].lastUsed)
    localStorageSet(KEY_COMPLETION_ENTITY_FRECENCY, Object.fromEntries(entries.slice(0, MAX_FRECENCY_ENTRIES)))
  }
  else {
    localStorageSet(KEY_COMPLETION_ENTITY_FRECENCY, map)
  }
}

function frecencyBoost(entry: FrecencyEntry | undefined, now: number): number {
  if (!entry)
    return 0
  const decayed = entry.count * 0.5 ** (Math.max(0, now - entry.lastUsed) / HALF_LIFE_MS)
  return Math.min(2500, Math.round(decayed * 300))
}

function formatCodepoint(cp: number): string {
  return `U+${cp.toString(16).toUpperCase().padStart(4, '0')}`
}

function parseDirectCodepoint(query: string): number | null {
  let cp: number | null = null
  if (/^U\+[0-9a-fA-F]{1,6}$/.test(query))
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
  if (!rec || rec.inv)
    return null
  return rec.c
}

export async function resolveExactVisibleEntity(name: string): Promise<string | null> {
  const dataset = await loadEntityDataset()
  const idx = dataset.byName[name]
  if (idx === undefined)
    return null
  const rec = dataset.records[idx]
  if (!rec || rec.inv)
    return null
  return rec.c
}

const MAX_CHARACTER_RESULTS = 24
const TIER2_FALLBACK_THRESHOLD = 8

export async function resolveCharacterCompletions(
  match: CompletionMatch,
): Promise<CompletionSourceResult> {
  const query = match.query
  const results: Array<{ item: CompletionItem, score: number }> = []

  // 0. Direct codepoint syntax (`&U+2192`, `&#x2192`, `&#8594`).
  const directCp = parseDirectCodepoint(query)
  if (directCp !== null) {
    const ch = String.fromCodePoint(directCp)
    const hex = formatCodepoint(directCp)
    const visible = showHiddenInCode(ch)
    const isInvisible = visible !== ch
    results.push({
      score: 20000,
      item: {
        id: `char:cp:${hex}`,
        trigger: 'character',
        label: hex,
        detail: isInvisible ? `Invisible character (${visible})` : `Unicode code point ${hex}`,
        badge: hex,
        iconKind: 'character',
        glyph: isInvisible ? visible : ch,
        insertText: ch,
        invisibleOrBidi: isInvisible,
        score: 20000,
      },
    })
  }

  // 1. Tier-1 WHATWG HTML5 named entities + curated keyboard/symbol aliases.
  const entityDataset = await loadEntityDataset()
  const frecency = readFrecency()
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
    const glyph = rec.inv ? showHiddenInCode(rec.c) : rec.c

    seenCodepoints.add(rec.cp)
    results.push({
      score: totalScore,
      item: {
        id: `char:entity:${rec.n}`,
        trigger: 'character',
        label: `&${rec.n};`,
        detail: rec.u || hex,
        badge: rec.inv ? 'Invisible' : hex,
        iconKind: 'character',
        glyph,
        insertText: rec.c,
        invisibleOrBidi: Boolean(rec.inv),
        score: totalScore,
        matchIndices: nameRank?.indices,
      },
    })
  }

  // 2. Tier-2 lazy fallback: full Unicode 16.0.0 DerivedName search when query >= 3 chars and Tier-1 is sparse.
  if (query.length >= 3 && results.length < TIER2_FALLBACK_THRESHOLD && directCp === null) {
    const unicodeDataset = await loadUnicodeNamesDataset()
    const tier2Matches: Array<{ cp: number, name: string, score: number }> = []
    const qUpper = query.toUpperCase()
    for (const [cp, name] of unicodeDataset.entries) {
      if (seenCodepoints.has(cp))
        continue
      // Fast substring pre-filter before full fuzzy scoring over 45k entries.
      if (name.includes(qUpper)) {
        const idx = name.indexOf(qUpper)
        tier2Matches.push({ cp, name, score: 1500 - idx * 3 - name.length })
      }
      else if (tier2Matches.length < MAX_CHARACTER_RESULTS) {
        const rank = fuzzyRank(qUpper, name)
        if (rank)
          tier2Matches.push({ cp, name, score: rank.score })
      }
    }
    tier2Matches.sort((a, b) => b.score - a.score || a.cp - b.cp)
    for (const entry of tier2Matches.slice(0, MAX_CHARACTER_RESULTS)) {
      const ch = String.fromCodePoint(entry.cp)
      const hex = formatCodepoint(entry.cp)
      const visible = showHiddenInCode(ch)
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

  results.sort((a, b) => b.score - a.score || a.item.label.localeCompare(b.item.label))

  return {
    items: results.slice(0, MAX_CHARACTER_RESULTS).map(r => r.item),
  }
}
