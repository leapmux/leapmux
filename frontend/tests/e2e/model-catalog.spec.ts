import type { Server } from 'node:http'
import type { AddressInfo } from 'node:net'
import type { DevServerHandle } from './helpers/devServer'
import { createServer } from 'node:http'
import { gzipSync } from 'node:zlib'
import { test as base, expect } from '@playwright/test'
import { startDevServer, stopDevServer } from './helpers/devServer'
import { openAppAs, openMenu, openPreferencesDialog } from './helpers/ui'

/**
 * A Worker downloads the model catalog from a server that this spec controls, as it does from leapmux.dev, and the
 * browser unpacks the bytes that the Worker passes on.
 */
interface CatalogServer {
  url: string
  /** Publish a catalog in which claude-opus-4-6 costs this much for 1 million input tokens. */
  publish: (updatedAt: string, input: number) => void
  requests: () => number
}

function catalogFile(updatedAt: string, input: number): Uint8Array {
  return gzipSync(JSON.stringify({
    schemaVersion: 1,
    version: updatedAt,
    updatedAt,
    vendors: ['anthropic'],
    providers: {
      anthropic: { name: 'Anthropic' },
    },
    models: {
      'anthropic/claude-opus-4-6': {
        provider: 'anthropic',
        id: 'claude-opus-4-6',
        name: 'Claude Opus 4.6',
        prices: [
          {
            usdPerMtok: { input, output: 25 },
          },
        ],
      },
    },
    names: { 'claude-opus-4-6': 'anthropic/claude-opus-4-6' },
  }))
}

const test = base.extend<{ catalogServer: CatalogServer, server: DevServerHandle }>({
  // eslint-disable-next-line no-empty-pattern
  catalogServer: async ({}, use) => {
    let body = catalogFile('2000-01-01T00:00:00Z', 1)
    let requests = 0
    const http: Server = createServer((_, response) => {
      requests++
      response.end(body)
    })
    await new Promise<void>(resolve => http.listen(0, '127.0.0.1', resolve))
    await use({
      url: `http://127.0.0.1:${(http.address() as AddressInfo).port}/model-catalog.json.gz`,
      publish: (updatedAt, input) => {
        body = catalogFile(updatedAt, input)
      },
      requests: () => requests,
    })
    http.closeAllConnections()
    await new Promise(resolve => http.close(resolve))
  },
  server: async ({ catalogServer }, use) => {
    const server = await startDevServer({
      dataDirPrefix: 'leapmux-e2e-model-catalog',
      env: { LEAPMUX_HUB_MODEL_CATALOG_REFRESH: 'true', LEAPMUX_HUB_MODEL_CATALOG_URL: catalogServer.url },
    })
    await use(server)
    await stopDevServer(server)
  },
  baseURL: async ({ server }, use) => {
    await use(server.hubUrl)
  },
})

test.describe('model catalog', () => {
  test('a check downloads new prices, and the price dialog shows them', async ({ page, server, catalogServer }) => {
    // The catalog of the build is older than each date below.
    catalogServer.publish('2098-01-02T00:00:00Z', 1234)
    await openAppAs(page, server.adminToken)
    await openPreferencesDialog(page, 'usage')
    await page.getByTestId('usage-settings-add-override-btn').click()
    const dialog = page.getByTestId('usage-price-override-dialog')

    // The dialog starts with the catalog of the build, and a dialog alone contacts no server.
    const price = dialog.getByTestId('usage-override-alias-trigger')
    await openMenu(dialog, 'usage-override-alias')
    await page.getByTestId('usage-override-alias-filter').fill('4.6 opus')
    // Enter takes the first match, and not a model of a reseller with a similar name.
    await page.getByTestId('usage-override-alias-filter').press('Enter')
    await expect(price).toContainText('claude-opus-4-6')
    await expect(price).not.toContainText('$1,234')
    expect(catalogServer.requests()).toBe(0)

    await dialog.getByTestId('usage-check-prices-btn').click()
    await expect(page.getByText('Downloaded new prices.')).toBeVisible()
    await expect(price).toContainText('$1,234 / $25')
    await expect(dialog.getByTestId('usage-price-list')).toContainText('2098')
    expect(catalogServer.requests()).toBe(1)

    // A second check within a minute does not reach the server.
    catalogServer.publish('2098-01-03T00:00:00Z', 5678)
    await dialog.getByTestId('usage-check-prices-btn').click()
    await expect(page.getByText('The prices are up to date.')).toBeVisible()
    await expect(price).toContainText('$1,234')
    expect(catalogServer.requests()).toBe(1)
  })
})
