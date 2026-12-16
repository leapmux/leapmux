import type { Page } from '@playwright/test'
import type { ModelScript } from './helpers/modelScriptFixture'
import type { UserEventsWatch } from './helpers/userEventsWatch'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, freshAdminSessionViaAPI, logoutViaAPI, openPinnedModeAgentViaAPI } from './helpers/api'
import { finishCleanup, withCleanup } from './helpers/cleanup'
import { withExtraClients } from './helpers/multiClient'
import { armTurnEndSound, sendToolUsingTurn, soundReceiptCursor, waitForIdleSoundReceipt } from './helpers/turnEndSound'
import { gotoWorkspace, waitForWorkspaceReady } from './helpers/ui'
import { waitForActiveClient, waitForSubscriberClientId, watchUserEvents } from './helpers/userEventsWatch'

/**
 * Active-client ding check.
 *
 * The hub tracks ONE user-wide active client keyed by `(credential, tabInstanceId)`
 * so only the most-recently-active client/tab plays the turn-end ding—even when
 * two tabs share the same login session or two clients view different workspaces.
 *
 * The audio element is unobservable from Playwright (autoplay is blocked in
 * some contexts), so each test listens for the `leapmux:turn-end-played` custom
 * event dispatched when—and only when—the local client plays the ding.
 */

async function recordDing(page: Page) {
  await page.evaluate(() => {
    ;(window as unknown as { __leapmuxDings?: number }).__leapmuxDings = 0
    window.addEventListener('leapmux:turn-end-played', () => {
      const w = window as unknown as { __leapmuxDings?: number }
      w.__leapmuxDings = (w.__leapmuxDings ?? 0) + 1
    })
  })
}

async function readDings(page: Page): Promise<number> {
  return await page.evaluate(() => (window as unknown as { __leapmuxDings?: number }).__leapmuxDings ?? 0)
}

/** One client of the test: its page and the watch of its `/ws/userevents` stream. */
interface Client {
  page: Page
  watch: UserEventsWatch
}

/**
 * Open the workspace in `client` with the turn-end sound armed, and return the
 * identity the hub assigned to this tab instance.
 */
async function openArmed(client: Client, session: string, workspaceId: string, userId: string): Promise<string> {
  await gotoWorkspace(client.page, session, workspaceId)
  await armTurnEndSound(client.page, userId, 'ding-dong')
  await waitForWorkspaceReady(client.page)
  await recordDing(client.page)
  return waitForSubscriberClientId(client.watch)
}

/**
 * Reload `client` (minting a fresh tab instance that claims presence on bootstrap)
 * and wait until every watch observes the new tab instance as the active client.
 */
async function becomeActive(client: Client, watches: readonly UserEventsWatch[]): Promise<string> {
  await client.page.reload()
  await waitForWorkspaceReady(client.page)
  await recordDing(client.page)
  const clientId = await waitForSubscriberClientId(client.watch)
  await waitForActiveClient(watches, clientId)
  return clientId
}

/**
 * Run one tool-using turn from `sender` and wait until every client applies its
 * idle edge while `activeClientId` is the confirmed active client on all watches.
 */
async function settledTurn(options: {
  sender: Client
  clients: readonly Client[]
  activeClientId: string
  modelScript: ModelScript
  gate: string
}): Promise<void> {
  const { sender, clients, activeClientId, modelScript, gate } = options
  const cursors = await Promise.all(clients.map(client => soundReceiptCursor(client.page)))
  const boundary = await sendToolUsingTurn(sender.page, modelScript, { answerGate: gate })
  await waitForActiveClient(clients.map(client => client.watch), activeClientId)
  await modelScript.releaseGate(gate)
  await Promise.all(clients.map((client, index) => waitForIdleSoundReceipt(client.page, { agentId: boundary.agentId, after: cursors[index]! })))
}

