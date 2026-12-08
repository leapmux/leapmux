import type { IncomingHttpHeaders } from 'node:http'
import type { TestPageServer } from './testPages'
import { Buffer } from 'node:buffer'
import { readdirSync, readFileSync } from 'node:fs'
import { Server as HttpServer, request } from 'node:http'
import { createConnection, Server as NetServer } from 'node:net'
import { extname, join } from 'node:path'
import process from 'node:process'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { collectE2EFiles } from '~/test-support/e2eFiles'
import { connectionResult } from './echoServer'
import { OTHER_ORIGIN_PREFIX, PICK_PAGES_DIR, PICK_PAGES_PREFIX, pickPageUrl, startTestPageServer, TEST_PAGES_DIR } from './testPages'

/** A read failure that the mocked `readFile` throws instead of reading, or undefined to read the file. */
const readFailure = vi.hoisted(() => ({ error: undefined as NodeJS.ErrnoException | undefined }))

vi.mock('node:fs/promises', async (importOriginal) => {
  const actual = await importOriginal<typeof import('node:fs/promises')>()
  return {
    ...actual,
    readFile: (...args: Parameters<typeof actual.readFile>) => readFailure.error
      ? Promise.reject(readFailure.error)
      : actual.readFile(...args),
  }
})

/**
 * The fixture files that the E2E specs and helpers state by name, read from their source. A list here would be a
 * second copy, which a new page could miss.
 *
 * - `pages`: the pages of `testPages.url(...)` and `testPages.otherOriginUrl(...)`, and the files that a spec reads
 *   below `TEST_PAGES_DIR`.
 * - `pickPages`: the pick fixtures of `pickPageUrl(...)`.
 */
