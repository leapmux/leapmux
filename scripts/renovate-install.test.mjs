import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { describe, expect, it } from 'bun:test'

const renovateRoot = resolve(import.meta.dirname, '../.github/renovate')

// The libc++ headers of the macOS SDK print "The selected platform is no longer
// supported by libc++." for every file that is compiled for a deployment target
// below this version (`usr/include/c++/v1/__configuration/availability.h`).
const LIBCXX_OLDEST_MACOS = '11.0'

/** Return each MACOSX_DEPLOYMENT_TARGET value that a gyp file sets outside a `#` comment line. */
function macosDeploymentTargets(gyp) {
  const code = gyp.split('\n').filter(line => !line.trimStart().startsWith('#')).join('\n')
  return Array.from(code.matchAll(/["']MACOSX_DEPLOYMENT_TARGET["']\s*:\s*["']([^"']*)["']/g), match => match[1])
}

/** Compare two dotted numeric versions. A missing part counts as 0, so `11` equals `11.0`. */
function compareDottedVersions(left, right) {
  const leftParts = left.split('.').map(Number)
  const rightParts = right.split('.').map(Number)
  for (let index = 0; index < Math.max(leftParts.length, rightParts.length); index++) {
    const difference = (leftParts[index] ?? 0) - (rightParts[index] ?? 0)
    if (difference !== 0)
      return Math.sign(difference)
  }
  return 0
}

describe('renovate dependency installation', () => {
  it('keys every patch file and applies each patch to the installed version', () => {
    const patched = JSON.parse(readFileSync(join(renovateRoot, 'package.json'), 'utf8')).patchedDependencies ?? {}

    // Bun applies only a patch that a key points at, so a patch file without a key is never applied.
    const patchDir = join(renovateRoot, 'patches')
    const patchFiles = existsSync(patchDir)
      ? readdirSync(patchDir).filter(name => name.endsWith('.patch')).map(name => `patches/${name}`)
      : []
    expect(
      patchFiles.sort(),
      'every .github/renovate/patches/*.patch file must have a key in package.json patchedDependencies, and every key must point at a file there',
    ).toEqual(Object.values(patched).sort())

    // A key gives an exact `name@version`. When the installed version moves past the key,
    // Bun 1.4.5 prints a warning, skips the patch, and still exits with 0, even with
    // --frozen-lockfile. A Renovate update of `renovate` can move a transitive dependency
    // this way.
    for (const [key, patch] of Object.entries(patched)) {
      const at = key.lastIndexOf('@')
      expect(at, `patchedDependencies key ${key} must have the form name@version`).toBeGreaterThan(0)
      const name = key.slice(0, at)
      const wanted = key.slice(at + 1)
      const manifest = join(renovateRoot, 'node_modules', name, 'package.json')
      expect(existsSync(manifest), `patchedDependencies gives ${name}, which is not installed in .github/renovate/node_modules`).toBe(true)
      const installed = JSON.parse(readFileSync(manifest, 'utf8')).version
      expect(
        installed,
        `patchedDependencies has the key ${key}, but ${name} ${installed} is installed, so Bun skips ${patch}. `
        + 'Update the patch for the installed version, rename it, and change its key.',
      ).toBe(wanted)
    }
  })

  it('compiles RE2 for a macOS version that the libc++ of the SDK supports', () => {
    // build-renovate-re2 compiles this package directory. A target that its binding.gyp does
    // not set comes from Node's common.gypi, which gives the oldest macOS that Node runs on.
    const gyp = readFileSync(join(renovateRoot, 'node_modules/re2/binding.gyp'), 'utf8')
    for (const target of macosDeploymentTargets(gyp)) {
      expect(target).toMatch(/^\d+(?:\.\d+)*$/)
      expect(
        compareDottedVersions(target, LIBCXX_OLDEST_MACOS),
        `re2's binding.gyp sets MACOSX_DEPLOYMENT_TARGET ${target}, which is below macOS ${LIBCXX_OLDEST_MACOS}, `
        + 'so libc++ prints a warning for every source file. Remove the setting in .github/renovate/patches/.',
      ).toBeGreaterThanOrEqual(0)
    }
  })
})

describe('macosDeploymentTargets', () => {
  it('reads double-quoted, single-quoted, and multiline settings and skips comment lines', () => {
    const gyp = [
      '{',
      '  "xcode_settings": {',
      '    # "MACOSX_DEPLOYMENT_TARGET": "10.9",',
      '    "MACOSX_DEPLOYMENT_TARGET": "10.15",',
      '  },',
      '  \'xcode_settings\': { \'MACOSX_DEPLOYMENT_TARGET\': \'11\' },',
      '  "xcode_settings": { "MACOSX_DEPLOYMENT_TARGET":',
      '    "13.5" },',
      '}',
    ].join('\n')

    expect(macosDeploymentTargets(gyp)).toEqual(['10.15', '11', '13.5'])
  })

  it('returns no value for a gyp file without the setting', () => {
    expect(macosDeploymentTargets('{ "xcode_settings": { "CLANG_CXX_LIBRARY": "libc++" } }')).toEqual([])
    expect(macosDeploymentTargets('')).toEqual([])
  })
})

describe('compareDottedVersions', () => {
  it('orders versions by each numeric part', () => {
    expect(compareDottedVersions('10.15', '11.0')).toBe(-1)
    expect(compareDottedVersions('13.5', '11.0')).toBe(1)
    expect(compareDottedVersions('11.0', '11.0')).toBe(0)
    expect(compareDottedVersions('10.15', '10.9')).toBe(1)
  })

  it('treats a missing part as zero', () => {
    expect(compareDottedVersions('11', '11.0')).toBe(0)
    expect(compareDottedVersions('11.0.1', '11')).toBe(1)
  })
})
