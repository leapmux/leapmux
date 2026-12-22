import { describe, expect, it } from 'vitest'
import { BACKOFF_AFTER, BACKOFF_NEW_SNIPPET, BACKOFF_OLD_SNIPPET, BACKOFF_TEST } from './siteFixtures'

describe('siteFixtures', () => {
  it('builds the jitter version of backoff.go from the committed file', () => {
    // String.replace returns its input when the old snippet is missing, so check both directions.
    expect(BACKOFF_AFTER).toContain(BACKOFF_NEW_SNIPPET)
    expect(BACKOFF_AFTER).not.toContain(BACKOFF_OLD_SNIPPET)
    expect(BACKOFF_AFTER.startsWith('package retry\n')).toBe(true)
  })

  it('tests the jitter that only the new version has', () => {
    expect(BACKOFF_TEST).toContain('func TestCalculateBackoffSpreadsAttempts')
    expect(BACKOFF_AFTER).toContain('rand.N(')
  })
})
