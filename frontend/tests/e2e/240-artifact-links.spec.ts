import type { Page, WebSocketRoute } from '@playwright/test'
import type { ModelScript } from './helpers/modelScriptFixture'
import { Buffer } from 'node:buffer'
import { expect } from '@playwright/test'
import { WS_CHANNEL_ROUTE, WS_USER_EVENTS_ROUTE } from '~/generated/contracts/wire'
import { deferred } from '~/test-support/async'
import { test } from './fixtures'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, TEST_ADMIN_PASSWORD, TEST_ADMIN_USERNAME } from './helpers/api'
import { withCleanup } from './helpers/cleanup'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { captureClipboardText } from './helpers/clipboardCapture'
import { withExtraClients } from './helpers/multiClient'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { agentTabs, archiveWorkspaceViaUI, assistantBubbles, csvBaseRevisionOption, loginViaToken, openWorkspace, selectedTabRow, submitLoginForm, tabById, visibleOnly, workspaceRow } from './helpers/ui'

for (const temporarilyUnavailable of [false, true]) {
  test(temporarilyUnavailable
    ? 'retains the artifact link and retries after the Worker transport recovers'
    : 'opens the exact private artifact link after sign-in in another browser context', async ({ page, browser, authenticatedWorkspace, leapmuxServer, modelScript }) => {
    const answer = 'Build queue results\n\n```csv\nTask,Wait\nPackage,0006\n```'
    await sendScriptedMarkdownTurn(page, modelScript, { prompt: 'Show the build queue results', answer })
    const reply = assistantBubbles(page).filter({ hasText: 'Build queue results' })
    await reply.getByRole('button', { name: 'Turn into Artifact' }).click()
    const viewer = visibleOnly(page.getByRole('region', { name: 'CSV table' }))
    await expect(viewer.getByRole('cell', { name: '0006' })).toBeVisible()
    const link = new URL(await captureClipboardText(page, () => viewer.getByRole('button', { name: 'Copy Version Link' }).click()))
    expect(link.origin).toBe(new URL(leapmuxServer.hubUrl).origin)
    expect(link.search).toBe('')
    expect(link.hash).toMatch(/^#artifact=[\w-]+$/u)
    const encoded = link.hash.slice('#artifact='.length)
    const fields: unknown = JSON.parse(Buffer.from(encoded, 'base64url').toString('utf8'))
    expect(fields).toEqual([
      1,
      authenticatedWorkspace.workspaceId,
      leapmuxServer.workerId,
      expect.any(String),
      expect.any(String),
      expect.any(String),
      expect.any(String),
    ])
    if (!Array.isArray(fields))
      throw new TypeError('The copied artifact link is malformed.')
    const artifactId: unknown = fields[3]
    const revisionId: unknown = fields[4]
    if (typeof artifactId !== 'string' || typeof revisionId !== 'string')
      throw new TypeError('The copied link has no exact artifact revision.')
    const [,,,,, sourceKind, sourceId] = fields as unknown[]
    const privateIdentifiers = [encoded, artifactId, revisionId]
    if (sourceKind === 'message' && typeof sourceId === 'string')
      privateIdentifiers.push(sourceId)

    await agentTabs(page).first().click()
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Show the updated build queue results.',
      answer: 'Updated queue results\n\n```csv\nTask,Wait\nPackage,0199\n```',
    })
    const replacement = assistantBubbles(page).filter({ hasText: 'Updated queue results' })
    await replacement.getByRole('button', { name: 'Add as Version…' }).click()
    const picker = page.getByRole('dialog', { name: 'Save as Version' })
    await picker.getByRole('button', { name: 'Choose a base version' }).click()
    await csvBaseRevisionOption(picker, revisionId).click()
    await picker.getByRole('button', { name: 'Save Version', exact: true }).click()
    await replacement.getByRole('button', { name: 'Open Saved Version 2' }).click()
    await expect(viewer.getByRole('cell', { name: '0199' })).toBeVisible()
    await expect(viewer).not.toHaveAttribute('data-artifact-revision', revisionId)

    const signedOutContext = await browser.newContext({ baseURL: leapmuxServer.hubUrl })
    await withCleanup(async () => {
      const signedOut = await signedOutContext.newPage()
      let workerUnavailable = temporarilyUnavailable
      await signedOut.route('**/leapmux.v1.ChannelService/GetWorkerHandshakeParams', async (route) => {
        if (workerUnavailable) {
          await route.fulfill({
            status: 503,
            contentType: 'application/json',
            body: JSON.stringify({ code: 'unavailable', message: 'The Worker is temporarily unavailable.' }),
          })
        }
        else {
          await route.continue()
        }
      })
      const bootFrame = deferred<void>()
      let releaseBoot = () => {}
      await signedOut.routeWebSocket(url => url.pathname === WS_USER_EVENTS_ROUTE, (route) => {
        const server = route.connectToServer()
        const held: Array<string | Buffer> = []
        let released = false
        releaseBoot = () => {
          released = true
          for (const message of held)
            route.send(message)
          held.length = 0
        }
        server.onMessage((message) => {
          if (released) {
            route.send(message)
          }
          else {
            held.push(message)
            bootFrame.resolve()
          }
        })
      })
      let workerSockets = 0
      let sawPrivateIdentifierInRequest = false
      signedOut.on('websocket', (socket) => {
        if (new URL(socket.url()).pathname === WS_CHANNEL_ROUTE)
          workerSockets++
      })
      signedOut.on('request', (request) => {
        const { origin, pathname, search } = new URL(request.url())
        if (origin !== link.origin)
          return
        const requestBody = request.postDataBuffer()
        const referer = request.headers().referer ?? ''
        sawPrivateIdentifierInRequest ||= privateIdentifiers.some(id =>
          `${pathname}${search}`.includes(id) || referer.includes(id) || requestBody?.includes(id) === true,
        )
      })
      await signedOut.goto(link.href)
      await expect(signedOut.getByRole('button', { name: 'Sign In' })).toBeVisible()
      const login = new URL(signedOut.url())
      expect(login.pathname).toBe('/login')
      expect(login.hash).toBe('')
      expect(privateIdentifiers.some(id => login.search.includes(id))).toBe(false)
      expect(workerSockets).toBe(0)

      const workersLoaded = signedOut.waitForResponse(response => new URL(response.url()).pathname.endsWith('/ListWorkers') && response.ok())
      await submitLoginForm(signedOut, TEST_ADMIN_USERNAME, TEST_ADMIN_PASSWORD)
      await workersLoaded
      await bootFrame.promise
      await expect(signedOut.locator('html')).toHaveAttribute('data-boot-phase', 'tabs')
      const failure = signedOut.getByRole('dialog', { name: 'Cannot open the artifact link' })
      await expect(failure).not.toBeVisible()
      releaseBoot()

      if (temporarilyUnavailable) {
        await expect(failure).toBeVisible()
        workerUnavailable = false
        await failure.getByRole('button', { name: 'Retry' }).click()
      }
      const reopened = visibleOnly(signedOut.getByRole('region', { name: 'CSV table' }))
      await expect(reopened).toHaveAttribute('data-artifact-revision', revisionId)
      await expect(reopened.getByRole('cell', { name: '0006' })).toBeVisible()
      await expect(signedOut).toHaveURL(`${link.origin}/`)
      expect(workerSockets).toBeGreaterThan(0)
      expect(sawPrivateIdentifierInRequest).toBe(false)
    }, () => signedOutContext.close())
  })
}

