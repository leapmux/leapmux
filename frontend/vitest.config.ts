import type { TestSpecification, Vite } from 'vitest/node'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { vanillaExtractPlugin } from '@vanilla-extract/vite-plugin'
import solid from 'vite-plugin-solid'
import { defineConfig } from 'vitest/config'
import { BaseSequencer } from 'vitest/node'
import { VITE_SOURCE_DIRECTORIES } from './viteAssetAccess.ts'
import {
  DOM_SHARED_TEST_FILES,
  NODE_ISOLATED_TEST_FILES,
  NODE_SHARED_TEST_FILES,
  NODE_TEST_FILES,
  PINNED_TEST_TIMEZONE,
  TIMEZONE_TEST_FILES,
} from './vitest.node.ts'

const require = createRequire(import.meta.url)
const TEST_TIMEOUT_MS = 30_000

// Start slow subprocess-driving integration suites first so they run alongside
// fast unit files instead of extending the tail of the run on Windows CI.
class IntegrationFirstSequencer extends BaseSequencer {
  override async sort(files: TestSpecification[]): Promise<TestSpecification[]> {
    const sorted = await super.sort(files)
    const priority = (file: TestSpecification) => Number(!file.moduleId.endsWith('.integration.test.ts'))
    return sorted.sort((a, b) => priority(a) - priority(b))
  }
}

const skipVanillaExtractDiskCache: Vite.Plugin = {
  name: 'skip-vanilla-extract-disk-cache',
  configureVitest({ defineCacheKeyGenerator }) {
    // Vanilla Extract embeds imported class names in each CSS module. The
    // module can change when an import changes, even with the same source.
    defineCacheKeyGenerator(({ id }) => /\.css\.ts(?:\.vanilla\.css)?(?:\?|$)/.test(id)
      ? false
      : undefined)
  },
}

// vite-plugin-solid aliases solid-refresh to /@solid-refresh even with hot:false.
// That option stops Babel hot-module-replacement (HMR) injection only.
// A direct runtime import still reaches this virtual ID. On Windows, conversion to file:///@solid-refresh fails.
// POSIX conversion accepts the same ID. Only Windows exposed the failure in #347.
//
// Resolve the virtual ID to the installed runtime file on every platform.
// A user alias cannot override the plugin alias, which Vite puts first.
// Register this pre-plugin before Solid's pre-plugin. The first non-null resolveId result wins.
// This configuration applies only to tests. The development server keeps Solid's virtual load handler.
const resolveSolidRefreshVirtual = {
  name: 'resolve-solid-refresh-to-file',
  enforce: 'pre' as const,
  resolveId(id: string) {
    if (id === '/@solid-refresh')
      return require.resolve('solid-refresh/dist/solid-refresh.mjs')
    // The next plugin resolves every other ID.
    return undefined
  },
}

