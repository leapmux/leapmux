import { afterEach, describe, expect, it } from 'bun:test'
import { scratchDirectories, writeFiles } from './test-support.mjs'
import { immutableAssetErrors, verifySecurityTxt } from './verify-site-security.mjs'

describe('verifySecurityTxt', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)
  const NOW = new Date('2026-11-29T05:00:00Z')

  function withSecurityTxt(lines) {
    const publicDir = scratch.create('security-txt')
    writeFiles(publicDir, { '.well-known/security.txt': `${lines.join('\n')}\n` })
    return publicDir
  }
  const fields = (overrides = {}) => Object.entries({
    Contact: 'https://github.com/leapmux/leapmux/security/advisories/new',
    Expires: '2027-05-29T05:00:00Z',
    Canonical: 'https://leapmux.dev/.well-known/security.txt',
    ...overrides,
  }).filter(([, value]) => value !== undefined).map(([name, value]) => `${name}: ${value}`)

  it('accepts a contact, the canonical URL, and an expiry date within one year', () => {
    expect(verifySecurityTxt(withSecurityTxt(fields()), NOW)).toEqual([])
    expect(verifySecurityTxt(withSecurityTxt(fields({ Contact: 'mailto:security@example.com' })), NOW)).toEqual([])
    expect(verifySecurityTxt(withSecurityTxt([
      '# A comment.',
      ...fields(),
      'Preferred-Languages: en',
    ]), NOW)).toEqual([])
  })

  it('rejects a build without the file', () => {
    expect(verifySecurityTxt(scratch.create('security-txt'), NOW)).toEqual(['.well-known/security.txt: missing security contact file'])
  })

  it('rejects a missing or an insecure contact, and a wrong canonical URL', () => {
    expect(verifySecurityTxt(withSecurityTxt(fields({ Contact: undefined })), NOW))
      .toEqual(['.well-known/security.txt: Contact must be an https:// or a mailto: address'])
    expect(verifySecurityTxt(withSecurityTxt(fields({ Contact: 'http://example.com/report' })), NOW))
      .toEqual(['.well-known/security.txt: Contact must be an https:// or a mailto: address'])
    expect(verifySecurityTxt(withSecurityTxt(fields({ Canonical: 'https://leapmux.dev/security.txt' })), NOW))
      .toEqual(['.well-known/security.txt: Canonical must be the URL of this file'])
  })

  it('rejects an expiry date that is absent, malformed, past, or more than one year ahead', () => {
    const expires = value => verifySecurityTxt(withSecurityTxt(fields({ Expires: value })), NOW)
    expect(expires(undefined)).toEqual(['.well-known/security.txt: Expires must be a date'])
    expect(expires('next year')).toEqual(['.well-known/security.txt: Expires must be a date'])
    expect(expires('2026-11-28T05:00:00Z')).toEqual(['.well-known/security.txt: Expires lies in the past'])
    // The moment of the check itself is not ahead of it.
    expect(expires('2026-11-29T05:00:00Z')).toEqual(['.well-known/security.txt: Expires lies in the past'])
    expect(expires('2026-11-29T05:00:01Z')).toEqual([])
    expect(expires('2027-11-30T05:00:00Z')).toEqual([])
    expect(expires('2027-11-30T05:00:01Z')).toEqual(['.well-known/security.txt: Expires lies more than one year ahead'])
  })

  it('reads the first value of a field that occurs twice', () => {
    expect(verifySecurityTxt(withSecurityTxt([
      ...fields(),
      'Expires: 2020-01-01T00:00:00Z',
    ]), NOW)).toEqual([])
  })
})

describe('immutableAssetErrors', () => {
  const scratch = scratchDirectories()
  afterEach(() => scratch.cleanup())

  it('accepts a directory of files whose names hold a hash of their content', () => {
    const dir = scratch.create('immutable-assets')
    writeFiles(dir, {
      'css/compiled/main.min.6ad611c27dc2e38f36f4ef9435a45073c725162871698bfdf7827d6a676e03ba.css': '',
      'js/download.min.99a19cc459c4844fb9058d43a0fa72e3781764f400e9f06140951ac13e687887.js': '',
      'images/docs/agent-fleet-poster-dark_hu_ad7e1b9bceebc4b8.webp': '',
      // Hugo drops the leading zeros of the hash, so its length varies.
      'images/docs/tile-grid-popover-dark_hu_eea616b09955d6.webp': '',
    })
    expect(immutableAssetErrors(dir)).toEqual([])
  })

  it('reports a file that a browser would keep for a year under a name that can change its content', () => {
    const dir = scratch.create('immutable-assets')
    writeFiles(dir, { 'js/main.js': '', 'images/docs/agent-fleet-poster-dark.png': '' })
    expect(immutableAssetErrors(dir)).toEqual([
      'images/docs/agent-fleet-poster-dark.png: _headers marks /images/docs/* immutable, but the name of the file holds no hash of its content',
      'js/main.js: _headers marks /js/* immutable, but the name of the file holds no hash of its content',
    ])
  })
})
