import { Buffer } from 'node:buffer'
import { mkdirSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { basename, join } from 'node:path'
import { expect } from '@playwright/test'
import { test as base } from './fixtures'
import { cssAttributeValue } from './helpers/cssAttribute'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { clearRecordedToasts, expectToastRecorded, getRecordedToasts } from './helpers/toast'
import {
  agentTabs,
  assistantBubbles,
  selectedTabRow,
  sidebarSectionHeader,
  treeRow,
  visibleOnly,
} from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'

/** Valid 1x1 PNG so Chromium decodes it with naturalWidth === 1. */
const TINY_PNG_BYTES = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=',
  'base64',
)

const TINY_SVG_SOURCE = '<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><rect width="16" height="16" fill="#3b82f6"/></svg>'

const test = base.extend({
  agentWorkingDir: async ({}, use) => {
    const dir = realpathSync(createTestDirectory('local-md-repo-'))
    mkdirSync(join(dir, 'docs', 'nested'), { recursive: true })
    writeFileSync(
      join(dir, 'README.md'),
      '# Workspace Root Readme\n\nRoot content marker.\n',
    )
    writeFileSync(
      join(dir, 'docs', 'guide.md'),
      [
        '# Local Guide Heading',
        '',
        'Guide line two marker.',
        '',
        '![Architecture](./arch.png)',
        '',
        '![Icon](./icon.svg)',
        '',
        'Back to [Root note](../README.md).',
      ].join('\n'),
    )
    writeFileSync(join(dir, 'docs', 'arch.png'), TINY_PNG_BYTES)
    writeFileSync(join(dir, 'docs', 'icon.svg'), TINY_SVG_SOURCE)
    writeFileSync(join(dir, 'docs', 'nested', 'info.txt'), 'nested file\n')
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

test.describe('local Markdown links, directory reveal, and inline local images', () => {
  test('opens local file links and line-suffixed links from chat with resolved-path hover tooltip', async ({ page, authenticatedWorkspace, modelScript }) => {
    const workingDir = authenticatedWorkspace.workingDir!
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Reply with local file links.',
      answer: 'Read [Open guide](./docs/guide.md) or jump to [Line ref](docs/guide.md:2).',
    })

    const guideLink = assistantBubbles(page).locator('[data-local-link="./docs/guide.md"]').first()
    const lineRefLink = assistantBubbles(page).locator('[data-local-link="docs/guide.md:2"]').first()
    await expect(guideLink).toBeVisible()
    await expect(guideLink).toHaveAttribute('role', 'button')
    await expect(guideLink).not.toHaveAttribute('title')

    // Hovering displays the resolved absolute path in a role="tooltip" popover.
    await guideLink.hover()
    const tooltip = page.getByRole('tooltip')
    await expect(tooltip).toBeVisible()
    await expect(tooltip).toHaveText(join(workingDir, 'docs', 'guide.md'))

    // Clicking opens docs/guide.md in a File Viewer tab in rendered Markdown mode.
    await guideLink.click()
    const fileContent = page.locator('[data-testid="file-viewer-content"]:visible').first()
    await expect(fileContent).toBeVisible()
    await expect(fileContent.getByRole('heading', { level: 1, name: 'Local Guide Heading' })).toBeVisible()

    // Return to the agent tab and click the line-suffixed link (docs/guide.md:2).
    await agentTabs(page).first().click()
    await expect(lineRefLink).toBeVisible()
    await lineRefLink.click()
    // Line 2 is blank, so the rendered view has no block for it. The viewer then shows the line in the Source view.
    const selectedLine = fileContent.locator('[data-line][data-selected-line]')
    await expect(selectedLine).toHaveCount(1)
    await expect(selectedLine).toHaveAttribute('data-line-num', '2')
    await expect(fileContent.getByText('# Local Guide Heading')).toBeVisible()
  })

  test('expands a standalone chat image and follows the link around a linked image', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Show the icon twice.',
      answer: '![Icon](./docs/icon.svg) [![Guide](./docs/icon.svg)](./docs/guide.md)',
    })
    const bubble = assistantBubbles(page).filter({ has: page.getByAltText('Icon') })
    const icon = bubble.getByAltText('Icon')
    await icon.click()
    const dialog = page.getByRole('dialog', { name: 'Image', exact: true })
    const header = dialog.locator('[data-viewer-header]')
    await expect(header.getByRole('heading', { name: 'Image' })).toBeVisible()
    await expect(header.getByRole('button', { name: 'Close' })).toBeVisible()
    const surface = dialog.locator('[data-panzoom-surface]')
    await expect(surface.getByAltText('Icon')).toHaveAttribute('src', await icon.getAttribute('src') ?? '')
    await expect(surface.locator('svg')).toHaveCount(0)
    await expect(selectedTabRow(page)).toHaveAttribute('data-tab-type', 'agent')
    await dialog.getByRole('button', { name: 'Actual Size (100%)' }).click()
    await dialog.getByRole('button', { name: 'Zoom In' }).click()
    await expect(dialog.getByTestId('panzoom-label')).toHaveText('125%')
    await dialog.getByRole('button', { name: 'Copy Image' }).click()
    await expect(dialog.getByRole('button', { name: 'Copied' })).toBeVisible()
    const download = page.waitForEvent('download')
    await dialog.getByRole('button', { name: 'Download Image' }).click()
    const file = await download
    expect(file.suggestedFilename()).toBe('icon.svg')
    expect(readFileSync(await file.path(), 'utf8')).toBe(TINY_SVG_SOURCE)
    await page.keyboard.press('Escape')
    await expect(dialog).toBeHidden()
    await expect(page.locator('[data-testid="tab"][data-tab-type="file"]')).toHaveCount(0)

    await bubble.getByRole('button', { name: 'Icon', exact: true }).press('Space')
    await dialog.getByRole('button', { name: 'Open in Tab' }).click()
    await expect(dialog).toBeHidden()
    await expect(selectedTabRow(page)).toContainText('icon.svg')
    const fileHeader = visibleOnly(page.getByTestId('file-viewer-top-bar'))
    await expect(fileHeader.getByRole('heading', { name: 'icon.svg' })).toBeVisible()
    await expect(fileHeader).toHaveCSS('height', '40px')
    await expect(fileHeader.getByRole('heading')).toHaveCSS('font-size', '16px')

    await agentTabs(page).first().click()
    await bubble.getByAltText('Guide').click()
    await expect(selectedTabRow(page)).toContainText('guide.md')
    await expect(dialog).toBeHidden()
  })

  test('renders inline local PNG and SVG images in FileViewer and resolves relative file links', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Link the guide.',
      answer: 'Inspect [Open guide](./docs/guide.md).',
    })

    await assistantBubbles(page).locator('[data-local-link="./docs/guide.md"]').first().click()
    const fileContent = page.locator('[data-testid="file-viewer-content"]:visible').first()
    await expect(fileContent.getByRole('heading', { level: 1, name: 'Local Guide Heading' })).toBeVisible()

    // Inline local PNG and SVG load over worker E2EE RPC into blob: URLs with real dimensions.
    const pngImg = fileContent.locator('[data-local-image="./arch.png"] img')
    const svgImg = fileContent.locator('[data-local-image="./icon.svg"] img')
    await expect(pngImg).toBeVisible()
    await expect(svgImg).toBeVisible()
    await expect(pngImg).toHaveAttribute('src', /^blob:/u)
    await expect(svgImg).toHaveAttribute('src', /^blob:/u)
    await expect.poll(() => pngImg.evaluate(el => (el as HTMLImageElement).naturalWidth)).toBeGreaterThan(0)
    await expect.poll(() => svgImg.evaluate(el => (el as HTMLImageElement).naturalWidth)).toBeGreaterThan(0)

    // Clicking the standalone PNG opens arch.png in a File Viewer image tab.
    await pngImg.click()
    const imageTab = page.locator('[data-testid="tab"][data-tab-type="file"]').filter({ hasText: 'arch.png' }).first()
    await expect(imageTab).toBeVisible()
    const viewerImg = page.locator('[data-testid="file-viewer-content"]:visible img').first()
    await expect(viewerImg).toBeVisible()
    await expect(viewerImg).toHaveAttribute('src', /^blob:/u)

    // Switch back to guide.md and follow the parent-relative ../README.md link.
    await page.locator('[data-testid="tab"][data-tab-type="file"]').filter({ hasText: 'guide.md' }).first().click()
    const rootNoteLink = fileContent.locator('[data-local-link="../README.md"]').first()
    await expect(rootNoteLink).toBeVisible()
    await rootNoteLink.click()

    await expect(fileContent.getByRole('heading', { level: 1, name: 'Workspace Root Readme' })).toBeVisible()
    await expect(fileContent).toContainText('Root content marker.')
  })

  test('expands a collapsed sidebar and Files section, focuses the target directory, and pulses the visual cue', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Link the nested directory.',
      answer: 'Check [Docs folder](./docs/nested) for files.',
    })

    // Ensure the Files tree and Goals & To-dos section are ready first (Files is
    // collapsible only when another section is visible in the right sidebar).
    const filesHeader = sidebarSectionHeader(page, 'files')
    await expect(filesHeader).toBeVisible()
    await expect(sidebarSectionHeader(page, 'todos')).toBeVisible()
    await expect(treeRow(page, 'docs')).toBeVisible()

    // Click the Files title text rather than the summary center, which overlaps
    // the Collapse All action button inside the header.
    await filesHeader.getByTestId('section-header-files-summary').getByText('Files', { exact: true }).click()
    await expect(filesHeader).toHaveAttribute('data-closed', '')

    const toggleRightSidebar = page.getByRole('button', { name: /Toggle Right Sidebar/u })
    await toggleRightSidebar.click()
    await expect(filesHeader).toBeHidden()

    // Click the local directory link in the chat message.
    await assistantBubbles(page).locator('[data-local-link="./docs/nested"]').first().click()

    // Check the transient 1400ms reveal cue first so parallel shard load does not
    // expire it while awaiting the persistent sidebar and expansion assertions.
    const docsRow = treeRow(page, 'docs')
    const nestedRow = treeRow(page, 'nested')
    await expect(nestedRow).toHaveAttribute('data-reveal-cue', 'true')

    await expect(filesHeader).toBeVisible()
    await expect(filesHeader).not.toHaveAttribute('data-closed')
    await expect(docsRow).toBeVisible()
    await expect(docsRow).toHaveAttribute('aria-expanded', 'true')
    await expect(nestedRow).toBeVisible()
    await expect(nestedRow).toHaveAttribute('aria-expanded', 'true')
    await expect(nestedRow).toBeFocused()

    // Visual cue clears automatically after the cue window.
    await expect(nestedRow).not.toHaveAttribute('data-reveal-cue')
  })

  test('shows a single-line warning toast for a directory outside the active file tree without re-rooting', async ({ page, authenticatedWorkspace, modelScript }) => {
    const workingDir = authenticatedWorkspace.workingDir!
    const outsideDir = realpathSync(createTestDirectory('local-md-outside-'))
    const markdownOutsideDest = `<${outsideDir.replace(/\\/g, '%5C').replace(/>/g, '%3E')}>`
    const expectedAttrHref = outsideDir.replace(/\\/g, '%5C').replace(/>/g, '%3E')
    try {
      await sendScriptedMarkdownTurn(page, modelScript, {
        prompt: 'Link an outside directory.',
        answer: `See [Outside dir](${markdownOutsideDest}).`,
      })

      const rootNode = page.locator('[data-testid="tree-root-node"]:visible').first()
      await expect(rootNode).toContainText(basename(workingDir))

      await clearRecordedToasts(page)
      await assistantBubbles(page).locator(`[data-local-link="${cssAttributeValue(expectedAttrHref)}"]`).first().click()

      await expectToastRecorded(page, `Directory is outside the current file tree: ${outsideDir}`)
      const toasts = await getRecordedToasts(page)
      const warning = toasts.find(t => t.message.includes('Directory is outside the current file tree:'))
      // showWarnToast renders with data-variant="danger" (see Toast.tsx).
      expect(warning?.variant).toBe('danger')
      expect(warning?.message).not.toContain('\n')

      // Files tree stays rooted at the workspace directory.
      await expect(rootNode).toContainText(basename(workingDir))
    }
    finally {
      rmSync(outsideDir, { recursive: true, force: true })
    }
  })

  test('keeps dangerous schemes, UNC paths, and remote file URIs stripped to plain text', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Reply with dangerous link targets.',
      answer: 'Links: [bad](javascript:alert(1)), [unc](\\\\\\\\evil.example\\\\share\\\\a.txt), and [file-unc](file:////evil.example/share/a.txt).',
    })

    const bubble = assistantBubbles(page).filter({ hasText: 'Links:' }).first()
    await expect(bubble).toContainText('bad')
    await expect(bubble).toContainText('unc')
    await expect(bubble).toContainText('file-unc')
    await expect(bubble.locator('a')).toHaveCount(0)
    await expect(bubble.locator('[data-local-link]')).toHaveCount(0)
  })

  test('shows prepended Lucide icons by link kind and a custom hover tooltip for remote links', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Reply with local and remote links.',
      answer: '[Guide](./docs/guide.md), [Docs](./docs/), [Arch](./docs/arch.png), and [Example](https://example.com/docs "Ignored")',
    })

    const bubble = assistantBubbles(page).filter({ hasText: 'Example' }).first()
    const fileLink = bubble.locator('[data-local-link="./docs/guide.md"]').first()
    const dirLink = bubble.locator('[data-local-link="./docs/"]').first()
    const imageLink = bubble.locator('[data-local-link="./docs/arch.png"]').first()
    const remoteLink = bubble.locator('a[href="https://example.com/docs"]').first()

    await expect(fileLink.locator('svg[data-markdown-link-icon="file"][aria-hidden="true"]')).toBeVisible()
    await expect(dirLink.locator('svg[data-markdown-link-icon="directory"][aria-hidden="true"]')).toBeVisible()
    await expect(imageLink.locator('svg[data-markdown-link-icon="image"][aria-hidden="true"]')).toBeVisible()
    await expect(remoteLink.locator('svg[data-markdown-link-icon="remote"][aria-hidden="true"]')).toBeVisible()
    await expect(remoteLink).not.toHaveAttribute('title')

    await remoteLink.hover()
    const tooltip = page.getByRole('tooltip')
    await expect(tooltip).toBeVisible()
    await expect(tooltip).toHaveText('https://example.com/docs')
  })
})
