import type { SiteBrowserPageServer, SiteBrowserTheme } from './siteBrowserPage'
import { Buffer } from 'node:buffer'
import { readFileSync } from 'node:fs'
import { request } from 'node:http'
import { join } from 'node:path'
import { afterEach, describe, expect, it } from 'vitest'
import { escapeRegExp } from '../src/lib/regexp'
import { PICK_PAGES_DIR } from '../tests/e2e/helpers/testPages'
import { SAVE_BUTTON_SOURCE, saveButtonCenter, SETTINGS_PAGE_PATH, SETTINGS_PAGE_TITLE, startSiteBrowserPageServer } from './siteBrowserPage'

// Each test closes the server that it started, also when an assertion failed first.
const started: SiteBrowserPageServer[] = []

afterEach(async () => {
  for (const server of started.splice(0))
    await server.close()
})

async function startedServer(theme: SiteBrowserTheme = 'light'): Promise<SiteBrowserPageServer> {
  const server = await startSiteBrowserPageServer(theme)
  started.push(server)
  return server
}

interface RawResponse {
  status: number
  headers: Record<string, string | string[] | undefined>
  body: string
}

/** Send one request with `target` exactly as given to the port of `url`, through 127.0.0.1. */
function rawRequest(url: string, target: string, method = 'GET'): Promise<RawResponse> {
  return new Promise((resolve, reject) => {
    const sent = request({
      host: '127.0.0.1',
      port: Number(new URL(url).port),
      path: target,
      method,
    }, (response) => {
      let body = ''
      response.setEncoding('utf8')
      response.on('data', (chunk: string) => {
        body += chunk
      })
      response.on('end', () => resolve({ status: response.statusCode ?? 0, headers: response.headers, body }))
      response.on('error', reject)
    })
    sent.on('error', reject)
    sent.end()
  })
}

describe('startSiteBrowserPageServer', () => {
  it('serves the settings page at a localhost URL, with its title and no caching', async () => {
    const server = await startedServer()
    const url = new URL(server.url)
    expect(url.hostname).toBe('localhost')
    expect(url.pathname).toBe(SETTINGS_PAGE_PATH)
    expect(Number(url.port)).toBeGreaterThan(0)

    const response = await rawRequest(server.url, SETTINGS_PAGE_PATH)
    expect(response.status).toBe(200)
    expect(response.headers['content-type']).toBe('text/html; charset=utf-8')
    expect(response.headers['cache-control']).toBe('no-store')
    expect(Number(response.headers['content-length'])).toBe(Buffer.byteLength(response.body, 'utf8'))
    expect(response.body).toContain(`<title>${SETTINGS_PAGE_TITLE}</title>`)
    expect(response.body).toMatch(/<link rel="icon" href="data:image\/svg\+xml,/)
  })

  it('keeps the query of the settings page out of the path it matches', async () => {
    const server = await startedServer()
    expect((await rawRequest(server.url, `${SETTINGS_PAGE_PATH}?tab=profile`)).status).toBe(200)
  })

  it('serves the selected theme even when the URL query has another theme', async () => {
    const light = await startedServer('light')
    const dark = await startedServer('dark')
    const [lightPage, darkPage] = await Promise.all([
      rawRequest(light.url, `${SETTINGS_PAGE_PATH}?theme=dark`),
      rawRequest(dark.url, `${SETTINGS_PAGE_PATH}?theme=light`),
    ])

    expect(lightPage.body).toContain('<html lang="en" data-theme="light">')
    expect(darkPage.body).toContain('<html lang="en" data-theme="dark">')
    expect(darkPage.body).toMatch(/:root\[data-theme="dark"\]\s*\{\s*color-scheme: dark/)
  })

  it('answers 404 for any other path, and for a target that starts with two slashes', async () => {
    const server = await startedServer()
    for (const target of [
      '/',
      '/settings/',
      '/favicon.ico',
      `//other-host${SETTINGS_PAGE_PATH}`,
    ]) {
      const response = await rawRequest(server.url, target)
      expect(response.status, target).toBe(404)
      expect(response.headers['cache-control'], target).toBe('no-store')
    }
  })

  it('answers a HEAD request with the headers of the page and no body', async () => {
    const server = await startedServer()
    const get = await rawRequest(server.url, SETTINGS_PAGE_PATH)
    const head = await rawRequest(server.url, SETTINGS_PAGE_PATH, 'HEAD')
    expect(head.status).toBe(200)
    expect(head.headers['content-length']).toBe(get.headers['content-length'])
    expect(head.body).toBe('')
  })

  it('refuses a method other than GET and HEAD with 405 and the allowed methods', async () => {
    const server = await startedServer()
    const response = await rawRequest(server.url, SETTINGS_PAGE_PATH, 'POST')
    expect(response.status).toBe(405)
    expect(response.headers.allow).toBe('GET, HEAD')
  })

  it('frees its port on close, and returns the first close to a second call', async () => {
    const server = await startSiteBrowserPageServer('light')
    const first = server.close()
    expect(server.close()).toBe(first)
    await first
    await expect(rawRequest(server.url, SETTINGS_PAGE_PATH)).rejects.toThrow(/ECONNREFUSED/)
  })
})

describe('SAVE_BUTTON_SOURCE', () => {
  it('states the line and the column of the <button> tag of the pick fixture src/SaveBar.tsx', () => {
    const lines = readFileSync(join(PICK_PAGES_DIR, SAVE_BUTTON_SOURCE.file), 'utf8').split('\n')
    const line = lines[SAVE_BUTTON_SOURCE.line - 1] ?? ''
    expect(line.indexOf('<button') + 1, `line ${SAVE_BUTTON_SOURCE.line}: ${JSON.stringify(line)}`).toBe(SAVE_BUTTON_SOURCE.column)
  })

  it('is the source that the Save button of the page states', async () => {
    const server = await startedServer()
    const { body } = await rawRequest(server.url, SETTINGS_PAGE_PATH)
    const { file, line, column } = SAVE_BUTTON_SOURCE
    expect(body).toMatch(new RegExp(`<button [^>]*data-source-loc="${escapeRegExp(`${file}:${line}:${column}`)}"[^>]*>Save</button>`))
  })
})

describe('saveButtonCenter', () => {
  it('places the button from the bottom-right corner of the viewport, at any size', () => {
    const small = saveButtonCenter({ width: 800, height: 600 })
    const large = saveButtonCenter({ width: 1280, height: 800 })
    expect(large.x - small.x).toBe(480)
    expect(large.y - small.y).toBe(200)
    expect(small).toEqual({ x: 800 - 32 - 48, y: 600 - 14 - 18 })
  })

  it('refuses a viewport too small to show the save bar', () => {
    expect(() => saveButtonCenter({ width: 0, height: 0 })).toThrow(RangeError)
    expect(() => saveButtonCenter({ width: 128, height: 600 })).toThrow(RangeError)
    expect(() => saveButtonCenter({ width: 800, height: 64 })).toThrow(RangeError)
    expect(() => saveButtonCenter({ width: Number.NaN, height: 600 })).toThrow(RangeError)
    expect(() => saveButtonCenter({ width: 800, height: Number.NaN })).toThrow(RangeError)
    expect(() => saveButtonCenter({ width: -800, height: -600 })).toThrow(RangeError)
  })

  it('places the button in the smallest viewport that shows the save bar', () => {
    expect(saveButtonCenter({ width: 129, height: 65 })).toEqual({ x: 129 - 32 - 48, y: 65 - 14 - 18 })
  })
})
