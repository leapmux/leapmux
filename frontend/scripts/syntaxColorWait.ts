/**
 * The wait of the site media generator (generate-site-media.ts) for the syntax colors of the
 * code that a page shows. The app draws a code view as plain text first and adds the syntax
 * colors later, in several steps, so a capture between two steps shows a view that is half
 * colored.
 */

/**
 * The elements that hold the text of a colored line:
 * - `[data-syntax-token]` for inline/command/JSON token spans (`AsyncHighlightedCode`)
 * - `pre.highlights span[class*="hl-"]` for Markdown fenced code blocks and ANSI tool output
 * - `diffs-container[data-pierre-highlighted="true"] [data-line] span[style*="--diffs-token-"]`
 *   for Pierre `File` / `FileDiff` Shadow DOM surfaces
 */
export const SYNTAX_TOKEN_SELECTOR
  = '[data-syntax-token], pre.highlights span[class*="hl-"], diffs-container[data-pierre-highlighted="true"] [data-line] span[style*="--diffs-token-"]'

/** The part of a Playwright page that the wait reads. A Playwright `Page` has this shape. */
export interface SyntaxColorPage {
  locator: (selector: string) => { count: () => Promise<number> }
  waitForTimeout: (timeout: number) => Promise<void>
}

export interface SyntaxColorWaitOptions {
  /**
   * Require at least one colored token. Use it for a capture whose subject is a code view that the
   * app drew a moment before, which has no token while it waits for its colors.
   */
  expectCode?: boolean
  /** The time between two polls, in milliseconds (default: 150). */
  pollMs?: number
  /** How many polls in a row must read the count of the poll before them (default: 3). */
  quietPolls?: number
  /** The number of polls before the wait gives up (default: 100, about 15 s). */
  maxPolls?: number
}

/**
 * Wait until the app has colored the code that `page` shows, and return whether it has.
 *
 * The app states nowhere that its last step ended, so the wait counts the token elements on each
 * poll, and it ends when the count stayed equal for `quietPolls` polls in a row. It returns false
 * when the count still changes after `maxPolls` polls, or, with `expectCode`, when no token
 * appeared. The wait counts polls and not time, so a test can drive it with no clock.
 */
export async function waitForSyntaxColors(page: SyntaxColorPage, options: SyntaxColorWaitOptions = {}): Promise<boolean> {
  const { expectCode = false, pollMs = 150, quietPolls = 3, maxPolls = 100 } = options
  let lastCount = -1
  let quiet = 0
  for (let poll = 0; poll < maxPolls; poll++) {
    if (poll > 0)
      await page.waitForTimeout(pollMs)
    const count = await page.locator(SYNTAX_TOKEN_SELECTOR).count()
    quiet = count === lastCount
      ? quiet + 1
      : 0
    lastCount = count
    if (quiet >= quietPolls && (count > 0 || !expectCode))
      return true
  }
  return false
}
