import * as fs from 'node:fs'
import * as os from 'node:os'
import * as path from 'node:path'
import { expect } from '@playwright/test'
import {
  accountStorageKey,
  KEY_BROWSER_PREFS,
  KEY_CLIENT_ID,
  PREFIX_DIRECTORY_TREE,
  PREFIX_DIRECTORY_TREE_EXPANDED,
  storageAccountFor,
} from '../../src/lib/browserStorage'
import { IDB_TRUST_DATABASE_NAME } from '../../src/lib/idb'
import { test } from './fixtures'
import { overrideThemeOnThisDevice } from './helpers/preferences'
import { databaseStores, readEntry, webStorageKeys } from './helpers/storage'
import { agentTabs, loginViaToken, openAppAs, openWorkspace, waitForWorkspaceReady } from './helpers/ui'
import { createWorkspaceWithAgentsViaAPI } from './helpers/workspace'

/**
 * WHERE the browser keeps its state, asserted end to end.
 *
 * The `leapmux:` family moved off localStorage and onto IndexedDB. Every other
 * spec asserts a BEHAVIOUR that would survive either medium -- a theme that
 * sticks, an account that does not inherit another's overrides -- so none of
 * them notices a value that quietly went back to `setItem`. This one asserts
 * the medium itself, which is the only statement that catches that.
 *
 * It also drives the CROSS-TAB path with two real tabs. That path changed
 * mechanism entirely: localStorage raised a `storage` event on every write, and
 * IndexedDB raises nothing, so `~/lib/browserStorageDb` carries committed
 * changes over a BroadcastChannel instead. The unit tests cover each half --
 * the publisher, and `PreferencesContext`'s subscriber -- but only a second
 * real tab covers the join.
 */

/** The four databases this app declares, and the stores each one must hold. */
const DECLARED = {
  'leapmux-kv': ['entries'],
  [IDB_TRUST_DATABASE_NAME]: ['entries'],
  'leapmux-crdt-state': ['checkpointChunks', 'checkpoints', 'opLog'],
  'leapmux-render-cache': ['artifacts'],
} as const

