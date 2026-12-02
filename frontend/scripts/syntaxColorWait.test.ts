import type { SyntaxColorPage } from './syntaxColorWait'
import { describe, expect, it } from 'vitest'
import { SYNTAX_TOKEN_SELECTOR, waitForSyntaxColors } from './syntaxColorWait'

/**
 * A page whose token count follows `counts`, one value for each poll. The last value repeats when
 * the wait polls more often. The page records each selector and each wait.
 */
function fakePage(counts: readonly number[]) {
  const selectors: string[] = []
  const waits: number[] = []
  let polls = 0
  const page: SyntaxColorPage = {
    locator: (selector) => {
      selectors.push(selector)
      return {
        count: async () => counts[Math.min(polls++, counts.length - 1)]!,
      }
    },
    waitForTimeout: async (timeout) => {
      waits.push(timeout)
    },
  }
  return {
    page,
    selectors,
    waits,
    polls: () => polls,
  }
}

/** A page whose count grows on every poll, so it never settles. */
function growingPage() {
  let polls = 0
  const page: SyntaxColorPage = {
    locator: () => ({
      count: async () => polls++,
    }),
    waitForTimeout: async () => {},
  }
  return {
    page,
    polls: () => polls,
  }
}

describe('waitForSyntaxColors', () => {
  it('returns when the count of tokens stayed equal for three polls in a row', async () => {
    const fake = fakePage([0, 4, 9, 9, 9, 9, 12])
    expect(await waitForSyntaxColors(fake.page)).toBe(true)
    // The fourth read of 9 is the third poll in a row that equals the poll before it.
    expect(fake.polls()).toBe(6)
  })

  it('waits the poll interval between two polls, and not before the first one', async () => {
    const fake = fakePage([5, 5, 5, 5])
    expect(await waitForSyntaxColors(fake.page, { pollMs: 40 })).toBe(true)
    expect(fake.waits).toEqual([40, 40, 40])
  })

  it('counts the elements that the app marks as syntax tokens', async () => {
    const fake = fakePage([2, 2, 2, 2])
    await waitForSyntaxColors(fake.page)
    expect(SYNTAX_TOKEN_SELECTOR).toContain('[data-syntax-token]')
    expect(SYNTAX_TOKEN_SELECTOR).toContain('pre.highlights span[class*="hl-"]')
    expect(SYNTAX_TOKEN_SELECTOR).toContain('diffs-container[data-pierre-highlighted="true"] [data-line] span[style*="--diffs-token-"]')
    expect(new Set(fake.selectors)).toEqual(new Set([SYNTAX_TOKEN_SELECTOR]))
  })

  it('starts the quiet streak again when the count changes in the middle of it', async () => {
    const fake = fakePage([3, 3, 3, 5, 5, 5, 5])
    expect(await waitForSyntaxColors(fake.page)).toBe(true)
    expect(fake.polls()).toBe(7)
  })

  it('accepts a page with no code when the capture does not expect any', async () => {
    const fake = fakePage([0])
    expect(await waitForSyntaxColors(fake.page)).toBe(true)
    expect(fake.polls()).toBe(4)
  })

  it('keeps waiting for code that the capture expects, and returns when it settles', async () => {
    const fake = fakePage([0, 0, 0, 0, 0, 0, 7, 7, 7, 7])
    expect(await waitForSyntaxColors(fake.page, { expectCode: true })).toBe(true)
    expect(fake.polls()).toBe(10)
  })

  it('gives up on expected code that never appears', async () => {
    const fake = fakePage([0])
    expect(await waitForSyntaxColors(fake.page, { expectCode: true, maxPolls: 12 })).toBe(false)
    expect(fake.polls()).toBe(12)
  })

  it('gives up on a count that never settles, after the last poll', async () => {
    const fake = growingPage()
    expect(await waitForSyntaxColors(fake.page, { maxPolls: 20 })).toBe(false)
    expect(fake.polls()).toBe(20)
  })

  it('follows the length of the quiet streak that the caller asks for', async () => {
    const fake = fakePage([1, 1, 1, 1, 1, 1])
    expect(await waitForSyntaxColors(fake.page, { quietPolls: 5 })).toBe(true)
    expect(fake.polls()).toBe(6)
  })

  it('polls once and gives up when the caller allows one poll only', async () => {
    const fake = fakePage([4])
    expect(await waitForSyntaxColors(fake.page, { maxPolls: 1 })).toBe(false)
    expect(fake.polls()).toBe(1)
    expect(fake.waits).toEqual([])
  })

  it('polls nothing and gives up when the caller allows no poll', async () => {
    const fake = fakePage([4])
    expect(await waitForSyntaxColors(fake.page, { maxPolls: 0 })).toBe(false)
    expect(fake.polls()).toBe(0)
  })

  it('stops at the first error of the page, and passes it to the caller', async () => {
    const page: SyntaxColorPage = {
      locator: () => ({
        count: async () => Promise.reject(new Error('Target page, context or browser has been closed')),
      }),
      waitForTimeout: async () => {},
    }
    await expect(waitForSyntaxColors(page)).rejects.toThrow('has been closed')
  })
})
