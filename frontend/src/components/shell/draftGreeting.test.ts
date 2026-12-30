import { describe, expect, it } from 'vitest'
import { draftGreeting, draftGreetings } from './draftGreeting'

describe('draft greetings', () => {
  it('keeps 500 distinct, short, single-line headings', () => {
    expect(draftGreetings).toHaveLength(500)
    const normalized = draftGreetings.map(text => text.toLowerCase().replace(/[^a-z0-9]/g, ''))
    expect(new Set(normalized).size).toBe(draftGreetings.length)
    for (const text of draftGreetings) {
      expect(text).toMatch(/^\S[^\r\n]*\S$/)
      expect(text.length).toBeLessThanOrEqual(38)
    }
  })

  it('can show every greeting and always gives a restored draft the same one', () => {
    const ids = Array.from({ length: draftGreetings.length * 20 }, (_, index) => String(index).padStart(48, 'A'))
    const greetings = ids.map(draftGreeting)
    expect(new Set(greetings)).toEqual(new Set(draftGreetings))
    expect(ids.map(draftGreeting)).toEqual(greetings)
  })
})
