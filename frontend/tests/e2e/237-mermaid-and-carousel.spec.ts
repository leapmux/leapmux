import type { Locator, Page } from '@playwright/test'
import { Buffer } from 'node:buffer'
import { mkdirSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test as base } from './fixtures'
import { settleFrames, settleTransitions } from './helpers/frames'
import { encodePng } from './helpers/png'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { solidPngBytes } from './helpers/toolImages'
import { PHONE_METRICS, touchSwipe } from './helpers/touch'
import {
  agentTabs,
  assistantBubbles,
  chatScrollContainer,
  chatScrollTop,
  readAttached,
  stableBox,
} from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'

/** Valid 1x1 PNG so Chromium decodes it with naturalWidth === 1. */
const TINY_PNG_BYTES = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=',
  'base64',
)

const TINY_SVG_SOURCE = '<svg xmlns="http://www.w3.org/2000/svg" width="32" height="32"><rect width="32" height="32" fill="#3b82f6"/></svg>'

const test = base.extend({
  agentWorkingDir: async ({}, use) => {
    const dir = realpathSync(createTestDirectory('mermaid-carousel-repo-'))
    mkdirSync(join(dir, 'docs'), { recursive: true })
    writeFileSync(
      join(dir, 'docs', 'guide.md'),
      '# Local Guide Heading\n\nGuide body marker.\n',
    )
    writeFileSync(join(dir, 'docs', 'arch.png'), TINY_PNG_BYTES)
    writeFileSync(join(dir, 'docs', 'report.png'), solidPngBytes(280, 160))
    writeFileSync(join(dir, 'docs', 'icon.svg'), TINY_SVG_SOURCE)
    try {
      await use(dir)
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  },
  authenticatedWorkspace: async ({ authenticatedWorkspace, leapmuxServer }, use) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, authenticatedWorkspace.workspaceId)
    await use(authenticatedWorkspace)
  },
})

interface PageSecurityMonitors {
  evilRequests: string[]
  consoleErrors: string[]
  pageErrors: string[]
  readCspViolations: () => Promise<string[]>
  expectClean: () => Promise<void>
}

async function installSecurityMonitors(page: Page): Promise<PageSecurityMonitors> {
  const evilRequests: string[] = []
  const consoleErrors: string[] = []
  const pageErrors: string[] = []

  page.on('request', (req) => {
    if (req.url().includes('evil.example'))
      evilRequests.push(req.url())
  })
  page.on('console', (msg) => {
    if (msg.type() === 'error')
      consoleErrors.push(msg.text())
  })
  page.on('pageerror', (err) => {
    pageErrors.push(err.message)
  })

  await page.evaluate(() => {
    const w = window as unknown as { __e2eCspViolations?: string[] }
    w.__e2eCspViolations = []
    document.addEventListener('securitypolicyviolation', (event) => {
      w.__e2eCspViolations!.push(`${event.violatedDirective}: ${event.blockedURI}`)
    })
  })

  const readCspViolations = () =>
    page.evaluate(() => {
      const w = window as unknown as { __e2eCspViolations?: string[] }
      return w.__e2eCspViolations ?? []
    })

  return {
    evilRequests,
    consoleErrors,
    pageErrors,
    readCspViolations,
    expectClean: async () => {
      expect(evilRequests).toEqual([])
      expect(await readCspViolations()).toEqual([])
      expect(consoleErrors).toEqual([])
      expect(pageErrors).toEqual([])
    },
  }
}

async function expectSlide(deck: Locator, number: number) {
  const active = deck.locator(`[data-carousel-slide="${number - 1}"]`)
  await expect(active).not.toHaveAttribute('inert')
  await expect(deck.getByRole('button', { name: `Go to Slide ${number}` })).toHaveAttribute('aria-current', 'true')
  await expect(deck.locator('[data-carousel-slide]:not([inert])')).toHaveCount(1)
  await expect.poll(() => active.evaluate((el) => {
    const track = el.parentElement!
    return Math.abs(el.getBoundingClientRect().left - track.getBoundingClientRect().left)
  })).toBeLessThanOrEqual(1)
}

const longDeck = [
  'Slide navigation check',
  '',
  '```carousel',
  '## First slide',
  '',
  'Swipe to read the report.',
  '<!-- slide -->',
  '## Release checks',
  '',
  'The desktop and mobile builds passed. The remaining checks cover keyboard navigation and touch input.',
  '',
  '| Platform | Build | Status |',
  '| --- | --- | --- |',
  '| Linux | Desktop | Passed |',
  '| macOS | Desktop | Passed |',
  '| Android | Web | Passed |',
  '',
  '### Detailed findings',
  '',
  ...Array.from({ length: 50 }, (_, index) => `- Report finding ${index + 1}`),
  '<!-- slide -->',
  '## Last slide',
  '',
  'End of report.',
  '```',
].join('\n')

