/**
 * The web page of the Browser tab screenshots (generate-site-media.ts): the settings page of a
 * small billing app, which a loopback server serves as the dev server of the app would.
 *
 * The Save button states its source in a `data-source-loc` attribute, which a pick reads on any
 * page (site/content/docs/using/browser.md, "Source locations"). The Worker resolves the path by
 * its suffix among the files of the agent's working directory, which holds the pick fixture's
 * `src/SaveBar.tsx` (siteFixtures.ts).
 */

import type { IncomingMessage, Server, ServerResponse } from 'node:http'
import { Buffer } from 'node:buffer'
import { createServer } from 'node:http'

/** The path of the settings page on the server. */
export const SETTINGS_PAGE_PATH = '/settings'

/** The title of the settings page, which the label of its Browser tab shows. */
export const SETTINGS_PAGE_TITLE = 'Billing settings · Acme'

export type SiteBrowserTheme = 'light' | 'dark'

/** Where the Save button comes from: the line of `src/SaveBar.tsx` that opens its `<button>`, and that tag's column. */
export const SAVE_BUTTON_SOURCE = { file: 'src/SaveBar.tsx', line: 8, column: 7 } as const

/**
 * The box of the Save button, in page CSS px from the bottom-right corner of the page viewport.
 * The save bar is fixed to the bottom of the viewport, so the button stays at this place at
 * any viewport size, and a click through the Browser tab can find it without reading the page.
 */
const SAVE_BUTTON = {
  right: 32,
  bottom: 14,
  width: 96,
  height: 36,
} as const

/** The height of the save bar, which is fixed to the bottom of the page viewport. */
const SAVE_BAR_HEIGHT = SAVE_BUTTON.bottom * 2 + SAVE_BUTTON.height

/** The center of the Save button in the page, in page CSS px, for a page viewport of `viewport`. */
export function saveButtonCenter(viewport: { width: number, height: number }): { x: number, y: number } {
  if (!(viewport.width > SAVE_BUTTON.right + SAVE_BUTTON.width && viewport.height > SAVE_BAR_HEIGHT))
    throw new RangeError(`The page viewport ${viewport.width}x${viewport.height} is too small to show the save bar.`)
  return {
    x: viewport.width - SAVE_BUTTON.right - SAVE_BUTTON.width / 2,
    y: viewport.height - SAVE_BUTTON.bottom - SAVE_BUTTON.height / 2,
  }
}

/** The billing page served to the Browser tab and copied into the demo repository. */
export function settingsPageHtml(theme: SiteBrowserTheme): string {
  return `<!doctype html>
<html lang="en" data-theme="${theme}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>${SETTINGS_PAGE_TITLE}</title>
  <style>
    :root {
      color-scheme: light;
      --ink: #1f2937; --muted: #6b7280; --line: #e5e7eb;
      --field-border: #d1d5db; --field-fill: #ffffff;
      --accent: #4f46e5; --button: #4f46e5;
      --badge-ink: #3730a3; --badge-fill: #e0e7ff;
      --surface: #ffffff; --page: #f5f6f8;
    }
    :root[data-theme="dark"] {
      color-scheme: dark;
      --ink: #f1f5f9; --muted: #adb9cb; --line: #384458;
      --field-border: #64748b; --field-fill: #111827;
      --accent: #a5b4fc;
      --badge-ink: #c7d2fe; --badge-fill: #312e81;
      --surface: #1e293b; --page: #0f172a;
    }
    * { box-sizing: border-box; }
    body { margin: 0; padding-bottom: ${SAVE_BAR_HEIGHT + 16}px; font: 15px/1.5 -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif; color: var(--ink); background: var(--page); }
    .top { display: flex; align-items: center; gap: 32px; height: 56px; padding: 0 32px; background: var(--surface); border-bottom: 1px solid var(--line); }
    .brand { display: flex; align-items: center; gap: 10px; font-weight: 700; font-size: 16px; }
    .logo { width: 24px; height: 24px; border-radius: 6px; background: linear-gradient(135deg, #6366f1, #4338ca); }
    .top nav { display: flex; gap: 24px; }
    .top nav a { color: var(--muted); text-decoration: none; font-weight: 500; }
    .top nav a[aria-current="page"] { color: var(--accent); }
    .avatar { margin-left: auto; display: grid; place-items: center; width: 32px; height: 32px; border-radius: 50%; background: var(--badge-fill); color: var(--badge-ink); font-size: 13px; font-weight: 600; }
    main { max-width: 760px; margin: 28px auto 0; padding: 0 32px; }
    h1 { margin: 0 0 4px; font-size: 24px; }
    .lead { margin: 0 0 24px; color: var(--muted); }
    .card { margin-bottom: 20px; padding: 8px 24px; background: var(--surface); border: 1px solid var(--line); border-radius: 8px; }
    .card h2 { margin: 12px 0 4px; font-size: 16px; }
    .field { display: grid; grid-template-columns: 180px 1fr; gap: 16px; align-items: center; padding: 10px 0; border-top: 1px solid var(--line); }
    .card h2 + .field { border-top: 0; }
    .field > :first-child { font-weight: 500; }
    input, select { width: 100%; padding: 7px 12px; font: inherit; color: inherit; background: var(--field-fill); border: 1px solid var(--field-border); border-radius: 6px; }
    .method { display: flex; align-items: center; gap: 12px; }
    .badge { padding: 1px 8px; font-size: 12px; font-weight: 600; color: var(--badge-ink); background: var(--badge-fill); border-radius: 999px; }
    .bar { position: fixed; left: 0; right: 0; bottom: 0; display: flex; align-items: center; justify-content: flex-end; gap: 16px; height: ${SAVE_BAR_HEIGHT}px; padding: 0 ${SAVE_BUTTON.right}px; background: var(--surface); border-top: 1px solid var(--line); }
    .bar span { color: var(--muted); }
    .bar button { width: ${SAVE_BUTTON.width}px; height: ${SAVE_BUTTON.height}px; font: inherit; font-weight: 600; color: #fff; background: var(--button); border: 0; border-radius: 6px; }
    @media (max-width: 620px) {
      .top { gap: 16px; padding-inline: 20px; }
      .top nav { gap: 12px; font-size: 13px; }
      .brand { white-space: nowrap; }
      main { margin-top: 20px; padding-inline: 20px; }
      .card { padding-inline: 16px; }
      .field { grid-template-columns: minmax(100px, 2fr) minmax(0, 3fr); gap: 12px; }
    }
  </style>
</head>
<body>
  <header class="top">
    <div class="brand"><span class="logo" aria-hidden="true"></span>Acme Billing</div>
    <nav aria-label="Main">
      <a href="#">Overview</a>
      <a href="#">Invoices</a>
      <a href="#">Customers</a>
      <a href="#" aria-current="page">Settings</a>
    </nav>
    <span class="avatar" aria-label="Ada Lovelace">AL</span>
  </header>
  <main>
    <h1>Billing settings</h1>
    <p class="lead">The details that every invoice and receipt states.</p>
    <form id="billing" novalidate>
      <section class="card" aria-labelledby="profile">
        <h2 id="profile">Billing profile</h2>
        <div class="field"><label for="company">Company name</label><input id="company" value="Acme Robotics, Inc."></div>
        <div class="field"><label for="email">Billing email</label><input id="email" type="email" value="billing@acme.dev"></div>
        <div class="field"><label for="prefix">Invoice prefix</label><input id="prefix" value="ACME-"></div>
        <div class="field"><label for="terms">Payment terms</label><select id="terms"><option>Due on receipt</option><option selected>Net 30</option><option>Net 60</option></select></div>
      </section>
      <section class="card" aria-labelledby="methods">
        <h2 id="methods">Payment method</h2>
        <div class="field"><span>Card</span><span class="method">Visa ending in 4242, expires 08/28 <span class="badge">Default</span></span></div>
      </section>
    </form>
  </main>
  <div class="bar">
    <span>Ready</span>
    <button type="submit" form="billing" data-source-loc="${SAVE_BUTTON_SOURCE.file}:${SAVE_BUTTON_SOURCE.line}:${SAVE_BUTTON_SOURCE.column}">Save</button>
  </div>
</body>
</html>
`
}

