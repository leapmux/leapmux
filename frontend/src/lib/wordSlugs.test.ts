import { describe, expect, it } from 'vitest'
import { WORD_SLUG_ADJECTIVES, WORD_SLUG_ADVERBS, WORD_SLUG_NOUNS } from '~/generated/contracts/word-slugs'
import { generateSlug, generateSlugWith, wordStem } from './wordSlugs'

const ADVERB_SET = new Set(WORD_SLUG_ADVERBS)
const ADJECTIVE_SET = new Set(WORD_SLUG_ADJECTIVES)
const NOUN_SET = new Set(WORD_SLUG_NOUNS)

describe('generateSlug', () => {
  it('generates three-word Title Case adverb-adjective-noun slugs from the shared contract without repeated stems', () => {
    const seen = new Set<string>()
    for (let i = 0; i < 100; i++) {
      const slug = generateSlug(3, { format: 'title' })
      const words = slug.split(' ')
      expect(words).toHaveLength(3)
      for (const word of words)
        expect(word).toMatch(/^[A-Z][a-z]+$/)
      expect(ADVERB_SET.has(words[0]!.toLowerCase())).toBe(true)
      expect(ADJECTIVE_SET.has(words[1]!.toLowerCase())).toBe(true)
      expect(NOUN_SET.has(words[2]!.toLowerCase())).toBe(true)
      const stems = new Set(words.map(w => wordStem(w.toLowerCase())))
      expect(stems.size).toBe(3)
      seen.add(slug)
    }
    expect(seen.size).toBeGreaterThan(80)
  })

  it('generates two-word Title Case adjective-noun slugs for SSH host display names without repeated stems', () => {
    for (let i = 0; i < 50; i++) {
      const slug = generateSlug(2, { format: 'title' })
      const words = slug.split(' ')
      expect(words).toHaveLength(2)
      expect(ADJECTIVE_SET.has(words[0]!.toLowerCase())).toBe(true)
      expect(NOUN_SET.has(words[1]!.toLowerCase())).toBe(true)
      expect(wordStem(words[0]!.toLowerCase())).not.toBe(wordStem(words[1]!.toLowerCase()))
    }
  })

  it('defaults to three-word lowercase kebab-case adverb-adjective-noun slugs for branch names', () => {
    const slug = generateSlug()
    const words = slug.split('-')
    expect(words).toHaveLength(3)
    expect(ADVERB_SET.has(words[0]!)).toBe(true)
    expect(ADJECTIVE_SET.has(words[1]!)).toBe(true)
    expect(NOUN_SET.has(words[2]!)).toBe(true)
  })

  it('returns a single noun when asked for one word or fewer', () => {
    const slug = generateSlug(0, { format: 'kebab' })
    expect(NOUN_SET.has(slug)).toBe(true)
  })

  it('draws distinct adjectives and distinct stems for 4+ word slugs', () => {
    for (let i = 0; i < 40; i++) {
      const slug = generateSlug(4, { format: 'kebab' })
      const words = slug.split('-')
      expect(words).toHaveLength(4)
      expect(ADVERB_SET.has(words[0]!)).toBe(true)
      expect(ADJECTIVE_SET.has(words[1]!)).toBe(true)
      expect(ADJECTIVE_SET.has(words[2]!)).toBe(true)
      expect(NOUN_SET.has(words[3]!)).toBe(true)
      expect(new Set(words.map(wordStem)).size).toBe(4)
    }

    // When all adjectives share a stem with the adverb, the distinct-index
    // fallback still picks distinct adjective indices without looping forever.
    const alwaysZero = (): number => 0
    expect(generateSlugWith(
      4,
      { format: 'kebab' },
      {
        adverbs: ['harmoniously'],
        adjectives: ['harmonic', 'harmonious'],
        nouns: ['acorn'],
      },
      alwaysZero,
    )).toBe('harmoniously-harmonic-harmonious-acorn')
  })

  it('re-rolls colliding stems across slots and terminates cleanly when every entry collides', () => {
    const picks = [0, 0, 1, 0, 1]
    let cursor = 0
    const pick = (length: number): number => {
      const value = picks[cursor % picks.length]! % length
      cursor++
      return value
    }

    expect(generateSlugWith(
      3,
      { format: 'title' },
      {
        adverbs: ['calmly', 'boldly'],
        adjectives: ['calm', 'breezy'],
        nouns: ['breeze', 'acorn'],
      },
      pick,
    )).toBe('Calmly Breezy Acorn')

    const alwaysZero = (): number => 0
    expect(generateSlugWith(
      3,
      { format: 'title' },
      {
        adverbs: ['harmoniously'],
        adjectives: ['harmonic', 'bright'],
        nouns: ['harmony', 'lantern'],
      },
      alwaysZero,
    )).toBe('Harmoniously Bright Lantern')

    expect(generateSlugWith(
      3,
      { format: 'title' },
      {
        adverbs: ['calmly'],
        adjectives: ['calm'],
        nouns: ['acorn'],
      },
      alwaysZero,
    )).toBe('Calmly Calm Acorn')
  })
})

describe('wordStem', () => {
  it('matches related derivations and keeps distinct words separate', () => {
    const related: [string, string][] = [
      ['calmly', 'calm'],
      ['happily', 'happy'],
      ['gently', 'gentle'],
      ['wholly', 'whole'],
      ['truly', 'true'],
      ['heroically', 'heroic'],
      ['musically', 'musical'],
      ['harmoniously', 'harmonic'],
      ['harmoniously', 'harmony'],
      ['melodically', 'melody'],
      ['breezy', 'breeze'],
      ['misty', 'mist'],
      ['oaken', 'oak'],
      ['rapid', 'rapids'],
      ['sailing', 'sail'],
    ]
    for (const [a, b] of related)
      expect(wordStem(a), `${a} vs ${b}`).toBe(wordStem(b))

    const unrelated: [string, string][] = [
      ['calmly', 'clear'],
      ['brightly', 'breeze'],
      ['firm', 'fir'],
      ['cleanly', 'clear'],
    ]
    for (const [a, b] of unrelated)
      expect(wordStem(a), `${a} vs ${b}`).not.toBe(wordStem(b))
  })
})
