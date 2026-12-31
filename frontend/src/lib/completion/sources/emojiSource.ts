import type { CompletionMatch, CompletionSourceResult } from '../types'
import type { EmojiDataset } from '../unicodeLoader'
import type { EmojiRecord } from '~/generated/unicode/emojiData'
import { KEY_COMPLETION_EMOJI_FRECENCY } from '~/lib/browserStorage'
import { frecencyBoost, readFrecency, recordUsage } from '../frecency'
import { fuzzyRank } from '../fuzzyRank'
import { loadEmojiDataset, peekEmojiDataset } from '../unicodeLoader'

export function recordEmojiUsage(key: string, now = Date.now()): void {
  recordUsage(KEY_COMPLETION_EMOJI_FRECENCY, key.toLowerCase(), now)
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

const MAX_EMOJI_RESULTS = 24

/** Recent usage can come from any alias of a shortcode. Show each glyph once. */
export function recentEmoji(dataset: EmojiDataset): EmojiRecord[] {
  const now = Date.now()
  const recent = new Map<EmojiRecord, { score: number, lastUsed: number }>()
  for (const [code, entry] of Object.entries(readFrecency(KEY_COMPLETION_EMOJI_FRECENCY))) {
    const index = dataset.byShortcode[code]
    const record = index === undefined ? undefined : dataset.records[index]
    if (!record)
      continue
    const prev = recent.get(record)
    recent.set(record, {
      score: (prev?.score ?? 0) + frecencyBoost(entry, now),
      lastUsed: Math.max(prev?.lastUsed ?? 0, entry.lastUsed),
    })
  }
  return [...recent].sort(([, a], [, b]) => b.score - a.score || b.lastUsed - a.lastUsed).map(([record]) => record)
}

interface EmojiMatch {
  record: EmojiRecord
  index: number
  shortcode: string
  indices: number[] | undefined
  score: number
}

export function searchEmoji(dataset: EmojiDataset, text: string, limit: number): EmojiMatch[] {
  const query = text.toLowerCase()
  const frecency = readFrecency(KEY_COMPLETION_EMOJI_FRECENCY)
  const now = Date.now()
  const matches: EmojiMatch[] = []

  for (let i = 0; i < dataset.records.length; i++) {
    const rec = dataset.records[i]!
    if (!rec.s.length)
      continue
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

    matches.push({
      record: rec,
      index: i,
      shortcode: matchedShortcode,
      indices: bestIndices,
      score: bestScore + frecencyBoost(frecency[matchedShortcode], now),
    })
  }

  matches.sort((a, b) => b.score - a.score || a.shortcode.localeCompare(b.shortcode))
  return matches.slice(0, limit)
}

export async function resolveEmojiCompletions(
  match: CompletionMatch,
  skinTone: number,
): Promise<CompletionSourceResult> {
  const rows = searchEmoji(await loadEmojiDataset(), match.query, MAX_EMOJI_RESULTS)
  return {
    items: rows.map(({ record, index, shortcode, indices, score }) => {
      const glyph = applyEmojiSkinTone(record, skinTone)
      return {
        id: `emoji:${shortcode}:${index}`,
        trigger: 'emoji',
        label: `:${shortcode}:`,
        detail: record.l,
        iconKind: 'emoji',
        glyph,
        insertText: glyph,
        score,
        matchIndices: indices,
      }
    }),
  }
}
