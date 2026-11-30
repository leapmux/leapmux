import type { Page } from '@playwright/test'
import type { ModelScript } from './helpers/modelScriptFixture'
import { execFile } from 'node:child_process'
import { join } from 'node:path'
import { promisify } from 'node:util'
import { expect } from '@playwright/test'
import { READ_REPORT_INTERVAL_MS } from '~/components/chat/timeline/readPosition'
import { isObject } from '~/lib/jsonPick'
import { test } from './fixtures'
import { sqliteTextLiteral } from './helpers/api'
import { READ_DIVIDER, READ_MARKER_DISMISS, READ_MARKER_PILL } from './helpers/chatOutline'
import { RAIL_READ_LINE, seedOverflowingConversation } from './helpers/chatScrollRail'
import { framesPass } from './helpers/chatScrollStability'
import { assistantBubbles, chatScrollContainer, sendMessage, userBubbles, visibleOnly, waitForAgentIdle } from './helpers/ui'

/**
 * Read position & "New since" marker E2E tests.
 * Listed in ISOLATED_CONTEXT_SPECS in fixtures.ts because each test installs the Playwright clock.
 */

const ELEVEN_MINUTES_MS = 11 * 60 * 1000
const FIVE_MINUTES_MS = 5 * 60 * 1000
const HELD_PROMPT = 'Held prompt after absence'
const HELD_REPLY = 'Held reply after absence'

const execFileAsync = promisify(execFile)

interface AgentReadPositionRow {
  read_seq: number
  read_at: string | null
  message_seq_hwm: number
}

async function readAgentReadPosition(dataDir: string, agentId: string): Promise<AgentReadPositionRow> {
  const database = join(dataDir, 'worker', 'worker.db')
  const sql = `SELECT read_seq, read_at, message_seq_hwm FROM agents WHERE id=${sqliteTextLiteral(agentId)}`
  const { stdout } = await execFileAsync(
    'sqlite3',
    [
      '-readonly',
      '-cmd',
      '.timeout 5000',
      '-json',
      database,
      sql,
    ],
    { encoding: 'utf8' },
  )
  const rows: unknown = JSON.parse(stdout || '[]')
  if (!Array.isArray(rows) || rows.length !== 1) {
    const actual = Array.isArray(rows)
      ? rows.length
      : typeof rows
    throw new Error(`Expected one agents row for ${agentId}, got ${actual}.`)
  }
  const [row] = rows
  if (
    !isObject(row)
    || typeof row.read_seq !== 'number'
    || (row.read_at !== null && typeof row.read_at !== 'string')
    || typeof row.message_seq_hwm !== 'number'
  ) {
    throw new Error(`Invalid agents read-position row for ${agentId}.`)
  }
  return {
    read_seq: row.read_seq,
    read_at: row.read_at,
    message_seq_hwm: row.message_seq_hwm,
  }
}

/**
 * Wait until the Worker stores `read_seq === message_seq_hwm` (and, when `afterReadAt` is given,
 * a newer `read_at` timestamp), then let one animation frame pass. Because `readPosition.ts`
 * serializes `GetAgentReadPosition` ahead of `AdvanceAgentReadPosition`, seeing the advance on
 * the Worker guarantees any preceding visit resolved and updated the DOM before a negative check.
 */
async function waitForReadPositionAtTail(
  page: Page,
  dataDir: string,
  agentId: string,
  afterReadAt?: string,
): Promise<string> {
  let latestReadAt: string | null = null
  await expect.poll(async () => {
    const row = await readAgentReadPosition(dataDir, agentId)
    if (row.message_seq_hwm <= 0 || row.read_seq !== row.message_seq_hwm || row.read_at === null)
      return JSON.stringify({ row, afterReadAt })
    if (afterReadAt !== undefined && row.read_at === afterReadAt)
      return JSON.stringify({ row, afterReadAt })
    latestReadAt = row.read_at
    return 'ok'
  }).toBe('ok')
  await framesPass(page, 1)
  return latestReadAt!
}

