import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { join } from 'node:path'
import process from 'node:process'

const [checkout, hubOrigin] = process.argv.slice(2)
const require = createRequire(join(checkout, 'frontend', 'package.json'))
const loginPath = '/login'
const authorizePath = '/oauth/authorize'

function loopbackURL(raw) {
  const url = new URL(raw)
  if (url.protocol !== 'http:' || url.hostname !== '127.0.0.1' || !url.port
    || url.username || url.password || url.hash) {
    throw new Error('Expected a disposable HTTP loopback URL.')
  }
  return url
}

function onPage(page, hub, pathname) {
  return page.waitForURL(url => url.origin === hub.origin && url.pathname === pathname)
}

async function main() {
  let stage = 'validating the Desktop request'
  let browser
  try {
    const hub = loopbackURL(hubOrigin)
    const { link, password } = JSON.parse(readFileSync(0, 'utf8'))
    const authorize = loopbackURL(link)
    const state = authorize.searchParams.get('state')
    const callback = loopbackURL(authorize.searchParams.get('redirect_uri'))
    if (hub.pathname !== '/' || hub.search || authorize.origin !== hub.origin
      || authorize.pathname !== authorizePath || authorize.searchParams.get('client_id') !== 'leapmux-desktop'
      || authorize.searchParams.get('response_type') !== 'code'
      || authorize.searchParams.get('code_challenge_method') !== 'S256'
      || !authorize.searchParams.get('code_challenge') || !state || authorize.searchParams.has('step_up')
      || callback.origin === hub.origin || callback.pathname !== '/callback' || callback.search
      || typeof password !== 'string' || !password) {
      throw new Error('Expected the Desktop sign-in request for the disposable Hub.')
    }

    stage = 'starting the isolated browser'
    const { chromium, expect } = require('@playwright/test')
    browser = await chromium.launch()
    const context = await browser.newContext({ serviceWorkers: 'block' })
    const isCallback = url => url.origin === callback.origin && url.pathname === callback.pathname
      && url.searchParams.get('state') === state && url.searchParams.has('code')
    const page = await context.newPage()
    page.setDefaultTimeout(15_000)
    // Use the same origin checks at the UI and network boundaries. The callback
    // is the only navigation permitted outside the disposable Hub origin.
    await context.route('**/*', (route) => {
      const request = route.request()
      const url = new URL(request.url())
      if (url.origin === hub.origin || (request.isNavigationRequest() && isCallback(url)))
        return route.continue()
      return route.abort()
    })

    stage = 'signing in to the disposable Hub'
    await page.goto(authorize.href)
    await onPage(page, hub, loginPath)
    const login = page.locator('form').filter({
      has: page.getByLabel('Password', { exact: true }),
    })
    const username = login.getByLabel('Username', { exact: true })
    await expect(username).toHaveValue('solo')
    await expect(username).not.toBeEditable()
    await login.getByLabel('Password', { exact: true }).fill(password)
    await login.getByRole('button', { name: 'Sign in', exact: true }).click()

    stage = 'confirming Desktop sign-in on the Hub'
    await onPage(page, hub, authorizePath)
    const consent = page.locator('form[action="/oauth/consent"]')
    if (await consent.locator('input[name="client_id"]').inputValue() !== 'leapmux-desktop')
      throw new Error('Expected Desktop sign-in consent.')
    await consent.getByRole('button', { name: 'Sign in', exact: true }).click()

    stage = 'returning to the Desktop loopback listener'
    await page.waitForURL(isCallback)
    await page.getByRole('heading', { name: 'Authorization received', exact: true }).waitFor()
    await page.getByText('You can close this window and return to LeapMux Desktop.').waitFor()
  }
  catch {
    // Playwright diagnostics can contain navigation URLs and filled values.
    console.error(`The packaged browser sign-in failed while ${stage}.`)
    process.exitCode = 1
  }
  finally {
    try {
      await browser?.close()
    }
    catch {
      console.error('The packaged sign-in browser could not close.')
      process.exitCode = 1
    }
  }
}

void main()
