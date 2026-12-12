import { WORD_SLUG_ADJECTIVES, WORD_SLUG_ADVERBS, WORD_SLUG_NOUNS } from '~/generated/contracts/word-slugs'

export type WordSlugFormat = 'kebab' | 'title'

export interface WordSlugOptions {
  format?: WordSlugFormat
}

const MAX_STEM_RETRY_ATTEMPTS = 16

function isAsciiVowel(ch: string): boolean {
  return ch === 'a' || ch === 'e' || ch === 'i' || ch === 'o' || ch === 'u'
}

/**
 * Normalizes a lowercase ASCII word from the slug pools to a coarse stem so
 * generated slugs avoid echoing the same root across slots (for example
 * `Calmly Calm`, `Happily Happy`, `Harmoniously Harmonic`, or `Breezy Breeze`).
 * Keep in sync with `wordStem` in `backend/internal/util/workspacename/name.go`.
 */
export function wordStem(word: string): string {
  let s = word
  if (s.endsWith('ically') && s.length > 7)
    s = s.slice(0, -6)
  else if (s.endsWith('ily') && s.length > 4)
    s = s.slice(0, -3)
  else if (s.endsWith('ly') && s.length > 4)
    s = s.slice(0, -2)

  if (s.endsWith('ical') && s.length > 5)
    s = s.slice(0, -4)
  else if (s.endsWith('ing') && s.length > 5)
    s = s.slice(0, -3)
  else if (s.endsWith('ous') && s.length > 5)
    s = s.slice(0, -3)
  else if (s.endsWith('ic') && s.length > 4)
    s = s.slice(0, -2)
  else if (s.endsWith('ed') && s.length > 4)
    s = s.slice(0, -2)
  else if (s.endsWith('en') && s.length > 4)
    s = s.slice(0, -2)
  else if (s.endsWith('le') && s.length > 4 && !isAsciiVowel(s[s.length - 3]!))
    s = s.slice(0, -2)
  else if (s.endsWith('y') && s.length > 3)
    s = s.slice(0, -1)

  if (s.endsWith('s') && s.length > 4)
    s = s.slice(0, -1)
  if (s.endsWith('e') && s.length > 3)
    s = s.slice(0, -1)
  if (s.endsWith('i') && s.length > 3)
    s = s.slice(0, -1)
  if (s.length >= 4 && s[s.length - 1] === s[s.length - 2])
    s = s.slice(0, -1)
  return s
}

function defaultPickIndex(length: number): number {
  return Math.floor(Math.random() * length)
}

function pickWithoutSharedStem(
  pool: readonly string[],
  usedStems: ReadonlySet<string>,
  pickIndex: (length: number) => number,
  usedIndices?: ReadonlySet<number>,
): { word: string, index: number } {
  if (pool.length === 0)
    return { word: '', index: -1 }

  let lastIdx = 0
  for (let attempt = 0; attempt < MAX_STEM_RETRY_ATTEMPTS; attempt++) {
    lastIdx = pickIndex(pool.length)
    const word = pool[lastIdx] ?? ''
    if ((!usedIndices || !usedIndices.has(lastIdx)) && !usedStems.has(wordStem(word)))
      return { word, index: lastIdx }
  }
  for (let offset = 1; offset < pool.length; offset++) {
    const idx = (lastIdx + offset) % pool.length
    const word = pool[idx] ?? ''
    if ((!usedIndices || !usedIndices.has(idx)) && !usedStems.has(wordStem(word)))
      return { word, index: idx }
  }
  if (usedIndices && usedIndices.has(lastIdx) && usedIndices.size < pool.length) {
    for (let offset = 1; offset < pool.length; offset++) {
      const idx = (lastIdx + offset) % pool.length
      if (!usedIndices.has(idx))
        return { word: pool[idx] ?? '', index: idx }
    }
  }
  return { word: pool[lastIdx] ?? '', index: lastIdx }
}

function titleCase(word: string): string {
  if (word.length === 0)
    return ''
  return word[0]!.toUpperCase() + word.slice(1)
}

export interface WordSlugPools {
  adverbs: readonly string[]
  adjectives: readonly string[]
  nouns: readonly string[]
}

const DEFAULT_POOLS: WordSlugPools = {
  adverbs: WORD_SLUG_ADVERBS,
  adjectives: WORD_SLUG_ADJECTIVES,
  nouns: WORD_SLUG_NOUNS,
}

export function generateSlugWith(
  numberOfWords = 3,
  options?: WordSlugOptions,
  pools: WordSlugPools = DEFAULT_POOLS,
  pickIndex: (length: number) => number = defaultPickIndex,
): string {
  const count = Math.max(1, Math.floor(numberOfWords))
  const words: string[] = []
  const usedStems = new Set<string>()

  const appendAdjectives = (adjCount: number): void => {
    const usedIndices = new Set<number>()
    for (let i = 0; i < adjCount; i++) {
      const { word, index } = pickWithoutSharedStem(pools.adjectives, usedStems, pickIndex, usedIndices)
      if (index >= 0)
        usedIndices.add(index)
      if (word !== '') {
        usedStems.add(wordStem(word))
        words.push(word)
      }
    }
  }

  if (count >= 3) {
    const { word: adv } = pickWithoutSharedStem(pools.adverbs, usedStems, pickIndex)
    if (adv !== '') {
      usedStems.add(wordStem(adv))
      words.push(adv)
    }
    appendAdjectives(count - 2)
  }
  else if (count === 2) {
    appendAdjectives(1)
  }

  const { word: noun } = pickWithoutSharedStem(pools.nouns, usedStems, pickIndex)
  if (noun !== '')
    words.push(noun)

  const format = options?.format ?? 'kebab'
  if (format === 'title')
    return words.map(titleCase).join(' ')
  return words.join('-')
}

/**
 * Generates a random word slug from `contracts/word-slugs.json`, re-rolling
 * any slot that would repeat a word stem already drawn in the slug:
 * - 1 word: `<noun>`
 * - 2 words: `<adjective> <noun>`
 * - 3 words (default): `<adverb> <adjective> <noun>`
 * - 4+ words: `<adverb>` + `n-2` distinct `<adjective>`s + `<noun>`
 */
export function generateSlug(numberOfWords = 3, options?: WordSlugOptions): string {
  return generateSlugWith(numberOfWords, options)
}