test('waits for refreshed workspace authority before opening a link queued during reconnect', async ({ page, browser, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  const { workspaceId } = authenticatedWorkspace
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show the source sample.',
    answer: 'Source sample\n\n```csv\nTask,Wait\nSetup,0110\n```',
  })
  await assistantBubbles(page).filter({ hasText: 'Source sample' }).getByRole('button', { name: 'Turn into Artifact' }).click()
  const viewer = visibleOnly(page.getByRole('region', { name: 'CSV table' }))
  await expect(viewer.getByRole('cell', { name: '0110' })).toBeVisible()
  const selected = selectedTabRow(page, 'CSV table')
  const viewerId = (await selected.getAttribute('data-tab-id'))!
  expect(viewerId).toBeTruthy()
  const cli = await mintCLITokenForAdmin(leapmuxServer)

  await withExtraClients(browser, leapmuxServer, 1, async ([second]) => {
    let initial: WebSocketRoute | undefined
    const reconnectStarted = deferred<void>()
    const allowReconnect = deferred<void>()
    const refreshReceived = deferred<void>()
    const allowRefresh = deferred<void>()
    await second.routeWebSocket(url => url.pathname === WS_USER_EVENTS_ROUTE, async (route) => {
      if (initial === undefined) {
        initial = route
        route.connectToServer()
        return
      }
      reconnectStarted.resolve()
      await allowReconnect.promise
      // The first message of the new connection states the current workspaces, tabs and layout.
      route.connectToServer().onMessage(async (message) => {
        refreshReceived.resolve()
        await allowRefresh.promise
        route.send(message)
      })
    })
    await loginViaToken(second, leapmuxServer.adminToken)
    await openWorkspace(second, workspaceId)
    await expect(tabById(second, viewerId)).toBeVisible()
    if (initial === undefined)
      throw new Error('The browser never connected to the Hub.')
    await initial.close({ code: 1012, reason: 'Pause the workspace event stream' })
    await reconnectStarted.promise
    try {
      const destination = await createWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, 'Created while disconnected')
      await runCLI(cli, [
        'tab',
        'move',
        viewerId,
        '--workspace',
        destination,
      ])
      await openWorkspace(page, destination)
      await tabById(page, viewerId).click()
      const link = new URL(await captureClipboardText(page, () => viewer.getByRole('button', { name: 'Copy Version Link' }).click()))
      await second.evaluate((hash) => {
        window.location.hash = hash
      }, link.hash)
      allowReconnect.resolve()
      await refreshReceived.promise
      await expect(second.getByRole('dialog', { name: 'Cannot open the artifact link' })).toBeHidden()
      await expect(workspaceRow(second, destination)).toHaveCount(0)
      allowRefresh.resolve()
      await expect(workspaceRow(second, destination)).toHaveAttribute('data-active', 'true')
      const reopened = visibleOnly(second.getByRole('region', { name: 'CSV table' }))
      await expect(reopened.getByRole('cell', { name: '0110' })).toBeVisible()
      await expect(second).toHaveURL(`${link.origin}/`)
    }
    finally {
      allowReconnect.resolve()
      allowRefresh.resolve()
    }
  })
})

