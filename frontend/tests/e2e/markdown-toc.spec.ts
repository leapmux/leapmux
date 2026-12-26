import { realpathSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test as base } from './fixtures'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { agentTabs, assistantBubbles, chatScrollContainer, visibleOnly } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'

function fillerParagraphs(prefix: string, count: number): string[] {
  return Array.from(
    { length: count },
    (_, i) => `${prefix} paragraph ${i + 1} with enough detail to give the section realistic vertical height across the viewport.\n`,
  )
}

function buildTallGuide(title: string): string {
  return [
    `# ${title}`,
    '',
    ...fillerParagraphs(`${title} intro`, 18),
    '## Architecture',
    '',
    ...fillerParagraphs(`${title} architecture`, 18),
    '## Verification',
    '',
    ...fillerParagraphs(`${title} verification`, 18),
    '## Deployment',
    '',
    ...fillerParagraphs(`${title} deployment`, 18),
  ].join('\n')
}

const test = base.extend({
  agentWorkingDir: async ({}, use) => {
    const dir = realpathSync(createTestDirectory('md-toc-repo-'))
    writeFileSync(
      join(dir, 'short.md'),
      ['# Brief Note', '', 'Only a single short heading and one line of text.'].join('\n'),
    )
    writeFileSync(join(dir, 'guide.md'), buildTallGuide('Guide Overview'))
    writeFileSync(join(dir, 'second.md'), buildTallGuide('Second Guide'))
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

test.describe('floating Markdown table of contents', () => {
  test('gates visibility by height, tracks scroll, jumps and syncs Split source, and persists viewer minimize state', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Link workspace Markdown files.',
      answer: 'Open [Short](./short.md), [Guide](./guide.md), or [Second](./second.md).',
    })

    // 1. Short file suppresses ToC completely.
    await assistantBubbles(page).locator('[data-local-link="./short.md"]').first().click()
    const fileContent = page.locator('[data-testid="file-viewer-content"]:visible').first()
    await expect(fileContent.getByRole('heading', { level: 1, name: 'Brief Note' })).toBeVisible()
    await expect(fileContent.getByTestId('markdown-toc')).toHaveCount(0)

    // 2. Tall multi-heading file opens expanded on wide pane and clears top bar.
    await agentTabs(page).first().click()
    await assistantBubbles(page).locator('[data-local-link="./guide.md"]').first().click()
    await expect(fileContent.getByRole('heading', { level: 1, name: 'Guide Overview' })).toBeVisible()

    const toc = fileContent.getByTestId('markdown-toc')
    await expect(toc).toBeVisible()
    await expect(toc).toHaveAttribute('data-toc-state', 'expanded')
    await expect(toc.getByTestId('markdown-toc-item')).toHaveCount(4)

    const topBar = page.locator('[data-testid="file-viewer-top-bar"]:visible').first()
    const [topBarRect, tocRect] = await Promise.all([topBar.boundingBox(), toc.boundingBox()])
    expect(topBarRect).not.toBeNull()
    expect(tocRect).not.toBeNull()
    expect(tocRect!.y).toBeGreaterThanOrEqual(topBarRect!.y + topBarRect!.height - 1)

    // 3. Clicking a ToC item jumps to the heading, marks data-md-anchor-target, and activates its pill.
    const verificationItem = toc.getByTestId('markdown-toc-item').filter({ hasText: 'Verification' })
    await verificationItem.click()
    const verificationHeading = fileContent.locator('h2[data-md-anchor="verification"]')
    await expect(verificationHeading).toHaveAttribute('data-md-anchor-target', '')
    await expect(verificationHeading).toBeInViewport()
    await expect(verificationItem).toHaveAttribute('aria-current', 'location')

    // 4. Scrolling manually updates scroll-spy active pill.
    const deploymentHeading = fileContent.locator('h2[data-md-anchor="deployment"]')
    await deploymentHeading.evaluate((el) => {
      let cur: HTMLElement | null = el.parentElement
      while (cur) {
        const oy = getComputedStyle(cur).overflowY
        if ((oy === 'auto' || oy === 'scroll') && cur.scrollHeight > cur.clientHeight + 1) {
          cur.scrollTop = cur.scrollHeight
          return
        }
        cur = cur.parentElement
      }
    })
    const deploymentItem = toc.getByTestId('markdown-toc-item').filter({ hasText: 'Deployment' })
    await expect(deploymentItem).toHaveAttribute('aria-current', 'location')

    // 5. Split mode keeps ToC and syncs right Shadow DOM source line on heading click.
    await page.getByRole('button', { name: 'Side-by-Side View' }).click()
    const splitToc = fileContent.getByTestId('markdown-toc')
    await expect(splitToc).toBeVisible()
    if (await splitToc.getAttribute('data-toc-state') === 'minimized')
      await splitToc.getByTestId('markdown-toc-restore').click()
    await splitToc.getByTestId('markdown-toc-item').filter({ hasText: 'Architecture' }).click()
    await expect(fileContent.locator('h2[data-md-anchor="architecture"]')).toHaveAttribute('data-md-anchor-target', '')
    await expect(fileContent.locator('[data-line][data-selected-line]')).toHaveCount(1)

    // 6. Minimize on wide Render pane persists across opening a second tall Markdown file.
    await page.getByRole('button', { name: 'Rendered View' }).click()
    await expect(toc).toHaveAttribute('data-toc-state', 'expanded')
    await toc.getByTestId('markdown-toc-minimize').click()
    await expect(toc).toHaveAttribute('data-toc-state', 'minimized')

    await agentTabs(page).first().click()
    await assistantBubbles(page).locator('[data-local-link="./second.md"]').first().click()
    await expect(fileContent.getByRole('heading', { level: 1, name: 'Second Guide' })).toBeVisible()
    await expect(fileContent.getByTestId('markdown-toc')).toHaveAttribute('data-toc-state', 'minimized')
  })

  test('pins ToC below artifact tab header in Preview, jumps and tracks scroll, and hides in Source', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Link guide.md to save as artifact.',
      answer: 'Open [Guide](./guide.md) and save it.',
    })

    await assistantBubbles(page).locator('[data-local-link="./guide.md"]').first().click()
    const fileContent = page.locator('[data-testid="file-viewer-content"]:visible').first()
    await expect(fileContent.getByRole('heading', { level: 1, name: 'Guide Overview' })).toBeVisible()

    // Save guide.md as a new Markdown artifact, which opens its ArtifactTabView tab.
    await page.locator('[data-testid="file-save-artifact-trigger"]:visible').first().click()
    await page.getByRole('menuitem', { name: 'Save as New Artifact' }).click()

    const artifactContent = page.locator('[data-testid="artifact-tab-content"]:visible').first()
    await expect(artifactContent.getByRole('heading', { level: 1, name: 'Guide Overview' })).toBeVisible()

    const artifactPane = artifactContent.locator('..').locator('..')
    const artifactHeader = artifactPane.getByTestId('artifact-tab-header')
    const artifactToc = artifactPane.getByTestId('markdown-toc')
    await expect(artifactToc).toBeVisible()
    await expect(artifactToc).toHaveAttribute('data-toc-state', 'expanded')

    const [headerRect, tocRect] = await Promise.all([artifactHeader.boundingBox(), artifactToc.boundingBox()])
    expect(headerRect).not.toBeNull()
    expect(tocRect).not.toBeNull()
    expect(tocRect!.y).toBeGreaterThanOrEqual(headerRect!.y + headerRect!.height - 1)

    // Jump to Verification via ToC and verify active pill updates.
    const verificationItem = artifactToc.getByTestId('markdown-toc-item').filter({ hasText: 'Verification' })
    await verificationItem.click()
    await expect(artifactContent.locator('h2[data-md-anchor="verification"]')).toHaveAttribute('data-md-anchor-target', '')
    await expect(verificationItem).toHaveAttribute('aria-current', 'location')

    // Scroll to bottom and verify active pill tracks Deployment.
    await artifactContent.evaluate((el) => {
      el.scrollTop = el.scrollHeight
    })
    await expect(artifactToc.getByTestId('markdown-toc-item').filter({ hasText: 'Deployment' })).toHaveAttribute('aria-current', 'location')

    // Switching to Source hides the ToC.
    await artifactHeader.getByRole('radio', { name: 'Source' }).click()
    await expect(artifactToc).toHaveCount(0)
  })

  test('clamps ToC inside a virtualized chat row past translateY 1000px with zero row height shift on toggle', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Provide first background note.',
      answer: fillerParagraphs('Background one', 14).join('\n'),
    })
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Provide second background note.',
      answer: fillerParagraphs('Background two', 14).join('\n'),
    })
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Write the long release plan.',
      answer: buildTallGuide('Release Plan'),
    })
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Provide closing note.',
      answer: fillerParagraphs('Closing note', 14).join('\n'),
    })

    const targetBubble = assistantBubbles(page).filter({ hasText: 'Release Plan' }).first()
    await targetBubble.scrollIntoViewIfNeeded()
    await expect(targetBubble.getByRole('heading', { level: 1, name: 'Release Plan' })).toBeVisible()

    const toc = targetBubble.getByTestId('markdown-toc')
    await expect(toc).toBeVisible()
    await expect(toc).toHaveAttribute('data-toc-state', 'minimized')

    const scrollBox = chatScrollContainer(page)
    const targetRow = targetBubble.locator('xpath=ancestor::*[@data-chat-row-id][1]')

    // Verify the target row sits deep in the virtualized list (`translateY > 1000px`).
    const rowTranslateY = await targetRow.evaluate((el) => {
      const m = /translateY\(([-\d.]+)px\)/.exec(getComputedStyle(el).transform)
      if (m)
        return Number(m[1])
      const matrix = new DOMMatrixReadOnly(getComputedStyle(el).transform)
      return matrix.m42
    })
    expect(rowTranslateY).toBeGreaterThan(1000)

    // Verify initial resting position clears top-right ToolHeaderActions (`initialTopPx = 28`) and right ChatScrollRail.
    await targetRow.evaluate((row) => {
      let scroller: HTMLElement | null = row.parentElement
      while (scroller) {
        const oy = getComputedStyle(scroller).overflowY
        if ((oy === 'auto' || oy === 'scroll') && scroller.scrollHeight > scroller.clientHeight + 1)
          break
        scroller = scroller.parentElement
      }
      if (!scroller)
        return
      const scrollerRect = scroller.getBoundingClientRect()
      const rowRect = row.getBoundingClientRect()
      scroller.scrollTop += (rowRect.top - scrollerRect.top) - 40
    })
    await expect.poll(async () => {
      const [rowRect, tocRect, scrollRect] = await Promise.all([
        targetRow.boundingBox(),
        toc.boundingBox(),
        scrollBox.boundingBox(),
      ])
      if (!rowRect || !tocRect || !scrollRect)
        return false
      return tocRect.y >= rowRect.y + 24 && tocRect.x + tocRect.width <= scrollRect.x + scrollRect.width - 12
    }).toBe(true)

    // Scroll deep into the middle of the tall row so the row top is far above the viewport top.
    await targetRow.evaluate((row) => {
      let scroller: HTMLElement | null = row.parentElement
      while (scroller) {
        const oy = getComputedStyle(scroller).overflowY
        if ((oy === 'auto' || oy === 'scroll') && scroller.scrollHeight > scroller.clientHeight + 1)
          break
        scroller = scroller.parentElement
      }
      if (!scroller)
        return
      const scrollerRect = scroller.getBoundingClientRect()
      const rowRect = row.getBoundingClientRect()
      scroller.scrollTop += (rowRect.top - scrollerRect.top) + 450
    })

    // Minimized ToC stays clamped inside the visible scroll viewport while scrolled mid-row.
    await expect.poll(async () => {
      const [scrollRect, tocRect] = await Promise.all([scrollBox.boundingBox(), toc.boundingBox()])
      if (!scrollRect || !tocRect)
        return false
      return tocRect.y >= scrollRect.y && tocRect.y + tocRect.height <= scrollRect.y + scrollRect.height
    }).toBe(true)

    // Expanding and minimizing causes zero virtualRow height shift.
    const beforeHeight = (await targetRow.boundingBox())!.height
    await toc.getByTestId('markdown-toc-restore').click()
    await expect(toc).toHaveAttribute('data-toc-state', 'expanded')
    const expandedHeight = (await targetRow.boundingBox())!.height
    expect(expandedHeight).toBe(beforeHeight)

    // Clicking a heading jumps inside the chat transcript and highlights the heading.
    await toc.getByTestId('markdown-toc-item').filter({ hasText: 'Verification' }).click()
    const verificationHeading = targetBubble.locator('h2[data-md-anchor="verification"]')
    await expect(verificationHeading).toHaveAttribute('data-md-anchor-target', '')
    await expect(verificationHeading).toBeInViewport()

    // Minimizing keeps row height unchanged.
    await toc.getByTestId('markdown-toc-minimize').click()
    await expect(toc).toHaveAttribute('data-toc-state', 'minimized')
    const afterHeight = (await targetRow.boundingBox())!.height
    expect(afterHeight).toBe(beforeHeight)

    // Scroll the virtualized list to the bottom so the closing turn mounts and the tall row exits above the viewport.
    await scrollBox.evaluate((el) => {
      el.scrollTop = el.scrollHeight
    })
    const closingBubble = visibleOnly(assistantBubbles(page).filter({ hasText: 'Closing note paragraph 14' })).first()
    await expect(closingBubble).toBeVisible()
    const tocBounds = await toc.boundingBox().catch(() => null)
    const rowBounds = await targetRow.boundingBox().catch(() => null)
    if (tocBounds && rowBounds)
      expect(tocBounds.y + tocBounds.height).toBeLessThanOrEqual(rowBounds.y + rowBounds.height + 2)
  })
})
