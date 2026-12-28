import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import { afterLineIndent } from '~/lib/regexp'
import { collectE2EFiles, e2eRoot } from '~/test-support/e2eFiles'
import { stripCommentLines } from '~/test-support/sourceScan'
import { collectFiles, frontendRoot, posixRelative } from '~/test-support/sourceTree'
import { isAllowedE2ESpecPath, isPlaywrightSpec, isUnitTest, providerSpecDependencies, siblingModulePath } from '~/test-support/testFileNaming'
import { DOM_SHARED_TEST_FILES, NODE_SHARED_TEST_FILES, NODE_TEST_FILES, TIMEZONE_TEST_FILES } from '../../vitest.node'

// Repo layout guard: the file EXTENSION decides which runner collects a test,
// everywhere in the repo. `.spec.ts` is Playwright, `.test.ts` is vitest.
//
// The rule exists because the previous split was by DIRECTORY: vitest excluded
// `tests/e2e/**` wholesale, and Playwright's default `testMatch` took every
// `*.spec.ts` AND `*.test.ts` under it. A unit test beside the helper it tests
// therefore landed in the E2E suite, inside a browser worker with a whole
// `leapmux dev` instance behind it, where vitest's API does not exist. The two
// unit tests that needed a home were written into `src/test-support/` instead,
// reaching back across the tree with a relative import.
//
// Now the extension decides, and the two runners cannot both claim a file --
// or both skip one. Four cases below, one for each way back into that hole:
// a spec that strays out of `tests/e2e/`, a `.test.ts` under `tests/e2e/` that
// identifies no module it tests (a mistyped E2E spec, which vitest now collects and
// Playwright ignores), a runner config that stops enforcing its half, and a
// `NODE_TEST_FILES` entry that identifies a file no longer there.

const srcRoot = join(frontendRoot, 'src')

/** Every co-located unit test under `tests/e2e/`, as an absolute path. */
function collectE2EUnitTests(): string[] {
  return collectE2EFiles().filter(isUnitTest)
}

