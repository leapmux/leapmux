import type { Locator, Page } from '@playwright/test'
import type { CLIConfigDir } from './cli'
import { expect } from '@playwright/test'
import { fitFrame, pageToPane } from '../../../src/components/browser/browserGeometry'
import { TAB_TYPE_WIRE_TOKEN } from '../../../src/generated/contracts/tab-types'
import { TabType } from '../../../src/generated/proto/leapmux/v1/common_pb'
import { escapeRegExp } from '../../../src/lib/regexp'
import { runCLI } from './cli'
import { tabIdSelector } from './tabSelectors'
import { waitForActiveTabContext } from './ui'

/** The CSS selector of the pane of each Browser tab. A tile keeps the pane of a hidden Browser tab mounted. */
const BROWSER_PANE_SELECTOR = '[data-testid="browser-pane"]'

/**
 * The buttons that open a tab bar's new-tab menu. A tab bar shows exactly one of them, by its width: `tab-more-menu`
 * on a wide strip, `collapsed-new-tab-button` on a narrow strip and on the phone layout, and
 * `collapsed-overflow-button` on the narrowest strip. Each menu holds the same new-tab items.
 */
const NEW_TAB_MENU_TRIGGERS = [
  '[data-testid="tab-more-menu"]:visible',
  '[data-testid="collapsed-new-tab-button"]:visible',
  '[data-testid="collapsed-overflow-button"]:visible',
].join(', ')

/** Who controls a Browser tab, as its banner states in `data-controller`. */
type BrowserController = 'agent' | 'user'

/** The `data` of `leapmux browser record list`. */
export interface BrowserRecordingList {
  recordings: Array<{ recording_id: string, in_progress: boolean, frame_count: number }>
}

/** The `data` of `leapmux browser downloads`. */
export interface BrowserDownloadList {
  downloads: Array<{ download_id: string, file_name: string, bytes: number, complete: boolean }>
}

/** The visible Browser tabs of the active workspace's tile tab strips. The phone layout lists its tabs in a sheet instead, which this omits. */
export function browserTabs(page: Page): Locator {
  return page.locator(`[data-testid="tab"][data-tab-type="${TAB_TYPE_WIRE_TOKEN[TabType.BROWSER]}"]:visible`)
}

/** The pane of the Browser tab `tabId`, whether its tab is the visible one of its tile or not. */
export function browserPane(page: Page, tabId: string): Locator {
  return page.locator(`${BROWSER_PANE_SELECTOR}${tabIdSelector(tabId)}`)
}

/** The tab IDs of every mounted Browser pane in the active workspace (excluding hidden warm workspace layers). */
export function browserPaneIds(page: Page): Promise<string[]> {
  return page.locator(BROWSER_PANE_SELECTOR).evaluateAll(panes =>
    panes
      .filter(pane => !pane.closest?.('[data-workspace-active="false"]'))
      .map(pane => pane.getAttribute('data-tab-id') ?? ''),
  )
}

/** Open the tab bar's new-tab menu and click the New Browser item after the active tab context is ready. */
export async function openNewBrowserTabMenu(page: Page): Promise<void> {
  await chooseInNewTabMenu(page, 'menu-new-browser')
}

/** Choose the item `testId` of the new-tab menu of the tab bar, in the desktop and in the phone layout. */
export async function chooseInNewTabMenu(page: Page, testId: string): Promise<void> {
  await waitForActiveTabContext(page)
  await page.locator(NEW_TAB_MENU_TRIGGERS).first().click()
  await page.locator(`menu[popover]:visible [data-testid="${testId}"]`).click()
}

/** Wait until a mounted Browser pane appears whose tab ID is not in `before`, and return that tab ID. */
export async function waitForNewBrowserPaneId(
  page: Page,
  before: ReadonlySet<string>,
  message = 'the menu opens a Browser tab',
): Promise<string> {
  let opened = ''
  await expect.poll(async () => {
    opened = (await browserPaneIds(page)).find(id => id !== '' && !before.has(id)) ?? ''
    return opened
  }, { message }).not.toBe('')
  return opened
}

/**
 * Open a Browser tab through the new-tab menu of the tab bar, and return its tab ID once it shows `about:blank` under
 * the user's control.
 *
 * - Wait for the active tab's directory first. The menu's Browser item reads the Worker of the current tab, and
 *   without one it shows a warning and opens nothing.
 * - Identify the new tab by its pane: the phone layout has no tab strip, and each Browser tab has one pane.
 * - The toolbar stays disabled until the Worker reports the tab's page, and the URL field shows about:blank as an
 *   empty field.
 */
