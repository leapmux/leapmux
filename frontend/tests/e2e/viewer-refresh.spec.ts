import type { Locator, Page, WebSocketRoute } from '@playwright/test'
import type { ServerInfo } from './fixtures'
import { Buffer } from 'node:buffer'
import { mkdirSync, renameSync, rmSync, utimesSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { WS_CHANNEL_ROUTE } from '~/generated/contracts/wire'
import { formatBytes } from '~/lib/formatBytes'
import { test } from './fixtures'
import { heldReplyCountIn, installReplyHoldIn, releaseHeldRepliesIn } from './helpers/chatScrollStability'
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

async function panePositions(file: Locator, next?: { top: number, left: number }) {
  return file.evaluate((root, desired) => {
    const panes = [
      ...root.querySelectorAll('div'),
    ].filter(el =>
      el.clientHeight > 0 && el.scrollHeight > el.clientHeight && getComputedStyle(el).overflowY === 'auto')
    if (desired && panes[0]) {
      panes[0].scrollTop = desired.top
      panes[0].scrollLeft = desired.left
    }
    return panes.map(el => ({
      top: el.scrollTop,
      left: el.scrollLeft,
      maxTop: el.scrollHeight - el.clientHeight,
      maxLeft: el.scrollWidth - el.clientWidth,
    }))
  }, next)
}

async function measure(file: Locator, top = 1800, count = 1, left = 0) {
  await expect.poll(async () => (await panePositions(file)).length).toBe(count)
  await settleFrames(file.page())
  const [initial] = await panePositions(file)
  expect(initial!.maxTop).toBeGreaterThan(top)
  if (left > 0)
    expect(initial!.maxLeft).toBeGreaterThan(left)
  await panePositions(file, { top, left })
  await settleFrames(file.page())
  const before = await panePositions(file)
  expect(before[0]).toMatchObject({ top, left })
  expect(before.every(pane => pane.top > 0)).toBe(true)
  return async () => {
    await settleFrames(file.page())
    const after = await panePositions(file)
    await test.info().attach('Pane positions', {
      body: JSON.stringify({ before, after }),
      contentType: 'application/json',
    })
    expect(after).toHaveLength(count)
    after.forEach((pane, index) => {
      expect(Math.abs(pane.top - before[index]!.top)).toBeLessThanOrEqual(1)
      expect(Math.abs(pane.left - before[index]!.left)).toBeLessThanOrEqual(1)
    })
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
      const size = (bytes: string) => file.locator('..').getByText(formatBytes(Buffer.byteLength(bytes)), { exact: true })
      await expect(size(contents('alpha'))).toBeVisible()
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
      const viewport = await file.boundingBox()
      expect(initial!.y).toBeGreaterThan(viewport!.y)
      expect(initial!.y + initial!.height).toBeLessThan(viewport!.y + viewport!.height)
      for (const value of ['bravo', 'delta']) {
        const destination = value === 'delta'
          ? `${path}.next`
          : path
        writeFileSync(destination, contents(value))
        utimesSync(destination, 1700000000, 1700000000)
        if (destination !== path)
          renameSync(destination, path)
        await expect(marker(value)).toBeVisible()
        await expect(size(contents(value))).toBeVisible()
        await check()
        const updated = await marker(value).boundingBox()
        expect(Math.abs(updated!.y - initial!.y)).toBeLessThanOrEqual(1)
        expect(Math.abs(updated!.x - initial!.x)).toBeLessThanOrEqual(1)
      }
      rmSync(path)
      await expect(file).toContainText(/file not found/iu)
      writeFileSync(path, lines('again'))
      await expect(marker('again')).toBeVisible()
      await expect(size(lines('again'))).toBeVisible()
      await check()
      await open('second.txt', 'Another tab')
      await expect(file.getByText('Another tab')).toBeVisible()
      writeFileSync(path, lines('while'))
      await tab.click()
      await expect(marker('while')).toBeVisible()
      await check()
      writeFileSync(path, 'short file')
      await expect(file.getByText('short file')).toBeVisible()
      await expect(size('short file')).toBeVisible()
      await expect.poll(() => panePositions(file)).toEqual([])
    })
  })
}

