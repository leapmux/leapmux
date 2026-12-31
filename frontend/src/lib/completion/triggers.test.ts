import { describe, expect, it } from 'vitest'
import { detectClosingAutoReplace, detectCompletionTrigger, isInsideMarkdownLinkOrUrl } from './triggers'

const ALL_TRIGGERS = ['skill', 'mention', 'emoji', 'character'] as const

describe('detectCompletionTrigger', () => {
  it.each([
    // URLs, C++/Rust/JS syntax, times, emoticons, emails, scoped npm pkgs, query params
    'https://example.com',
    'http://localhost:8080',
    'std::vector',
    'foo:bar',
    'key:value',
    '10:30',
    '12:345',
    ':12',
    ':)',
    ':D',
    ':a',
    'a:bc',
    'foo::bar',
    'a && b',
    '&&',
    '&mut',
    'AT&T',
    'R&D',
    '?a=1&b=2',
    'https://x.com/?foo=1&bar=2',
    '&a',
    'a&middot',
    'user@example.com',
    'foo@bar',
    '@scope/pkg',
    '@types/node',
    'hello /not-at-start',
    'path /etc/hosts',
    '//comment',
    '///triple',
    'price $100',
    'echo $HOME',
    'foo$bar',
    '10:00am',
    'x:yz',
    'a&b',
    '&123',
  ])('stays closed for negative case %j', (input) => {
    expect(detectCompletionTrigger(input, { enabledTriggers: ALL_TRIGGERS })).toBeNull()
  })

  it.each([
    { input: '/', trigger: 'skill', prefix: '/', query: '', from: 0 },
    { input: '/rev', trigger: 'skill', prefix: '/', query: 'rev', from: 0 },
    { input: '  /apps/web:deploy', trigger: 'skill', prefix: '/', query: 'apps/web:deploy', from: 2 },
    { input: '@', trigger: 'mention', prefix: '@', query: '', from: 0 },
    { input: 'check @app', trigger: 'mention', prefix: '@', query: 'app', from: 6 },
    { input: '(@tab:auth', trigger: 'mention', prefix: '@', query: 'auth', from: 1, scope: 'tab' },
    { input: '@file:src/app', trigger: 'mention', prefix: '@', query: 'src/app', from: 0, scope: 'file' },
    { input: '@memory:prefs', trigger: 'mention', prefix: '@', query: 'prefs', from: 0, scope: 'memory' },
    { input: '@skill:rev', trigger: 'mention', prefix: '@', query: 'rev', from: 0, scope: 'skill' },
    { input: '@branch:main', trigger: 'mention', prefix: '@', query: 'main', from: 0, scope: 'branch' },
    { input: '@worker:dev', trigger: 'mention', prefix: '@', query: 'dev', from: 0, scope: 'worker' },
    { input: '/review @src', trigger: 'mention', prefix: '@', query: 'src', from: 8, inCommandArgs: true },
    { input: ':la', trigger: 'emoji', prefix: ':', query: 'la', from: 0 },
    { input: 'hi :laugh', trigger: 'emoji', prefix: ':', query: 'laugh', from: 3 },
    { input: '(:+1', trigger: 'emoji', prefix: ':', query: '+1', from: 1 },
    { input: '&mi', trigger: 'character', prefix: '&', query: 'mi', from: 0 },
    { input: 'a &middot', trigger: 'character', prefix: '&', query: 'middot', from: 2 },
    { input: '&U+2192', trigger: 'character', prefix: '&', query: 'U+2192', from: 0 },
    { input: '&#x2192', trigger: 'character', prefix: '&', query: '#x2192', from: 0 },
    { input: '&#8594', trigger: 'character', prefix: '&', query: '#8594', from: 0 },
  ])('opens $trigger for positive case "$input"', ({ input, trigger, prefix, query, from, scope, inCommandArgs }) => {
    const m = detectCompletionTrigger(input, { enabledTriggers: ALL_TRIGGERS })
    expect(m).not.toBeNull()
    expect(m!.trigger).toBe(trigger)
    expect(m!.prefix).toBe(prefix)
    expect(m!.query).toBe(query)
    expect(m!.from).toBe(from)
    expect(m!.to).toBe(input.length)
    if (scope)
      expect(m!.scope).toBe(scope)
    if (inCommandArgs)
      expect(m!.inCommandArgs).toBe(true)
  })

  it('activates inline $ skill trigger only when triggerPrefixes includes "$"', () => {
    expect(detectCompletionTrigger('please run $rev', {
      enabledTriggers: ALL_TRIGGERS,
      triggerPrefixes: ['/'],
    })).toBeNull()

    const m = detectCompletionTrigger('please run $rev', {
      enabledTriggers: ALL_TRIGGERS,
      triggerPrefixes: ['/', '$'],
    })
    expect(m).toEqual({
      trigger: 'skill',
      prefix: '$',
      query: 'rev',
      from: 11,
      to: 15,
    })
  })

  it('replaces the whole token and recognizes arguments by invocation syntax', () => {
    const opts = { enabledTriggers: ALL_TRIGGERS, triggerPrefixes: ['/', '$'] }
    expect.soft(detectCompletionTrigger('@file:con', { ...opts, afterCaret: 'fig and more' })?.to).toBe(12)
    expect.soft(detectCompletionTrigger('/etc/hosts @file:a', opts)?.inCommandArgs).toBe(false)
    expect.soft(detectCompletionTrigger('$review @file:a', opts)?.inCommandArgs).toBe(true)
    expect(detectCompletionTrigger('&#X2192', opts)?.query).toBe('#X2192')
  })

  it('does not trigger leading / when not at document start', () => {
    expect(detectCompletionTrigger('/review', {
      enabledTriggers: ALL_TRIGGERS,
      isAtDocStart: false,
    })).toBeNull()
  })
})