async function setupHeldTurn(
  page: Page,
  modelScript: ModelScript,
  gateName: string,
  readPos?: { dataDir: string, agentId: string },
): Promise<string | null> {
  await page.setViewportSize({ width: 720, height: 380 })
  // Keep the browser clock synchronized with the real Worker clock (which stamps read_at),
  // while still letting tests fast-forward absence intervals deterministically.
  await page.clock.install()
  await page.reload()
  await seedOverflowingConversation(page, modelScript, 1, ['Seed'])

  const beforeHeldReadAt = readPos
    ? (await readAgentReadPosition(readPos.dataDir, readPos.agentId)).read_at
    : null

  await modelScript.queue({ text: HELD_REPLY, gate: gateName })
  await sendMessage(page, modelScript.prompt(HELD_PROMPT))
  await modelScript.waitForGate(gateName)
  await modelScript.releaseGate(gateName)
  await expect(assistantBubbles(page).filter({ hasText: HELD_REPLY })).toHaveCount(1)
  await waitForAgentIdle(page)
  return beforeHeldReadAt
}

/**
 * Flush any trailing read-position report queued during `setupHeldTurn` and wait
 * until the Worker commits that report before the caller jumps the clock forward.
 * Otherwise, under load an in-flight RPC can defer the flushed report until after
 * the long `fastForward`, stamping `lastReportSentMs` at the post-absence time and
 * throttling the next wheel input into a fake-clock timer that never fires on its own.
 */
async function flushPendingReadReport(
  page: Page,
  dataDir: string,
  agentId: string,
  priorReadAt: string | null,
): Promise<void> {
  await page.clock.fastForward(READ_REPORT_INTERVAL_MS)
  await expect.poll(async () => {
    const row = await readAgentReadPosition(dataDir, agentId)
    return row.read_at !== null && row.read_at !== priorReadAt
  }).toBe(true)
}

async function wheelDown(page: Page): Promise<void> {
  const scroller = chatScrollContainer(page)
  const box = await scroller.boundingBox()
  expect(box).not.toBeNull()
  await page.mouse.move(box!.x + box!.width / 2, box!.y + box!.height / 2)
  await page.mouse.wheel(0, 120)
}

