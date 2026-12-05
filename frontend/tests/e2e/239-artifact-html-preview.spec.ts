import { readFile, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test as base } from './fixtures'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { agentTabs, assistantBubbles } from './helpers/ui'

const interactiveSource = `<!doctype html>
<style>
  .motion { opacity: 0.7; animation-name: fade; animation-duration: 2s; animation-iteration-count: infinite }
  @keyframes fade { from { opacity: 0.4 } to { opacity: 1 } }
</style>
<h1>Queue simulation</h1>
<p id="status">Static result</p>
<svg viewBox="0 0 100 40" width="100" height="40"><circle id="dot" class="motion" cx="20" cy="20" r="5" fill="teal"></circle></svg>
<button id="next">Advance queue</button>
<button id="long">Start long timer</button>
<script>
  const status = document.getElementById('status');
  const dot = document.getElementById('dot');
  status.textContent = 'Isolated script is ready';
  document.getElementById('next').addEventListener('click', () => {
    Promise.resolve().then(() => {
      dot.setAttribute('cx', '75');
      status.textContent = 'Queue advanced';
    });
  });
  document.getElementById('long').addEventListener('click', () => {
    setTimeout(() => { for (;;) {} }, 10);
  });
</script>
`

const unsupportedSource = '<h1>Static summary</h1>\n<link rel="stylesheet" href="https://preview-test.invalid/theme.css">\n<p>Source is available.</p>\n'

const test = base.extend({
  // eslint-disable-next-line no-empty-pattern -- Playwright requires a fixture argument.
  agentWorkingDir: async ({}, use) => {
    const directory = createTestDirectory('html-preview-')
    await writeFile(join(directory, 'queue.html'), interactiveSource)
    await writeFile(join(directory, 'fallback.htm'), unsupportedSource)
    await use(directory)
  },
})

test('runs a local HTML preview only on request and retires a stalled timer', async ({ page, authenticatedWorkspace, modelScript }) => {
  void authenticatedWorkspace
  const wasmRequests: string[] = []
  const foreignRequests: string[] = []
  page.on('request', (request) => {
    const url = request.url()
    if (url.includes('emscripten') || url.includes('artifactHtmlGuest'))
      wasmRequests.push(url)
    if (url.includes('preview-test.invalid'))
      foreignRequests.push(url)
  })
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show the HTML files.',
    answer: 'Read the [queue demo](./queue.html) and [fallback report](./fallback.htm).',
  })
  const bubble = assistantBubbles(page).filter({ hasText: 'queue demo' }).first()
  const tabLists = page.getByTestId('tab-list').and(page.locator(':visible'))
  const initialTiles = await tabLists.count()
  await bubble.locator('[data-local-link="./queue.html"]').click()
  const file = page.getByTestId('file-viewer-content').and(page.locator(':visible'))
  await expect(file.getByRole('radio', { name: 'Source', exact: true })).toHaveAttribute('aria-checked', 'true')
  expect(wasmRequests).toHaveLength(0)
  await file.getByRole('radio', { name: 'Preview', exact: true }).click()
  const preview = file.getByRole('region', { name: 'HTML preview' })
  await expect(preview.getByText('Static result')).toBeVisible()
  expect(wasmRequests).toHaveLength(0)
  await file.getByRole('button', { name: 'Run preview' }).click()
  await expect(preview.getByText('Isolated script is ready')).toBeVisible()
  await expect.poll(() => preview.locator('circle').evaluate(element => getComputedStyle(element).animationPlayState)).toBe('running')
  await preview.getByRole('button', { name: 'Advance queue' }).click()
  await expect(preview.getByText('Queue advanced')).toBeVisible()
  await expect(preview.locator('circle')).toHaveAttribute('cx', '75')
  await preview.getByRole('button', { name: 'Start long timer' }).click()
  await expect(file.getByRole('status').filter({ hasText: /time limit|stopped responding/iu })).toBeVisible()
  await expect(preview.getByText('Static result')).toBeVisible()
  await expect(preview.locator('circle')).toHaveAttribute('cx', '20')
  expect(await tabLists.count()).toBe(initialTiles)

  await file.getByRole('radio', { name: 'Source', exact: true }).click()
  await expect(file.getByRole('radio', { name: 'Source', exact: true })).toHaveAttribute('aria-checked', 'true')
  await agentTabs(page).first().click()
  await bubble.locator('[data-local-link="./fallback.htm"]').click()
  await file.getByRole('radio', { name: 'Preview', exact: true }).click()
  await expect(preview.getByRole('heading', { name: 'Static summary' })).toBeVisible()
  await expect(file.getByRole('status').filter({ hasText: 'Line 2' })).toBeVisible()
  await expect(file.getByRole('button', { name: 'Run preview' })).toHaveCount(0)
  expect(foreignRequests).toHaveLength(0)
  await page.getByTestId('file-actions-trigger').and(page.locator(':visible')).click()
  const download = page.waitForEvent('download')
  await page.getByTestId('file-actions-download-button').click()
  expect(await readFile(await (await download).path(), 'utf8')).toBe(unsupportedSource)
})
