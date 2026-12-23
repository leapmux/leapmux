import { readdirSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { resolveConfig } from 'vite'
import { afterEach, describe, expect, it, vi } from 'vitest'

const frontend = fileURLToPath(new URL('..', import.meta.url))
const HOOKS_MODULE = 'terminalTestHooks'

async function testHooksConstant(): Promise<unknown> {
  const config = await resolveConfig({
    root: frontend,
    configFile: join(frontend, 'vite.config.ts'),
    logLevel: 'silent',
  }, 'build')
  return JSON.parse(String(config.define?.['import.meta.env.LEAPMUX_TEST_HOOKS']))
}

describe('the test hooks', () => {
  afterEach(() => {
    vi.unstubAllEnvs()
  })

  it.each([
    {
      name: 'a local build',
      compress: '',
      ci: '',
      hooks: true,
    },
    {
      name: 'a CI build',
      compress: '',
      ci: 'true',
      hooks: false,
    },
    {
      name: 'a release build',
      compress: 'true',
      ci: '',
      hooks: false,
    },
  ])('are $hooks in $name', async ({ compress, ci, hooks }) => {
    vi.stubEnv('LEAPMUX_COMPRESS_ASSETS', compress)
    vi.stubEnv('CI', ci)
    expect(await testHooksConstant()).toBe(hooks)
  })

  it('have a module that only the terminal view imports', () => {
    // Another importer could use the module outside the constant, and a release
    // build would then hold it.
    const importers = import.meta.glob<string>('../src/**/*.{ts,tsx}', { query: '?raw', import: 'default', eager: true })
    const files = Object.entries(importers)
      .filter(([path, text]) => !path.includes('.test.') && text.includes(`/${HOOKS_MODULE}'`))
      .map(([path]) => path)
    expect(files).toEqual(['../src/components/terminal/TerminalView.tsx'])
    expect(readdirSync(join(frontend, 'src/components/terminal'))).toContain(`${HOOKS_MODULE}.ts`)
  })
})
