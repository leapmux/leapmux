import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { filterValues, hasFilterValue, hasIsFilter, negatedFilterValues, parseSearchQuery, validateSearchRegex } from './queryParser'

interface ConformanceCase {
  name: string
  input: string
  filters: { key: string, value: string, negated?: boolean }[]
  expr: unknown
  positive_terms: string[]
  has_positive: boolean
  expect_error?: boolean
}

interface ConformanceFixture {
  cases: ConformanceCase[]
}

const fixturePath = resolve(import.meta.dirname, '../../../../testdata/search_query_conformance.json')
const fixture = JSON.parse(readFileSync(fixturePath, 'utf8')) as ConformanceFixture

describe('parseSearchQuery', () => {
  it('matches every cross-language vector in testdata/search_query_conformance.json', () => {
    expect(fixture.cases.length).toBeGreaterThan(0)
    for (const tc of fixture.cases) {
      const got = parseSearchQuery(tc.input)
      if (tc.expect_error) {
        expect(got.error, tc.name).toBeTruthy()
        continue
      }
      expect(got.error, tc.name).toBeUndefined()
      expect(got.filters, tc.name).toEqual(tc.filters)
      expect(got.expr, tc.name).toEqual(tc.expr)
      expect(got.positiveTerms, tc.name).toEqual(tc.positive_terms)
      expect(got.hasPositive, tc.name).toBe(tc.has_positive)
    }
  })

  it('handles Unicode full-width spaces and Hangul syllables cleanly', () => {
    const got = parseSearchQuery('인증토큰을\u3000검증')
    expect(got.error).toBeUndefined()
    expect(got.positiveTerms).toEqual(['인증토큰을', '검증'])
    expect(got.hasPositive).toBe(true)
  })

  it('exposes filter helper predicates cleanly', () => {
    const parsed = parseSearchQuery('is:closed versions:all type:chat type:code -is:archived -ext:lock')
    expect(hasIsFilter(parsed, 'closed')).toBe(true)
    expect(hasIsFilter(parsed, 'archived')).toBe(false)
    expect(hasFilterValue(parsed, 'versions', 'all')).toBe(true)
    expect(filterValues(parsed, 'type')).toEqual(['chat', 'code'])
    expect(negatedFilterValues(parsed, 'ext')).toEqual(['lock'])
  })

  it('handles empty queries and validates regex syntax including RE2 inline flags', () => {
    const empty = parseSearchQuery('   \t\n  ')
    expect(empty.error).toBeUndefined()
    expect(empty.expr).toBeNull()
    expect(empty.filters).toEqual([])
    expect(empty.hasPositive).toBe(false)

    expect(validateSearchRegex('(?im)retry\\d+')).toBeUndefined()
    expect(validateSearchRegex('[unterminated')).toBeTruthy()
  })
})