export default defineConfig({
  // Native conformance fixtures require raw reads when JSON transforms reject valid UTF-16 units.
  server: {
    fs: {
      allow: [
        ...VITE_SOURCE_DIRECTORIES,
        fileURLToPath(new URL('../testdata', import.meta.url)),
      ],
    },
  },
  resolve: {
    // tsconfig.json supplies one `~` mapping for the compiler and both runners.
    tsconfigPaths: true,
  },
  // Tests require no HMR injection. Its /@solid-refresh ID breaks fileURLToPath on Windows.
  plugins: [
    vanillaExtractPlugin(),
    skipVanillaExtractDiskCache,
    resolveSolidRefreshVirtual,
    solid({ hot: false }),
  ],
  test: {
    // Threads avoid the cost of one process per file. Keep isolation for per-file mocks.
    pool: 'threads',
    globals: true,
    globalSetup: ['./scripts/vitestWindowsJobSetup.ts'],
    // Vite defines this for a build; see vite.config.ts.
    env: { LEAPMUX_TEST_HOOKS: 'true' },
    sequence: {
      sequencer: IntegrationFirstSequencer,
    },
    // One timeout for every test and hook, so no test states its own. Subprocess
    // and server-driving tests need far more time than the runner defaults,
    // above all on the two-core Windows CI runner.
    testTimeout: TEST_TIMEOUT_MS,
    hookTimeout: TEST_TIMEOUT_MS,
    // Show a test's captured stdout and stderr only when it fails. Passing
    // tests' console noise flooded the CI logs and buried the failures.
    silent: 'passed-only',
    // Solid's dev mode warns whenever a computation or a cleanup is created
    // outside a root. Many tests construct stores outside a root on purpose
    // (vitest.setup.ts owns the roots it needs), and the two warnings then
    // repeat for nearly every dom test -- thousands of lines per CI log that
    // no assertion reads. Drop exactly these two lines and keep every other
    // console line visible.
    onConsoleLog(log) {
      const solidDevNoise = [
        'computations created outside a `createRoot` or `render` will never be disposed',
        'cleanups created outside a `createRoot` or `render` will never be run',
      ]
      return solidDevNoise.some(message => log.includes(message))
        ? false
        : undefined
    },
    // Playwright owns .spec.ts. Keep co-located .test.ts files in Vitest.
    exclude: ['tests/e2e/**/*.spec.ts', 'node_modules/**'],
    projects: [
      {
        // Solid adds browser conditions and DOM matchers. Node tests require neither.
        // Vitest 5 makes an inline project extend the root by default, and the
        // root's Solid plugin then resolves packages such as
        // decode-named-character-reference to their DOM builds, which fail at
        // import under the node environment.
        // Stateless Node tests share a worker module graph (`isolate: false`) so
        // thousands of shared modules are evaluated once per worker thread.
        extends: false,
        resolve: { tsconfigPaths: true },
        test: {
          name: 'node',
          environment: 'node',
          globals: true,
          pool: 'threads',
          isolate: false,
          include: NODE_SHARED_TEST_FILES,
          // This project does not extend the root, so its tests and hooks
          // need the same timeouts here.
          testTimeout: TEST_TIMEOUT_MS,
          hookTimeout: TEST_TIMEOUT_MS,
        },
      },
      {
        // Node tests that use module mocks, process/env mutations, or global
        // registries keep per-file isolation.
        extends: false,
        resolve: { tsconfigPaths: true },
        test: {
          name: 'node-isolated',
          environment: 'node',
          globals: true,
          pool: 'threads',
          isolate: true,
          include: NODE_ISOLATED_TEST_FILES,
          testTimeout: TEST_TIMEOUT_MS,
          hookTimeout: TEST_TIMEOUT_MS,
        },
      },
      {
        // The node tests that read the local calendar. vitest.node.ts states
        // why they need forked processes and not threads. It does not extend
        // the root, for the same reason as the node project.
        extends: false,
        resolve: { tsconfigPaths: true },
        test: {
          name: 'node-timezone',
          environment: 'node',
          globals: true,
          pool: 'forks',
          env: { TZ: PINNED_TEST_TIMEZONE },
          include: TIMEZONE_TEST_FILES,
          testTimeout: TEST_TIMEOUT_MS,
          hookTimeout: TEST_TIMEOUT_MS,
        },
      },
      {
        extends: true,
        test: {
          name: 'dom-shared',
          environment: 'happy-dom',
          isolate: false,
          include: DOM_SHARED_TEST_FILES,
          // Install IDBKeyRange before Dexie and the file's broadcast bus before storage.
          setupFiles: ['./vitest.idbKeyRange.ts', './vitest.broadcastChannel.ts', './vitest.setup.ts'],
          sequence: { setupFiles: 'list' },
          server: {
            deps: {
              inline: ['@panzoom/panzoom'],
            },
          },
        },
      },
      {
        extends: true,
        test: {
          name: 'dom',
          // happy-dom builds a DOM ~2.7x faster than jsdom. Tooltip.tsx treats
          // empty computed overflow values as non-clipping so happy-dom's empty
          // default matches browser/jsdom 'visible'. Tests that genuinely require
          // jsdom-specific APIs (e.g. jsdom.reconfigure) opt in with
          // `// @vitest-environment jsdom`.
          environment: 'happy-dom',
          exclude: [
            ...NODE_TEST_FILES,
            ...TIMEZONE_TEST_FILES,
            ...DOM_SHARED_TEST_FILES,
          ],
          // Install IDBKeyRange before Dexie and the file's broadcast bus before storage.
          setupFiles: ['./vitest.idbKeyRange.ts', './vitest.broadcastChannel.ts', './vitest.setup.ts'],
          sequence: { setupFiles: 'list' },
          // @panzoom/panzoom@4.6.2 declares "type": "module" alongside a UMD "main"
          // (dist/panzoom.js) and an ESM "module" (dist/panzoom.es.js) with no
          // "exports" map. Inlining lets Vite resolve its ESM "module" entry just
          // as dev and production builds do.
          server: {
            deps: {
              inline: ['@panzoom/panzoom'],
            },
          },
        },
      },
    ],
  },
})