function fixturesThatSpecsLoad(): { pages: Set<string>, pickPages: Set<string> } {
  const pages = new Set<string>()
  const pickPages = new Set<string>()
  // The unit tests beside the helpers state pages that do not exist on purpose, such as `missing.html`.
  for (const file of collectE2EFiles().filter(path => !path.endsWith('.test.ts'))) {
    const source = readFileSync(file, 'utf8')
    for (const [, name] of source.matchAll(/\btestPages\.(?:url|otherOriginUrl)\(\s*'([^'?#]+)/g))
      pages.add(name!.replace(/^\//, ''))
    for (const [, name] of source.matchAll(/\bTEST_PAGES_DIR,\s*'([^']+)'/g))
      pages.add(name!)
    for (const [, name] of source.matchAll(/\bpickPageUrl\(\s*\w+,\s*'([^']+)'/g))
      pickPages.add(name!)
  }
  return { pages, pickPages }
}

/** The `Content-Type` of each extension that a fixture of `TEST_PAGES_DIR` has. A fixture of another extension fails. */
const FIXTURE_CONTENT_TYPES: Record<string, string> = {
  '.html': 'text/html; charset=utf-8',
  '.txt': 'text/plain; charset=utf-8',
  '.pdf': 'application/pdf',
}

// Each test closes what it started here, also when an assertion failed first.
const cleanups: Array<() => Promise<void>> = []

afterEach(async () => {
  readFailure.error = undefined
  for (const cleanup of cleanups.splice(0))
    await cleanup()
})

async function startedServer(): Promise<TestPageServer> {
  const pages = await startTestPageServer()
  cleanups.push(pages.close)
  return pages
}

/** The port of a URL that the server returned. */
function portOf(url: string): number {
  return Number(new URL(url).port)
}

interface RawResponse {
  status: number
  headers: IncomingHttpHeaders
  body: string
}

/**
 * Send one request with `target` exactly as given, to the port of `url`. `fetch` normalizes a path, so it cannot send
 * the targets that this test needs, such as an encoded `..%2f`.
 */
function rawRequest(url: string, target: string, method = 'GET'): Promise<RawResponse> {
  return new Promise((resolve, reject) => {
    const sent = request({
      host: '127.0.0.1',
      port: portOf(url),
      path: target,
      method,
    }, (response) => {
      const chunks: Buffer[] = []
      response.on('data', (chunk: Buffer) => chunks.push(chunk))
      response.on('end', () => resolve({
        status: response.statusCode ?? 0,
        headers: response.headers,
        body: Buffer.concat(chunks).toString('utf8'),
      }))
      response.on('error', reject)
    })
    sent.on('error', reject)
    sent.end()
  })
}

describe('startTestPageServer', () => {
  it('holds every page that the browser specs load', () => {
    const { pages, pickPages } = fixturesThatSpecsLoad()
    // The scan reads the specs at all: these pages are among the ones that they load.
    expect([...pages]).toEqual(expect.arrayContaining([
      'form.html',
      'upload-frame.html',
      'picker-hover-inner.html',
      'report.txt',
      'sample.pdf',
    ]))
    expect([...pickPages]).toEqual(expect.arrayContaining(['plain.html']))

    expect(readdirSync(TEST_PAGES_DIR)).toEqual(expect.arrayContaining([...pages]))
    expect(readdirSync(PICK_PAGES_DIR)).toEqual(expect.arrayContaining([...pickPages]))
  })

  it('serves each fixture on both origins, with its bytes, its type, and no caching', async () => {
    const pages = await startedServer()
    const names = readdirSync(TEST_PAGES_DIR)
    // Every request at once: the two listeners serve concurrent requests.
    const responses = await Promise.all(names.flatMap(name => [
      pages.url(name),
      pages.otherOriginUrl(name),
    ].map(async (url) => {
      const response = await fetch(url)
      return {
        name,
        url,
        response,
        body: Buffer.from(await response.arrayBuffer()),
      }
    })))

    expect(responses).toHaveLength(names.length * 2)
    for (const { name, url, response, body } of responses) {
      expect(response.status, url).toBe(200)
      expect(body.equals(readFileSync(join(TEST_PAGES_DIR, name))), url).toBe(true)
      expect(response.headers.get('cache-control'), url).toBe('no-store')
      expect(response.headers.get('content-type'), url).toBe(FIXTURE_CONTENT_TYPES[extname(name)])
    }
  })

  it('gives the two origins different hosts and different ports, so they are different sites', async () => {
    const pages = await startedServer()
    const main = new URL(pages.url('form.html'))
    const other = new URL(pages.otherOriginUrl('form.html'))

    expect(main.hostname).toBe('127.0.0.1')
    expect(other.hostname).toBe('localhost')
    expect(main.port).not.toBe(other.port)
    expect(main.pathname).toBe('/form.html')
    expect(other.pathname).toBe('/form.html')
  })

  it('builds the same URL from a relative and an absolute path, and keeps the query', async () => {
    const pages = await startedServer()

    expect(pages.url('/form.html')).toBe(pages.url('form.html'))
    expect(pages.otherOriginUrl('/form.html')).toBe(pages.otherOriginUrl('form.html'))
    expect(new URL(pages.url('select.html?theme=light')).search).toBe('?theme=light')
  })

  it.each([
    ['a host after two slashes', '//example.com/form.html'],
    ['an absolute URL', 'https://example.com/form.html'],
    ['another scheme', 'javascript:alert(1)'],
  ])('refuses a path with %s, which leaves the origin', async (_label, path) => {
    const pages = await startedServer()

    expect(() => pages.url(path)).toThrow('leaves the origin')
    expect(() => pages.otherOriginUrl(path)).toThrow('leaves the origin')
  })

  it('serves a page whose request target starts with two slashes from its own directory', async () => {
    const pages = await startedServer()

    const response = await rawRequest(pages.url(''), '//form.html')
    expect(response.status).toBe(200)
    expect(response.body).toBe(readFileSync(join(TEST_PAGES_DIR, 'form.html'), 'utf8'))
  })

  it('redirects the other-origin path to the other origin, with its query, from each origin', async () => {
    const pages = await startedServer()
    const target = `${OTHER_ORIGIN_PREFIX}frame-inner.html?step=2`

    const fromMain = await rawRequest(pages.url(''), target)
    expect(fromMain.status).toBe(302)
    expect(fromMain.headers.location).toBe(pages.otherOriginUrl('frame-inner.html?step=2'))

    const fromOther = await rawRequest(pages.otherOriginUrl(''), target)
    expect(fromOther.status).toBe(302)
    expect(fromOther.headers.location).toBe(pages.url('frame-inner.html?step=2'))
  })

  it('loads the inner frame of the outer page from the other origin', async () => {
    const pages = await startedServer()
    const outer = readFileSync(join(TEST_PAGES_DIR, 'frame-outer.html'), 'utf8')
    const source = /<iframe [^>]*\bsrc="([^"]+)"/.exec(outer)?.[1]
    expect(source).toBe(`${OTHER_ORIGIN_PREFIX}frame-inner.html`)

    const response = await fetch(new URL(source!, pages.url('frame-outer.html')))
    expect(response.status).toBe(200)
    expect(response.url).toBe(pages.otherOriginUrl('frame-inner.html'))
    expect(await response.text()).toBe(readFileSync(join(TEST_PAGES_DIR, 'frame-inner.html'), 'utf8'))
  })

  it.each([
    ['a page that does not exist', '/missing.html'],
    ['the directory itself', '/'],
    ['an encoded path that leaves the directory', '/..%2f..%2fglobal-setup.ts'],
    ['an encoded backslash path that leaves the directory', '/..%5c..%5cglobal-setup.ts'],
    ['a malformed percent-encoding', '/%E0%A4%A'],
    ['an encoded NUL', '/form.html%00.txt'],
    ['the pick directory itself', '/pick/'],
    ['an encoded path that leaves the pick directory', '/pick/..%2f..%2fbrowser.go'],
    ['a test page under the pick prefix', '/pick/form.html'],
  ])('answers 404 for %s', async (_label, target) => {
    const pages = await startedServer()

    const response = await rawRequest(pages.url(''), target)
    expect(response.status).toBe(404)
    expect(response.headers['cache-control']).toBe('no-store')
    expect(response.body).toContain('No test page is at')
  })

  it('serves the pick fixtures of the Go tests below the pick prefix, with their types', async () => {
    const pages = await startedServer()

    for (const [name, type] of [
      ['react19.html', 'text/html; charset=utf-8'],
      ['react19-module.js', 'text/javascript; charset=utf-8'],
    ] as const) {
      const response = await fetch(pages.url(`${PICK_PAGES_PREFIX}${name}`))
      expect(response.status).toBe(200)
      expect(response.headers.get('content-type')).toBe(type)
      expect(await response.text()).toBe(readFileSync(join(PICK_PAGES_DIR, name), 'utf8'))
    }
  })

  it('answers a HEAD request with the headers of the page and no body', async () => {
    const pages = await startedServer()

    const response = await rawRequest(pages.url(''), '/form.html', 'HEAD')
    expect(response.status).toBe(200)
    expect(Number(response.headers['content-length'])).toBe(readFileSync(join(TEST_PAGES_DIR, 'form.html')).byteLength)
    expect(response.body).toBe('')
  })

  it('refuses a method other than GET and HEAD with 405 and the allowed methods', async () => {
    const pages = await startedServer()

    const response = await rawRequest(pages.url(''), '/form.html', 'POST')
    expect(response.status).toBe(405)
    expect(response.headers.allow).toBe('GET, HEAD')
  })

  it('answers 500 with the reason when a fixture cannot be read', async () => {
    const pages = await startedServer()
    readFailure.error = Object.assign(new Error('EACCES: permission denied'), { code: 'EACCES' })

    const response = await rawRequest(pages.url(''), '/form.html')
    expect(response.status).toBe(500)
    expect(response.body).toContain('EACCES: permission denied')
  })

  it('answers 404 when the fixture disappears between the request and the read', async () => {
    const pages = await startedServer()
    readFailure.error = Object.assign(new Error('ENOENT: no such file'), { code: 'ENOENT' })

    const response = await rawRequest(pages.url(''), '/form.html')
    expect(response.status).toBe(404)
  })

  it('frees both ports on close, even while a connection holds an unfinished request', async () => {
    const pages = await startedServer()
    const ports = [
      portOf(pages.url('')),
      portOf(pages.otherOriginUrl('')),
    ]
    // A request without its final blank line keeps the connection busy, so a plain `close` would wait for it.
    const held = createConnection({ host: '127.0.0.1', port: ports[0]! })
    held.on('error', () => held.destroy())
    await new Promise<void>(resolve => held.once('connect', () => resolve()))
    held.write('GET /form.html HTTP/1.1\r\nHost: 127.0.0.1\r\n')
    const heldClosed = new Promise<void>(resolve => held.once('close', () => resolve()))

    await Promise.all([
      pages.close(),
      pages.close(),
    ])

    await heldClosed
    expect(await Promise.all(ports.map(connectionResult))).toEqual(['ECONNREFUSED', 'ECONNREFUSED'])
  })

  it('closes the first listener when the second one cannot listen', async () => {
    // An HTTP server inherits `listen` from the net server, and overrides `close`.
    const listen = NetServer.prototype.listen
    let calls = 0
    const failingListen = vi.spyOn(NetServer.prototype, 'listen').mockImplementation(function (this: NetServer, ...args: unknown[]) {
      calls++
      if (calls === 2) {
        process.nextTick(() => this.emit('error', Object.assign(new Error('listen EADDRINUSE: address already in use'), { code: 'EADDRINUSE' })))
        return this
      }
      return (listen as (...listenArgs: unknown[]) => NetServer).apply(this, args)
    })
    const close = vi.spyOn(HttpServer.prototype, 'close')
    try {
      await expect(startTestPageServer()).rejects.toThrow('EADDRINUSE')

      expect(close).toHaveBeenCalledOnce()
      expect(close.mock.contexts[0]).toMatchObject({ listening: false })
    }
    finally {
      failingListen.mockRestore()
      close.mockRestore()
    }
  })
})

describe('pickPageUrl', () => {
  it('puts the pick fixture below the pick prefix of the main origin', () => {
    const pages = {
      url: (path: string) => new URL(path, 'http://127.0.0.1:4100/').href,
    }
    expect(pickPageUrl(pages, 'react19.html')).toBe('http://127.0.0.1:4100/pick/react19.html')
  })
})