/** A running server of the settings page. */
export interface SiteBrowserPageServer {
  /** The URL of the settings page, `http://localhost:<port>/settings`, as a dev server states it. */
  url: string
  /** Stop the server and end its open connections. A second call returns the first call's promise. */
  close: () => Promise<void>
}

/**
 * Serve one theme of the settings page on an ephemeral port of the loopback address.
 *
 * - The URL gives the host `localhost`, as a dev server does. The Worker's egress proxy dials
 *   `127.0.0.1` first for `localhost`, which this server binds (frontend/tests/e2e/helpers/testPages.ts).
 * - Each response states `Cache-Control: no-store`, so a reload reaches the server again.
 * - A request answers 404 for any other path, and 405 for a method other than GET or HEAD.
 */
export async function startSiteBrowserPageServer(theme: SiteBrowserTheme): Promise<SiteBrowserPageServer> {
  const pageBytes = Buffer.from(settingsPageHtml(theme), 'utf8')
  const server = createServer((request, response) => respond(request, response, pageBytes))
  const port = await listen(server)
  let closing: Promise<void> | undefined
  return {
    url: `http://localhost:${port}${SETTINGS_PAGE_PATH}`,
    close: () => closing ??= closeServer(server),
  }
}

function respond(request: IncomingMessage, response: ServerResponse, pageBytes: Buffer): void {
  if (request.method !== 'GET' && request.method !== 'HEAD') {
    send(response, 405, `The settings page server answers GET and HEAD, not ${String(request.method)}.`, { Allow: 'GET, HEAD' })
    return
  }
  // The target is appended to a fixed origin, not resolved against it: resolution reads a
  // target that starts with `//` as a host.
  const { pathname } = new URL(`http://settings-page-server${request.url ?? '/'}`)
  if (pathname !== SETTINGS_PAGE_PATH) {
    send(response, 404, `No page is at ${pathname}.`)
    return
  }
  response.writeHead(200, {
    'Content-Type': 'text/html; charset=utf-8',
    'Content-Length': pageBytes.byteLength,
    'Cache-Control': 'no-store',
  })
  // Node sends no body for a HEAD request, and keeps the Content-Length of the GET.
  response.end(pageBytes)
}

/** Answer with `status` and a plain-text body. */
function send(response: ServerResponse, status: number, text: string, headers: Record<string, string> = {}): void {
  response.writeHead(status, {
    ...headers,
    'Content-Type': 'text/plain; charset=utf-8',
    'Cache-Control': 'no-store',
  })
  response.end(text)
}

/** Listen on an ephemeral port of the loopback address, and return the port. */
function listen(server: Server): Promise<number> {
  return new Promise((resolvePort, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', () => {
      server.off('error', reject)
      const address = server.address()
      if (address === null || typeof address === 'string')
        reject(new Error(`The settings page server reported no TCP address: ${String(address)}`))
      else
        resolvePort(address.port)
    })
  })
}

/**
 * Stop the server, and end its open connections. A browser keeps idle connections open, so
 * `close` alone could wait for them.
 */
function closeServer(server: Server): Promise<void> {
  const closed = new Promise<void>((resolveClose, reject) => {
    server.close(error => error
      ? reject(error)
      : resolveClose())
  })
  server.closeAllConnections()
  return closed
}
