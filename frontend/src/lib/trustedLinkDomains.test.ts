import { describe, expect, it } from 'vitest'
import {
  MAX_TRUSTED_LINK_DOMAINS,
  TRUSTED_LINK_DEFAULT_DOMAINS,
} from '~/generated/contracts/trusted-links'
import {
  areDomainListsEqual,
  isTrustedLinkHost,
  normalizeTrustedDomainInput,
  parseTrustedDomainList,
  suggestTrustedLinkCandidates,
  validateTrustedDomainPattern,
} from './trustedLinkDomains'

describe('normalizeTrustedDomainInput', () => {
  it('trims, lowercases, strips trailing dots, and extracts hostnames from URLs', () => {
    expect(normalizeTrustedDomainInput('  GitHub.com.  ')).toBe('github.com')
    expect(normalizeTrustedDomainInput('https://GitHub.com/org/repo/pull/42?tab=files#diff')).toBe('github.com')
    expect(normalizeTrustedDomainInput('http://REVIEW.Acme.Example:8080/pr/1')).toBe('review.acme.example')
    expect(normalizeTrustedDomainInput('https://[::1]:8443/path')).toBe('[::1]')
    expect(normalizeTrustedDomainInput('*.Example.COM.')).toBe('*.example.com')
    expect(normalizeTrustedDomainInput('https://[bad')).toBe('https://[bad')
    expect(normalizeTrustedDomainInput('*.example.com:443')).toBe('*.example.com:443')
    expect(normalizeTrustedDomainInput('   ')).toBe('')
  })

  it('converts Unicode IDNs to canonical lowercase punycode', () => {
    expect(normalizeTrustedDomainInput('bücher.example')).toBe('xn--bcher-kva.example')
    expect(normalizeTrustedDomainInput('*.bücher.example')).toBe('*.xn--bcher-kva.example')
  })
})

describe('validateTrustedDomainPattern', () => {
  it('accepts every shipped default domain and valid exact/wildcard/IP patterns', () => {
    for (const domain of TRUSTED_LINK_DEFAULT_DOMAINS)
      expect(validateTrustedDomainPattern(domain), domain).toBeNull()

    for (const valid of [
      'github.com',
      'a.b.example.com',
      'intranet',
      'xn--bcher-kva.example',
      '192.168.1.10',
      '[::1]',
      '[2001:db8::1]',
      '*.github.com',
      '*.example.co.uk',
      '*.a.b.example.com',
    ])
      expect(validateTrustedDomainPattern(valid), valid).toBeNull()
  })

  it('rejects empty, non-canonical, malformed, numeric-TLD, and overly broad wildcard patterns', () => {
    for (const invalid of [
      '',
      ' github.com',
      'github.com ',
      'GitHub.com',
      'github.com.',
      '.github.com',
      'https://github.com',
      'github.com:443',
      'github.com/org',
      'github.com?x=1',
      'github.com#frag',
      '*',
      '*.com',
      '*.co.uk',
      '*.github.io',
      '*.vercel.app',
      '*.168.1.1',
      '*.[::1]',
      'a.*.example.com',
      '*foo.example.com',
      'foo..example.com',
      '-foo.example.com',
      'foo-.example.com',
      '999.999.999.999',
      '192.168.01.1',
      '[::1',
      '::1]',
      '[0:0:0:0:0:0:0:1]',
      '[::1%eth0]',
      'github\x00.com',
      'bücher.example',
      `${'a'.repeat(64)}.com`,
      `${'a.'.repeat(128)}com`,
    ])
      expect(validateTrustedDomainPattern(invalid), invalid).not.toBeNull()
  })
})

describe('parseTrustedDomainList', () => {
  it('accepts empty and valid arrays and rejects malformed, duplicate, or oversized lists', () => {
    expect(parseTrustedDomainList([])).toEqual([])
    expect(parseTrustedDomainList(['github.com', '*.acme.example'])).toEqual(['github.com', '*.acme.example'])

    expect(parseTrustedDomainList(null)).toBeUndefined()
    expect(parseTrustedDomainList('github.com')).toBeUndefined()
    expect(parseTrustedDomainList([123])).toBeUndefined()
    expect(parseTrustedDomainList(['github.com', 'github.com'])).toBeUndefined()
    expect(parseTrustedDomainList(['*.co.uk'])).toBeUndefined()

    const tooMany = Array.from({ length: MAX_TRUSTED_LINK_DOMAINS + 1 }, (_, i) => `host-${i}.example`)
    expect(parseTrustedDomainList(tooMany)).toBeUndefined()
  })
})

