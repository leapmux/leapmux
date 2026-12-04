/**
 * Each command of `leapmux browser` that the other browser specs do not run,
 * against a real page.
 *
 * The Worker's own tests run each action on a page. This spec runs each
 * command through the whole path: the CLI, the Hub, the Worker, and the
 * browser. The user runs each command, through `browserCLI`. An agent runs
 * `upload` and `run` in `claude-code/browser-agent.spec.ts`, because an agent
 * gives a file of its own working directory and pipes a script, which the
 * user's CLI outside a tab does not.
 */

import type { CLIConfigDir } from './helpers/cli'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { browserCLI, browserElementText, browserPane, browserRef, openBrowserTabViaUI } from './helpers/browserTabs'
import { mintCLITokenForAdmin } from './helpers/cli'
import { tabById } from './helpers/ui'

/** The `data` of a read of the browser CLI: `get` and `is`. */
interface BrowserRead {
  value: string
  present: boolean
  box?: { x: number, y: number, width: number, height: number }
}

/** The `data` of an action of the browser CLI. */
interface BrowserAction {
  target: { url?: string }
  effects: { dialog?: { kind: string, message: string } }
  eval?: unknown
}

/** The page of a Browser tab, as `page list` states it. */
interface BrowserPage {
  page_id: string
  url: string
  active: boolean
}

/** Read the Event log of `controls.html`, which states the last event of the page. */
function eventLog(cli: CLIConfigDir, tabId: string): Promise<string> {
  return browserElementText(cli, tabId, 'region', 'Event log')
}

/** Read whether the element of `role` and `name` is visible, enabled, or checked. */
async function isState(cli: CLIConfigDir, tabId: string, state: 'visible' | 'enabled' | 'checked', role: string, name: string): Promise<string> {
  const ref = await browserRef(cli, tabId, role, name)
  return (await browserCLI(cli, ['is', state, ref, '--tab', tabId]) as BrowserRead).value
}

