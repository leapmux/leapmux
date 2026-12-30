import type { Locator, Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { cssAttributeValue } from './cssAttribute'
import { settleFrames } from './frames'
import { boxOf, clickContextMenuItem } from './ui'

/**
 * Pointer drags for the E2E specs. The touch drag lives in `./touch.ts` as `touchDragGripOnto`.
 *
 * The app's drag sensor (`~/components/shell/guardedPointerSensor.ts`) starts a mouse drag after 10px of travel or
 * after a 250ms hold, whichever comes first. A drag here starts by travel, so no step waits for a timer, and each
 * drag ends on a rendered frame, never on a sleep: a wall-clock wait elapses on schedule however far behind the
 * main thread runs, so it fails under exactly the load that it guesses at.
 */

/** A viewport position in CSS pixels. */
export interface ViewportPoint {
  x: number
  y: number
}

/** The center of the element's box. It waits for a box, because an element has none before its layout. */
export async function boxCenter(locator: Locator): Promise<ViewportPoint> {
  const box = await boxOf(locator)
  return { x: box.x + box.width / 2, y: box.y + box.height / 2 }
}

export async function rowPoint(row: Locator, fraction: number): Promise<ViewportPoint> {
  if (!(fraction >= 0 && fraction < 1))
    throw new RangeError('The point must be inside the row.')
  const box = await boxOf(row)
  return { x: box.x + box.width / 2, y: box.y + box.height * fraction }
}

export async function moveToTile(tab: Locator, tileId: string): Promise<void> {
  const page = tab.page()
  const trigger = page.getByTestId('tab-menu-move-to-tile').filter({ visible: true })
  await clickContextMenuItem(tab, trigger)
  await page.locator(`[data-tile-destination="${cssAttributeValue(tileId)}"]:visible`).click()
}

/**
 * The first move of a drag, relative to the press: past the sensor's 10px activation distance, on both axes, so it
 * does not depend on the side of the press that the target lies on.
 */
const ACTIVATION_MOVE = { x: 8, y: 20 } as const

/** The row that a drag lifts, and the class that the row carries while it is lifted, such as `/tabDragging/`. */
export interface DraggedRow {
  row: Locator
  draggingClass: RegExp
}

/**
 * Drag with the real mouse from `from` onto `to`, and release.
 *
 * - The press is followed by a short move past the activation distance, which starts the drag at once.
 * - The move to the target goes out in `steps` input events, because the drag library recomputes the drop target
 *   on each move. A jump in one event can skip the target.
 * - The release waits for two rendered frames (`settleFrames`), because a release that races the last move
 *   resolves the drop at an earlier position.
 * - With an element as the target, the drag follows it. A page that still loads can move the element under the held
 *   drag, for example a workspace row below a tab tree that fills in, and the release then hits another row.
 *
 * With `dragged`, the row must carry its dragging class after the activation move and lose it after the release,
 * so a press that never started a drag, or a release that the drag never saw, fails here and not later as an
 * unchanged layout. Omit it for a drag that moves the row out of the page, such as a move to another workspace:
 * the class check after the release needs the row on the page.
 *
 * `whileLifted` runs after the activation move, while the drag holds the row and before the move to the target, for
 * a check of the lifted state. `beforeRelease` runs at the target, for a check of the drop preview. The button stays
 * down until each of them returns, and a failure in it still releases the button.
 */
export async function mouseDragOnto(page: Page, opts: {
  from: ViewportPoint
  to: ViewportPoint | Locator
  steps?: number
  dragged?: DraggedRow
  whileLifted?: () => Promise<void>
  beforeRelease?: () => Promise<void>
}): Promise<void> {
  const steps = opts.steps ?? 12
  if (!Number.isSafeInteger(steps) || steps < 1)
    throw new RangeError(`A drag needs a positive whole number of steps, not ${steps}.`)
  const { from, to, dragged, whileLifted, beforeRelease } = opts
  await page.mouse.move(from.x, from.y)
  await page.mouse.down()
  // `finally`, so a failed check still releases the button. A held button would turn every later mouse action of
  // the test into a drag.
  try {
    await page.mouse.move(from.x + ACTIVATION_MOVE.x, from.y + ACTIVATION_MOVE.y)
    if (dragged)
      await expect(dragged.row, 'the press started a drag').toHaveClass(dragged.draggingClass)
    await whileLifted?.()
    let target = 'x' in to
      ? to
      : await boxCenter(to)
    await page.mouse.move(target.x, target.y, { steps })
    await settleFrames(page)
    if (!('x' in to)) {
      await expect.poll(async () => {
        const previous = target
        target = await boxCenter(to)
        if (target.x === previous.x && target.y === previous.y)
          return true
        await page.mouse.move(target.x, target.y, { steps })
        await settleFrames(page)
        return false
      }, { message: 'the drop target stays in place under the drag' }).toBe(true)
    }
    await beforeRelease?.()
  }
  finally {
    await page.mouse.up()
  }
  if (dragged)
    await expect(dragged.row, 'the release ended the drag').not.toHaveClass(dragged.draggingClass)
}

/**
 * Drag a sidebar tab leaf onto `target` with synthetic pointer events, dispatched in the page.
 *
 * Accept a location header or a leaf. Synthetic events preserve fractional coordinates during stationary
 * edge scrolling. Use mouseDragOnto for real pointer hit tests on the visible labels.
 *
 * `beforeRelease` runs after the pointer reaches the target and before the release. The button stays down until it
 * returns, so a layout revision can land under a held drag. A failure in it still releases the button.
 */
export async function dragSidebarLeafTo(leaf: Locator, target: ViewportPoint | Locator, cancel = false, beforeRelease?: () => Promise<void>): Promise<void> {
  const page = leaf.page()
  const origin = await leaf.evaluate((element, move) => {
    const rect = element.getBoundingClientRect()
    const x = rect.x + 10
    const y = rect.y + rect.height / 2
    element.dispatchEvent(new PointerEvent('pointerdown', {
      clientX: x,
      clientY: y,
      pointerId: 1,
      button: 0,
      buttons: 1,
      isPrimary: true,
      bubbles: true,
      cancelable: true,
    }))
    document.dispatchEvent(new PointerEvent('pointermove', {
      clientX: x + move.x,
      clientY: y + move.y,
      pointerId: 1,
      button: 0,
      buttons: 1,
      isPrimary: true,
      bubbles: true,
      cancelable: true,
    }))
    return { x: x + move.x, y: y + move.y }
  }, ACTIVATION_MOVE)

  let destination = origin
  try {
    if (!('x' in target))
      await settleFrames(page)
    destination = 'x' in target
      ? target
      : await boxCenter(target)
    await page.evaluate(async ({ from, to, cancel }) => {
      for (let step = 1; step <= 10; step++) {
        const x = from.x + (to.x - from.x) * step / 10
        const y = from.y + (to.y - from.y) * step / 10
        document.dispatchEvent(new PointerEvent('pointermove', {
          clientX: x,
          clientY: y,
          pointerId: 1,
          button: 0,
          buttons: 1,
          isPrimary: true,
          bubbles: true,
          cancelable: true,
        }))
      }
      await new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve())))
      if (cancel)
        document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
    }, { from: origin, to: destination, cancel })
    // The button stays down until this returns, so a layout revision can land under a held drag.
    await beforeRelease?.()
  }
  finally {
    await page.evaluate(({ x, y }) => {
      document.dispatchEvent(new PointerEvent('pointerup', {
        clientX: x,
        clientY: y,
        pointerId: 1,
        button: 0,
        buttons: 0,
        isPrimary: true,
        bubbles: true,
        cancelable: true,
      }))
    }, destination)
  }
  await settleFrames(page)
}
