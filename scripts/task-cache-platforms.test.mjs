import { existsSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { createTaskCacheFixtures, platformOutputs, platforms, run, useGoCommandRecipes, write } from './task-cache-test-support.mjs'

const { fixture, cleanup } = createTaskCacheFixtures()
afterEach(cleanup)

describe('task build cache platforms', () => {
  it.each(platforms)('reuses a complete $os/$arch build without other platforms\' files', (platform) => {
    const dir = fixture(platform)
    useGoCommandRecipes(dir, platform)
    const first = run(dir, 'build')
    expect(first).toContain(`build-desktop-${platform.os}`)
    for (const other of ['darwin', 'linux', 'windows'].filter(os => os !== platform.os))
      expect(first).not.toContain(`build-desktop-${other}`)
    expect(first.includes('prepare-dmg-tools')).toBe(platform.os === 'darwin')
    expect(existsSync(join(dir, platform.os === 'windows'
      ? 'leapmux'
      : 'leapmux.exe'))).toBe(false)
    for (const optional of [
      'frontend/.npmrc',
      'frontend/bunfig.toml',
      'desktop/rust/rust-toolchain.toml',
      '.cargo/config.toml',
    ])
      expect(existsSync(join(dir, optional))).toBe(false)
    expect(run(dir, 'build')).toEqual([])
  })

  it.each(platforms)('repairs each missing $os/$arch artifact and then returns to a cached build', (platform) => {
    const dir = fixture(platform)
    useGoCommandRecipes(dir, platform)
    const { sidecar, bundle } = platformOutputs(platform)
    run(dir, 'build')
    const artifacts = [
      {
        path: platform.os === 'windows'
          ? 'leapmux.exe'
          : 'leapmux',
        task: 'build-backend',
      },
      { path: `desktop/go/bin/${sidecar}`, task: 'build-desktop-sidecar' },
      ...bundle.map(path => ({ path, task: `build-desktop-${platform.os}` })),
    ]
    for (const { path, task } of artifacts) {
      rmSync(join(dir, path))
      expect(run(dir, 'build'), path).toContain(task)
      expect(existsSync(join(dir, path))).toBe(true)
      expect(run(dir, 'build'), path).toEqual([])
    }
  })

  it.each(platforms)('keeps build-desktop-$os cached when only Go test files change', (platform) => {
    const dir = fixture(platform)
    useGoCommandRecipes(dir, platform)
    expect(run(dir, 'build')).toContain(`build-desktop-${platform.os}`)
    expect(run(dir, 'build')).toEqual([])
    write(dir, 'backend/main_test.go', 'backend test edit')
    write(dir, 'desktop/go/main_test.go', 'desktop test edit')
    expect(run(dir, 'build')).toEqual([])
  })
})
