import type { Locator, Page } from '@playwright/test'
import type { RegisteredWorker } from './helpers/nativeWorker'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { escapeRegExp } from '../../src/lib/regexp'
import { deregisterWorkerViaAPI, listWorkersViaAPI } from './helpers/api'
import { finishCleanup } from './helpers/cleanup'
import { cssAttributeValue } from './helpers/cssAttribute'
import { spawnRegisteredWorker } from './helpers/nativeWorker'
import { stopProcess } from './helpers/process'
import { PHONE_METRICS, touchDown } from './helpers/touch'
import { expandSidebarSection, expectAnyVisible, openAppAs, sidebarSectionHeader, waitForWorkspaceReady } from './helpers/ui'
import { watchUserEvents } from './helpers/userEventsWatch'
import { restartWorker, SEPARATE_WORKER_NAME, stopWorker, processTest as test, waitForWorkerOffline } from './process-control-fixtures'

/** The name of the temporary Worker that this file deregisters. */
const TEMP_WORKER_NAME = 'deregister-test-worker'

/** The name of the Worker that registers while a page shows the Workers section. */
const LIVE_WORKER_NAME = 'live-list-test-worker'

// This file registers its own temporary Worker, so that the deregistration
// leaves the main Worker of the separate Hub to the other tests.
let tempWorker: RegisteredWorker | undefined

/**
 * Open the app as the administrator of the separate Hub and expand the Workers sidebar section.
 * Returns the workers section locator.
 */
async function openWorkersSidebar(page: Page, adminToken: string): Promise<Locator> {
  await openAppAs(page, adminToken)
  const workersSection = sidebarSectionHeader(page, 'workers')
  await expandSidebarSection(workersSection)
  // The workers list has its own container: it fills the section width so a
  // row clips its name, unlike the workspace list, which sizes to its widest row.
  await expect(workersSection.getByTestId('worker-list')).toBeVisible()
  return workersSection
}

/**
 * Find a worker item by name within the Workers section and open its context menu.
 * Uses the `worker-row` testid scoped to the matching worker-name span so the
 * lookup doesn't collide with name text inside an open WorkerContextMenu popover.
 */
async function openWorkerContextMenu(page: Page, workersSection: Locator, workerName: string) {
  const workerItem = workersSection
    .getByTestId('worker-row')
    .filter({
      has: page.getByTestId('worker-name').filter({ hasText: workerName }),
    })
  await expect(workerItem).toBeVisible()
  await workerItem.hover()
  await workerItem.locator('button[aria-expanded]').click()
  return workerItem
}

