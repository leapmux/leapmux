import type { Buffer } from 'node:buffer'
import type { IncomingMessage, Server, ServerResponse } from 'node:http'
import { readFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { extname, isAbsolute, join, relative, resolve, sep } from 'node:path'
import { cleanupOnFailure, finishCleanup } from './cleanup'

/**
 * The fixture pages of the browser specs. The server resolves the directory from this module, not from the working
 * directory of the Playwright process.
 */
export const TEST_PAGES_DIR = join(import.meta.dirname, '..', 'fixtures', 'browser-pages')

/**
 * The pick fixtures of the Worker's Go tests (`backend/internal/worker/browser/testdata/pick/`), which the pick spec
 * loads too, so the two suites share one copy. The server resolves the directory from this module, as it does
 * `TEST_PAGES_DIR`. A page there that holds `%WORKING_DIR%` is served as it is: only the Go tests replace it.
 */
export const PICK_PAGES_DIR = join(import.meta.dirname, '..', '..', '..', '..', 'backend', 'internal', 'worker', 'browser', 'testdata', 'pick')

/** The path prefix that serves `PICK_PAGES_DIR`, such as `/pick/react19.html`. */
export const PICK_PAGES_PREFIX = '/pick/'

/** The URL of the pick fixture `name`, such as `react19.html`, on the main origin of `pages`. */
export function pickPageUrl(pages: Pick<TestPageServer, 'url'>, name: string): string {
  return pages.url(`${PICK_PAGES_PREFIX}${name}`)
}

/**
 * The path prefix that redirects to the same path on the other origin.
 *
 * `frame-outer.html` embeds `/other-origin/frame-inner.html`, so its frame loads from the other site, and the page
 * holds no port. The redirect keeps the query string.
 */
export const OTHER_ORIGIN_PREFIX = '/other-origin/'

/**
 * The address that both listeners bind. Only loopback reaches them.
 *
 * The other origin binds this address too, and its URLs give the host `localhost`. A client that resolves `localhost`
 * to `::1` first falls back to `127.0.0.1`: the Worker's egress proxy dials `127.0.0.1` first for `localhost`, and
 * Node's `fetch` tries every address. A listener on `::1` would fail on a machine without IPv6.
 */
const BIND_ADDRESS = '127.0.0.1'

/** The host of the other origin. `localhost` and `127.0.0.1` are different sites, so its frame is cross-site. */
const OTHER_ORIGIN_HOST = 'localhost'

/** The `Content-Type` of each file extension that a fixture uses. Any other file is served as bytes. */
const CONTENT_TYPES: ReadonlyMap<string, string> = new Map([
  ['.html', 'text/html; charset=utf-8'],
  ['.js', 'text/javascript; charset=utf-8'],
  ['.mjs', 'text/javascript; charset=utf-8'],
  ['.css', 'text/css; charset=utf-8'],
  ['.json', 'application/json; charset=utf-8'],
  ['.pdf', 'application/pdf'],
  ['.map', 'application/json; charset=utf-8'],
  ['.svg', 'image/svg+xml'],
  ['.png', 'image/png'],
  ['.txt', 'text/plain; charset=utf-8'],
])

/** The read errors that mean that no file is at the path. */
const MISSING_FILE_CODES: ReadonlySet<string> = new Set(['ENOENT', 'ENOTDIR', 'EISDIR'])

/** A running test page server. */
export interface TestPageServer {
  /** The URL of `path` on the main origin, `http://127.0.0.1:<port>/<path>`. A path that leaves the origin throws. */
  url: (path: string) => string
  /**
   * The URL of `path` on the other origin, `http://localhost:<other port>/<path>`. Its host differs from the host of
   * `url`, so it is another site. A path that leaves the origin throws.
   */
  otherOriginUrl: (path: string) => string
  /** Stop both listeners and end their open connections. A second call returns the first call's promise. */
  close: () => Promise<void>
}

/**
 * Serve the fixture pages of `TEST_PAGES_DIR` on two loopback origins, for the browser of the suite's Worker.
 *
 * - Each response states `Cache-Control: no-store`, so a reload and a second visit reach the server again.
 * - A request answers 404 for a path that matches no file of the directory, and 405 for a method other than GET or HEAD.
 * - `OTHER_ORIGIN_PREFIX` redirects to the other origin.
 */
export async function startTestPageServer(): Promise<TestPageServer> {
  let mainOrigin = ''
  let otherOrigin = ''
  const main = createServer(servePages(() => otherOrigin))
  const other = createServer(servePages(() => mainOrigin))
  const closeListening = () => finishCleanup([main, other].filter(server => server.listening).map(closeServer))
  return cleanupOnFailure(async () => {
    // One listener at a time, so a failed second listen leaves no first listen in flight for the cleanup to miss.
    mainOrigin = `http://${BIND_ADDRESS}:${await listen(main)}`
    otherOrigin = `http://${OTHER_ORIGIN_HOST}:${await listen(other)}`
    let closing: Promise<void> | undefined
    return {
      url: path => originUrl(mainOrigin, path),
      otherOriginUrl: path => originUrl(otherOrigin, path),
      close: () => closing ??= closeListening(),
    }
  }, closeListening)
}

/** The URL of `path` below `origin`. A path that resolves to another origin, such as `//host/x`, throws. */
function originUrl(origin: string, path: string): string {
  const url = new URL(path, `${origin}/`)
  if (url.origin !== origin)
    throw new Error(`The test page path ${JSON.stringify(path)} leaves the origin ${origin}.`)
  return url.href
}

/** Listen on an ephemeral port of the loopback address, and return the port. */
export function listen(server: Server): Promise<number> {
  return new Promise((resolvePort, reject) => {
    server.once('error', reject)
    server.listen(0, BIND_ADDRESS, () => {
      server.off('error', reject)
      const address = server.address()
      if (address === null || typeof address === 'string')
        reject(new Error(`The test page server reported no TCP address: ${String(address)}`))
      else
        resolvePort(address.port)
    })
  })
}

/**
 * Stop a listener, and end its open connections. A browser keeps idle connections open, and an unfinished request
 * keeps its connection busy, so `close` alone could wait for them.
 */
export function closeServer(server: Server): Promise<void> {
  const closed = new Promise<void>((resolveClose, reject) => {
    server.close(error => error
      ? reject(error)
      : resolveClose())
  })
  server.closeAllConnections()
  return closed
}

/** The request handler of one origin. `otherOrigin` returns the origin that `OTHER_ORIGIN_PREFIX` redirects to. */
function servePages(otherOrigin: () => string): (request: IncomingMessage, response: ServerResponse) => void {
  return (request, response) => {
    respond(request, response, otherOrigin).catch((error: unknown) => {
      if (response.headersSent) {
        response.destroy(error instanceof Error
          ? error
          : new Error(String(error)))
        return
      }
      send(response, 500, `The test page server failed: ${error instanceof Error
        ? error.message
        : String(error)}`)
    })
  }
}

async function respond(request: IncomingMessage, response: ServerResponse, otherOrigin: () => string): Promise<void> {
  if (request.method !== 'GET' && request.method !== 'HEAD') {
    send(response, 405, `The test page server answers GET and HEAD, not ${String(request.method)}.`, { Allow: 'GET, HEAD' })
    return
  }
  // The path and the query of the request. The target is appended to a fixed origin, not resolved against it:
  // resolution reads a target that starts with `//` as a host.
  const target = new URL(`http://test-page-server${request.url ?? '/'}`)
  if (target.pathname.startsWith(OTHER_ORIGIN_PREFIX)) {
    response.writeHead(302, {
      'Location': `${otherOrigin()}/${target.pathname.slice(OTHER_ORIGIN_PREFIX.length)}${target.search}`,
      'Cache-Control': 'no-store',
    })
    response.end()
    return
  }
  const file = fixtureFile(target.pathname)
  const body = file === undefined
    ? undefined
    : await readFixture(file)
  if (file === undefined || body === undefined) {
    send(response, 404, `No test page is at ${target.pathname}.`)
    return
  }
  response.writeHead(200, {
    'Content-Type': CONTENT_TYPES.get(extname(file).toLowerCase()) ?? 'application/octet-stream',
    'Content-Length': body.byteLength,
    'Cache-Control': 'no-store',
  })
  // Node sends no body for a HEAD request, and keeps the Content-Length of the GET.
  response.end(body)
}

/**
 * The fixture file that a URL path resolves to: below `PICK_PAGES_PREFIX`, a file of `PICK_PAGES_DIR`, and elsewhere a file
 * of `TEST_PAGES_DIR`. A path that leaves its directory resolves to none. The path is percent-decoded first, so an encoded
 * `..%2f` cannot leave the directory either.
 */
function fixtureFile(pathname: string): string | undefined {
  let decoded: string
  try {
    decoded = decodeURIComponent(pathname)
  }
  catch {
    return undefined
  }
  if (decoded.includes('\0'))
    return undefined
  const [root, path] = decoded.startsWith(PICK_PAGES_PREFIX)
    ? [
        PICK_PAGES_DIR,
        decoded.slice(PICK_PAGES_PREFIX.length - 1),
      ]
    : [TEST_PAGES_DIR, decoded]
  const file = resolve(root, `.${path}`)
  const inside = relative(root, file)
  if (inside === '' || inside === '..' || inside.startsWith(`..${sep}`) || isAbsolute(inside))
    return undefined
  return file
}

/** The bytes of a fixture file, or undefined when no file is at the path. Every other read error throws. */
async function readFixture(file: string): Promise<Buffer | undefined> {
  try {
    return await readFile(file)
  }
  catch (error) {
    if (MISSING_FILE_CODES.has((error as NodeJS.ErrnoException).code ?? ''))
      return undefined
    throw error
  }
}

/** Answer with `status` and a plain-text body. */
export function send(response: ServerResponse, status: number, text: string, headers: Record<string, string> = {}): void {
  response.writeHead(status, {
    ...headers,
    'Content-Type': 'text/plain; charset=utf-8',
    'Cache-Control': 'no-store',
  })
  response.end(text)
}
