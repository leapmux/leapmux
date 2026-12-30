import type { Page } from '@playwright/test'

export interface ActionRowRecord {
  /** Each place that a button had, by its test ID. One entry means that the button never moved and kept its size. */
  places: Record<string, string[]>
  /** The names that the busy buttons had, such as "Submitting…". */
  busyNames: string[]
}

/**
 * Record the place of each action button of the open prompt, at each change of the page, until the prompt is gone.
 * An answer is on its way for only a few frames, so a later look at the row cannot see that state.
 */
export async function recordActionRow(page: Page): Promise<() => Promise<ActionRowRecord>> {
  const record = await page.evaluateHandle(() => {
    const row = [...document.querySelectorAll<HTMLElement>('[data-testid="control-actions"]')].find(element => element.querySelector('button')?.getClientRects().length)
    if (!row)
      throw new Error('The page shows no action button of a prompt.')
    const places: Record<string, string[]> = {}
    const busyNames: string[] = []
    const read = () => {
      for (const button of row.querySelectorAll<HTMLElement>('button[data-testid]')) {
        const box = button.getBoundingClientRect()
        // The row leaves the page with the prompt.
        if (!row.isConnected || box.width === 0)
          return
        const place = [box.left, box.top, box.width, box.height].map(Math.round).join(' ')
        const known = places[button.getAttribute('data-testid')!] ??= []
        if (!known.includes(place))
          known.push(place)
        const name = button.getAttribute('aria-label')
        if (name?.endsWith('…') && !busyNames.includes(name))
          busyNames.push(name)
      }
    }
    read()
    new MutationObserver(read).observe(document.body, { subtree: true, childList: true, attributes: true, characterData: true })
    return { places, busyNames }
  })
  return () => record.jsonValue()
}
