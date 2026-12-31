import type { CompletionItem, CompletionMatch, CompletionSourceResult } from '../types'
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

export async function resolveEmojiCompletions(
  match: CompletionMatch,
  skinTone: number,
): Promise<CompletionSourceResult> {
  const dataset = await loadEmojiDataset()
  const query = match.query.toLowerCase()
  const frecency = readFrecency(KEY_COMPLETION_EMOJI_FRECENCY)
  const now = Date.now()
  const matches: Array<{ item: CompletionItem, score: number }> = []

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
