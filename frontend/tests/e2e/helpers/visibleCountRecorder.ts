import type { Page } from '@playwright/test'
import { uniqueMarker } from './shellArguments'

/**
 * The largest number of elements that a reader could see at one moment of a navigation, for a check that a page
 * never showed a stale state while it loaded, not even for one frame.
 *
 * A retrying assertion after the load sees only the final state, and a wait before it sees one more moment. The
 * recorder sees every DOM change from the first byte of the new document, so a stale state that the page showed and
 * then replaced still counts.
 */

/** Where the recorder counts: the visible `item` elements inside each element that matches `container`. */
export interface VisibleCountScope {
  container: string
  item: string
}

/** The record that the recorder keeps on `window`, under its own key. */
interface VisibleCountRecord {
  max: number
  /** Re-sample the settled DOM when reading the final max after navigation. */
  sample?: () => void
}

/**
 * Count, on every DOM change from now on, the visible `scope.item` elements inside each `scope.container` element,
 * and keep the largest count of one container in `window[key].max`.
 *
 * The count is per container, because the app mounts some parts twice (the desktop and the mobile sidebar), and both
 * copies can show for a moment during a layout change. Each copy then shows its own items once, which is no stale
 * state.
 *
 * "Visible" is `checkVisibility` with the `visibility` property: an element in a `display: none` subtree, or under
 * `visibility: hidden`, as the shell is while the boot splash covers it, does not count. The recorder runs before the
 * document has a root element, so it observes the document itself.
 *
 * This function runs in the page as the source text of an init script, so it uses nothing from its module scope.
 */
export function installVisibleCountRecorder(scope: VisibleCountScope, key: string): void {
  const record: VisibleCountRecord = { max: 0 }
  const visible = (element: Element) => element.checkVisibility({ visibilityProperty: true })
  const count = () => {
    for (const container of document.querySelectorAll(scope.container)) {
      if (!visible(container))
        continue
      let items = 0
      for (const item of container.querySelectorAll(scope.item)) {
        if (visible(item))
          items++
      }
      record.max = Math.max(record.max, items)
    }
  }
  record.sample = count
  Object.defineProperty(window, key, { value: record, configurable: true })
  new MutationObserver(count).observe(document, {
    subtree: true,
    childList: true,
    attributes: true,
    characterData: true,
  })
  count()
}

/**
 * Run `navigate`, which reloads or navigates `page` and then waits for the end of the load, and return the largest
 * number of visible `scope.item` elements that one `scope.container` element held at any moment of the new document
 * until `navigate` returned.
 *
 * The recorder is an init script that the helper adds with `page.addInitScript` and disposes again after `navigate`,
 * also after a failure, so that the page that the next tests share keeps no recorder.
 */
export async function maxVisibleCountDuring(page: Page, scope: VisibleCountScope, navigate: () => Promise<void>): Promise<number> {
  if (scope.container.trim() === '' || scope.item.trim() === '')
    throw new Error('A visible count needs a container selector and an item selector.')
  const key = `__e2eVisibleCount_${uniqueMarker()}`
  const source = `(${installVisibleCountRecorder.toString()})(${JSON.stringify(scope)}, ${JSON.stringify(key)})`
  const recorder = await page.addInitScript({ content: source })
  try {
    await navigate()
    return await page.evaluate((name) => {
      const record: unknown = Reflect.get(window, name)
      if (typeof record === 'object' && record !== null) {
        const sample: unknown = Reflect.get(record, 'sample')
        if (typeof sample === 'function')
          (sample as () => void)()
      }
      const max: unknown = typeof record === 'object' && record !== null
        ? Reflect.get(record, 'max')
        : undefined
      if (typeof max !== 'number')
        throw new TypeError('The page holds no visible count: the navigation did not start a new document after the recorder was added.')
      return max
    }, key)
  }
  finally {
    await recorder.dispose()
  }
}