test.describe('Worker Deregistration', () => {
  // These tests are ORDER-DEPENDENT: "should deregister worker after
  // confirmation" removes the temporary Worker, and "should still show main
  // worker after deregistration" reads the world that left behind. They rely
  // on playwright.config.ts keeping fullyParallel off; if that ever flips, this
  // describe needs `test.describe.configure({ mode: 'serial' })`.

  test.beforeAll(async ({ separateHubWorker }) => {
    tempWorker = await spawnRegisteredWorker(separateHubWorker, {
      name: TEMP_WORKER_NAME,
      dataDir: join(separateHubWorker.dataDir, 'worker-deregister-data'),
      // The lines of the temporary Worker join the server log that a failed test attaches.
      output: separateHubWorker.output,
    })
  })

  test.afterAll(async ({ separateHubWorker }) => {
    const worker = tempWorker
    tempWorker = undefined
    if (!worker)
      return
    const { hubUrl, adminToken } = separateHubWorker
    // Both steps run, and a failure of either one fails the hook.
    await finishCleanup([
      stopProcess(worker.proc),
      (async () => {
        // The hub stops listing the Worker once a test deregisters it. A Worker that the hub still lists goes away here.
        const workers = await listWorkersViaAPI(hubUrl, adminToken)
        if (workers.some(listed => listed.id === worker.workerId))
          await deregisterWorkerViaAPI(hubUrl, adminToken, worker.workerId)
      })(),
    ])
  })

  test('should show confirmation dialog with worker details', async ({ page, separateHubWorker }) => {
    const workersSection = await openWorkersSidebar(page, separateHubWorker.adminToken)

    // Open context menu for the temp worker and click Deregister
    await openWorkerContextMenu(page, workersSection, TEMP_WORKER_NAME)
    await page.getByRole('menuitem', { name: 'Deregister…' }).click()

    // Confirmation dialog should appear
    const dialog = page.getByTestId('worker-settings-dialog')
    await expect(dialog).toBeVisible()
    await expect(dialog.getByText('Deregister Worker')).toBeVisible()

    // Warning about termination should be visible
    const warning = page.getByTestId('deregister-warning')
    await expect(warning).toBeVisible()
    await expect(warning).toContainText('This stops every agent and terminal on this Worker.')

    // Cancel for now
    await page.getByTestId('deregister-cancel').click()
  })

  test('should cancel deregistration', async ({ page, separateHubWorker }) => {
    const workersSection = await openWorkersSidebar(page, separateHubWorker.adminToken)

    // Open deregister dialog
    await openWorkerContextMenu(page, workersSection, TEMP_WORKER_NAME)
    await page.getByRole('menuitem', { name: 'Deregister…' }).click()
    await expect(page.getByTestId('worker-settings-dialog')).toBeVisible()

    // Cancel
    await page.getByTestId('deregister-cancel').click()
    await expect(page.getByTestId('worker-settings-dialog')).not.toBeVisible()

    // Worker should still be visible
    await expect(workersSection.getByTestId('worker-name').filter({ hasText: TEMP_WORKER_NAME })).toBeVisible()
  })

  test('should deregister worker after confirmation', async ({ page, separateHubWorker }) => {
    const workersSection = await openWorkersSidebar(page, separateHubWorker.adminToken)

    // Open deregister dialog
    await openWorkerContextMenu(page, workersSection, TEMP_WORKER_NAME)
    await page.getByRole('menuitem', { name: 'Deregister…' }).click()
    await expect(page.getByTestId('worker-settings-dialog')).toBeVisible()

    // Confirm deregistration
    await page.getByTestId('deregister-confirm').click()

    // Dialog should close
    await expect(page.getByTestId('worker-settings-dialog')).not.toBeVisible()

    // The deregister-test-worker should disappear from the list
    await expect(workersSection.getByTestId('worker-name').filter({ hasText: TEMP_WORKER_NAME })).not.toBeVisible()
  })

  test('should still show main worker after deregistration of temp worker', async ({ page, separateHubWorker }) => {
    const workersSection = await openWorkersSidebar(page, separateHubWorker.adminToken)

    // The deregister-test-worker should be gone
    await expect(workersSection.getByTestId('worker-name').filter({ hasText: TEMP_WORKER_NAME })).not.toBeVisible()

    // The main worker should still be listed.
    // Worker names are fetched via E2EE and may not be available on the
    // app home (no active workspace), so check for the worker name OR
    // the em-dash fallback that appears when the name is unavailable.
    await expectAnyVisible(
      workersSection.getByTestId('worker-name').filter({
        hasText: new RegExp(`^${escapeRegExp(SEPARATE_WORKER_NAME)}$`),
      }),
      workersSection.getByTestId('worker-name').filter({ hasText: /^—$/ }),
    )
  })
})

test.describe('Worker List Updates', () => {
  let liveWorker: RegisteredWorker | undefined

  test.afterEach(async ({ separateHubWorker }) => {
    const worker = liveWorker
    liveWorker = undefined
    if (!worker)
      return
    const { hubUrl, adminToken } = separateHubWorker
    await finishCleanup([
      stopProcess(worker.proc),
      (async () => {
        const workers = await listWorkersViaAPI(hubUrl, adminToken)
        if (workers.some(listed => listed.id === worker.workerId))
          await deregisterWorkerViaAPI(hubUrl, adminToken, worker.workerId)
      })(),
    ])
  })

  // The page re-fetches the list only when its /ws/userevents stream announces a change, so a worker that registers or
  // deregisters while the page is open must reach the sidebar through those announcements alone. The page loads a
  // worker's name only while the list reads the worker online, and a worker registers before it connects, so the name
  // appears only because its connection is announced too.
  test('should list a worker that registers while the page is open, and drop it after it deregisters', async ({ page, separateHubWorker }) => {
    const watch = watchUserEvents(page)
    const workersSection = await openWorkersSidebar(page, separateHubWorker.adminToken)
    const liveWorkerName = workersSection.getByTestId('worker-name').filter({ hasText: LIVE_WORKER_NAME })
    await expect(liveWorkerName).toHaveCount(0)

    liveWorker = await spawnRegisteredWorker(separateHubWorker, {
      name: LIVE_WORKER_NAME,
      dataDir: join(separateHubWorker.dataDir, 'worker-live-list-data'),
      output: separateHubWorker.output,
    })
    await expect(liveWorkerName).toBeVisible()
    const announcedBeforeDeregistration = watch.workersChangedCount()
    expect(announcedBeforeDeregistration, 'the registration and the connection each reached the page').toBeGreaterThanOrEqual(2)

    await deregisterWorkerViaAPI(separateHubWorker.hubUrl, separateHubWorker.adminToken, liveWorker.workerId)
    await expect(liveWorkerName).toHaveCount(0)
    expect(watch.workersChangedCount(), 'the deregistration reached the page as another announcement').toBeGreaterThan(announcedBeforeDeregistration)
  })
})