describe('test file naming', () => {
  it('keeps browser specs at the root or directly inside a known provider directory', () => {
    const checklist = JSON.parse(readFileSync(join(e2eRoot, 'feature-matrix/checklist.json'), 'utf8')) as {
      providerGroups: Array<Array<{ id: string }>>
    }
    const providers = new Set(checklist.providerGroups.flat().map(provider => provider.id))
    expect(providers.size).toBeGreaterThan(0)
    const misplaced = collectE2EFiles()
      .filter(isPlaywrightSpec)
      .map(file => posixRelative(e2eRoot, file))
      .filter(file => !isAllowedE2ESpecPath(file, providers))
    expect(misplaced, 'Generic browser specs belong at the root. Provider specs belong directly inside their provider directory.').toEqual([])
  })

  it('keeps direct provider scenarios and fixtures out of generic root specs', () => {
    const checklist = JSON.parse(readFileSync(join(e2eRoot, 'feature-matrix/checklist.json'), 'utf8')) as { providerGroups: Array<Array<{ id: string }>> }
    const providers = new Set(checklist.providerGroups.flat().map(provider => provider.id))
    const rootFiles = collectE2EFiles().filter(file => !posixRelative(e2eRoot, file).includes('/'))
    const fixtures = new Set(rootFiles
      .filter(file => file.endsWith('-fixtures.ts') && providerSpecDependencies(readFileSync(file, 'utf8'), providers, new Set()).length > 0)
      .map(file => `./${posixRelative(e2eRoot, file).replace(/\.ts$/, '')}`))
    expect(fixtures.size).toBe(providers.size)
    const misplaced = rootFiles.filter(isPlaywrightSpec).flatMap(file =>
      providerSpecDependencies(readFileSync(file, 'utf8'), providers, fixtures)
        .map(dependency => `${posixRelative(e2eRoot, file)}: ${dependency}`),
    )
    expect(misplaced, 'Move each native scenario into its provider directory or remove the concrete dependency from a generic test.').toEqual([])
  })

  it('keeps every .spec file under tests/e2e, where Playwright collects it', () => {
    const strays = collectFiles(srcRoot, { matches: isPlaywrightSpec })
      .map(file => posixRelative(frontendRoot, file))

    expect(
      strays,
      'A `.spec` file declares itself a Playwright spec, but `testDir` is `tests/e2e`, so '
      + 'Playwright never sees these. Rename them to `.test.ts` (vitest) or move them '
      + `under tests/e2e/:\n  ${strays.join('\n  ')}`,
    ).toEqual([])
  })

  it('co-locates every .test.ts under tests/e2e with the module it tests', () => {
    // `mail.test.ts` must sit beside `mail.ts`. A file that identifies no sibling is
    // almost always a spec whose author typed `.test.ts`: vitest would collect
    // it, its Playwright fixtures would be undefined, and Playwright itself
    // would never run it.
    const orphans = collectE2EUnitTests()
      .filter(file => !existsSync(siblingModulePath(file)))
      .map(file => posixRelative(frontendRoot, file))

    expect(
      orphans,
      'A `.test.ts` under tests/e2e/ is a vitest unit test, and it must sit beside the '
      + 'module it tests. If you meant to write an E2E spec, rename it to `.spec.ts`:'
      + `\n  ${orphans.join('\n  ')}`,
    ).toEqual([])
  })

  it('pins both runner configs to the extension rule', () => {
    // Without this case the guard above still passes when someone widens the
    // vitest exclude back to `tests/e2e/**`: the co-located tests stay exactly
    // where they belong and stop running, silently, which is the failure the
    // whole rule exists to remove.
    const vitestConfig = readFileSync(join(frontendRoot, 'vitest.config.ts'), 'utf8')
    const playwrightConfig = readFileSync(join(frontendRoot, 'playwright.config.ts'), 'utf8')

    expect(
      vitestConfig,
      'vitest must exclude the Playwright specs BY NAME. Excluding `tests/e2e/**` also '
      + 'drops the unit tests co-located with the helpers, and nothing else runs them.',
    ).toContain('\'tests/e2e/**/*.spec.ts\'')
    expect(
      vitestConfig,
      'The whole-directory pattern is back in vitest.config.ts. If it is only quoted '
      + 'inside a comment, re-word the comment: this case reads the file as text and '
      + 'cannot tell a comment from the exclude list.',
    ).not.toContain('\'tests/e2e/**\'')

    expect(
      playwrightConfig,
      'Playwright must be pinned to `.spec.ts`. Its default `testMatch` also takes '
      + '`*.test.ts`, which drags the vitest unit tests into a browser worker.',
    ).toContain('testMatch: \'**/*.spec.ts\'')
  })

  it('gives no two files one name with the extensions .ts and .tsx', () => {
    // TypeScript takes the `.ts` file of such a pair and drops the `.tsx` file from the
    // project without a message. Then `tsc` reports no error in it, and the type-aware lint
    // sees `any` for each of its imports. Vitest still runs it, so nothing else shows.
    const pairs = ['src', 'scripts', 'tests/e2e']
      .flatMap(directory => collectFiles(join(frontendRoot, directory), { matches: name => name.endsWith('.tsx') }))
      .filter(file => existsSync(file.replace(/\.tsx$/, '.ts')))
      .map(file => posixRelative(frontendRoot, file))

    expect(pairs, 'Rename one file of each pair. A test of the rendering ends with `Rendering.test.tsx`.').toEqual([])
  })

  /**
   * Every `NODE_TEST_FILES` entry identifies a file that exists.
   *
   * The list is the node project's `include` AND the dom project's `exclude`
   * (`vitest.config.ts`), so an entry that identifies nothing is invisible: the test
   * it meant to place keeps running under jsdom, passing, just slower. Five entries
   * rotted that way: two pointed at a module a rename moved, and three pointed at a
   * file that no longer exists. Nothing reported it, because a stale entry cannot fail.
   */
  it('points every node-project entry at a file that exists', () => {
    const stale = NODE_TEST_FILES.filter(entry => !existsSync(join(frontendRoot, entry)))
    expect(
      stale,
      'A `NODE_TEST_FILES` entry that identifies no file silently leaves its test in the '
      + 'jsdom project. Repoint the entry at the module\'s new path, or delete it.',
    ).toEqual([])
  })

  it('lists each test once in its explicit environment', () => {
    for (const entries of [NODE_TEST_FILES, TIMEZONE_TEST_FILES, DOM_SHARED_TEST_FILES])
      expect(new Set(entries).size).toBe(entries.length)
    expect(DOM_SHARED_TEST_FILES.filter(entry => !existsSync(join(frontendRoot, entry)))).toEqual([])
    expect(DOM_SHARED_TEST_FILES.filter(entry => NODE_TEST_FILES.includes(entry) || TIMEZONE_TEST_FILES.includes(entry))).toEqual([])
  })

  /**
   * Every `TIMEZONE_TEST_FILES` entry identifies a file that exists, and no
   * file sits in both lists. An entry that identifies nothing leaves its test
   * in the jsdom project, which runs in the host's timezone, so a test that
   * needs the pinned timezone passes on one host and fails on another.
   */
  it('points every timezone-project entry at a file that only that project runs', () => {
    const stale = TIMEZONE_TEST_FILES.filter(entry => !existsSync(join(frontendRoot, entry)))
    expect(
      stale,
      'A `TIMEZONE_TEST_FILES` entry that identifies no file leaves its test in the '
      + 'jsdom project, outside the pinned timezone. Repoint the entry, or delete it.',
    ).toEqual([])
    expect(
      TIMEZONE_TEST_FILES.filter(entry => NODE_TEST_FILES.includes(entry)),
      'A file in both lists runs twice, once in a thread outside the pinned timezone.',
    ).toEqual([])
    expect(TIMEZONE_TEST_FILES.length).toBeGreaterThan(0)
  })

  /**
   * The shared projects run many files in one module graph (`isolate: false`), so a
   * module mock of one file replaces the module for each file that the same worker runs
   * after it. The later file then fails, and only for some worker assignments.
   */
  it('keeps each file that mocks a module out of the projects that share one module graph', () => {
    const moduleMock = afterLineIndent(/(?:await )?vi\.(?:mock|doMock|resetModules)\(/)
    const mocking = NODE_SHARED_TEST_FILES.concat(DOM_SHARED_TEST_FILES)
      .filter(entry => moduleMock.test(readFileSync(join(frontendRoot, entry), 'utf8')))
    expect(
      mocking,
      'Move a node test to `NODE_ISOLATED_TEST_FILES`. Delete the entry of a DOM test, so that the isolated `dom` project runs it.',
    ).toEqual([])
  })

  // The storage module opens its channel once. In a shared worker it keeps
  // the first file's channel, while each subsequent file gets a new one.
  it('isolates DOM tests that open a peer channel for browser storage', () => {
    const peer = /\bnew\s+BroadcastChannel\(\s*['"]leapmux:browser-storage['"]/
    const shared = DOM_SHARED_TEST_FILES.filter(entry =>
      peer.test(stripCommentLines(readFileSync(join(frontendRoot, entry), 'utf8'))),
    )
    expect(shared, 'Remove these files from DOM_SHARED_TEST_FILES so their peers can reach the storage channel.').toEqual([])
  })

  it('finds the files it judges, so no case above passes vacuously', () => {
    expect(NODE_TEST_FILES.length).toBeGreaterThan(100)
    // Both walks return an empty array for a directory that moved, and an
    // empty array satisfies every emptiness assertion above.
    expect(collectFiles(srcRoot, { matches: isUnitTest }).length).toBeGreaterThan(100)
    expect(collectE2EUnitTests().length).toBeGreaterThanOrEqual(2)
  })
})

// The predicates the guard above is built from, against paths rather than
// against the tree. A predicate that answered "fine" for every input would
// leave every case above asserting that an empty list is empty.
describe('isUnitTest', () => {
  it('accepts a .test.ts and a .test.tsx', () => {
    expect(isUnitTest('helpers/mail.test.ts')).toBe(true)
    expect(isUnitTest('components/Button.test.tsx')).toBe(true)
  })

  it('rejects the module under test and a near miss', () => {
    expect(isUnitTest('helpers/mail.ts')).toBe(false)
    expect(isUnitTest('helpers/testing.ts')).toBe(false)
    expect(isUnitTest('helpers/mail.test.ts.bak')).toBe(false)
  })

  it('rejects a Playwright spec, so the two sets never overlap', () => {
    expect(isUnitTest('001-auth.spec.ts')).toBe(false)
  })
})

describe('isPlaywrightSpec', () => {
  it('accepts a .spec.ts and a .spec.tsx', () => {
    expect(isPlaywrightSpec('001-auth.spec.ts')).toBe(true)
    expect(isPlaywrightSpec('001-auth.spec.tsx')).toBe(true)
  })

  it('rejects a unit test and a name that merely contains "spec"', () => {
    expect(isPlaywrightSpec('helpers/mail.test.ts')).toBe(false)
    expect(isPlaywrightSpec('lib/inspector.ts')).toBe(false)
    expect(isPlaywrightSpec('lib/spec.ts')).toBe(false)
  })
})

describe('isAllowedE2ESpecPath', () => {
  const providers = new Set(['claude-code', 'codex'])

  it.each([
    '001-auth.spec.ts',
    'codex/basic-chat.spec.ts',
    'claude-code/basic-chat.spec.ts',
    'codex\\basic-chat.spec.ts',
  ])('accepts %s', (path) => {
    expect(isAllowedE2ESpecPath(path, providers)).toBe(true)
  })

  it.each([
    '',
    '/001-auth.spec.ts',
    './001-auth.spec.ts',
    '../001-auth.spec.ts',
    'helpers/toolImages.spec.ts',
    'unknown/basic-chat.spec.ts',
    'codex/nested/basic-chat.spec.ts',
    'codex//basic-chat.spec.ts',
    'codex/../basic-chat.spec.ts',
    'codex/basic-chat.test.ts',
    'codex/basic-chat.spec.tsx',
  ])('rejects %s', (path) => {
    expect(isAllowedE2ESpecPath(path, providers)).toBe(false)
  })

  it('rejects provider specs when the provider set is empty', () => {
    expect(isAllowedE2ESpecPath('codex/basic-chat.spec.ts', new Set())).toBe(false)
    expect(isAllowedE2ESpecPath('001-auth.spec.ts', new Set())).toBe(true)
  })
})

describe('providerSpecDependencies', () => {
  const providers = new Set(['codex', 'claude-code'])
  const fixtures = new Set(['./codex-fixtures', './claude-fixtures'])

  it('finds provider scenarios and fixtures across static and dynamic imports', () => {
    expect(providerSpecDependencies(`
      import { nativeContext } from './claude-code/scenarios'
      import type { Example } from './codex/scenarios.ts'
      const test = import('./codex-fixtures')
      const other = require('./claude-fixtures.ts')
    `, providers, fixtures)).toEqual([
      './claude-code/scenarios',
      './codex/scenarios.ts',
      './codex-fixtures',
      './claude-fixtures.ts',
    ])
  })

  it('accepts shared fixtures and helpers and ignores comments and ordinary strings', () => {
    expect(providerSpecDependencies(`
      import { test } from './fixtures'
      import { test as processTest } from './process-control-fixtures'
      import { helper } from './helpers/nativeScenario'
      // import { ignored } from './codex/scenarios'
      const example = "import { ignored } from './claude-fixtures'"
    `, providers, fixtures)).toEqual([])
  })
})

describe('siblingModulePath', () => {
  it('drops the .test segment and keeps the extension', () => {
    expect(siblingModulePath('tests/e2e/helpers/mail.test.ts'))
      .toBe('tests/e2e/helpers/mail.ts')
    expect(siblingModulePath('src/components/Button.test.tsx'))
      .toBe('src/components/Button.tsx')
  })

  it('does not answer the path it was given for a unit test', () => {
    // The silent-pass mode this whole module exists to close: an unchanged
    // path exists on disk, so the co-location case would find every orphan
    // "co-located" and could never fail again.
    const test = 'tests/e2e/helpers/mail.test.ts'
    expect(siblingModulePath(test)).not.toBe(test)
  })

  it('rewrites only the end of the path', () => {
    // A directory that carries `.test.` in its name is not the test file.
    expect(siblingModulePath('a/x.test.ts/mail.test.ts')).toBe('a/x.test.ts/mail.ts')
  })

  it('leaves a path that is not a unit test alone', () => {
    expect(siblingModulePath('helpers/mail.ts')).toBe('helpers/mail.ts')
    expect(siblingModulePath('001-auth.spec.ts')).toBe('001-auth.spec.ts')
  })
})