test('preserves viewer position across a channel reconnect', async ({ page, leapmuxServer }) => {
  let relay: WebSocketRoute | undefined
  let offline = false
  let rejectedConnections = 0
  let connections = 0
  await page.routeWebSocket(url => url.pathname === WS_CHANNEL_ROUTE, async (route) => {
    if (offline) {
      rejectedConnections++
      await route.close({ code: 1012 })
      return
    }
    relay = route
    route.connectToServer()
    connections++
  })
  await withViewer(page, leapmuxServer, async ({ file, dir, open }) => {
    const tab = await open('resume.txt', lines('before'))
    const before = file.getByText('// before row 90', { exact: true })
    const after = file.getByText('// after row 90', { exact: true })
    await expect(before).toBeVisible()
    const check = await measure(file)
    const initialConnections = connections
    offline = true
    await relay!.close({ code: 1012 })
    writeFileSync(join(dir, 'resume.txt'), lines('after'))
    await expect.poll(() => rejectedConnections).toBeGreaterThan(0)
    await expect(tab).toHaveAttribute('aria-selected', 'true')
    await expect(before).toBeVisible()
    await expect(after).toHaveCount(0)
    await check()
    offline = false
    await expect.poll(() => connections).toBeGreaterThan(initialConnections)
    await expect(after).toBeVisible()
    await expect(tab).toHaveAttribute('aria-selected', 'true')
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
  const holdKey = '__fileMarkdownReply'
  const hold = await page.addInitScript(installReplyHoldIn, { key: holdKey, marker: 'Paragraph 50 version 4' })
  try {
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
      await file.getByText('Jump', { exact: true }).first().click()
      await expect(file.getByRole('heading', { name: 'Target' })).toBeInViewport()
      await settleFrames(page)
      await panePositions(file, { top: 400, left: 0 })
      await settleFrames(page)
      const previous = await panePositions(file)
      await open('jump.md', '# Contents\n\n[Jump to target](./guide.md#target)')
      const link = file.getByRole('button', { name: 'Jump to target' })
      await expect(link).toBeVisible()
      writeFileSync(join(dir, 'guide.md'), doc(++version))
      await link.click()
      await expect.poll(() => page.evaluate(heldReplyCountIn, holdKey)).toBeGreaterThan(0)
      const fresh = file.getByText(`Paragraph 50 version ${version}`, { exact: true })
      await expect(fresh).toHaveCount(1)
      await page.evaluate(releaseHeldRepliesIn, holdKey)
      await expect(fresh).toHaveCount(2)
      await expect(file.getByRole('heading', { name: 'Target' })).toBeInViewport()
      await settleFrames(page)
      const afterJump = await panePositions(file)
      expect(afterJump).toHaveLength(2)
      afterJump.forEach((pane, index) => expect(pane.top).toBeGreaterThan(previous[index]!.top))

      const fileRect = (await file.boundingBox())!
      await page.mouse.move(fileRect.x + fileRect.width / 4, fileRect.y + fileRect.height / 2)
      await page.mouse.wheel(0, -600)
      await expect.poll(async () => {
        const [rendered, source] = await panePositions(file)
        if (!rendered || !source)
          return false
        const expectedSourceTop = rendered.top / rendered.maxTop * source.maxTop
        return rendered.top < afterJump[0]!.top
          && Math.abs(source.top - afterJump[1]!.top) > 1
          && Math.abs(source.top - expectedSourceTop) <= 1
      }).toBe(true)
    })
  }
  finally {
    await page.evaluate(releaseHeldRepliesIn, holdKey)
    await hold.dispose()
  }
})

test('preserves viewer position in hex and recovers a stat-only card', async ({ page, leapmuxServer }) => {
  await withViewer(page, leapmuxServer, async ({ file, dir, open }) => {
    const parent = join(dir, 'files')
    mkdirSync(parent)
    const path = join(parent, 'data.zip')
    await open('files/data.zip', Buffer.alloc(8192, 65))
    await page.setViewportSize({ width: 390, height: 844 })
    const card = file.getByTestId('unsupported-meta')
    await expect(card).toContainText('8.0 KiB')
    writeFileSync(path, Buffer.alloc(16384, 66))
    await expect(card).toContainText('16.0 KiB')
    await file.getByTestId('unsupported-show-anyway-button').click()
    const header = visibleOnly(page.getByTestId('file-viewer-top-bar'))
    await expect(header.getByRole('heading', { name: 'data.zip' })).toBeVisible()
    await expect(header).toHaveCSS('height', '40px')
    expect(await header.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1)
    const check = await measure(file, 1800, 1, 24)
    const box = (await header.boundingBox())!
    expect(box.y + box.height).toBeLessThanOrEqual((await file.boundingBox())!.y + 1)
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