test.describe('Worker Status Indicator', () => {
  test('refreshes a stopped external Worker and wakes its watch without advancing the clock', async ({ page, authenticatedWorkspace, separateHubWorker }) => {
    void authenticatedWorkspace
    await waitForWorkspaceReady(page)
    const section = sidebarSectionHeader(page, 'workers')
    await expandSidebarSection(section)
    const id = separateHubWorker.workerId
    const row = section.locator(`[data-worker-id="${cssAttributeValue(id)}"]:visible`)
    await expect(row.locator('[data-status="connected"]')).toBeVisible()
    const counts = await page.evaluateHandle((workerId) => {
      const events = { redial: 0, open: 0 }
      for (const kind of ['redial', 'open'] as const) {
        window.addEventListener(`leapmux:watch-events-${kind}`, (event) => {
          if (event instanceof CustomEvent && event.detail.workerId === workerId)
            events[kind]++
        })
      }
      return events
    }, id)
    // Reserve a full minute of virtual time before the outage. A 100 ms
    // offset can expire while the browser processes the pause command.
    const start = Date.now()
    await page.clock.install({ time: start })
    await page.clock.pauseAt(start + 60_000)
    let stopped = false
    try {
      await stopWorker(separateHubWorker)
      stopped = true
      await waitForWorkerOffline(separateHubWorker)
      await expect.poll(() => counts.evaluate(events => events.redial)).toBeGreaterThan(0)
      await expect(row.locator('[data-status="disconnected"]')).toBeVisible()
      const retry = section.getByRole('button', { name: /^Refresh Status for / })
      await retry.focus()
      const redialsBeforeRetry = await counts.evaluate(events => events.redial)
      const listing = page.waitForResponse(response => response.url().endsWith('/ListWorkers'))
      await page.keyboard.press('Enter')
      expect((await listing).ok()).toBe(true)
      await expect.poll(() => counts.evaluate(events => events.redial)).toBeGreaterThan(redialsBeforeRetry)
      await expect(row.locator('[data-status="disconnected"]')).toBeVisible()
      expect(separateHubWorker.workerProc.exitCode !== null || separateHubWorker.workerProc.signalCode !== null).toBe(true)
      const opensBeforeRestart = await counts.evaluate(events => events.open)
      await restartWorker(separateHubWorker)
      stopped = false
      await expect.poll(() => counts.evaluate(events => events.open)).toBeGreaterThan(opensBeforeRestart)
      await expect(row.locator('[data-status="connected"]')).toBeVisible()
      await expect(row.locator('button[aria-expanded]')).toBeFocused()
    }
    finally {
      await page.clock.resume()
      if (stopped)
        await restartWorker(separateHubWorker)
    }
  })

  test.describe('narrow touch sidebar', () => {
    test.use(PHONE_METRICS)

    test('keeps the offline action visible and opens its menu on long press', async ({ page, authenticatedWorkspace, separateHubWorker }, testInfo) => {
      void authenticatedWorkspace
      await page.getByRole('button', { name: 'Toggle Workspaces' }).click()
      const section = sidebarSectionHeader(page, 'workers')
      await expandSidebarSection(section)
      const row = section.locator(`[data-worker-id="${cssAttributeValue(separateHubWorker.workerId)}"]:visible`)
      await expect(row.locator('[data-status="connected"]')).toBeVisible()
      await stopWorker(separateHubWorker)
      try {
        const retry = section.getByRole('button', { name: /^Refresh Status for / })
        await expect(retry).toBeInViewport()
        expect(await section.getByTestId('worker-list').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
        for (const colorScheme of ['light', 'dark'] as const) {
          await page.emulateMedia({ colorScheme })
          await expect(page.locator('html')).toHaveAttribute('data-theme', colorScheme)
          await testInfo.attach(`touch-${colorScheme}`, { body: await section.screenshot(), contentType: 'image/png' })
        }
        // The outage toast can cover the center of the row. Check hit testing
        // on the leading chevron before starting the continuous touch.
        const position = { x: 12, y: 12 }
        await row.tap({ trial: true, position })
        const box = (await row.boundingBox())!
        const hold = await touchDown(page, box.x + position.x, box.y + position.y)
        try {
          await expect(row.getByRole('menuitem', { name: 'Refresh Status' })).toBeVisible()
        }
        finally {
          await hold.end()
        }
      }
      finally {
        await restartWorker(separateHubWorker)
      }
    })
  })

  test('should show red status dot when worker goes offline and green when back online', async ({ page, authenticatedWorkspace, separateHubWorker }) => {
    const workersSection = sidebarSectionHeader(page, 'workers')
    await expandSidebarSection(workersSection)

    // Worker should initially be connected (green)
    await expect(workersSection.locator('[data-status="connected"]')).toBeVisible()

    // Stop the worker
    await stopWorker(separateHubWorker)
    await waitForWorkerOffline(separateHubWorker)

    // Status dot should change to disconnected (red)
    await expect(workersSection.locator('[data-status="disconnected"]')).toBeVisible()

    // Restart the worker. The dot follows the Hub's presence for the worker, so
    // it turns green without a reload.
    await restartWorker(separateHubWorker)

    // Status dot should change back to connected (green)
    await expect(workersSection.locator('[data-status="connected"]')).toBeVisible()
  })
})
