import type { MultiWorkerHarness } from './helpers/multiWorker'
import { test as base, expect } from '@playwright/test'
import { openAgentViaAPI } from './helpers/api'
import { withCleanup } from './helpers/cleanup'
import { cssAttributeValue } from './helpers/cssAttribute'
import { withExtraClients } from './helpers/multiClient'
import { startMultiWorkerHarness } from './helpers/multiWorker'
import { expandSidebarSection, loginViaToken, openWorkspace, sidebarSectionHeader, stableBox } from './helpers/ui'
import { withTestWorkspace } from './helpers/workspace'

const test = base.extend<{ multiWorker: MultiWorkerHarness }, { multiWorkerHarness: MultiWorkerHarness }>({
  multiWorkerHarness: [
    async ({}, use) => {
      const harness = await startMultiWorkerHarness(2)
      await withCleanup(() => use(harness), () => harness.stop())
    },
    { scope: 'worker' },
  ],
  multiWorker: async ({ multiWorkerHarness }, use) => {
    await use(multiWorkerHarness)
  },
})

test.describe('Worker visual identity and customization', () => {
  test('assigns OS icons and theme colors, shows multi-Worker indicators without child repetition, and persists customization across reload', async ({ browser, multiWorker }) => {
    const [workerA, workerB] = multiWorker.workers
    if (!workerA || !workerB)
      throw new Error('expected multiWorker harness to start two workers')

    await withTestWorkspace(multiWorker, 'appearance', async ({ workspaceId }) => {
      await openAgentViaAPI({ hubUrl: multiWorker.hubUrl, adminToken: multiWorker.adminToken, workerId: workerA.id }, workspaceId)
      await openAgentViaAPI({ hubUrl: multiWorker.hubUrl, adminToken: multiWorker.adminToken, workerId: workerB.id }, workspaceId)

      await withExtraClients(browser, multiWorker, 1, async ([page]) => {
        await loginViaToken(page, multiWorker.adminToken)
        await openWorkspace(page, workspaceId)

        // Expand Workers section and confirm both Workers received automatic OS icons + chromatic colors.
        const workersSection = sidebarSectionHeader(page, 'workers')
        await expandSidebarSection(workersSection)

        const rowA = workersSection.locator(`[data-testid="worker-row"][data-worker-id="${cssAttributeValue(workerA.id)}"]:visible`)
        const rowB = workersSection.locator(`[data-testid="worker-row"][data-worker-id="${cssAttributeValue(workerB.id)}"]:visible`)
        await expect(rowA).toBeVisible()
        await expect(rowB).toBeVisible()

        const iconA = rowA.locator('[data-testid="worker-icon"]')
        const iconB = rowB.locator('[data-testid="worker-icon"]')
        await expect(iconA).toHaveAttribute('data-worker-icon', /^os:(linux|macos|windows)$/)
        await expect(iconB).toHaveAttribute('data-worker-icon', /^os:(linux|macos|windows)$/)
        await expect(iconA).not.toHaveAttribute('data-worker-color', 'neutral')
        await expect(iconB).not.toHaveAttribute('data-worker-color', 'neutral')

        // Tab bar tabs show Worker icons alongside their TabTypeIcon in multi-Worker setups.
        const tabs = page.locator('[data-testid="tab"]:visible')
        await expect(tabs).toHaveCount(2)
        await expect(tabs.nth(0).locator('[data-testid="worker-icon"]')).toBeVisible()
        await expect(tabs.nth(1).locator('[data-testid="worker-icon"]')).toBeVisible()

        // Sidebar checkout/directory group rows show Worker icons, while same-Worker child tabs omit them.
        const workspaceTree = page.locator('[data-testid="workspace-tab-tree"]:visible')
        const placeGroups = workspaceTree.locator('[data-testid="tab-tree-branch-group"]:visible, [data-testid="tab-tree-directory-group"]:visible, [data-testid="tab-tree-scratch-group"]:visible')
        await expect.poll(() => placeGroups.count()).toBeGreaterThanOrEqual(2)
        const groupCount = await placeGroups.count()
        for (let i = 0; i < groupCount; i++)
          await expect(placeGroups.nth(i).locator('[data-testid="worker-icon"]')).toBeVisible()

        const treeLeaves = workspaceTree.locator('[data-testid="tab-tree-leaf"]:visible')
        await expect(treeLeaves).toHaveCount(2)
        await expect(treeLeaves.nth(0).locator('[data-testid="worker-icon"]')).toHaveCount(0)
        await expect(treeLeaves.nth(1).locator('[data-testid="worker-icon"]')).toHaveCount(0)

        // Customize Worker A by clicking its icon button directly.
        await rowA.locator('[data-testid="worker-row-icon-button"]').click()
        const dialog = page.locator('[data-testid="worker-appearance-dialog"]:visible')
        await expect(dialog).toBeVisible()
        // getBBox excludes the stroke. Keep one to two units of clear space
        // above and below each drawing. The apple has a slimmer silhouette.
        for (const os of ['linux', 'macos', 'windows']) {
          const icon = dialog.getByTestId(`worker-icon-option-os:${os}`).getByTestId('worker-icon')
          const { top, bottom, left, right } = await icon.evaluate((svg: SVGSVGElement) => {
            const { x, y, width, height } = svg.getBBox()
            const frame = svg.viewBox.baseVal
            return { top: y, bottom: frame.height - y - height, left: x, right: frame.width - x - width }
          })
          expect(Math.min(top, bottom), os).toBeGreaterThanOrEqual(2)
          expect(Math.max(top, bottom), os).toBeLessThanOrEqual(3)
          expect(Math.min(left, right), os).toBeGreaterThanOrEqual(os === 'macos' ? 3.5 : 2)
          expect(Math.max(left, right), os).toBeLessThanOrEqual(os === 'macos' ? 4 : 3)
          expect(Math.abs(left - right), os).toBeLessThanOrEqual(0.5)
          expect(Math.abs(top - bottom), os).toBeLessThanOrEqual(0.5)
        }

        await dialog.getByTestId('worker-icon-search').fill('rocket')
        await dialog.getByTestId('worker-icon-option-lucide:rocket').click()
        const colors = dialog.getByRole('radiogroup', { name: 'Worker color' })
        await expect(colors.getByRole('radio')).toHaveCount(13)
        const preview = dialog.getByTestId('worker-appearance-preview').getByTestId('worker-icon').first()
        for (const name of ['Lime', 'Mint', 'Sky', 'Rose']) {
          const swatch = colors.getByRole('radio', { name, exact: true })
          await swatch.click()
          await expect(swatch).toBeChecked()
          await expect(preview).toHaveAttribute('data-worker-color', name.toLowerCase())
          await expect(preview).toHaveCSS('color', await swatch.evaluate(el => getComputedStyle(el).backgroundColor))
        }
        await dialog.getByTestId('worker-appearance-save').click()
        await expect(dialog).toBeHidden()

        // Verify live update on Worker row and tab bar.
        await expect(iconA).toHaveAttribute('data-worker-icon', 'lucide:rocket')
        await expect(iconA).toHaveAttribute('data-worker-color', 'rose')
        await expect(page.locator('[data-testid="tab"]:visible [data-testid="worker-icon"][data-worker-icon="lucide:rocket"][data-worker-color="rose"]')).toHaveCount(1)

        // Customize Worker B via its context menu ("Change Icon & Color…").
        await rowB.hover()
        await rowB.locator('button[aria-expanded]').click()
        await page.locator('[data-testid="worker-menu-appearance"]:visible').click()
        await expect(dialog).toBeVisible()
        await dialog.getByTestId('worker-icon-search').fill('gpu')
        await dialog.getByTestId('worker-icon-option-lucide:cpu').click()
        await dialog.getByTestId('worker-color-swatch-teal').click()
        await dialog.getByTestId('worker-appearance-save').click()
        await expect(dialog).toBeHidden()

        await expect(iconB).toHaveAttribute('data-worker-icon', 'lucide:cpu')
        await expect(iconB).toHaveAttribute('data-worker-color', 'teal')

        // Reload and verify both customized appearances persist from Worker SQLite + sync cache.
        await page.reload()
        await openWorkspace(page, workspaceId)
        await expandSidebarSection(sidebarSectionHeader(page, 'workers'))

        const reloadedA = page.locator(`[data-testid="worker-row"][data-worker-id="${cssAttributeValue(workerA.id)}"]:visible [data-testid="worker-icon"]`)
        const reloadedB = page.locator(`[data-testid="worker-row"][data-worker-id="${cssAttributeValue(workerB.id)}"]:visible [data-testid="worker-icon"]`)
        await expect(reloadedA).toHaveAttribute('data-worker-icon', 'lucide:rocket')
        await expect(reloadedA).toHaveAttribute('data-worker-color', 'rose')
        await expect(reloadedB).toHaveAttribute('data-worker-icon', 'lucide:cpu')
        await expect(reloadedB).toHaveAttribute('data-worker-color', 'teal')
        await expect(reloadedA).toHaveAttribute('data-worker-icon-ready', 'true')
        await expect(reloadedB).toHaveAttribute('data-worker-icon-ready', 'true')
      })
    })
  })

  test('saves distribution and platform icons and restores their paths on reload', async ({ browser, multiWorker }) => {
    await withTestWorkspace(multiWorker, 'Worker logos', async ({ workspaceId }) => {
      await withExtraClients(browser, multiWorker, 1, async ([page]) => {
        const loadedBrands: string[] = []
        page.on('request', (request) => {
          const slug = /\/worker-brand-(.+)-[\w-]{8}\.js$/.exec(new URL(request.url()).pathname)?.[1]
          if (slug)
            loadedBrands.push(slug)
        })
        await loginViaToken(page, multiWorker.adminToken)
        await openWorkspace(page, workspaceId)
        const workers = sidebarSectionHeader(page, 'workers')
        await expandSidebarSection(workers)
        expect(loadedBrands).toEqual([])
        const workerId = cssAttributeValue(multiWorker.workers[0]!.id)
        const row = workers.locator(`[data-testid="worker-row"][data-worker-id="${workerId}"]:visible`)
        const icon = row.getByTestId('worker-icon')
        const dialog = page.getByTestId('worker-appearance-dialog')
        for (const [tab, query, label, id] of [
          ['OS & Devices', 'ubuntu', 'Ubuntu', 'os:ubuntu'],
          ['Server & Cloud', 'k8s', 'Kubernetes', 'platform:kubernetes'],
          ['Server & Cloud', 'gcp', 'Google Cloud', 'platform:google-cloud'],
        ] as const) {
          await row.getByTestId('worker-row-icon-button').click()
          await expect(dialog.getByTestId('worker-icon-option-os:ubuntu').locator('path')).toBeVisible()
          expect(loadedBrands).not.toContain('proxmox')
          expect(loadedBrands).not.toContain('google-cloud')
          await dialog.getByRole('radio', { name: tab }).click()
          const choice = dialog.getByRole('radio', { name: label, exact: true })
          await expect(choice).toBeVisible()
          const marks = dialog.locator('[data-testid^="worker-icon-option-os:"], [data-testid^="worker-icon-option-platform:"]')
          const ready = marks.locator('svg[data-worker-icon-ready="true"]')
          await expect(ready).toHaveCount(await marks.count())
          const drawings = await ready.evaluateAll(icons => icons.map((icon) => {
            const { x, y, width, height } = (icon as SVGSVGElement).getBBox()
            return {
              id: icon.getAttribute('data-worker-icon'),
              inset: Math.min(x, y, 24 - x - width, 24 - y - height),
              size: Math.max(width, height),
            }
          }))
          for (const drawing of drawings) {
            expect(drawing.inset, drawing.id!).toBeGreaterThanOrEqual(1.9)
            expect(drawing.size, drawing.id!).toBeGreaterThanOrEqual(16)
          }
          if (id === 'platform:google-cloud')
            await test.info().attach('server-and-cloud', { body: await dialog.screenshot(), contentType: 'image/png' })
          await dialog.getByTestId('worker-icon-search').fill(query)
          await choice.click()
          const path = await choice.locator('svg path').getAttribute('d')
          expect(path).toBeTruthy()
          await expect(dialog.getByTestId('worker-appearance-preview').getByTestId('worker-icon').first()).toHaveAttribute('data-worker-icon', id)
          await dialog.getByTestId('worker-appearance-save').click()
          await expect(dialog).toBeHidden()
          await expect(icon).toHaveAttribute('data-worker-icon', id)
          loadedBrands.length = 0
          await page.reload()
          await openWorkspace(page, workspaceId)
          await expandSidebarSection(workers)
          await expect(icon).toHaveAttribute('data-worker-icon', id)
          await expect(icon.locator('path')).toHaveAttribute('d', path!)
          expect(loadedBrands).toEqual([id.split(':')[1]])
        }
      })
    })
  })

  test('loads offscreen Lucide icons only when scrolled into view', async ({ browser, multiWorker }) => {
    await withTestWorkspace(multiWorker, 'Lazy icons', async ({ workspaceId }) => {
      await withExtraClients(browser, multiWorker, 1, async ([page]) => {
        const requested: string[] = []
        page.on('request', (request) => {
          const path = new URL(request.url()).pathname
          if (path.includes('/banknote-x-'))
            requested.push(path)
        })
        await loginViaToken(page, multiWorker.adminToken)
        await openWorkspace(page, workspaceId)
        const workers = sidebarSectionHeader(page, 'workers')
        await expandSidebarSection(workers)
        await workers.getByTestId('worker-row-icon-button').first().click()
        const dialog = page.getByTestId('worker-appearance-dialog')
        await dialog.getByRole('radio', { name: 'All Icons' }).click()
        const tile = dialog.getByTestId('worker-icon-option-lucide:banknote-x')
        await expect(tile).toBeAttached()
        await expect(tile).not.toBeInViewport()
        await expect(tile.locator('svg')).toHaveCount(0)
        expect(requested).toHaveLength(0)
        await tile.scrollIntoViewIfNeeded()
        await expect(tile.getByTestId('worker-icon')).toHaveAttribute('data-worker-icon-ready', 'true')
        expect(requested).toHaveLength(1)
      })
    })
  })

  test('keeps the icon tiles compact and the footer stationary across categories and searches', async ({ browser, multiWorker }) => {
    await withTestWorkspace(multiWorker, 'icon grid', async ({ workspaceId }) => {
      await withExtraClients(browser, multiWorker, 1, async ([page]) => {
        await loginViaToken(page, multiWorker.adminToken)
        await openWorkspace(page, workspaceId)
        const workers = sidebarSectionHeader(page, 'workers')
        await expandSidebarSection(workers)
        await workers.getByTestId('worker-row-icon-button').first().click()
        const dialog = page.getByTestId('worker-appearance-dialog')
        const search = dialog.getByTestId('worker-icon-search')
        const save = dialog.getByTestId('worker-appearance-save')
        const tiles = dialog.getByRole('radiogroup', { name: 'Worker icon' }).getByRole('radio')
        await expect(dialog.getByTestId('worker-icon-option-lucide:cpu')).toBeVisible()
        for (const width of [1280, 390, 320]) {
          await page.setViewportSize({ width, height: 800 })
          const measure = async () => {
            const box = await stableBox(dialog)
            const footer = await save.boundingBox()
            return { height: box.height, saveY: footer!.y }
          }
          const initial = await measure()
          const suggested = dialog.getByRole('radio', { name: 'Suggested', exact: true })
          const lines = await suggested.evaluate((button) => {
            const range = document.createRange()
            range.selectNodeContents(button)
            return range.getClientRects().length
          })
          expect(lines, `Suggested at ${width}px`).toBe(1)
          for (const name of ['Suggested', 'OS & Devices', 'Server & Cloud', 'All Icons']) {
            await dialog.getByRole('radio', { name, exact: true }).click()
            const geometry = await measure()
            const layout = await tiles.evaluateAll((buttons) => {
              const boxes = buttons.map(button => button.getBoundingClientRect())
              const first = boxes[0]!
              return {
                width: first.width,
                height: first.height,
                columnStep: boxes[1]!.x - first.x,
                rowStep: boxes.find(box => box.y > first.y)!.y - first.y,
              }
            })
            expect(geometry, `${name} at ${width}px`).toEqual(initial)
            expect(layout.columnStep).toBeCloseTo(layout.rowStep)
            expect(layout.width).toBeCloseTo(layout.height)
            expect(layout.width).toBeGreaterThanOrEqual(36)
            await expect(save).toBeInViewport({ ratio: 1 })
          }
          const first = tiles.first()
          const start = await stableBox(first)
          await first.press('ArrowDown')
          const focused = await stableBox(dialog.locator('[role="radio"]:focus'))
          expect(focused.x).toBeCloseTo(start.x)
          expect(focused.y).toBeGreaterThan(start.y)
          await tiles.last().scrollIntoViewIfNeeded()
          await suggested.click()
          await expect(first, 'the category opens at the first row').toBeInViewport({ ratio: 1 })
          for (const query of ['rocket', 'zzzz-no-such-icon-xyz', '']) {
            await search.fill(query)
            expect(await measure(), `Search for "${query}" at ${width}px`).toEqual(initial)
          }
          await expect(dialog.getByRole('radiogroup', { name: 'Icon category' })).toBeVisible()
          await test.info().attach(`icon-grid-${width}`, { body: await dialog.screenshot(), contentType: 'image/png' })
        }
      })
    })
  })
})
