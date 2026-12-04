import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { after, before, test } from 'node:test'
import { startupPage } from './native_setup_page.mjs'

const require = createRequire(new URL('../../../frontend/package.json', import.meta.url))
const { chromium } = require('@playwright/test')
let browser
before(async () => { browser = await chromium.launch() })
after(async () => { await browser?.close() })
test('waits for the first attached page and rejects extra windows', async () => {
  const context = await browser.newContext()
  try {
    const pending = startupPage(context, Date.now() + 30_000)
    // Start observing the promise before requesting the page from Chromium.
    const actual = pending.then(page => ({ page }), error => ({ error }))
    const page = await context.newPage()
    const result = await actual
    assert.ifError(result.error)
    assert.equal(result.page, page)
    assert.equal(await startupPage(context, Date.now() + 30_000), page)
    await context.newPage()
    await assert.rejects(startupPage(context, Date.now() + 30_000), /one WebView/)
  }
  finally { await context.close() }
})