/** Open an artifact viewer in the workspace on screen, and return its tab and the link to its version. */
async function openLinkedViewer(page: Page, modelScript: ModelScript) {
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show the archive sample.',
    answer: 'Archive sample\n\n```csv\nTask,Wait\nFormat,0030\n```',
  })
  await assistantBubbles(page).filter({ hasText: 'Archive sample' }).getByRole('button', { name: 'Turn into Artifact' }).click()
  const viewer = visibleOnly(page.getByRole('region', { name: 'CSV table' }))
  await expect(viewer.getByRole('cell', { name: '0030' })).toBeVisible()
  const viewerId = await selectedTabRow(page, 'CSV table').getAttribute('data-tab-id')
  if (!viewerId)
    throw new Error('The opened viewer has no tab ID.')
  const link = new URL(await captureClipboardText(page, () => viewer.getByRole('button', { name: 'Copy Version Link' }).click()))
  return { viewer, viewerId, link }
}

test('reveals the exact pinned viewer from another workspace after archive without registering another pin', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  const { workspaceId } = authenticatedWorkspace
  const otherWorkspace = await createWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, 'Open workspace')
  const { viewer, viewerId, link } = await openLinkedViewer(page, modelScript)
  await archiveWorkspaceViaUI(page, workspaceId)
  await openWorkspace(page, otherWorkspace)
  await expect(viewer).toBeHidden()
  await page.evaluate((hash) => {
    window.location.hash = hash
  }, link.hash)
  await expect(tabById(page, viewerId)).toHaveAttribute('aria-selected', 'true')
  await expect(viewer.getByRole('cell', { name: '0030' })).toBeVisible()
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const listing = await runCLI(cli, [
    'tab',
    'list',
    '--workspace',
    workspaceId,
  ]) as { tabs: { id: string, type: string }[] }
  expect(listing.tabs.filter(tab => tab.type === 'artifact').map(tab => tab.id)).toEqual([viewerId])
})

