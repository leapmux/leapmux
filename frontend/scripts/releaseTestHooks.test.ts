import type { Rolldown } from 'vite'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { build, resolveConfig } from 'vite'
import { afterEach, describe, expect, it, vi } from 'vitest'

const frontend = fileURLToPath(new URL('..', import.meta.url))
const HOOKS_CONSTANT = 'import.meta.env.LEAPMUX_TEST_HOOKS'

async function testHooksConstant(): Promise<unknown> {
  const config = await resolveConfig({
    root: frontend,
    configFile: join(frontend, 'vite.config.ts'),
    logLevel: 'silent',
  }, 'build')
  return JSON.parse(String(config.define?.[HOOKS_CONSTANT]))
}

/**
 * The bundle of the module that holds the terminal hooks. Library mode keeps each export of
 * the module, so the bundle holds the code that any caller of any export would get.
 */
async function bundleOfTerminalHooks(constant: boolean): Promise<string> {
  const output = await build({
    root: frontend,
    configFile: false,
    logLevel: 'silent',
    define: {
      [HOOKS_CONSTANT]: JSON.stringify(constant),
    },
    build: {
      write: false,
      minify: true,
      lib: {
        entry: join(frontend, 'src/components/terminal/terminalTestHooks.ts'),
        formats: ['es'],
      },
      rolldownOptions: { external: /^~\// },
    },
  }) as Rolldown.RolldownOutput[]
  return output.flatMap(({ output: files }) => files)
    .map(file => (file.type === 'chunk'
      ? file.code
      : ''))
    .join('\n')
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
  ])('sets the constant to $hooks in $name', async ({ compress, ci, hooks }) => {
    vi.stubEnv('LEAPMUX_COMPRESS_ASSETS', compress)
    vi.stubEnv('CI', ci)
    expect(await testHooksConstant()).toBe(hooks)
  })

  it('leaves every hook out of a bundle without the constant', async () => {
    const bundle = await bundleOfTerminalHooks(false)
    expect(bundle).toContain('installTerminalTestHooks')
    // Each hook is a property of `window` with a name that starts with two underscores.
    expect(bundle).not.toContain('__')
    // The log of the typed input. Every export uses it, so one that kept its code keeps it.
    expect(bundle).not.toContain('new Map')
  })

  it('keeps the hooks in a bundle with the constant', async () => {
    const bundle = await bundleOfTerminalHooks(true)
    expect(bundle).toContain('__sendActiveTerminalInput')
    expect(bundle).toContain('new Map')
  })
})