export async function openBlankBrowserTabViaUI(page: Page): Promise<string> {
  const before = new Set(await browserPaneIds(page))
  await openNewBrowserTabMenu(page)
  await page.locator('[data-testid="tab-launcher"]:visible button[type="submit"]').click()
  const opened = await waitForNewBrowserPaneId(page, before, 'the menu opens a Browser tab')
  const pane = browserPane(page, opened)
  await expect(pane, 'the new Browser tab is the selected tab of its tile').toBeVisible()
  // The toolbar enables Reload once the Worker reports the tab's active page, and only while the user controls it.
  await expect(pane.getByTestId('browser-reload'), 'the new Browser tab shows its page under the user\'s control').toBeEnabled()
  await expect(pane.getByTestId('browser-url'), 'the new Browser tab opens at about:blank').toHaveValue('')
  return opened
}

/**
 * Open a Browser tab through the new-tab menu of the tab bar (see `openBlankBrowserTabViaUI`), navigate it to `url`
 * through its URL field, and return its tab ID after the page reaches `url`: the field shows the URL of the page
 * again once the page navigated.
 *
 * `url` is an absolute http or https URL, such as `startTestPageServer().url('form.html')`.
 */
export async function openBrowserTabViaUI(page: Page, url: string): Promise<string> {
  const target = new URL(url)
  if (target.protocol !== 'http:' && target.protocol !== 'https:')
    throw new Error(`openBrowserTabViaUI: the URL must use http or https, got ${JSON.stringify(url)}`)
  const opened = await openBlankBrowserTabViaUI(page)
  const address = browserPane(page, opened).getByTestId('browser-url')
  await address.fill(target.href)
  await address.press('Enter')
  await expect(address, `the Browser tab navigates to ${target.href}`).toHaveValue(target.href)
  return opened
}

/** Open a Browser tab at `url` through the new-tab menu, and wait for its first frame. */
export async function openBrowserPageViaUI(page: Page, url: string): Promise<string> {
  const tabId = await openBrowserTabViaUI(page, url)
  await waitForBrowserFrame(page, tabId, 0)
  return tabId
}

/** Take control of the Browser tab `tabId` from the agents with its banner's button, and wait until the user controls it. */
export async function takeControl(page: Page, tabId: string): Promise<void> {
  await switchController(page, tabId, 'browser-take-control', 'user')
}

/** Hand the Browser tab `tabId` back to the agents with its banner's button, and wait until an agent controls it. */
export async function handBack(page: Page, tabId: string): Promise<void> {
  await switchController(page, tabId, 'browser-hand-back', 'agent')
}

async function switchController(page: Page, tabId: string, buttonTestId: string, controller: BrowserController): Promise<void> {
  const pane = browserPane(page, tabId)
  await pane.getByTestId(buttonTestId).click()
  await expect(pane.getByTestId('browser-control-banner'), `the ${controller} controls the Browser tab ${tabId}`).toHaveAttribute('data-controller', controller)
}

/**
 * Wait until the pane of the Browser tab `tabId` draws a frame whose seq is above `afterSeq`, and return that seq.
 *
 * The viewport keeps the last painted sequence in `data-frame-seq` while hidden. Pass that sequence when the
 * same stream resumes. A new stream counts from 1, so pass 0 when the pane opens with no preview.
 */
export async function waitForBrowserFrame(page: Page, tabId: string, afterSeq: number): Promise<number> {
  if (!Number.isSafeInteger(afterSeq) || afterSeq < 0)
    throw new RangeError(`waitForBrowserFrame: afterSeq must be a non-negative integer, got ${afterSeq}`)
  const viewport = browserPane(page, tabId).getByTestId('browser-viewport')
  let seq = 0
  await expect.poll(async () => {
    seq = browserFrameSeq(await viewport.getAttribute('data-frame-seq'))
    return seq
  }, { message: `the Browser tab ${tabId} draws a frame after frame ${afterSeq}` }).toBeGreaterThan(afterSeq)
  return seq
}

/**
 * The seq of the frame that a viewport shows, from its `data-frame-seq`: 0 when it shows none. A value that is not a
 * decimal seq throws, because the pane wrote something that no frame has.
 */
export function browserFrameSeq(attribute: string | null): number {
  if (attribute === null)
    return 0
  const seq = /^\d+$/.test(attribute)
    ? Number(attribute)
    : Number.NaN
  if (!Number.isSafeInteger(seq))
    throw new TypeError(`The browser viewport states the frame seq ${JSON.stringify(attribute)}, which is not a decimal seq.`)
  return seq
}