test.describe('chat read position', () => {
  test('marks the rows that arrived during a long absence', async ({ page, authenticatedWorkspace, modelScript }) => {
    await setupHeldTurn(page, modelScript, 'read-pos-long-absence')

    await page.clock.fastForward(ELEVEN_MINUTES_MS)
    await wheelDown(page)

    const pill = visibleOnly(page.locator(READ_MARKER_PILL))
    await expect(pill).toBeVisible()
    // Accept both same-day ("HH:MM") and midnight-crossing ("Mon D, HH:MM") formats so
    // fast-forwarding 11 minutes near local midnight stays deterministic.
    await expect(pill).toContainText(/New since (?:[A-Z][a-z]{2} \d{1,2}, )?\d{2}:\d{2}/)
    await expect(visibleOnly(page.locator(RAIL_READ_LINE))).toBeVisible()

    await pill.click()
    const divider = visibleOnly(page.locator(READ_DIVIDER))
    await expect(divider).toBeInViewport()

    const dividerBox = await divider.boundingBox()
    const promptBox = await userBubbles(page).filter({ hasText: HELD_PROMPT }).first().boundingBox()
    const replyBox = await assistantBubbles(page).filter({ hasText: HELD_REPLY }).first().boundingBox()
    expect(dividerBox).not.toBeNull()
    expect(promptBox).not.toBeNull()
    expect(replyBox).not.toBeNull()
    expect(promptBox!.y).toBeGreaterThan(dividerBox!.y)
    expect(replyBox!.y).toBeGreaterThan(promptBox!.y)
  })

  test('shows no marker after a short absence', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
    const beforeHeldReadAt = await setupHeldTurn(page, modelScript, 'read-pos-short-absence', {
      dataDir: leapmuxServer.dataDir,
      agentId: authenticatedWorkspace.agentId,
    })

    // Flush any trailing read-position report from sending the held prompt before advancing
    // the rest of the 5-minute window, so the wheel report sends immediately.
    await flushPendingReadReport(page, leapmuxServer.dataDir, authenticatedWorkspace.agentId, beforeHeldReadAt)
    await page.clock.fastForward(FIVE_MINUTES_MS - READ_REPORT_INTERVAL_MS)
    await wheelDown(page)
    const firstReadAt = await waitForReadPositionAtTail(page, leapmuxServer.dataDir, authenticatedWorkspace.agentId)
    await expect(visibleOnly(page.locator(READ_MARKER_PILL))).toHaveCount(0)
    await expect(visibleOnly(page.locator(RAIL_READ_LINE))).toHaveCount(0)

    await page.clock.fastForward(ELEVEN_MINUTES_MS)
    await wheelDown(page)
    await waitForReadPositionAtTail(page, leapmuxServer.dataDir, authenticatedWorkspace.agentId, firstReadAt)
    await expect(visibleOnly(page.locator(READ_MARKER_PILL))).toHaveCount(0)
    await expect(visibleOnly(page.locator(RAIL_READ_LINE))).toHaveCount(0)
  })

  test('forgets the marker on dismiss', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
    const beforeHeldReadAt = await setupHeldTurn(page, modelScript, 'read-pos-dismiss', {
      dataDir: leapmuxServer.dataDir,
      agentId: authenticatedWorkspace.agentId,
    })

    // Flush any trailing read-position report from sending the held prompt so the
    // first wheel's advance is not throttled behind it.
    await flushPendingReadReport(page, leapmuxServer.dataDir, authenticatedWorkspace.agentId, beforeHeldReadAt)
    await page.clock.fastForward(ELEVEN_MINUTES_MS)
    await wheelDown(page)

    const pill = visibleOnly(page.locator(READ_MARKER_PILL))
    await expect(pill).toBeVisible()
    const readAtAfterFirstWheel = await waitForReadPositionAtTail(page, leapmuxServer.dataDir, authenticatedWorkspace.agentId)
    await visibleOnly(page.locator(READ_MARKER_DISMISS)).click()

    await expect(pill).toHaveCount(0)
    await expect(visibleOnly(page.locator(RAIL_READ_LINE))).toHaveCount(0)
    await expect(visibleOnly(page.locator(READ_DIVIDER))).toHaveCount(0)

    // Dismiss schedules a trailing report while within the 5-second throttle window;
    // flush it before advancing 11 minutes so the second wheel reports immediately.
    await page.clock.fastForward(READ_REPORT_INTERVAL_MS)
    const readAtAfterDismiss = await waitForReadPositionAtTail(page, leapmuxServer.dataDir, authenticatedWorkspace.agentId, readAtAfterFirstWheel)

    await page.clock.fastForward(ELEVEN_MINUTES_MS)
    await wheelDown(page)
    await waitForReadPositionAtTail(page, leapmuxServer.dataDir, authenticatedWorkspace.agentId, readAtAfterDismiss)
    await expect(pill).toHaveCount(0)
    await expect(visibleOnly(page.locator(RAIL_READ_LINE))).toHaveCount(0)
  })

  test('keeps the position across a reload', async ({ page, authenticatedWorkspace, modelScript }) => {
    await setupHeldTurn(page, modelScript, 'read-pos-reload')

    await page.reload()
    await expect(assistantBubbles(page).filter({ hasText: HELD_REPLY })).toHaveCount(1)

    await page.clock.fastForward(ELEVEN_MINUTES_MS)
    await wheelDown(page)

    const pill = visibleOnly(page.locator(READ_MARKER_PILL))
    await expect(pill).toBeVisible()
    await expect(pill).toContainText(/New since/)
  })
})
