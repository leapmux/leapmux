import type { Locator, Page, WebSocketRoute } from '@playwright/test'
import type { ServerInfo } from './fixtures'
import { Buffer } from 'node:buffer'
import { mkdirSync, renameSync, rmSync, utimesSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { WS_CHANNEL_ROUTE } from '~/generated/contracts/wire'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { settleFrames } from './helpers/frames'
import { createTestDirectory } from './helpers/runDirectory'
import { solidPngBytes } from './helpers/toolImages'
import { loginViaToken, openWorkspace, tabById, visibleOnly } from './helpers/ui'
import { withTestWorkspace } from './helpers/workspace'
import { initGitRepo } from './helpers/worktree'

async function withViewer(page: Page, server: ServerInfo, use: (viewer: {
  file: Locator
  open: (name: string, data: string | Buffer) => Promise<Locator>
  dir: string
}) => Promise<void>) {
  const dir = createTestDirectory('viewer-refresh-')
  initGitRepo(dir)
  await withTestWorkspace(server, 'File refresh', async ({ workspaceId }) => {
    const cli = await mintCLITokenForAdmin(server)
    await loginViaToken(page, server.adminToken)
    await openWorkspace(page, workspaceId)
    await use({
      dir,
      file: visibleOnly(page.getByTestId('file-viewer-content')),
      async open(name, data) {
        const path = join(dir, name)
        writeFileSync(path, data)
        utimesSync(path, 1700000000, 1700000000)
        const { id } = await runCLI(cli, [
          'file',
          'open',
          path,
          '--worker',
          server.workerId,
          '--workspace',
          workspaceId,
          '--dir',
          dir,
          '--view-mode',
          'working',
        ]) as { id: string }
        const tab = tabById(page, id)
        await tab.click()
        await expect(tab).toHaveAttribute('aria-selected', 'true')
        return tab
      },
    })
  })
}

async function offsets(file: Locator, top?: number) {
  return file.evaluate((root, desired) => {
    const panes = [
      ...root.querySelectorAll('div'),
    ].filter(el =>
      el.clientHeight > 0 && el.scrollHeight > el.clientHeight && getComputedStyle(el).overflowY === 'auto')
    if (desired !== undefined && panes[0])
      panes[0].scrollTop = desired
    return panes.map(el => [el.scrollTop, el.scrollLeft])
  }, top)
}

async function measure(file: Locator, top = 1800, count = 1) {
  await expect.poll(async () => (await offsets(file)).length).toBe(count)
  await settleFrames(file.page())
  await offsets(file, top)
  await settleFrames(file.page())
  const before = await offsets(file)
  expect(before[0]?.[0]).toBe(top)
  expect(before.every(([y]) => Number(y) > 0)).toBe(true)
  return async () => {
    await settleFrames(file.page())
    const after = await offsets(file)
    await test.info().attach('Pane positions', {
      body: JSON.stringify({ before, after }),
      contentType: 'application/json',
    })
    expect(after).toHaveLength(count)
    after.flat().forEach((value, index) => expect(Math.abs(value - before.flat()[index]!)).toBeLessThanOrEqual(1))
  }
}

const lines = (value: string) => Array.from({ length: 500 }, (_, i) => `// ${value} row ${i}\n`).join('')

for (const name of ['code.ts', 'plain.txt', 'large.log']) {
  test(`preserves viewer position across edits to ${name}`, async ({ page, leapmuxServer }) => {
    await withViewer(page, leapmuxServer, async ({ file, dir, open }) => {
      const path = join(dir, name)
      const contents = (s: string) => lines(s) + (name === 'large.log'
        ? ' '.repeat(11 * 1024 * 1024)
        : '')
      const tab = await open(name, contents('alpha'))
      const marker = (s: string) => file.getByText(`// ${s} row 90`, { exact: true }).first()
      await expect(marker('alpha')).toBeVisible()
      await settleFrames(page)
      const top = await marker('alpha').evaluate((el) => {
        const root = el.closest('[data-testid="file-viewer-content"]') ?? (el.getRootNode() as ShadowRoot).host.closest('[data-testid="file-viewer-content"]')!
        return Math.round(el.getBoundingClientRect().top - root.getBoundingClientRect().top - 200)
      })
      expect(top).toBeGreaterThan(0)
      const check = await measure(file, top)
      await expect(marker('alpha')).toBeInViewport()
      const initial = await marker('alpha').boundingBox()
      for (const value of ['bravo', 'delta']) {
        const destination = value === 'delta'
          ? `${path}.next`
          : path
        writeFileSync(destination, contents(value))
        utimesSync(destination, 1700000000, 1700000000)
        if (destination !== path)
          renameSync(destination, path)
        await expect(marker(value)).toBeVisible()
        await check()
        const updated = await marker(value).boundingBox()
        expect(Math.abs(updated!.y - initial!.y)).toBeLessThanOrEqual(1)
      }
      rmSync(path)
      await expect(file).toContainText(/file not found/iu)
      writeFileSync(path, lines('again'))
      await expect(marker('again')).toBeVisible()
      await check()
      await open('second.txt', 'Another tab')
      await expect(file.getByText('Another tab')).toBeVisible()
      writeFileSync(path, lines('while'))
      await tab.click()
      await expect(marker('while')).toBeVisible()
      await check()
      writeFileSync(path, 'short file')
      await expect(file.getByText('short file')).toBeVisible()
      await expect.poll(() => offsets(file)).toEqual([])
    })
  })
}

test('preserves viewer position across a channel reconnect', async ({ page, leapmuxServer }) => {
  let relay: WebSocketRoute | undefined
  let offline = false
  await page.routeWebSocket(url => url.pathname === WS_CHANNEL_ROUTE, async (route) => {
    if (offline) {
      await route.close({ code: 1012 })
      return
    }
    relay = route
    route.connectToServer()
  })
  await withViewer(page, leapmuxServer, async ({ file, dir, open }) => {
    await open('resume.txt', lines('before'))
    await expect(file.getByText('// before row 90', { exact: true })).toBeVisible()
    const check = await measure(file)
    offline = true
    await relay!.close({ code: 1012 })
    writeFileSync(join(dir, 'resume.txt'), lines('after'))
    offline = false
    await expect(file.getByText('// after row 90', { exact: true })).toBeVisible()
    await check()
  })
})

test('preserves viewer position when empty files and oversized images become readable', async ({ page, leapmuxServer }) => {
  await withViewer(page, leapmuxServer, async ({ file, dir, open }) => {
    await open('empty.txt', '')
    await expect(file).toBeVisible()
    await expect(file.getByTestId('file-viewer-loading')).toHaveCount(0)
    writeFileSync(join(dir, 'empty.txt'), 'Fresh content')
    await expect(file.getByText('Fresh content')).toBeVisible()
    await open('photo.png', Buffer.alloc(6 * 1024 * 1024))
    await expect(file.getByTestId('unsupported-meta')).toContainText('6.0 MiB')
    writeFileSync(join(dir, 'photo.png'), solidPngBytes(200, 100))
    await expect(file.locator('[data-panzoom-surface] img')).toBeVisible()
  })
})

test('preserves viewer position in Markdown and follows a new fragment', async ({ page, leapmuxServer }) => {
  await withViewer(page, leapmuxServer, async ({ file, dir, open }) => {
    const doc = (version: number) => `# Notes\n\n[Jump](#target)\n\n${Array.from({ length: 240 }, (_, i) =>
      `Paragraph ${i} version ${version}\n\n`).join('')}## Target\n\n\`\`\`ts\nlet total = 3\n\`\`\`\n`
    await open('guide.md', doc(0))
    let version = 0
    for (const mode of ['Rendered', 'Source', 'Side-by-side']) {
      await visibleOnly(page.getByRole('button', { name: `${mode} view` })).click()
      const count = mode === 'Side-by-side'
        ? 2
        : 1
      const marker = () => file.getByText(`Paragraph 50 version ${version}`, { exact: true })
      await expect(marker()).toHaveCount(count)
      const check = await measure(file, 1200, count)
      writeFileSync(join(dir, 'guide.md'), doc(++version))
      await expect(marker()).toHaveCount(count)
      await check()
    }
    await offsets(file, 400)
    await settleFrames(page)
    await file.getByText('Jump', { exact: true }).first().click()
    await expect(file.getByRole('heading', { name: 'Target' })).toBeInViewport()
    await settleFrames(page)
    await offsets(file, 600)
    await expect.poll(async () => (await offsets(file))[1]?.[0]).toBeGreaterThan(0)
  })
})

test('preserves viewer position in hex and recovers a stat-only card', async ({ page, leapmuxServer }) => {
  await withViewer(page, leapmuxServer, async ({ file, dir, open }) => {
    const parent = join(dir, 'files')
    mkdirSync(parent)
    const path = join(parent, 'data.zip')
    await open('files/data.zip', Buffer.alloc(8192, 65))
    const card = file.getByTestId('unsupported-meta')
    await expect(card).toContainText('8.0 KiB')
    writeFileSync(path, Buffer.alloc(16384, 66))
    await expect(card).toContainText('16.0 KiB')
    await file.getByTestId('unsupported-show-anyway-button').click()
    const check = await measure(file)
    const row = file.locator('[data-hex-row]').first()
    await expect(row).toContainText('BBBBBBBB')
    const offset = await row.locator('span').first().textContent()
    writeFileSync(path, Buffer.alloc(16384, 67))
    await expect(row).toContainText('CCCCCCCC')
    await check()
    await expect(row.locator('span').first()).toHaveText(offset!)
    await visibleOnly(page.getByTestId('file-show-download-view-button')).click()
    await expect(card).toBeVisible()
    rmSync(parent, { recursive: true })
    writeFileSync(parent, 'obstruction')
    await expect(file).toContainText(/file not found/iu)
    rmSync(parent)
    mkdirSync(parent)
    writeFileSync(path, '')
    await expect(card).toContainText('0 B')
    await expect(file.getByTestId('unsupported-show-anyway-button')).toHaveCount(0)
  })
})