describe('isTrustedLinkHost', () => {
  it('matches exact hosts case-insensitively and ignores trailing dots', () => {
    expect(isTrustedLinkHost('github.com', ['github.com'])).toBe(true)
    expect(isTrustedLinkHost('GITHUB.COM.', ['github.com'])).toBe(true)
    expect(isTrustedLinkHost('gist.github.com', ['github.com'])).toBe(false)
    expect(isTrustedLinkHost('notgithub.com', ['github.com'])).toBe(false)
  })

  it('matches strict wildcards at any subdomain depth and never the apex domain', () => {
    expect(isTrustedLinkHost('a.foo.com', ['*.foo.com'])).toBe(true)
    expect(isTrustedLinkHost('a.b.foo.com', ['*.foo.com'])).toBe(true)
    expect(isTrustedLinkHost('A.B.C.FOO.COM.', ['*.foo.com'])).toBe(true)
    expect(isTrustedLinkHost('foo.com', ['*.foo.com'])).toBe(false)
    expect(isTrustedLinkHost('notfoo.com', ['*.foo.com'])).toBe(false)
    expect(isTrustedLinkHost('foo.com', [])).toBe(false)
  })
})

describe('suggestTrustedLinkCandidates', () => {
  it('suggests exact host and parent wildcard for subdomains', () => {
    expect(suggestTrustedLinkCandidates('https://review.acme.example/pull/472')).toEqual({
      exactHost: 'review.acme.example',
      wildcardLabel: '*.acme.example',
      wildcardPatterns: ['*.acme.example'],
    })
    expect(suggestTrustedLinkCandidates('https://a.b.acme.example/path')).toEqual({
      exactHost: 'a.b.acme.example',
      wildcardLabel: '*.b.acme.example',
      wildcardPatterns: ['*.b.acme.example'],
    })
    expect(suggestTrustedLinkCandidates('https://Review.Acme.Example./pr/1')).toEqual({
      exactHost: 'review.acme.example',
      wildcardLabel: '*.acme.example',
      wildcardPatterns: ['*.acme.example'],
    })
    expect(suggestTrustedLinkCandidates('https://bücher.example/x')).toEqual({
      exactHost: 'xn--bcher-kva.example',
      wildcardLabel: 'xn--bcher-kva.example and *.xn--bcher-kva.example',
      wildcardPatterns: ['xn--bcher-kva.example', '*.xn--bcher-kva.example'],
    })
  })

  it('suggests exact plus wildcard together for apex domains and tenant roots under disallowed suffixes', () => {
    expect(suggestTrustedLinkCandidates('https://acme.example/pull/1')).toEqual({
      exactHost: 'acme.example',
      wildcardLabel: 'acme.example and *.acme.example',
      wildcardPatterns: ['acme.example', '*.acme.example'],
    })
    expect(suggestTrustedLinkCandidates('https://example.co.uk/docs')).toEqual({
      exactHost: 'example.co.uk',
      wildcardLabel: 'example.co.uk and *.example.co.uk',
      wildcardPatterns: ['example.co.uk', '*.example.co.uk'],
    })
    expect(suggestTrustedLinkCandidates('https://myuser.github.io/site')).toEqual({
      exactHost: 'myuser.github.io',
      wildcardLabel: 'myuser.github.io and *.myuser.github.io',
      wildcardPatterns: ['myuser.github.io', '*.myuser.github.io'],
    })
    expect(suggestTrustedLinkCandidates('https://myorg.atlassian.net/browse/ENG-1')).toEqual({
      exactHost: 'myorg.atlassian.net',
      wildcardLabel: 'myorg.atlassian.net and *.myorg.atlassian.net',
      wildcardPatterns: ['myorg.atlassian.net', '*.myorg.atlassian.net'],
    })
    expect(suggestTrustedLinkCandidates('https://myproj.readthedocs.io/en/latest/')).toEqual({
      exactHost: 'myproj.readthedocs.io',
      wildcardLabel: 'myproj.readthedocs.io and *.myproj.readthedocs.io',
      wildcardPatterns: ['myproj.readthedocs.io', '*.myproj.readthedocs.io'],
    })
  })

  it('omits wildcard suggestions for IP literals and single-label hosts and rejects invalid URLs', () => {
    expect(suggestTrustedLinkCandidates('https://192.168.1.10/dashboard')).toEqual({
      exactHost: '192.168.1.10',
      wildcardLabel: null,
      wildcardPatterns: [],
    })
    expect(suggestTrustedLinkCandidates('https://[::1]/dashboard')).toEqual({
      exactHost: '[::1]',
      wildcardLabel: null,
      wildcardPatterns: [],
    })
    expect(suggestTrustedLinkCandidates('https://intranet/wiki')).toEqual({
      exactHost: 'intranet',
      wildcardLabel: null,
      wildcardPatterns: [],
    })
    expect(suggestTrustedLinkCandidates('not-a-url')).toBeNull()
  })
})

describe('areDomainListsEqual', () => {
  it('compares domain lists element by element', () => {
    expect(areDomainListsEqual(['a.com', 'b.com'], ['a.com', 'b.com'])).toBe(true)
    expect(areDomainListsEqual(['a.com'], ['a.com', 'b.com'])).toBe(false)
    expect(areDomainListsEqual(['a.com', 'b.com'], ['b.com', 'a.com'])).toBe(false)
  })
})