test.describe('carousel touch navigation', () => {
  test.use(PHONE_METRICS)

  test('continues a pinch over a slide image in the viewer and preserves the reading position', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    const answer = [
      ...Array.from({ length: 24 }, (_, i) => `Section ${i}.\n`),
      '```carousel',
      '![Report](./docs/report.png)',
      '<!-- slide -->',
      'Next slide',
      '```',
      '',
      ...Array.from({ length: 24 }, (_, i) => `Paragraph ${i}.\n`),
    ].join('\n')
    await sendScriptedMarkdownTurn(page, modelScript, { prompt: 'Show a report in the middle of a long reply.', answer })
    const deck = assistantBubbles(page).locator('[data-carousel-block]')
    const image = deck.locator('img')
    await readAttached(image, 'slide image', (elements) => {
      const attached = elements.find(el => el.isConnected)
      if (!attached)
        return null
      attached.scrollIntoView({ block: 'center', behavior: 'instant' })
      return true
    })
    const box = await stableBox(image)
    const before = await chatScrollTop(page)
    expect(before).toBeGreaterThan(0)
    const viewer = page.getByTestId('image-expand-dialog')
    const enlarged = viewer.locator('[data-panzoom-surface] img')
    const x = box.x + box.width * 0.4
    const y = box.y + box.height * 0.6
    const contacts = (radius: number, dx = 0) => [
      { id: 1, x: x + dx - radius, y },
      { id: 2, x: x + dx + radius, y },
    ]
    const cdp = await page.context().newCDPSession(page)
    try {
      await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: contacts(36) })
      await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: contacts(54) })
      await expect(viewer).toBeVisible()
      const first = await stableBox(enlarged)
      expect(first.width).toBeGreaterThan(box.width)
      await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: contacts(90, 18) })
      await expect.poll(async () => (await enlarged.boundingBox())?.width).toBeGreaterThan(first.width * 1.5)
      const zoomed = await stableBox(enlarged)
      expect(Math.abs(zoomed.x + zoomed.width * 0.4 - (x + 18))).toBeLessThan(2)
      expect(Math.abs(zoomed.y + zoomed.height * 0.6 - y)).toBeLessThan(2)
      expect(await page.evaluate(() => window.visualViewport?.scale)).toBe(1)
    }
    finally {
      await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
      await cdp.detach()
    }
    await viewer.getByRole('button', { name: 'Fit to View' }).tap()
    await expect.poll(async () => (await enlarged.boundingBox())?.width).toBeLessThan(PHONE_METRICS.viewport.width)
    await viewer.getByRole('button', { name: 'Close', exact: true }).tap()
    await expect(viewer).toBeHidden()
    await expectSlide(deck, 1)
    expect(await chatScrollTop(page)).toBe(before)
    await touchSwipe(page, { from: { x: x + 80, y }, to: { x: x - 70, y } })
    await expectSlide(deck, 2)
    await expect(viewer).toBeHidden()
  })

  test('scrolls over an image without expanding it and opens it on a tap', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    const answer = [
      '```carousel',
      '![Report](./docs/report.png)',
      '<!-- slide -->',
      'Next slide',
      '```',
      '',
      ...Array.from({ length: 40 }, (_, i) => `Paragraph ${i}.\n`),
    ].join('\n')
    await sendScriptedMarkdownTurn(page, modelScript, { prompt: 'Show the illustrated report.', answer })
    const image = assistantBubbles(page).locator('[data-carousel-block] img')
    await chatScrollContainer(page).evaluate((el) => {
      el.scrollTop = 0
    })
    await expect(image).toBeInViewport()
    const viewer = page.getByTestId('image-expand-dialog')
    const box = await stableBox(image)
    const x = box.x + box.width / 2
    const y = box.y + box.height / 2
    // Chromium sends a click after a short vertical drag that does not start a scroll.
    await touchSwipe(page, { from: { x, y }, to: { x, y: y - 12 } })
    await settleFrames(page)
    await expect(viewer).toBeHidden()

    const scroll = await chatScrollContainer(page).evaluateHandle(el => ({
      done: new Promise<void>(resolve => el.addEventListener('scrollend', () => resolve(), { once: true })),
    }))
    const before = await chatScrollTop(page)
    await touchSwipe(page, { from: { x, y }, to: { x, y: y - 100 } })
    await expect.poll(() => chatScrollTop(page)).toBeGreaterThan(before)
    await scroll.evaluate(state => state.done)
    await scroll.dispose()
    await expect(viewer).toBeHidden()
    await image.tap()
    await expect(viewer).toBeVisible()
    await viewer.getByRole('button', { name: 'Close', exact: true }).tap()
  })

  test('swipes between slides inline and expanded without opening drawers or losing vertical scrolling', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await sendScriptedMarkdownTurn(page, modelScript, { prompt: 'Show a report on slides.', answer: longDeck })
    const inline = assistantBubbles(page).locator('[data-carousel-block]').first()
    const swipe = async (deck: Locator, dx: number, dy = 0) => {
      const track = deck.locator('[data-carousel-track]')
      await track.scrollIntoViewIfNeeded()
      const box = await stableBox(track)
      const x = box.x + box.width / 2
      const y = box.y + box.height / 2
      await touchSwipe(page, { from: { x, y }, to: { x: x + dx, y: y + dy } })
    }
    await expectSlide(inline, 1)
    await swipe(inline, 110)
    await expectSlide(inline, 1)
    await swipe(inline, -110)
    await expectSlide(inline, 2)
    await swipe(inline, 110)
    await expectSlide(inline, 1)
    await expect(page.getByTestId('mobile-drawer-left')).not.toBeInViewport()
    await expect(page.getByTestId('mobile-drawer-right')).not.toBeInViewport()
    await inline.getByRole('button', { name: 'Expand Slides' }).tap()
    const dialog = page.getByTestId('carousel-expand-dialog')
    await expectSlide(dialog, 1)
    await swipe(dialog, -110)
    await expectSlide(dialog, 2)
    await test.info().attach('mobile-carousel', { body: await dialog.screenshot(), contentType: 'image/png' })
    // A new touch during vertical momentum stops that scroll before it can move the deck.
    const slide = dialog.locator('[data-carousel-slide="1"]')
    const scroll = await slide.evaluateHandle(el => ({
      done: new Promise<void>(resolve => el.addEventListener('scrollend', () => resolve(), { once: true })),
    }))
    await swipe(dialog, 4, -170)
    await expect.poll(() => slide.evaluate(el => el.scrollTop)).toBeGreaterThan(0)
    await scroll.evaluate(state => state.done)
    await scroll.dispose()
    await expectSlide(dialog, 2)
    await swipe(dialog, 110)
    await expectSlide(dialog, 1)
    await dialog.getByRole('button', { name: 'Go to Slide 3' }).tap()
    await expectSlide(dialog, 3)
    await dialog.getByRole('button', { name: 'Close', exact: true }).tap()
    await expect(dialog).toBeHidden()
    await expectSlide(inline, 3)
    await swipe(inline, -110)
    await expectSlide(inline, 3)
    await expect(page.getByTestId('mobile-drawer-right')).not.toBeInViewport()
  })
})

