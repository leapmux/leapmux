import type { ResolvedConfig, ViteDevServer } from 'vite'
import { existsSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { createServer, normalizePath } from 'vite'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { pierreShikiStubPlugin } from './pierreShikiStub'

const frontend = fileURLToPath(new URL('..', import.meta.url))
const stub = fileURLToPath(new URL('../src/lib/disabledShikiStub.ts', import.meta.url))
const pierreFile = `${frontend}node_modules/@pierre/diffs/dist/highlighter/backends/shiki.js`
const errorViewer = `${frontend}node_modules/@solidjs/start/dist/shared/dev-toolbar/error-viewer/CodeView.jsx`

describe('pierreShikiStubPlugin', () => {
  it('matches a pierre importer in each spelling of a path, and no other importer', () => {
    const { resolveId } = pierreShikiStubPlugin('/stub.ts')
    if (typeof resolveId !== 'object')
      throw new TypeError('the plugin must declare a filter')
    const resolve = resolveId.handler as (source: string, importer: string | undefined) => string | null
    expect(resolve('shiki/core', '/app/node_modules/@pierre/diffs/dist/worker/shiki.js')).toBe('/stub.ts')
    expect(resolve('shiki/core', '/app/node_modules/.bun/diffs@1/node_modules/@pierre/diffs/dist/index.js?v=1')).toBe('/stub.ts')
    expect(resolve('shiki/core', 'C:\\app\\node_modules\\@pierre\\theming\\dist\\index.js')).toBe('/stub.ts')
    expect(resolve('shiki', '/app/node_modules/@solidjs/start/dist/CodeView.jsx')).toBeNull()
    expect(resolve('shiki', '/app/src/pierre/index.ts')).toBeNull()
    expect(resolve('shiki', undefined)).toBeNull()
  })
})

// The config of the app must give the stub to `@pierre` only. An alias for
// `shiki` gave it to the error viewer of SolidStart also, which then never
// opened on the development server.
describe('the Vite config of the app', () => {
  let server: ViteDevServer
  let config: ResolvedConfig

  beforeAll(async () => {
    server = await createServer({
      root: frontend,
      configFile: `${frontend}vite.config.ts`,
      logLevel: 'silent',
      server: { middlewareMode: true, watch: null, ws: false },
      optimizeDeps: { noDiscovery: true, include: [] },
    })
    config = server.config
  })
  afterAll(async () => {
    await server?.close()
  })

  async function resolved(source: string, importer: string): Promise<string | undefined> {
    return (await server.environments.client.pluginContainer.resolveId(source, importer))?.id
  }

  it.each([
    'shiki/core',
    'shiki/langs',
    'shiki/textmate',
    'shiki/engine/oniguruma',
    '@pierre/theming/themes',
    '@pierre/highlights/themes/loader',
  ])('replaces %s for the pierre packages', async (source) => {
    // Vite writes each resolved ID with forward slashes, also on Windows.
    expect(await resolved(source, pierreFile)).toBe(normalizePath(stub))
  })

  it.each([
    'shiki',
    'shiki/engine/oniguruma',
    'shiki/langs/javascript.mjs',
    'shiki/themes/dark-plus.mjs',
  ])('keeps the installed %s for the error viewer of SolidStart', async (source) => {
    expect(existsSync(errorViewer), 'SolidStart moved its error viewer; correct the path').toBe(true)
    const id = await resolved(source, errorViewer)
    expect(id).toContain('/node_modules/')
    expect(id).not.toContain('disabledShikiStub')
  })

  it('also replaces them in the dependency optimizer and in a worker bundle', async () => {
    const names = (plugins: unknown) => (plugins as { name: string }[]).map(plugin => plugin.name)
    expect(names(config.optimizeDeps.rolldownOptions?.plugins)).toContain('leapmux:pierre-shiki-stub')
    const { plugins } = await config.worker.plugins([])
    expect(names(plugins)).toContain('leapmux:pierre-shiki-stub')
  })
})
