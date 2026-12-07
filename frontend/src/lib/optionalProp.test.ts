import { describe, expect, it } from 'vitest'
import { optionalProp } from './optionalProp'

describe('optionalProp', () => {
  it('returns an empty object when value is undefined', () => {
    expect(optionalProp('title', undefined)).toEqual({})
    expect('title' in optionalProp('title', undefined)).toBe(false)
  })

  it('preserves defined falsy values as explicit properties', () => {
    expect(optionalProp('count', 0)).toEqual({ count: 0 })
    expect(optionalProp('label', '')).toEqual({ label: '' })
    expect(optionalProp('enabled', false)).toEqual({ enabled: false })
  })
})
