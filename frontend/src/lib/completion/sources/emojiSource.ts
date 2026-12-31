import type { CompletionItem, CompletionMatch, CompletionSourceResult } from '../types'
import type { EmojiRecord } from '~/generated/unicode/emojiData'
import { KEY_COMPLETION_EMOJI_FRECENCY, localStorageGet, localStorageSet } from '~/lib/browserStorage'
import { fuzzyRank } from '../fuzzyRank'
import { loadEmojiDataset, peekEmojiDataset } from '../unicodeLoader'

interface FrecencyEntry {
  count: number
  lastUsed: number
}

type FrecencyMap = Record<string, FrecencyEntry>

const HALF_LIFE_MS = 14 * 24 * 60 * 60 * 1000
const MAX_FRECENCY_ENTRIES = 128

function readFrecency(): FrecencyMap {
  return localStorageGet<FrecencyMap>(KEY_COMPLETION_EMOJI_FRECENCY) ?? {}
}

export function recordEmojiUsage(shortcode: string, now = Date.now()): void {
  const key = shortcode.toLowerCase()
  const map = { ...readFrecency() }
  const prev = map[key]
  const decayed = prev ? prev.count * 0.5 ** (Math.max(0, now - prev.lastUsed) / HALF_LIFE_MS) : 0
  map[key] = { count: decayed + 1, lastUsed: now }

  const entries = Object.entries(map)
  if (entries.length > MAX_FRECENCY_ENTRIES) {
    entries.sort((a, b) => b[1].lastUsed - a[1].lastUsed)
    localStorageSet(KEY_COMPLETION_EMOJI_FRECENCY, Object.fromEntries(entries.slice(0, MAX_FRECENCY_ENTRIES)))
  }
  else {
    localStorageSet(KEY_COMPLETION_EMOJI_FRECENCY, map)
  }
}

function frecencyBoost(entry: FrecencyEntry | undefined, now: number): number {
  if (!entry)
    return 0
  const decayed = entry.count * 0.5 ** (Math.max(0, now - entry.lastUsed) / HALF_LIFE_MS)
  return Math.min(2500, Math.round(decayed * 300))
}

export function applyEmojiSkinTone(record: EmojiRecord, skinTone: number): string {
  if (skinTone >= 1 && skinTone <= 5 && record.t && record.t[skinTone - 1])
    return record.t[skinTone - 1]!
  return record.e
}

/**
 * Synchronously resolve an exact `:shortcode:` for closing-delimiter auto-replace
 * when the emoji chunk is already loaded; returns `null` if unknown or unloaded.
 */
export function resolveExactEmojiShortcodeSync(shortcode: string, skinTone = 0): string | null {
  const dataset = peekEmojiDataset()
  if (!dataset)
    return null
  const idx = dataset.byShortcode[shortcode.toLowerCase()]
  if (idx === undefined)
    return null
  const rec = dataset.records[idx]
  return rec ? applyEmojiSkinTone(rec, skinTone) : null
}

/** Async fallback for exact `:shortcode:` auto-replace when the chunk loads on first use. */
export async function resolveExactEmojiShortcode(shortcode: string, skinTone = 0): Promise<string | null> {
  const dataset = await loadEmojiDataset()
  const idx = dataset.byShortcode[shortcode.toLowerCase()]
  if (idx === undefined)
    return null
  const rec = dataset.records[idx]
  return rec ? applyEmojiSkinTone(rec, skinTone) : null
}

const MAX_EMOJI_RESULTS = 24

export async function resolveEmojiCompletions(
  match: CompletionMatch,
  skinTone: number,
): Promise<CompletionSourceResult> {
  const dataset = await loadEmojiDataset()
  const query = match.query.toLowerCase()
  const frecency = readFrecency()
  const now = Date.now()
  const matches: Array<{ item: CompletionItem, score: number }> = []

  for (let i = 0; i < dataset.records.length; i++) {
    const rec = dataset.records[i]!
    let bestScore = -Infinity
    let matchedShortcode = rec.s[0]!
    let bestIndices: number[] | undefined

    for (const code of rec.s) {
      const rank = fuzzyRank(query, code)
      if (rank && rank.score + 500 > bestScore) {
        bestScore = rank.score + 500
        matchedShortcode = code
        bestIndices = rank.indices
      }
    }

    if (bestScore === -Infinity && rec.l) {
      const labelRank = fuzzyRank(query, rec.l)
      if (labelRank)
        bestScore = labelRank.score + 100
    }

    if (bestScore === -Infinity && rec.k) {
      for (const kw of rec.k) {
        const kwRank = fuzzyRank(query, kw)
        if (kwRank && kwRank.score > bestScore)
          bestScore = kwRank.score
      }
    }

    if (bestScore === -Infinity)
      continue

    const boost = frecencyBoost(frecency[matchedShortcode], now)
    const glyph = applyEmojiSkinTone(rec, skinTone)
    const totalScore = bestScore + boost

    matches.push({
      score: totalScore,
      item: {
        id: `emoji:${matchedShortcode}:${i}`,
        trigger: 'emoji',
        label: `:${matchedShortcode}:`,
        detail: rec.l,
        iconKind: 'emoji',
        glyph,
        insertText: glyph,
        score: totalScore,
        matchIndices: bestIndices,
      },
    })
  }

  matches.sort((a, b) => b.score - a.score || a.item.label.localeCompare(b.item.label))

  return {
    items: matches.slice(0, MAX_EMOJI_RESULTS).map(m => m.item),
  }
}