test.describe('browser storage medium', () => {
  test('keeps the leapmux family in IndexedDB and nothing in localStorage', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)
    // A device-tier write, so there is certainly a row to find.
    await overrideThemeOnThisDevice(page, 'nord')

    const adminAccount = storageAccountFor(new URL(leapmuxServer.hubUrl).origin, leapmuxServer.adminUserId)
    const prefsKey = accountStorageKey(adminAccount, KEY_BROWSER_PREFS)
    // POLLED: writes go behind, so the row reaches disk a moment after the UI
    // settles.
    await expect.poll(
      async () => (await databaseStores(page, 'leapmux-kv')) ?? [],
      'the key-value database must exist with its declared store',
    ).toEqual([...DECLARED['leapmux-kv']])
    await expect.poll(
      async () => (await databaseStores(page, IDB_TRUST_DATABASE_NAME)) ?? [],
      'the strict trust database must exist with its declared store',
    ).toEqual([...DECLARED[IDB_TRUST_DATABASE_NAME]])

    // THE HEADLINE. Every `leapmux:` key lives in IndexedDB now, and the
    // retirement sweep deletes anything the old build left in localStorage. A
    // key here means either a caller that bypassed the gateway, or a family
    // that was never migrated -- and both read as working until a second
    // account signs in to the same browser.
    await expect.poll(
      async () => (await webStorageKeys(page, 'local'))
        .filter(key => key.startsWith('leapmux:') || key.startsWith('leapmux-')),
      'no leapmux key may survive in localStorage',
    ).toEqual([])

    // sessionStorage KEEPS its per-tab family: it dies with the tab, and that
    // lifetime is load-bearing for the CRDT client identity and per-tab cache
    // state (such as file scroll positions and directory listings). IndexedDB
    // is per origin and cannot express per-tab lifetime.
    const sessionKeys = await webStorageKeys(page, 'session')
    expect(
      sessionKeys,
      'the CRDT client identity must still be a per-tab sessionStorage key',
    ).toContain(accountStorageKey(adminAccount, KEY_CLIENT_ID))
    // And it is still SCOPED: nothing of the app's own sits at a flat name.
    expect(sessionKeys.filter(key => key.startsWith('leapmux:'))).not.toEqual([])

    // The row the theme override wrote, read back through the same layout the
    // app composes. `v` is the unwrapped value -- a structured clone, not a
    // JSON envelope -- so the palette is readable without a parse.
    const prefs = await readEntry(page, prefsKey)
    const palette = (prefs?.v as { theme?: { name?: string } } | undefined)?.theme?.name
    expect(palette, 'the palette must be readable as a structured value').toBe('nord')
  })

  test('builds the CRDT checkpoint database with its declared stores', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)

    // The CRDT runtime opens this on its first checkpoint write, which follows
    // the projection the shell hydrates from -- hence the poll rather than a
    // read straight after the load.
    await expect.poll(
      async () => (await databaseStores(page, 'leapmux-crdt-state')) ?? [],
      'the checkpoint database must exist with all three declared stores',
    ).toEqual([...DECLARED['leapmux-crdt-state']])
  })

  // The THIRD database, and the one the rest of the suite never names. It caches
  // rendered markdown and highlighted code, so every behaviour it backs is
  // invisible when it silently falls back to re-rendering -- which is exactly
  // the shape of failure this file exists to catch.
  test('builds the render cache with its declared store', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)

    // Opened lazily, on the first artifact a render persists, so this polls for
    // the same reason the checkpoint database above does.
    await expect.poll(
      async () => (await databaseStores(page, 'leapmux-render-cache')) ?? [],
      'the render cache must exist with its declared store',
    ).toEqual([...DECLARED['leapmux-render-cache']])
  })

  test('carries a preference change to a second tab', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)
    await expect(page.locator('html')).toHaveAttribute('data-ui-theme', /.+/)

    // A SECOND REAL TAB on the same origin, which is what makes this a test of
    // the BroadcastChannel rather than of one tab talking to itself. It comes
    // from THIS page's context: that is the one the harness gave a `baseURL`
    // and the one holding the session cookie, so the second tab signs in as the
    // same account without repeating the login.
    const second = await page.context().newPage()
    await second.goto('/')
    await expect(second.locator('html')).toHaveAttribute('data-ui-theme', /.+/)

    await overrideThemeOnThisDevice(page, 'nord')

    // WITHOUT a reload. localStorage raised a `storage` event that carried this
    // for free; IndexedDB raises nothing, so a channel message published after
    // the transaction commits is the only thing that can move the second tab.
    await expect(
      second.locator('html'),
      'the second tab must follow the palette without reloading',
    ).toHaveAttribute('data-ui-theme', 'nord')

    await second.close()
  })

  test('persists Files directory tree expansion in account- and worker-scoped IndexedDB across a fresh tab', async ({ page, leapmuxServer }) => {
    const tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'leapmux-files-idb-'))
    const nestedDir = path.join(tempDir, 'nested-folder')
    fs.mkdirSync(nestedDir)
    fs.writeFileSync(path.join(nestedDir, 'hello.txt'), 'hello\n')
    const realRoot = fs.realpathSync(tempDir)
    const realNested = path.join(realRoot, 'nested-folder')

    try {
      const { workspaceId } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Files IDB Persist', { workingDir: realRoot })
      await loginViaToken(page, leapmuxServer.adminToken)
      await openWorkspace(page, workspaceId)
      await agentTabs(page).first().waitFor()

      const filesSection = page.locator('[data-testid="section-header-files"]:visible').first()
      const folderRow = filesSection.getByRole('treeitem', { name: 'nested-folder' })
      await expect(folderRow).toHaveAttribute('aria-expanded', 'false')
      await folderRow.click()
      await expect(folderRow).toHaveAttribute('aria-expanded', 'true')
      await expect(filesSection.getByRole('treeitem', { name: 'hello.txt' })).toBeVisible()

      // Verify expandedPaths landed in IndexedDB under account + worker + rootPath + files,
      // while the directory listing cache stayed in sessionStorage.
      const account = storageAccountFor(new URL(leapmuxServer.hubUrl).origin, leapmuxServer.adminUserId)
      const expandedKey = accountStorageKey(account, `${PREFIX_DIRECTORY_TREE_EXPANDED}${leapmuxServer.workerId}:${realRoot}:files`)
      const cacheKey = accountStorageKey(account, `${PREFIX_DIRECTORY_TREE}${leapmuxServer.workerId}:${realRoot}:files`)
      await expect.poll(async () => {
        const entry = await readEntry(page, expandedKey)
        const paths = Array.isArray(entry?.v)
          ? entry.v
          : []
        return paths.includes(realNested)
      }, 'DirectoryTree expandedPaths must commit to IndexedDB under account + worker key').toBe(true)

      await expect.poll(async () => (await webStorageKeys(page, 'session')).includes(cacheKey), 'listing cache must stay in sessionStorage').toBe(true)

      // Open a brand-new browser tab (empty sessionStorage, shared IndexedDB):
      // the expanded folder must restore from IndexedDB and fetch fresh children.
      const second = await page.context().newPage()
      try {
        await second.goto('/')
        await waitForWorkspaceReady(second)
        await agentTabs(second).first().waitFor()

        const secondFiles = second.locator('[data-testid="section-header-files"]:visible').first()
        await expect(secondFiles.getByRole('treeitem', { name: 'nested-folder' })).toHaveAttribute('aria-expanded', 'true')
        await expect(secondFiles.getByRole('treeitem', { name: 'hello.txt' })).toBeVisible()
      }
      finally {
        await second.close()
      }
    }
    finally {
      fs.rmSync(tempDir, { recursive: true, force: true })
    }
  })
})