/** A box on the screen of the host page, in its viewport CSS px, which `page.mouse` and the touch helpers take. */
export interface ScreenBox {
  x: number
  y: number
  width: number
  height: number
}

/**
 * The expression that `pageElementBoxOnScreen` evaluates on the element `el`: its box in the page viewport, and the
 * size of that viewport, both in page CSS px.
 */
const ELEMENT_GEOMETRY_EXPRESSION = '(() => { const box = el.getBoundingClientRect(); return { x: box.x, y: box.y, width: box.width, height: box.height, viewportWidth: window.innerWidth, viewportHeight: window.innerHeight } })()'

/** The result of `ELEMENT_GEOMETRY_EXPRESSION`. */
interface ElementGeometry extends ScreenBox {
  viewportWidth: number
  viewportHeight: number
}

function isElementGeometry(value: unknown): value is ElementGeometry {
  if (typeof value !== 'object' || value === null)
    return false
  const fields = value as Record<string, unknown>
  return [
    'x',
    'y',
    'width',
    'height',
    'viewportWidth',
    'viewportHeight',
  ].every(key => typeof fields[key] === 'number' && Number.isFinite(fields[key]))
  && (fields.viewportWidth as number) > 0
  && (fields.viewportHeight as number) > 0
}

/**
 * The expression that `pageFrameOnScreen` evaluates: the whole page viewport as a box, and its size, in page CSS px.
 */
const VIEWPORT_GEOMETRY_EXPRESSION = '({ x: 0, y: 0, width: window.innerWidth, height: window.innerHeight, viewportWidth: window.innerWidth, viewportHeight: window.innerHeight })'

/**
 * Map a box of the page, which `geometry` states with the size of the page viewport, to the screen of the host page:
 * where the Browser tab `tabId` draws it.
 *
 * It maps through `fitFrame` and `pageToPane`, the mapping that the pane itself uses. The page viewport stands in for
 * the frame's size, which is the same size in DIP while the page is not zoomed. The tests never zoom a page. The center
 * of the box must be inside the drawn frame, because a point outside it reaches no page element.
 */
async function pageBoxOnScreen(page: Page, tabId: string, what: string, geometry: unknown): Promise<ScreenBox> {
  if (!isElementGeometry(geometry))
    throw new TypeError(`The page states no box for ${what}: ${JSON.stringify(geometry)}`)
  const viewport = await browserPane(page, tabId).getByTestId('browser-viewport').boundingBox()
  if (viewport === null)
    throw new Error(`The Browser tab ${tabId} shows no viewport.`)
  const metrics = {
    deviceWidth: geometry.viewportWidth,
    deviceHeight: geometry.viewportHeight,
    pageScaleFactor: 1,
    offsetTop: 0,
  }
  const drawn = fitFrame({ width: viewport.width, height: viewport.height }, { width: metrics.deviceWidth, height: metrics.deviceHeight })
  const box = pageToPane(geometry, drawn, metrics)
  if (drawn === null || box === null)
    throw new Error(`The Browser tab ${tabId} draws no frame to find ${what} in.`)
  const center = { x: box.x + box.width / 2, y: box.y + box.height / 2 }
  if (center.x < drawn.x || center.x >= drawn.x + drawn.width || center.y < drawn.y || center.y >= drawn.y + drawn.height)
    throw new Error(`The center of ${what} is outside the drawn frame of the Browser tab ${tabId}; scroll it into view first.`)
  return {
    x: viewport.x + box.x,
    y: viewport.y + box.y,
    width: box.width,
    height: box.height,
  }
}

/**
 * The box of the page element that `locator` addresses, on the screen of the host page: where the Browser tab `tabId`
 * draws that element.
 *
 * - `locator` is a locator of the browser CLI: a ref, or `css=<selector>`.
 * - It reads the element's box and the page viewport through `leapmux browser eval`, which acts as the user, so the user
 *   must control the tab.
 * - The center of the element must be in the page viewport; see `pageBoxOnScreen`.
 */
export async function pageElementBoxOnScreen(page: Page, cli: CLIConfigDir, tabId: string, locator: string): Promise<ScreenBox> {
  const result = await browserCLI(cli, [
    'eval',
    ELEMENT_GEOMETRY_EXPRESSION,
    '--on',
    locator,
    '--tab',
    tabId,
  ]) as { eval?: unknown }
  return pageBoxOnScreen(page, tabId, locator, result.eval)
}

