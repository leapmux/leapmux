import { execFileSync } from 'node:child_process'
import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { dirname, join, resolve } from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

import { installedCopies } from '~/test-support/installedCopies'

// Every entry in package.json's `overrides` is there to collapse a package to
// one installed copy, and each one breaks differently when it doesn't. Nothing
// else fails when an entry is dropped -- not until two versions happen to
// diverge, at which point the error names only the symptom.
//
// Listed explicitly rather than derived from `Object.keys(overrides)`: an
// override declares a version spec, so a future floor bump or CVE pin would
// silently acquire a copy-count assertion nobody meant to make, and would get a
// generic failure message where these can each prescribe the actual remedy.
const SINGLETONS = [
  {
    name: '@types/hast',
    // The markdown pipeline threads one hast tree through packages that each
    // depend on `@types/hast` under their own range: remark-rehype and
    // mdast-util-to-hast build it, rehype-stringify and hast-util-to-html
    // serialize it, and `@pierre/diffs` consumes HAST elements too. Two copies
    // declare structurally DIFFERENT `Root` types (3.0.5 replaced the loose
    // `Properties` record with per-attribute types), and `tsc` rejects passing
    // one pipeline's tree to another with a wall of "Root is not assignable to
    // Root". One dependency asking for `^3.0.5` while others asked for `^3.0.0`
    // was enough to make bun nest a second copy.
    why: 'the markdown pipeline\'s Root types will not be assignable to each other',
    remedy: 'Restore the `overrides["@types/hast"]` entry in package.json and re-run `bun install --force`',
  },
  {
    name: 'vite',
    // @vanilla-extract/compiler evaluates `.css.ts` files through vite-node
    // 3.2.4, which declares `vite: ^5.0.0 || ^6.0.0 || ^7.0.0-0` while the
    // root is on 8.x, so without the override bun nests a second Vite. The
    // compiler then loads vite.config.ts and evaluates every `.css.ts` file
    // with Vite 7, while the build and the dev server run Vite 8.
    why: 'the vanilla-extract compiler would evaluate .css.ts files with a different Vite than the build',
    remedy: 'Restore the `overrides["vite"]` entry in package.json and re-run `bun install --force`',
  },
]

const frontendRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..', '..')

describe('singleton installs', () => {
  for (const { name, why, remedy } of SINGLETONS) {
    it(`resolves ${name} to exactly one copy`, () => {
      const copies = installedCopies(name)

      // `toHaveLength(1)` fails in both directions, and the two mean opposite
      // things. At zero the "restore the override" remedy is actively wrong --
      // the override is still there; the package is gone, or the walker cannot
      // see the install layout -- so say that instead of sending the reader to
      // re-add something that is already present.
      expect(
        copies,
        copies.length === 0
          ? `No ${name} install found at all. Either it left the dependency tree (drop the overrides entry and this guard), or node_modules is not installed / not in a hoisted layout the walker understands.`
          : `Multiple ${name} installs -- ${why}. ${remedy}:\n  ${copies.join('\n  ')}`,
      ).toHaveLength(1)
    })
  }

  it('keeps an override entry for every package guarded here', () => {
    // The guards above only hold while the overrides that produce them exist.
    // Without this, deleting an override and its guard together would look
    // like a clean removal rather than the regression it is.
    const overrides = JSON.parse(readFileSync(join(frontendRoot, 'package.json'), 'utf-8')).overrides ?? {}

    for (const { name } of SINGLETONS) {
      expect(overrides, `package.json overrides no longer pins ${name}`).toHaveProperty([name])
    }
  })

  it('keys every patch file and applies each patch to the version installed', () => {
    // `patchedDependencies` keys on an exact `name@version`. When the resolved
    // version moves past the key, bun applies nothing and only prints a
    // warning -- verified against bun 1.4.5: a patch keyed at 1.27.1 against a
    // resolved 1.27.2 installs with exit 0, even with --frozen-lockfile, and
    // the patch is absent. Pin a patched dependency exactly; this catches the
    // other direction -- a deliberate bump that forgets to re-key the patch.
    const pkg = JSON.parse(readFileSync(join(frontendRoot, 'package.json'), 'utf-8'))
    const patched: Record<string, string> = pkg.patchedDependencies ?? {}

    // bun applies only a patch that a key points at, so a patch file with no
    // key is just as silently absent. This also keeps the test meaningful
    // while no dependency needs a patch.
    const patchDir = join(frontendRoot, 'patches')
    const patchFiles = existsSync(patchDir)
      ? readdirSync(patchDir).filter(name => name.endsWith('.patch')).map(name => `patches/${name}`)
      : []
    expect(
      [...patchFiles].sort(),
      'every frontend/patches/*.patch file must be keyed in package.json patchedDependencies, and every key must point at a file there',
    ).toEqual(Object.values(patched).sort())

    for (const key of Object.keys(patched)) {
      const at = key.lastIndexOf('@')
      const name = key.slice(0, at)
      const wanted = key.slice(at + 1)
      const [dir] = installedCopies(name)

      expect(dir, `patchedDependencies names ${name}, which is not installed`).toBeTruthy()
      // Narrowing only: the expect above has already failed the test by here.
      if (dir === undefined)
        continue

      const installed = JSON.parse(readFileSync(join(dir, 'package.json'), 'utf-8')).version
      expect(
        installed,
        `patchedDependencies is keyed at ${key} but ${name} resolved to ${installed}, `
        + `so bun skips ${patched[key]}. Re-key the patch and re-pin the dependency.`,
      ).toBe(wanted)
    }
  })
})

describe('serialization installs', () => {
  for (const consumer of ['solid-js', '@solidjs/start']) {
    for (const mode of ['development', 'production']) {
      it(`round-trips web values through ${consumer} in ${mode}`, () => {
        const require = createRequire(import.meta.url)
        // Resolve from each consumer. Solid and SolidStart can install different
        // Seroval versions, and each plugin must load its own compatible peer.
        const consumerEntry = require.resolve(consumer)
        execFileSync(process.execPath, [
          `--conditions=${mode}`,
          '--conditions=browser',
          '--input-type=module',
          '--eval',
          `
            import assert from 'node:assert/strict';
            import { createRequire } from 'node:module';
            const require = createRequire(process.argv[1]);
            const { toJSON, fromJSON } = require('seroval');
            const { HeadersPlugin } = require('seroval-plugins/web');
            const plugins = [HeadersPlugin];
            const value = {
              headers: new Headers({ 'x-test': 'serialized' }),
              empty: '', zero: 0, negative: -1,
              large: Number.MAX_SAFE_INTEGER, absent: undefined, nil: null,
            };
            value.self = value;
            const restored = fromJSON(toJSON(value, { plugins }), { plugins });
            assert.deepEqual([...restored.headers], [['x-test', 'serialized']]);
            assert.equal(restored.self, restored);
            for (const key of ['empty', 'zero', 'negative', 'large', 'absent', 'nil']) {
              assert.ok(Object.hasOwn(restored, key));
              assert.equal(restored[key], value[key]);
            }
          `,
          consumerEntry,
        ], { stdio: 'pipe' })
      })
    }
  }
})