test('opens a link into an archived workspace on a fresh page with Archived closed, until the workspace is gone', async ({ page, browser, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken } = leapmuxServer
  const { workspaceId } = authenticatedWorkspace
  const otherWorkspace = await createWorkspaceViaAPI(hubUrl, adminToken, 'Open workspace')
  const { viewerId, link } = await openLinkedViewer(page, modelScript)
  await archiveWorkspaceViaUI(page, workspaceId)

  await withExtraClients(browser, leapmuxServer, 1, async ([fresh]) => {
    const failure = fresh.getByRole('dialog', { name: 'Cannot open the artifact link' })
    await loginViaToken(fresh, adminToken)
    await fresh.goto(link.href)
    // The link opens its own tab, and not a preview of the artifact.
    await expect(tabById(fresh, viewerId)).toHaveAttribute('aria-selected', 'true')
    await expect(visibleOnly(fresh.getByRole('region', { name: 'CSV table' })).getByRole('cell', { name: '0030' })).toBeVisible()
    await expect(fresh).toHaveURL(`${link.origin}/`)
    await expect(failure).toBeHidden()

    await openWorkspace(fresh, otherWorkspace)
    await deleteWorkspaceViaAPI(hubUrl, adminToken, workspaceId)
    await fresh.goto('about:blank')
    await fresh.goto(link.href)
    await expect(failure).toBeVisible()
  })
})

test('confirms the exact viewer close when another client already closed it', async ({ page, browser, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show the dock queue.',
    answer: 'Dock queue\n\n```csv\nDock,Wait\nNorth,0012\n```',
  })
  await assistantBubbles(page).filter({ hasText: 'Dock queue' }).getByRole('button', { name: 'Turn into Artifact' }).click()
  const viewer = selectedTabRow(page, 'CSV table')
  const viewerId = await viewer.getAttribute('data-tab-id')
  if (!viewerId)
    throw new Error('The opened viewer has no tab ID.')

  await withExtraClients(browser, leapmuxServer, 1, async ([second]) => {
    let pauseEvents = false
    let releaseEvents = () => {}
    await second.routeWebSocket(url => url.pathname === WS_USER_EVENTS_ROUTE, (route) => {
      const server = route.connectToServer()
      const held: Array<string | Buffer> = []
      releaseEvents = () => {
        pauseEvents = false
        for (const message of held)
          route.send(message)
        held.length = 0
      }
      server.onMessage((message) => {
        if (pauseEvents)
          held.push(message)
        else
          route.send(message)
      })
    })
    await loginViaToken(second, leapmuxServer.adminToken)
    await openWorkspace(second, authenticatedWorkspace.workspaceId)
    const staleViewer = tabById(second, viewerId)
    await expect(staleViewer).toBeVisible()

    pauseEvents = true
    try {
      await viewer.getByRole('button', { name: 'Close Tab' }).click()
      await expect(tabById(page, viewerId)).toHaveCount(0)
      await expect(staleViewer).toBeVisible()

      const confirmed = second.waitForResponse(response => new URL(response.url()).pathname.endsWith('/CloseArtifactViewer'))
      await staleViewer.getByRole('button', { name: 'Close Tab' }).click()
      expect((await confirmed).ok()).toBe(true)
    }
    finally {
      releaseEvents()
    }
    await expect(staleViewer).toHaveCount(0)
  })
})