test.describe('leapmux browser', () => {
  test('opens, selects, and closes pages, moves through the history, and closes the tab', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserTabViaUI(page, testPages.url('form.html'))
    const pages = async () => (await browserCLI(cli, ['page', 'list', '--tab', tabId]) as { pages: BrowserPage[] }).pages

    const opened = await browserCLI(cli, [
      'page',
      'new',
      testPages.url('select.html'),
      '--tab',
      tabId,
    ]) as { effects: { opened_pages?: string[] } }
    expect(opened.effects.opened_pages).toEqual(['p2'])
    expect((await pages()).map(entry => entry.page_id)).toEqual(['p1', 'p2'])
    await browserCLI(cli, ['page', 'select', 'p1', '--tab', tabId])
    expect((await pages()).find(entry => entry.active)?.page_id).toBe('p1')
    await browserCLI(cli, ['page', 'close', 'p2', '--tab', tabId])
    expect((await pages()).map(entry => entry.page_id)).toEqual(['p1'])

    const location = async () => (await browserCLI(cli, [
      'eval',
      'location.href',
      '--tab',
      tabId,
    ]) as BrowserAction).eval
    await browserCLI(cli, [
      'goto',
      testPages.url('controls.html'),
      '--tab',
      tabId,
    ])
    await browserCLI(cli, ['back', '--tab', tabId])
    expect(await location(), 'back returns to the form').toBe(testPages.url('form.html'))
    await browserCLI(cli, ['forward', '--tab', tabId])
    expect(await location(), 'forward returns to the controls').toBe(testPages.url('controls.html'))
    expect((await browserCLI(cli, [
      'eval',
      'window.reloadMarker = 1',
      '--tab',
      tabId,
    ]) as BrowserAction).eval).toBe(1)
    await browserCLI(cli, ['reload', '--tab', tabId])
    expect((await browserCLI(cli, [
      'eval',
      'typeof window.reloadMarker',
      '--tab',
      tabId,
    ]) as BrowserAction).eval, 'reload starts a new document').toBe('undefined')

    await browserCLI(cli, ['viewport', '390x844', '--tab', tabId])
    expect((await browserCLI(cli, [
      'eval',
      '[window.innerWidth, window.innerHeight]',
      '--tab',
      tabId,
    ]) as BrowserAction).eval).toEqual([390, 844])

    await browserCLI(cli, ['close', '--tab', tabId])
    await expect(tabById(page, tabId), 'closing through the CLI removes the tab').toHaveCount(0)
    await expect.poll(async () => (await browserCLI(cli, ['list']) as { tabs: Array<{ tab_id: string }> }).tabs.map(tab => tab.tab_id), {
      message: 'the Worker ends the session of the closed tab',
    }).not.toContain(tabId)
  })

  test('finds elements, and reads their attributes, boxes, states, and the selection', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserTabViaUI(page, testPages.url('controls.html'))

    const found = await browserCLI(cli, [
      'find',
      'Double-click',
      '--role',
      'button',
      '--tab',
      tabId,
    ]) as { elements: Array<{ ref: string, role: string, name: string }> }
    expect(found.elements).toHaveLength(1)
    expect(found.elements[0]).toMatchObject({ role: 'button', name: 'Double-click me' })
    expect(found.elements[0]!.ref).toMatch(/^e\d+$/)

    const docs = await browserRef(cli, tabId, 'link', 'Docs link')
    expect((await browserCLI(cli, ['get', 'text', docs, '--tab', tabId]) as BrowserRead).value).toBe('Docs link')
    const href = await browserCLI(cli, [
      'get',
      'attr',
      'href',
      docs,
      '--tab',
      tabId,
    ]) as BrowserRead
    expect(href).toMatchObject({ value: 'form.html', present: true })
    const box = await browserCLI(cli, ['get', 'box', docs, '--tab', tabId]) as BrowserRead
    expect(box.box?.width).toBeGreaterThan(0)
    expect(box.box?.height).toBeGreaterThan(0)

    await browserCLI(cli, [
      'eval',
      'getSelection().selectAllChildren(document.getElementById("quote"))',
      '--tab',
      tabId,
    ])
    expect((await browserCLI(cli, ['get', 'selection', '--tab', tabId]) as BrowserRead).value).toBe('Selectable text')

    expect(await isState(cli, tabId, 'visible', 'link', 'Docs link')).toBe('true')
    expect(await isState(cli, tabId, 'enabled', 'button', 'Disabled')).toBe('false')
    expect(await isState(cli, tabId, 'checked', 'checkbox', 'Agree')).toBe('false')

    const requests = (await browserCLI(cli, [
      'network',
      'list',
      '--all',
      '--tab',
      tabId,
    ]) as { requests: Array<{ request_id: string, url: string }> }).requests
    const pageRequest = requests.find(request => request.url === testPages.url('controls.html'))
    expect(pageRequest, 'the network log holds the request of the page').toBeDefined()
    const shown = await browserCLI(cli, [
      'network',
      'show',
      pageRequest!.request_id,
      '--tab',
      tabId,
    ]) as { request: { status: number, method: string } }
    expect(shown.request).toMatchObject({ status: 200, method: 'GET' })
  })

  test('acts on the controls of a page, and answers its dialogs', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserTabViaUI(page, testPages.url('controls.html'))

    await browserCLI(cli, [
      'dblclick',
      'css=#double',
      '--tab',
      tabId,
    ])
    expect(await eventLog(cli, tabId)).toBe('double-clicked')
    await browserCLI(cli, ['hover', 'css=#hover', '--tab', tabId])
    expect(await eventLog(cli, tabId)).toBe('hovered')

    await browserCLI(cli, ['click', 'css=#name', '--tab', tabId])
    await browserCLI(cli, ['type', 'Ada', '--tab', tabId])
    await browserCLI(cli, ['press', 'Enter', '--tab', tabId])
    expect(await eventLog(cli, tabId)).toBe('pressed Enter: Ada')

    await browserCLI(cli, [
      'select',
      'css=#color',
      'blue',
      '--tab',
      tabId,
    ])
    expect(await eventLog(cli, tabId)).toBe('color: blue')

    await browserCLI(cli, ['check', 'css=#agree', '--tab', tabId])
    expect(await isState(cli, tabId, 'checked', 'checkbox', 'Agree')).toBe('true')
    await browserCLI(cli, [
      'uncheck',
      'css=#agree',
      '--tab',
      tabId,
    ])
    expect(await isState(cli, tabId, 'checked', 'checkbox', 'Agree')).toBe('false')

    await browserCLI(cli, [
      'drag',
      'css=#a',
      'css=#c',
      '--tab',
      tabId,
    ])
    expect(await eventLog(cli, tabId)).toBe('dropped a after c')

    await browserCLI(cli, [
      'scroll',
      '--dy',
      '500',
      '--tab',
      tabId,
    ])
    expect((await browserCLI(cli, [
      'eval',
      'window.scrollY',
      '--tab',
      tabId,
    ]) as BrowserAction).eval).toBeGreaterThan(0)

    await browserCLI(cli, [
      'goto',
      testPages.url('dialogs.html'),
      '--tab',
      tabId,
    ])
    const confirm = await browserCLI(cli, [
      'click',
      'css=#confirm',
      '--tab',
      tabId,
    ]) as BrowserAction
    expect(confirm.effects.dialog).toMatchObject({ kind: 'confirm', message: 'Discard the unsaved changes?' })
    await browserCLI(cli, ['dialog', 'accept', '--tab', tabId])
    expect(await browserElementText(cli, tabId, 'region', 'Dialog result')).toBe('confirmed')
    await browserCLI(cli, [
      'click',
      'css=#confirm',
      '--tab',
      tabId,
    ])
    await browserCLI(cli, ['dialog', 'dismiss', '--tab', tabId])
    expect(await browserElementText(cli, tabId, 'region', 'Dialog result')).toBe('cancelled')
  })

  // The suite's Worker runs its browser without windows (global-setup.ts), as a standalone Worker or a container
  // does. The window commands then refuse, and the toolbar offers no window.
  test('refuses to show or hide a window on a Worker whose browser runs without windows', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserTabViaUI(page, testPages.url('form.html'))

    for (const operation of ['show', 'hide']) {
      await expect(browserCLI(cli, ['window', operation, '--tab', tabId]), `window ${operation}`).rejects.toMatchObject({
        code: 'browser_refused',
        message: expect.stringContaining('runs without windows'),
      })
    }
    await expect(browserPane(page, tabId).getByTestId('browser-reload'), 'the toolbar is ready').toBeEnabled()
    await expect(browserPane(page, tabId).getByTestId('browser-window')).toHaveCount(0)
  })
})