test.describe('Active-client ding check', () => {
  test('plays only on the active client across separate sessions and when viewing different workspaces', async ({ browser, emptyWorkspace, leapmuxServer, modelScript }) => {
    const { hubUrl, adminToken, workerId, adminUserId } = leapmuxServer
    const wsId = emptyWorkspace.workspaceId
    const secondWsId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Second Presence Workspace')
    await openPinnedModeAgentViaAPI({ hubUrl, adminToken, workerId }, wsId)
    const sessions = [await freshAdminSessionViaAPI(hubUrl), await freshAdminSessionViaAPI(hubUrl)] as const

    await withCleanup(() => withExtraClients(browser, leapmuxServer, 2, async ([pageA, pageB]) => {
      const a: Client = {
        page: pageA,
        watch: watchUserEvents(pageA),
      }
      const b: Client = {
        page: pageB,
        watch: watchUserEvents(pageB),
      }
      const watches = [a.watch, b.watch]

      // Open A on wsId and B on secondWsId. B opened last so B leads user-wide
      // even though A and B view different workspaces.
      const clientA0 = await openArmed(a, sessions[0], wsId, adminUserId)
      const clientB0 = await openArmed(b, sessions[1], secondWsId, adminUserId)
      expect(clientA0).not.toBe(clientB0)
      await waitForActiveClient(watches, clientB0)

      // A sends a turn on wsId, then B reclaims focus before the turn settles:
      // only B (viewing secondWsId) plays the ding, and A stays quiet.
      const cursors = await Promise.all([a, b].map(c => soundReceiptCursor(c.page)))
      const boundary = await sendToolUsingTurn(a.page, modelScript, { answerGate: 'turn-cross-ws' })
      // Reload B so B is confirmed user-wide leader across both watches.
      const clientB1 = await becomeActive(b, watches)
      await modelScript.releaseGate('turn-cross-ws')
      await Promise.all([
        waitForIdleSoundReceipt(a.page, { agentId: boundary.agentId, after: cursors[0]! }),
        waitForIdleSoundReceipt(b.page, { agentId: boundary.agentId, after: cursors[1]! }),
      ])
      expect(await readDings(pageB), 'active client on another workspace plays the ding').toBe(1)
      expect(await readDings(pageA), 'inactive client on the agent workspace plays no ding').toBe(0)

      // Make A active again: now only A plays on the next turn.
      const clientA1 = await becomeActive(a, watches)
      expect(clientA1).not.toBe(clientB1)
      await settledTurn({
        sender: a,
        clients: [a, b],
        activeClientId: clientA1,
        modelScript,
        gate: 'turn-of-a',
      })
      expect(await readDings(pageA), 'newly active client plays the ding').toBe(1)
      expect(await readDings(pageB), 'previously active client plays no further ding').toBe(1)
    }), () => finishCleanup([
      ...sessions.map(session => logoutViaAPI(hubUrl, session)),
      deleteWorkspaceViaAPI(hubUrl, adminToken, secondWsId),
    ]))
  })

  test('plays only on the active tab when two tabs share the same login session', async ({ browser, emptyWorkspace, leapmuxServer, modelScript }) => {
    const { hubUrl, adminToken, workerId, adminUserId } = leapmuxServer
    const wsId = emptyWorkspace.workspaceId
    await openPinnedModeAgentViaAPI({ hubUrl, adminToken, workerId }, wsId)
    const session = await freshAdminSessionViaAPI(hubUrl)

    await withCleanup(() => withExtraClients(browser, leapmuxServer, 2, async ([pageA, pageB]) => {
      const a: Client = {
        page: pageA,
        watch: watchUserEvents(pageA),
      }
      const b: Client = {
        page: pageB,
        watch: watchUserEvents(pageB),
      }
      const watches = [a.watch, b.watch]

      // Both tabs authenticate with the exact same session cookie, yet receive
      // distinct hub presence IDs via their per-load tabInstanceId.
      const tabA = await openArmed(a, session, wsId, adminUserId)
      const tabB = await openArmed(b, session, wsId, adminUserId)
      expect(tabA, 'same-session tabs get distinct presence identities').not.toBe(tabB)
      await waitForActiveClient(watches, tabB)

      const activeA = await becomeActive(a, watches)
      await settledTurn({
        sender: a,
        clients: [a, b],
        activeClientId: activeA,
        modelScript,
        gate: 'turn-same-session',
      })
      expect(await readDings(pageA), 'active tab plays the ding').toBe(1)
      expect(await readDings(pageB), 'inactive tab in the same session stays quiet').toBe(0)
    }), () => finishCleanup([
      logoutViaAPI(hubUrl, session),
    ]))
  })
})
