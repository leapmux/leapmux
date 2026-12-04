import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { createRequire } from 'node:module'
import { join } from 'node:path'
import { setTimeout as wait } from 'node:timers/promises'
import { startupPage } from './native_setup_page.mjs'

const [checkout, port, skillPath, choicesPath] = process.argv.slice(2)
const require = createRequire(join(checkout, 'frontend', 'package.json'))
const { chromium, expect } = require('@playwright/test')
const endpoint = `http://127.0.0.1:${port}`
const deadline = Date.now() + 60_000
for (;;) {
  try {
    const status = await fetch(`${endpoint}/json/version`)
    if (status.ok)
      break
  }
  catch (error) {
    if (Date.now() >= deadline)
      throw error
  }
  if (Date.now() >= deadline)
    throw new Error('The packaged WebView did not expose its test debugging endpoint.')
  await wait(100)
}

const browser = await chromium.connectOverCDP(endpoint)
try {
  const contexts = browser.contexts()
  assert.equal(contexts.length, 1, 'the packaged WebView owns one browser context')
  const page = await startupPage(contexts[0], deadline)
  page.setDefaultTimeout(30_000)
  const connect = page.getByRole('button', { name: 'Connect', exact: true })
  const shell = page.getByRole('button', { name: /^Toggle left sidebar/ })
  await expect(connect.or(shell).first()).toBeVisible({ timeout: 30_000 })
  if (await connect.isVisible())
    await connect.click()
  await expect(shell).toBeVisible({ timeout: 60_000 })
  const refusal = await page.evaluate(async () => {
    try {
      await window.__TAURI_INTERNALS__.invoke('inspect_setup', new Uint8Array())
      return ''
    }
    catch (error) {
      return String(error)
    }
  })
  assert.match(refusal, /missing .*session-binding header/i)
  await page.keyboard.press('Control+,')
  await page.getByTestId('preferences-nav-developer-tools').click()
  await page.getByRole('button', { name: 'Review setup', exact: true }).click()
  const choices = JSON.parse(await readFile(choicesPath, 'utf8'))
  assert.ok(Array.isArray(choices) && choices.length > 0, 'the window driver needs the reviewed skill choices')
  for (const { label, selected } of choices) {
    const escaped = RegExp.escape(label)
    const box = page.getByRole('checkbox', { name: new RegExp(`^${escaped}(?:$| )`) })
    if (await box.isChecked() !== selected)
      await box.setChecked(selected)
    assert.equal(await box.isChecked(), selected, label)
  }
  await page.getByRole('button', { name: 'Review changes' }).click()
  await expect(page.getByText(skillPath, { exact: true }).first()).toBeVisible({ timeout: 30_000 })
  await assert.rejects(readFile(skillPath), { code: 'ENOENT' })
  const apply = page.getByRole('button', { name: 'Apply selected' })
  await apply.click()
  const results = page.getByRole('heading', { name: 'Results by destination' })
  await expect(results).toBeVisible({ timeout: 30_000 })
  const item = page.locator('article').filter({ has: page.getByText(skillPath, { exact: true }) })
  await expect(item.getByText('applied', { exact: true })).toBeVisible()
  const bytes = await readFile(skillPath, 'utf8')
  assert.match(bytes, /name: leapmux-review/)
  console.log('PACKAGED_GUI_APPLIED: reviewed Agent Skill installed through the packaged Desktop WebView.')
}
finally {
  await browser.close()
}