/**
 * The box on the screen of the host page where the Browser tab `tabId` draws the page: the frame without the
 * letterbox around it. A page viewport whose aspect differs from the pane's leaves a letterbox, where a press reaches
 * no page element. It reads the page viewport through `leapmux browser eval`, so the user must control the tab.
 */
export async function pageFrameOnScreen(page: Page, cli: CLIConfigDir, tabId: string): Promise<ScreenBox> {
  const result = await browserCLI(cli, [
    'eval',
    VIEWPORT_GEOMETRY_EXPRESSION,
    '--tab',
    tabId,
  ]) as { eval?: unknown }
  return pageBoxOnScreen(page, tabId, 'the page viewport', result.eval)
}

/** The center of a box on the screen. */
export function screenBoxCenter(box: ScreenBox): { x: number, y: number } {
  return { x: box.x + box.width / 2, y: box.y + box.height / 2 }
}

/** Click the center of the page element that `locator` addresses through the canvas of the Browser tab `tabId`. */
export async function clickPageElement(page: Page, cli: CLIConfigDir, tabId: string, locator: string): Promise<void> {
  const center = screenBoxCenter(await pageElementBoxOnScreen(page, cli, tabId, locator))
  await page.mouse.click(center.x, center.y)
}

/** Start the element picker of the Browser tab `tabId` with the toolbar's Select Element button. */
export async function startElementPicker(page: Page, tabId: string): Promise<void> {
  const pick = browserPane(page, tabId).getByTestId('browser-pick')
  await pick.click()
  await expect(pick, `the picker of the Browser tab ${tabId} is on`).toHaveAttribute('aria-pressed', 'true')
}

/**
 * Pick the page element that `locator` addresses in the Browser tab `tabId`: start the picker, click the element
 * through the canvas, and return the pick's popover once it shows. The picker takes control for the user, so the
 * user's CLI reads the element's box after the start, even in a tab that an agent controlled.
 */
export async function pickPageElement(page: Page, cli: CLIConfigDir, tabId: string, locator: string): Promise<Locator> {
  await startElementPicker(page, tabId)
  await clickPageElement(page, cli, tabId, locator)
  const popover = browserPane(page, tabId).getByTestId('browser-pick-popover')
  await expect(popover, `the pick of ${locator} opens its popover`).toBeVisible()
  return popover
}

/**
 * The ref that a snapshot of the Browser tab `tabId` gives the element of `role` and accessible `name`, such as
 * `region` and `Status`. `get` and `is` take only a ref, not a CSS selector.
 *
 * The snapshot runs as the user, which either controller allows. An element that the snapshot does not list throws,
 * with the snapshot in the message.
 */
export async function browserRef(cli: CLIConfigDir, tabId: string, role: string, name: string): Promise<string> {
  const { snapshot } = await browserCLI(cli, ['snapshot', '--tab', tabId]) as { snapshot: string }
  const line = new RegExp(`(?:^|\\s)${escapeRegExp(role)} "${escapeRegExp(name)}" \\[ref=(e\\d+)\\]`, 'm')
  const ref = line.exec(snapshot)?.[1]
  if (ref === undefined)
    throw new Error(`The snapshot of the Browser tab ${tabId} lists no ${role} "${name}":\n${snapshot}`)
  return ref
}

/** The text of the element of `role` and accessible `name` in the Browser tab `tabId`, read as the user. */
export async function browserElementText(cli: CLIConfigDir, tabId: string, role: string, name: string): Promise<string> {
  const ref = await browserRef(cli, tabId, role, name)
  return (await browserCLI(cli, ['get', 'text', ref, '--tab', tabId]) as { value: string }).value
}

/** Evaluate `expression` in the page of the Browser tab `tabId`, as the user. */
export async function browserEval<T = unknown>(cli: CLIConfigDir, tabId: string, expression: string): Promise<T> {
  return (await browserCLI(cli, ['eval', expression, '--tab', tabId]) as { eval: T }).eval
}

/**
 * Run `leapmux browser <args>` with `cli`, the administrator's credential from `mintCLITokenForAdmin`, and return the
 * `data` of its JSON envelope. A refusal throws `CLIError`: a refusal of the Worker has the code `browser_refused`.
 *
 * The command runs outside every LeapMux tab, because `runCLI` removes the variables of a tab. So:
 * - It uses a direct account grant with browser:write.
 * - A leaf that acts on one browser tab needs `--tab <id>`, because no calling tab supplies a default one.
 * - `list` lists every browser tab of the sole online Worker.
 */
export function browserCLI(cli: CLIConfigDir, args: readonly string[]): Promise<unknown> {
  return runCLI(cli, ['browser', ...args])
}
