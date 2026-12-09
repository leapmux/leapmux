import { appendFileSync, existsSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import {
  APPLE_TOUCH_ICON,
  createTaskCacheFixtures,
  productionTaskfile,
  run,
  runWithEnv,
  SITE_MERMAID_BUNDLE,
  SITE_MERMAID_SOURCE,
  SQUARE_ICON,
  write,
} from './task-cache-test-support.mjs'

const { fixture, cleanup } = createTaskCacheFixtures()
afterEach(cleanup)

// The site task reads the newest releases before each build. That task has no sources, so it
// runs each time, and the site itself stays up to date while the releases stay the same.
const MANIFEST = 'generate-site-release-manifest'
const FIRST_SITE_BUILD = [
  MANIFEST,
  'install-frontend-deps',
  'generate-frontend-icons',
  'prepare-site-diagrams',
  'validate-json',
  'install-site-deps',
  'site',
]

function expectFirstSiteBuild(dir, extraEnv = {}) {
  const executed = runWithEnv(dir, extraEnv, 'site')
  // Manifest, icon generation, and diagram preparation are independent dependencies of the site.
  expect(executed.toSorted()).toEqual(FIRST_SITE_BUILD.toSorted())
  expect(executed.indexOf('install-frontend-deps')).toBeLessThan(executed.indexOf('generate-frontend-icons'))
  expect(executed.indexOf('generate-frontend-icons')).toBeLessThan(executed.indexOf('site'))
  expect(executed.indexOf('install-frontend-deps')).toBeLessThan(executed.indexOf('prepare-site-diagrams'))
  expect(executed.indexOf('prepare-site-diagrams')).toBeLessThan(executed.indexOf('site'))
  expect(executed.indexOf(MANIFEST)).toBeLessThan(executed.indexOf('site'))
}

describe('task build cache site', () => {
  it('propagates site Mermaid widget edits to prepare-site-diagrams and site without rebuilding build-frontend', () => {
    const dir = fixture()
    expectFirstSiteBuild(dir)
    run(dir, 'build-frontend')
    expect(run(dir, 'build-frontend')).toEqual([])

    const bundle = join(dir, SITE_MERMAID_BUNDLE)
    const before = readFileSync(bundle, 'utf8')
    appendFileSync(join(dir, SITE_MERMAID_SOURCE), '\n// updated widget\n')

    const executed = run(dir, 'site')
    expect(executed.toSorted()).toEqual([MANIFEST, 'prepare-site-diagrams', 'site'].toSorted())
    expect(executed.indexOf('prepare-site-diagrams')).toBeLessThan(executed.indexOf('site'))
    expect(readFileSync(bundle, 'utf8')).not.toBe(before)
    expect(run(dir, 'build-frontend')).toEqual([])
    expect(run(dir, 'site')).toEqual([MANIFEST])
  })

  it('repairs a missing generated Mermaid bundle without rebuilding site when its bytes match', () => {
    const dir = fixture()
    expectFirstSiteBuild(dir)
    const bundle = join(dir, SITE_MERMAID_BUNDLE)
    const before = readFileSync(bundle, 'utf8')
    rmSync(bundle)

    expect(run(dir, 'site').toSorted()).toEqual([MANIFEST, 'prepare-site-diagrams'].toSorted())
    expect(readFileSync(bundle, 'utf8')).toBe(before)
  })

  it('ignores test-only edits under frontend/src/site for prepare-site-diagrams and site', () => {
    const dir = fixture()
    expectFirstSiteBuild(dir)
    write(dir, 'frontend/src/site/mermaidCard.test.ts', 'test change')
    expect(run(dir, 'site')).toEqual([MANIFEST])
  })

  it('invalidates prepare-site-diagrams and site on clipboardCore.ts edits even with identical diagram bytes, and invalidates prepare-site-diagrams on rovingFocus.ts and shallowEqual.ts edits', () => {
    const dir = fixture()
    write(dir, 'frontend/src/lib/clipboardCore.ts', 'export const copy = 1\n')
    write(dir, 'frontend/src/lib/rovingFocus.ts', 'export const focus = 1\n')
    write(dir, 'frontend/src/lib/shallowEqual.ts', 'export const equal = 1\n')
    expectFirstSiteBuild(dir)
    expect(run(dir, 'site')).toEqual([MANIFEST])

    // Editing clipboardCore.ts leaves fixture prepare-site-diagrams bytes identical, yet both prepare-site-diagrams and site must run.
    const bundle = join(dir, SITE_MERMAID_BUNDLE)
    const bundleBefore = readFileSync(bundle, 'utf8')
    write(dir, 'frontend/src/lib/clipboardCore.ts', 'export const copy = 2\n')
    const afterClipboard = run(dir, 'site')
    expect(afterClipboard.toSorted()).toEqual([MANIFEST, 'prepare-site-diagrams', 'site'].toSorted())
    expect(afterClipboard.indexOf('prepare-site-diagrams')).toBeLessThan(afterClipboard.indexOf('site'))
    expect(readFileSync(bundle, 'utf8')).toBe(bundleBefore)
    expect(run(dir, 'site')).toEqual([MANIFEST])

    // Editing rovingFocus.ts invalidates prepare-site-diagrams.
    write(dir, 'frontend/src/lib/rovingFocus.ts', 'export const focus = 2\n')
    expect(run(dir, 'site').toSorted()).toEqual([MANIFEST, 'prepare-site-diagrams'].toSorted())
    expect(run(dir, 'site')).toEqual([MANIFEST])

    // Editing shallowEqual.ts invalidates prepare-site-diagrams.
    write(dir, 'frontend/src/lib/shallowEqual.ts', 'export const equal = 2\n')
    expect(run(dir, 'site').toSorted()).toEqual([MANIFEST, 'prepare-site-diagrams'].toSorted())
    expect(run(dir, 'site')).toEqual([MANIFEST])
  })

  it('removes only the four generated site directories via clean-site, keeps tracked siblings, and invalidates the next task site', () => {
    expect(productionTaskfile.tasks.clean.cmds).toContainEqual({ task: 'clean-site' })

    const dir = fixture()
    const trackedSiblings = [
      'site/assets/css/custom.css',
      'site/assets/js/site-media.js',
      'site/data/home.yaml',
      'site/content/docs/page.md',
    ]
    for (const file of trackedSiblings)
      write(dir, file, `tracked:${file}`)

    // Run the real clean-site commands from production Taskfile.yaml inside the fixture.
    // Patch Taskfile.yaml and write tracked siblings BEFORE the first build so clean-site
    // itself — not the sibling edits — is what invalidates prepare-site-diagrams and site.
    const taskfilePath = join(dir, 'Taskfile.yaml')
    const config = Bun.YAML.parse(readFileSync(taskfilePath, 'utf8'))
    config.tasks['clean-site'].cmds = productionTaskfile.tasks['clean-site'].cmds
    writeFileSync(taskfilePath, Bun.YAML.stringify(config))

    expectFirstSiteBuild(dir)
    expect(run(dir, 'site')).toEqual([MANIFEST])

    run(dir, 'clean-site')

    for (const removed of [
      'site/public',
      'site/assets/js/generated',
      'site/assets/css/generated',
      'site/data/generated',
    ])
      expect(existsSync(join(dir, removed)), removed).toBe(false)

    for (const file of trackedSiblings)
      expect(readFileSync(join(dir, file), 'utf8'), file).toBe(`tracked:${file}`)

    // With .task/ still intact, task site must rebuild both prepare-site-diagrams and site.
    const rebuilt = run(dir, 'site')
    expect(rebuilt).toContain('prepare-site-diagrams')
    expect(rebuilt).toContain('site')
    expect(rebuilt.indexOf('prepare-site-diagrams')).toBeLessThan(rebuilt.indexOf('site'))
  })

  it('rebuilds the site when the source of the Apple touch icon changes', () => {
    const dir = fixture()
    expectFirstSiteBuild(dir)
    const icon = join(dir, APPLE_TOUCH_ICON)
    const before = readFileSync(icon, 'utf8')
    appendFileSync(join(dir, SQUARE_ICON), 'changed icon')

    const executed = run(dir, 'site')
    expect(executed.toSorted()).toEqual([MANIFEST, 'generate-frontend-icons', 'site'].toSorted())
    expect(executed.indexOf('generate-frontend-icons')).toBeLessThan(executed.indexOf('site'))
    expect(readFileSync(icon, 'utf8')).not.toBe(before)
    expect(run(dir, 'site')).toEqual([MANIFEST])
  })

  it('repairs a missing Apple touch icon without rebuilding the site when its bytes match', () => {
    const dir = fixture()
    expectFirstSiteBuild(dir)
    const icon = join(dir, APPLE_TOUCH_ICON)
    const before = readFileSync(icon, 'utf8')
    rmSync(icon)

    expect(run(dir, 'site').toSorted()).toEqual([MANIFEST, 'generate-frontend-icons'].toSorted())
    expect(readFileSync(icon, 'utf8')).toBe(before)
  })

  it('rebuilds the site after its Hugo environment changes', () => {
    const dir = fixture()
    const first = { HUGO_BASEURL: 'https://first.example/' }
    const second = { HUGO_BASEURL: 'https://second.example/' }
    expectFirstSiteBuild(dir, first)
    expect(runWithEnv(dir, first, 'site')).toEqual([MANIFEST])
    expect(runWithEnv(dir, second, 'site')).toEqual([MANIFEST, 'site'])
    expect(runWithEnv(dir, second, 'site')).toEqual([MANIFEST])
  })

  it('rebuilds the site and validates a changed provider matrix', () => {
    const dir = fixture()
    expectFirstSiteBuild(dir)
    expect(run(dir, 'site')).toEqual([MANIFEST])
    write(dir, 'frontend/tests/e2e/feature-matrix/checklist.json', '{"changed":true}')
    expect(run(dir, 'site')).toEqual([MANIFEST, 'validate-json', 'site'])
    expect(run(dir, 'site')).toEqual([MANIFEST])
  })

  it('rebuilds the site when the provider roster contract changes', () => {
    const dir = fixture()
    expectFirstSiteBuild(dir)
    expect(run(dir, 'site')).toEqual([MANIFEST])
    write(dir, 'contracts/providers.json', '{"changed":true}')
    expect(run(dir, 'site')).toEqual([MANIFEST, 'validate-json', 'site'])
    expect(run(dir, 'site')).toEqual([MANIFEST])
  })

  it('rebuilds the site when a new release changes the manifest, and not while the releases stay the same', () => {
    const dir = fixture()
    const first = { FIXTURE_RELEASE: 'prerelease-20261129-005600' }
    const second = { FIXTURE_RELEASE: 'prerelease-20261130-091500' }
    expectFirstSiteBuild(dir, first)
    // The manifest task writes the same bytes again, so the site keeps its build.
    expect(runWithEnv(dir, first, 'site')).toEqual([MANIFEST])
    expect(runWithEnv(dir, first, 'site')).toEqual([MANIFEST])
    // The download links of the built site would now lead to an older release.
    expect(runWithEnv(dir, second, 'site')).toEqual([MANIFEST, 'site'])
    expect(runWithEnv(dir, second, 'site')).toEqual([MANIFEST])
  })
})