test.describe('mermaid diagrams, carousel blocks, and pan-zoom image viewing', () => {
  test('renders Mermaid diagrams with theme palette, source toggle, external/local links, expand pan/zoom + text selection, and zero exfiltration', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    const monitors = await installSecurityMonitors(page)

    const reply = [
      'Mermaid verification reply:',
      '',
      '```mermaid',
      'flowchart LR',
      '  A@{ img: "https://evil.example/leak.png", label: "x" } --> B[Open Docs]',
      '  B --> C[Local Guide]',
      '  C --> D[Blocked JS]',
      '  classDef accent fill:#2563eb,stroke:#1d4ed8,color:#ffffff',
      '  class B accent',
      '  click B "https://example.com/docs"',
      '  click C "./docs/guide.md"',
      '  click D "javascript:alert(1)"',
      '```',
      '',
      '```mermaid',
      '%%{init: {"themeVariables": {"pie1": "#ff0000"}}}%%',
      'pie title Budget',
      '  "Compute" : 60',
      '  "Storage" : 40',
      '```',
      '',
      '```mermaid',
      'classDiagram',
      '  class A',
      '  class B',
      '  A --> B',
      '  style A fill:url(https://evil.example/p.svg)',
      '  style B fill:var(--page-secret)',
      '```',
    ].join('\n')

    await sendScriptedMarkdownTurn(page, modelScript, { prompt: 'Render Mermaid diagrams.', answer: reply })

    const bubble = assistantBubbles(page).filter({ hasText: 'Mermaid verification reply:' }).first()
    const cards = bubble.locator('[data-mermaid-card]')
    const svgs = bubble.locator('[data-mermaid-block] svg')
    await expect(cards).toHaveCount(3)
    await expect(svgs).toHaveCount(3)
    await expect(svgs.nth(0)).toBeVisible()
    await expect(svgs.nth(1)).toBeVisible()
    await expect(svgs.nth(2)).toBeVisible()

    // Zero <image> elements, zero url(...), zero var(--page-secret), and theme --pele-series-1 preserved.
    await expect(bubble.locator('[data-mermaid-block] svg image')).toHaveCount(0)
    const svgCheck = await readAttached(svgs, 'mermaid SVGs', (els) => {
      const connected = els.filter(el => el.isConnected)
      if (connected.length < 3)
        return null
      const htmls = connected.map(el => el.outerHTML)
      const pieSeries1 = getComputedStyle(connected[1]!).getPropertyValue('--pele-series-1').trim()
      return {
        hasUrl: htmls.some(h => h.includes('url(')),
        hasPageSecret: htmls.some(h => h.includes('--page-secret')),
        hasPieOverride: htmls.some(h => h.toLowerCase().includes('#ff0000')),
        pieSeries1,
      }
    })
    expect(svgCheck.hasUrl).toBe(false)
    expect(svgCheck.hasPageSecret).toBe(false)
    expect(svgCheck.hasPieOverride).toBe(false)
    expect(svgCheck.pieSeries1).not.toBe('')
    expect(svgCheck.pieSeries1.toLowerCase()).not.toBe('#ff0000')
    expect(svgCheck.pieSeries1.toLowerCase()).not.toBe('rgb(255, 0, 0)')

    // Diagram | Source toggle switches cleanly with no duplicate injected copy button.
    const firstCard = cards.nth(0)
    await firstCard.getByRole('radio', { name: 'Source' }).click()
    await expect(firstCard.locator('[data-no-code-copy] pre')).toBeVisible()
    await expect(firstCard.locator('[data-no-code-copy] .copy-code-button')).toHaveCount(0)
    await firstCard.getByRole('radio', { name: 'Diagram' }).click()
    await expect(firstCard.locator('[data-mermaid-block] svg')).toBeVisible()

    // javascript: node has no link role or data-diagram-* attribute.
    const blockedNodeHasLink = await readAttached(
      firstCard.locator('[data-mermaid-block] svg'),
      'blocked javascript node',
      (els) => {
        const svg = els.find(el => el.isConnected)
        if (!svg)
          return null
        const textEl = Array.from(svg.querySelectorAll('text')).find(t => t.textContent?.includes('Blocked JS'))
        if (!textEl)
          return null
        return Boolean(textEl.closest('[role="link"], [data-diagram-link], [data-diagram-local-link]'))
      },
    )
    expect(blockedNodeHasLink).toBe(false)

    // Clicking local diagram link opens docs/guide.md in FileViewer.
    const localNode = firstCard.locator('[data-diagram-local-link="./docs/guide.md"]').first()
    await expect(localNode).toBeVisible()
    await localNode.click()
    const fileContent = page.locator('[data-testid="file-viewer-content"]:visible').first()
    await expect(fileContent.getByRole('heading', { level: 1, name: 'Local Guide Heading' })).toBeVisible()

    // Return to agent tab and click external diagram link -> UntrustedLinkDialog appears.
    await agentTabs(page).first().click()
    const extNode = firstCard.locator('[data-diagram-link="https://example.com/docs"]').first()
    await expect(extNode).toBeVisible()
    await extNode.click()
    const untrustedDialog = page.getByTestId('untrusted-link-dialog')
    await expect(untrustedDialog).toBeVisible()
    await expect(untrustedDialog.getByTestId('untrusted-link-target')).toHaveText('https://example.com/docs')
    await untrustedDialog.getByTestId('untrusted-link-cancel').click()
    await expect(untrustedDialog).toBeHidden()

    // Expand button opens <Dialog huge> with PanZoomViewport:
    // dragging across SVG <text> selects text without panning; dragging background pans.
    await firstCard.getByRole('button', { name: 'Expand Diagram' }).click()
    const expandDialog = page.getByTestId('mermaid-expand-dialog')
    await expect(expandDialog).toBeVisible()
    const surface = expandDialog.locator('[data-panzoom-surface]')
    await expect(surface.locator('[data-mermaid-block] svg')).toBeVisible()

    const transform = () => surface.evaluate(el => (el as HTMLElement).style.transform)
    // The viewer fits the diagram one frame after the SVG appears, and the fit moves each label.
    await expect.poll(transform).toMatch(/^scale\(/)
    const transformBeforeTextDrag = await transform()
    const labelBox = await surface.locator('[data-mermaid-block] svg text').filter({ hasText: 'Open Docs' }).first().boundingBox()
    expect(labelBox).not.toBeNull()
    await page.mouse.move(labelBox!.x + 2, labelBox!.y + labelBox!.height / 2)
    await page.mouse.down()
    await page.mouse.move(labelBox!.x + labelBox!.width - 2, labelBox!.y + labelBox!.height / 2, { steps: 6 })
    await page.mouse.up()

    const transformAfterTextDrag = await transform()
    const selectedText = await page.evaluate(() => window.getSelection()?.toString() ?? '')
    expect(transformAfterTextDrag).toBe(transformBeforeTextDrag)
    expect(selectedText.length).toBeGreaterThan(0)

    // Clear selection and drag the background viewport to pan.
    await page.evaluate(() => window.getSelection()?.removeAllRanges())
    const stageBox = await expandDialog.locator('[data-panzoom-stage]').boundingBox()
    expect(stageBox).not.toBeNull()
    const bgX = stageBox!.x + 24
    const bgY = stageBox!.y + stageBox!.height - 24
    await page.mouse.move(bgX, bgY)
    await page.mouse.down()
    await page.mouse.move(bgX + 80, bgY - 40, { steps: 6 })
    await page.mouse.up()

    await expect.poll(() =>
      surface.evaluate(el => (el as HTMLElement).style.transform),
    ).not.toBe(transformAfterTextDrag)

    await expandDialog.getByRole('button', { name: 'Close' }).click()
    await expect(expandDialog).toBeHidden()

    await monitors.expectClean()
  })

  test('pages with horizontal trackpad input and scrolls a tall expanded slide below the controls', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await sendScriptedMarkdownTurn(page, modelScript, { prompt: 'Show the full report on slides.', answer: longDeck })
    const inline = assistantBubbles(page).locator('[data-carousel-block]').first()
    await expectSlide(inline, 1)
    await inline.locator('[data-carousel-track]').hover()
    await page.mouse.wheel(120, 0)
    await expectSlide(inline, 2)
    await inline.getByRole('button', { name: 'Expand Slides' }).click()
    const dialog = page.getByTestId('carousel-expand-dialog')
    await expectSlide(dialog, 2)
    const active = dialog.locator('[data-carousel-slide="1"]')
    const heading = active.getByRole('heading', { name: 'Release checks' })
    const box = await stableBox(active)
    const title = await stableBox(heading)
    expect(title.x - box.x).toBeGreaterThanOrEqual(12)
    expect(title.y - box.y).toBeGreaterThanOrEqual(12)
    expect(box.height).toBeGreaterThan(480)
    const dots = dialog.getByRole('group', { name: 'Slide navigation' })
    const nav = await stableBox(dots)
    await test.info().attach('expanded-carousel', { body: await dialog.screenshot(), contentType: 'image/png' })
    await active.hover()
    await page.mouse.wheel(0, 2000)
    await expect(active.getByText('Report finding 50', { exact: true })).toBeInViewport()
    expect(await stableBox(dots)).toEqual(nav)
    await page.mouse.wheel(-120, 0)
    await expectSlide(dialog, 1)
    await page.keyboard.press('End')
    await expectSlide(dialog, 3)
    await page.keyboard.press('Escape')
    await expect(dialog).toBeHidden()
    await expectSlide(inline, 3)
  })

  test('navigates Carousel slides with inert off-screen slides, literal fenced slide comments, local images, nested Mermaid, and the expanded carousel', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    const monitors = await installSecurityMonitors(page)

    const reply = [
      'Carousel verification reply:',
      '',
      '````carousel',
      '![Architecture](./docs/arch.png)',
      '<!-- slide -->',
      '```ts',
      '/*',
      '<!-- slide -->',
      '*/',
      'export const intact = true',
      '```',
      '<!-- slide -->',
      'UNIQUE_SLIDE_THREE_MARKER',
      '',
      '```mermaid',
      'flowchart LR',
      '  SlideThreeStart --> SlideThreeEnd',
      '```',
      '````',
    ].join('\n')

    await sendScriptedMarkdownTurn(page, modelScript, { prompt: 'Render Carousel deck.', answer: reply })

    const bubble = assistantBubbles(page).filter({ hasText: 'Carousel verification reply:' }).first()
    const carousel = bubble.locator('[data-carousel-block]').first()
    await expect(carousel).toBeVisible()
    await expect(carousel).toContainText('1 / 3')

    const slide0 = carousel.locator('[data-carousel-slide="0"]')
    const slide1 = carousel.locator('[data-carousel-slide="1"]')
    const slide2 = carousel.locator('[data-carousel-slide="2"]')

    // Slide 1 hydrates local image visibly while Slides 2 and 3 carry inert.
    const slide0Img = slide0.locator('[data-local-image="./docs/arch.png"] img')
    await expect(slide0Img).toBeVisible()
    await expect(slide0Img).toHaveAttribute('src', /^blob:/u)
    await expect.poll(() =>
      readAttached(slide0Img, 'slide 1 image naturalWidth', (els) => {
        const img = els.find(el => el.isConnected) as HTMLImageElement | undefined
        return img ? img.naturalWidth : null
      }),
    ).toBeGreaterThan(0)
    await expect(slide0).not.toHaveAttribute('inert')
    await expect(slide1).toHaveAttribute('inert', '')
    await expect(slide2).toHaveAttribute('inert', '')

    // Next advances to 2 / 3 with literal <!-- slide --> preserved inside TypeScript block.
    await carousel.getByRole('button', { name: 'Next Slide' }).click()
    await expect(carousel).toContainText('2 / 3')
    await expect(slide0).toHaveAttribute('inert', '')
    await expect(slide1).not.toHaveAttribute('inert')
    await expect(slide1).toContainText('<!-- slide -->')
    await expect(slide1).toContainText('export const intact = true')

    await carousel.getByRole('button', { name: 'Expand Slides' }).click()
    const dialog = page.getByTestId('carousel-expand-dialog')
    await expect(dialog).toBeVisible()
    await expectSlide(dialog, 2)
    await expect(dialog.getByRole('button', { name: 'Go to Slide', exact: true })).toHaveCount(0)
    await expect(dialog.getByRole('searchbox')).toHaveCount(0)
    await dialog.getByRole('button', { name: 'Search Slides' }).click()
    await expect(dialog.getByRole('searchbox')).toBeFocused()
    await dialog.getByRole('searchbox').fill('UNIQUE_SLIDE_THREE_MARKER')
    await expect(dialog).toContainText('1 of 3 slides')
    await expectSlide(dialog, 3)
    await page.keyboard.press('Escape')
    await expect(dialog.getByRole('searchbox')).toHaveCount(0)
    await expect(dialog.getByRole('button', { name: 'Search Slides' })).toBeFocused()
    await dialog.getByRole('button', { name: 'Close', exact: true }).click()
    await expect(dialog).toBeHidden()
    await expect(carousel).toContainText('3 / 3')
    await expect(slide2).not.toHaveAttribute('inert')
    await expect(slide2.locator('[data-mermaid-block] svg')).toBeVisible()

    await carousel.getByRole('button', { name: 'Expand Slides' }).click()
    await dialog.getByRole('button', { name: 'Expand Diagram' }).click()
    const diagram = page.getByTestId('mermaid-expand-dialog')
    await diagram.getByRole('button', { name: 'Open in Tab' }).click()
    await expect(diagram).toBeHidden()
    await expect(page.getByTestId('image-tab-header')).toBeVisible()
    await expect(dialog).toBeHidden()
    await expect(page.locator('[data-panzoom-surface]:visible')).toContainText('SlideThreeEnd')

    await monitors.expectClean()
  })

  test('renders PNG and SVG files in FileViewer through PanZoomViewport with zoom toolbar and img-isolated SVG', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    const monitors = await installSecurityMonitors(page)

    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Link image files.',
      answer: 'Open [PNG image](./docs/arch.png) and [SVG image](./docs/icon.svg).',
    })

    const bubble = assistantBubbles(page).filter({ hasText: 'PNG image' }).first()
    await bubble.locator('[data-local-link="./docs/arch.png"]').first().click()

    const viewer = page.locator('[data-testid="file-viewer-content"]:visible').first()
    const surface = viewer.locator('[data-panzoom-surface]')
    const zoomLabelEl = viewer.getByTestId('panzoom-label')
    const pngImg = surface.locator('img')
    await expect(pngImg).toBeVisible()
    await expect(pngImg).toHaveAttribute('src', /^blob:/u)
    await expect(zoomLabelEl).toBeVisible()
    const fitLabel = (await zoomLabelEl.textContent())?.trim() ?? ''
    expect(fitLabel).not.toBe('')

    await viewer.getByRole('button', { name: 'Actual Size (100%)' }).click()
    await expect(zoomLabelEl).toHaveText('100%')
    await expect.poll(() =>
      surface.evaluate(el => (el as HTMLElement).style.transform),
    ).toContain('scale(1)')
    const transform100 = await surface.evaluate(el => (el as HTMLElement).style.transform)

    await viewer.getByRole('button', { name: 'Zoom In' }).click()
    await expect(zoomLabelEl).toHaveText('125%')
    await expect.poll(() =>
      surface.evaluate(el => (el as HTMLElement).style.transform),
    ).not.toBe(transform100)

    await viewer.getByRole('button', { name: 'Zoom Out' }).click()
    await expect(zoomLabelEl).toHaveText('100%')

    await viewer.getByRole('button', { name: 'Fit to View' }).click()
    await expect(zoomLabelEl).toHaveText(fitLabel)

    // Open ./docs/icon.svg -> must stay isolated inside <img src="blob:..."> with zero inline <svg> in surface.
    await agentTabs(page).first().click()
    await bubble.locator('[data-local-link="./docs/icon.svg"]').first().click()

    const svgViewer = page.locator('[data-testid="file-viewer-content"]:visible').first()
    const svgSurface = svgViewer.locator('[data-panzoom-surface]')
    const svgImg = svgSurface.locator('img')
    await expect(svgImg).toBeVisible()
    await expect(svgImg).toHaveAttribute('src', /^blob:/u)
    await expect(svgSurface.locator('svg')).toHaveCount(0)

    await monitors.expectClean()
  })
  for (const ext of ['svg', 'png']) {
    test(`preserves viewer position while replacing a decoded ${ext}`, async ({ page, authenticatedWorkspace, modelScript }) => {
      const path = join(authenticatedWorkspace.workingDir!, 'docs', `swap.${ext}`)
      const write = (color: string, size = 1600) => {
        if (ext === 'svg') {
          writeFileSync(path, `<svg xmlns="http://www.w3.org/2000/svg" width="${size}" height="${size}">\n${
            (`<rect width="100" height="100" fill="${color}"/>\n`).repeat(200)}</svg>`)
        }
        else {
          const alternate = encodePng({
            width: size,
            height: size,
            colorType: 0,
            scanlines: Buffer.alloc((size + 1) * size),
          })
          writeFileSync(path, color === 'red'
            ? solidPngBytes(size, size)
            : alternate)
        }
      }
      write('red')
      await sendScriptedMarkdownTurn(page, modelScript, {
        prompt: 'Link the file.',
        answer: `Inspect [picture](./docs/swap.${ext}).`,
      })
      await assistantBubbles(page).getByRole('button', { name: 'picture' }).click()
      const viewer = page.locator('[data-testid="file-viewer-content"]:visible')
      const surface = viewer.locator('[data-panzoom-surface]')
      const img = surface.locator('img:visible')
      const transform = () => surface.evaluate((el) => {
        const m = new DOMMatrixReadOnly(getComputedStyle(el).transform)
        return {
          scaleX: m.a,
          scaleY: m.d,
          x: m.e,
          y: m.f,
        }
      })
      const decoded = () => img.evaluate(el => el instanceof HTMLImageElement && el.complete && el.naturalWidth
        ? el.src
        : '')
      await expect.poll(decoded).toMatch(/^blob:/u)
      await viewer.getByRole('button', { name: 'Actual Size (100%)' }).click()
      await viewer.getByRole('button', { name: 'Zoom In' }).click()
      await settleFrames(page)
      await settleTransitions(surface)
      const stage = viewer.locator('[data-panzoom-stage]')
      const box = (await stage.boundingBox())!
      const x = box.x + box.width / 2
      const y = box.y + box.height / 2
      await page.mouse.move(x, y)
      await page.mouse.down()
      await page.mouse.move(x + 85, y - 50, { steps: 8 })
      await page.mouse.up()
      await settleFrames(page)
      const before = await transform()
      expect(before.scaleX).toBeCloseTo(1.25, 3)
      expect(before.scaleY).toBeCloseTo(1.25, 3)
      expect(before.x).toBeGreaterThan(1)
      expect(before.y).toBeLessThan(-1)
      const expectTransform = async () => {
        const current = await transform()
        for (const axis of Object.keys(before) as (keyof typeof before)[])
          expect(current[axis]).toBeCloseTo(before[axis], 3)
      }
      const src = await decoded()
      write('blue')
      await expect.poll(async () => {
        const next = await decoded()
        return next !== '' && next !== src
      }).toBe(true)
      await settleFrames(page)
      const after = await transform()
      await expectTransform()
      if (ext === 'svg') {
        await expect(surface.locator('svg')).toHaveCount(0)
        const zoomed = async () => {
          await expect.poll(decoded).toMatch(/^blob:/u)
          await settleFrames(page)
          await expectTransform()
        }
        const sourcePosition = (top?: number) => viewer.locator('[data-code-view]').evaluate((code, top) => {
          for (let pane = code.parentElement; pane; pane = pane.parentElement) {
            if (pane.dataset.testid === 'file-viewer-content')
              break
            if (pane.clientHeight <= 0 || pane.scrollHeight <= pane.clientHeight || getComputedStyle(pane).overflowY !== 'auto')
              continue
            if (top !== undefined)
              pane.scrollTop = top
            return pane.scrollTop
          }
          return null
        }, top)
        const offsets = [
          { mode: 'Side-by-side', top: 570, color: 'lime' },
          { mode: 'Source', top: 930, color: 'cyan' },
        ]
        for (const { mode, top, color } of offsets) {
          await page.getByRole('button', { name: `${mode} view` }).click()
          if (mode === 'Side-by-side')
            await zoomed()
          const line = viewer.locator('[data-line-num="100"]').first()
          await expect(line).toBeVisible()
          await settleFrames(page)
          expect(await sourcePosition(top)).toBe(top)
          write(color)
          await expect(line).toContainText(color)
          await settleFrames(page)
          await expect.poll(() => sourcePosition()).toBe(top)
        }
        for (const { mode, top } of offsets) {
          await page.getByRole('button', { name: `${mode} view` }).click()
          await expect(viewer.locator('[data-line-num="100"]').first()).toBeVisible()
          await settleFrames(page)
          await expect.poll(() => sourcePosition()).toBe(top)
        }
        await page.getByRole('button', { name: 'Rendered View' }).click()
        await zoomed()
      }

      const stageContentSize = await stage.evaluate((el) => {
        const { paddingLeft, paddingRight, paddingTop, paddingBottom } = getComputedStyle(el)
        return {
          width: el.clientWidth - Number.parseFloat(paddingLeft) - Number.parseFloat(paddingRight),
          height: el.clientHeight - Number.parseFloat(paddingTop) - Number.parseFloat(paddingBottom),
        }
      })
      const stageCenterLimit = { x: stageContentSize.width / 2, y: stageContentSize.height / 2 }
      await stage.dispatchEvent('wheel', { bubbles: true, deltaX: -10000, deltaY: 10000 })
      await settleFrames(page)
      const far = await transform()
      expect(far.x).toBeGreaterThan(stageCenterLimit.x + 1)
      expect(far.y).toBeLessThan(-stageCenterLimit.y - 1)
      const replacementSize = 32
      write('gray', replacementSize)
      await expect.poll(() => img.evaluate(el => el instanceof HTMLImageElement && el.complete && el.naturalWidth))
        .toBe(replacementSize)
      await settleFrames(page)
      const shrunk = await transform()
      expect(shrunk.scaleX).toBeCloseTo(before.scaleX, 3)
      expect(shrunk.scaleY).toBeCloseTo(before.scaleY, 3)
      // At 125% the remaining half of the 32 px image fits at each edge.
      expect(Math.abs(shrunk.x - stageCenterLimit.x)).toBeLessThanOrEqual(1)
      expect(Math.abs(shrunk.y + stageCenterLimit.y)).toBeLessThanOrEqual(1)
      await expect(img).toBeInViewport()
      await viewer.getByRole('button', { name: 'Fit to View' }).click()
      await settleFrames(page)
      await settleTransitions(surface)
      const fitted = await transform()
      const expectedFit = Math.min(stageContentSize.width, stageContentSize.height) / replacementSize
      expect(Math.abs(fitted.scaleX - expectedFit) * replacementSize).toBeLessThanOrEqual(1)
      expect(Math.abs(fitted.scaleY - expectedFit) * replacementSize).toBeLessThanOrEqual(1)
      expect(fitted.x).toBeCloseTo(0, 3)
      expect(fitted.y).toBeCloseTo(0, 3)
      await test.info().attach('Image transforms', {
        body: JSON.stringify({
          before,
          after,
          far,
          shrunk,
          fitted,
          expectedFit,
          stageCenterLimit,
        }),
        contentType: 'application/json',
      })
    })
  }
})