describe('detectClosingAutoReplace', () => {
  it.each(['hand_with_index_and_middle_finger_crossed', 'raised_hand_with_part_between_middle_and_ring_fingers'])('accepts the long Discord shortcode %s while typing and on closing', (token) => {
    const prefix = `hi :${token}`
    expect(detectCompletionTrigger(prefix, { enabledTriggers: ALL_TRIGGERS })).toMatchObject({ trigger: 'emoji', query: token, from: 3 })
    expect(detectClosingAutoReplace(`${prefix}:`, { enableEmoji: true, enableEntity: false })).toMatchObject({ kind: 'emoji', token, from: 3 })
  })

  it('limits both emoji trigger paths to 64 characters', () => {
    const prefix = `:${'a'.repeat(64)}`
    const opts = { enableEmoji: true, enableEntity: false }
    expect(detectCompletionTrigger(prefix, { enabledTriggers: ALL_TRIGGERS })).toBeTruthy()
    expect(detectClosingAutoReplace(`${prefix}:`, opts)).toBeTruthy()
    expect(detectCompletionTrigger(`${prefix}a`, { enabledTriggers: ALL_TRIGGERS })).toBeNull()
    expect(detectClosingAutoReplace(`${prefix}a:`, opts)).toBeNull()
  })

  it('matches :laugh: and &middot; at word boundaries and ignores URLs/operators', () => {
    expect(detectClosingAutoReplace('hi :laugh:', { enableEmoji: true, enableEntity: true })).toEqual({
      kind: 'emoji',
      token: 'laugh',
      raw: ':laugh:',
      from: 3,
      to: 10,
    })
    expect(detectClosingAutoReplace('a &middot;', { enableEmoji: true, enableEntity: true })).toEqual({
      kind: 'entity',
      token: 'middot',
      raw: '&middot;',
      from: 2,
      to: 10,
    })
    expect(detectClosingAutoReplace('https://foo:bar:', { enableEmoji: true, enableEntity: true })).toBeNull()
    expect(detectClosingAutoReplace('10:30:', { enableEmoji: true, enableEntity: true })).toBeNull()
    expect(detectClosingAutoReplace('a&&b;', { enableEmoji: true, enableEntity: true })).toBeNull()
  })
})

describe('isInsideMarkdownLinkOrUrl', () => {
  it.each([
    ['https://example.com/(:laugh:', 'https://example.com/(:laugh:'.length, true],
    ['ftp://files.example.com/(@Rel', 'ftp://files.example.com/(@Rel'.length, true],
    ['mailto:user@example.com/(:la', 'mailto:user@example.com/(:la'.length, true],
    ['leapmux:file/(:laugh:', 'leapmux:file/(:laugh:'.length, true],
    ['<https://example.com/(:laugh:', '<https://example.com/(:laugh:'.length, true],
    ['<mailto:user@example.com/(@Rel>', '<mailto:user@example.com/(@Rel'.length, true],
    ['See [docs](https://example.com/(:la', 'See [docs](https://example.com/(:la'.length, true],
    ['See [docs](:la', 'See [docs](:la'.length, true],
    ['See [:la](https://example.com)', 'See [:la'.length, true],
    ['line 1\nhttps://example.com/(:la', 'line 1\nhttps://example.com/(:la'.length, true],
    ['See [docs](https://example.com) :la', 'See [docs](https://example.com) :la'.length, false],
    ['https://example.com :laugh:', 'https://example.com :laugh:'.length, false],
    ['<https://example.com> :la', '<https://example.com> :la'.length, false],
    ['\n:la', 0, false],
  ])('returns %s for %j at caret %i', (text, caret, expected) => {
    expect(isInsideMarkdownLinkOrUrl(text, caret)).toBe(expected)
  })
})

describe('detectCompletionTrigger with setting commands', () => {
  const detect = (text: string, afterCaret = '', isAtDocStart = true) =>
    detectCompletionTrigger(text, { enabledTriggers: ALL_TRIGGERS, settingCommands: ['model', 'effort'], afterCaret, isAtDocStart })

  it.each([
    ['/model ', '', 'model', '', 0, 7],
    ['/model opus', '', 'model', 'opus', 0, 11],
    ['/MODEL  claude opus', '', 'model', 'claude opus', 0, 19],
    ['  /effort x', '', 'effort', 'x', 2, 11],
    ['/model op', 'us', 'model', 'op', 0, 11],
    ['/model opus', ' fix the bug', 'model', 'opus', 0, 11],
    ['/model @src', '', 'model', '@src', 0, 11],
  ])('reads the argument of %j before %j', (text, after, settingCommand, query, from, to) => {
    expect(detect(text, after)).toEqual({ trigger: 'skill', prefix: '/', settingCommand, query, from, to })
  })

  it('leaves every other command and position alone', () => {
    expect(detect('/unknown foo')).toBeNull()
    expect(detect('/model')).toMatchObject({ query: 'model' })
    expect(detect('/model')).not.toHaveProperty('settingCommand')
    expect(detect('/model opus', '', false)).toBeNull()
    expect(detect('/model\nopus')).toBeNull()
    expect(detect('/unknown @src')).toMatchObject({ trigger: 'mention', inCommandArgs: true })
  })
})
