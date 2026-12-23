import { describe, expect, it } from 'vitest'
import { normalizeUserCode } from './userCode'

describe('normalizeUserCode', () => {
  it.each([
    ['ABC-234', 'ABC234'],
    [' abc 234\n', 'ABC234'],
    ['a-b-c', 'ABC'],
    ['', ''],
  ])('normalizes %j', (input, expected) => {
    expect(normalizeUserCode(input)).toBe(expected)
  })
})
