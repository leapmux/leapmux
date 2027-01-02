import fs from 'node:fs'
import path from 'node:path'
import { describe, expect, it } from 'vitest'
import { MENTION_KINDS, MENTION_MAX_LABEL_LENGTH, MENTION_MAX_URI_LENGTH } from '~/generated/contracts/mentions'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  formatLeapMuxMentionHref,
  formatMentionMarkdown,
  formatPathMentionMarkdown,
  isTabMentionKind,
  parseLeapMuxMentionHref,
  sanitizeMentionLabel,
  scanBareMentionUris,
  tabMentionKind,
} from './mentionUri'

interface ConformanceFixture {
  valid: Array<{
    name: string
    uri: string
    canonicalUri?: string
    kind: string
    id: string
    params?: Record<string, string>
  }>
  invalid: Array<{
    name: string
    uri: string
  }>
  labels: Array<{
    name: string
    raw: string
    expected: string
  }>
}

const fixturePath = path.resolve(__dirname, '../../../../testdata/mentions_conformance.json')
const fixture = JSON.parse(fs.readFileSync(fixturePath, 'utf8')) as ConformanceFixture

describe('mentionUri conformance (shared with Go)', () => {
  it.each(fixture.valid)('parses and round-trips valid URI: $name', (tc) => {
    const parsed = parseLeapMuxMentionHref(tc.uri)
    expect(parsed).not.toBeNull()
    expect(parsed!.kind).toBe(tc.kind)
    expect(parsed!.id).toBe(tc.id)
    expect(parsed!.params).toEqual(tc.params ?? {})

    const formatted = formatLeapMuxMentionHref(parsed!.kind, parsed!.id, parsed!.params)
    expect(formatted).toBe(tc.canonicalUri ?? tc.uri)
    expect(parseLeapMuxMentionHref(formatted)).toEqual(parsed)
  })

  it.each(fixture.invalid)('rejects invalid URI: $name', (tc) => {
    expect(parseLeapMuxMentionHref(tc.uri)).toBeNull()
  })

  it.each(fixture.labels)('sanitizes label: $name', (tc) => {
    expect(sanitizeMentionLabel(tc.raw)).toBe(tc.expected)
  })
})

describe('mentions of tabs', () => {
  it.each([
    [TabType.AGENT, 'agent'],
    [TabType.TERMINAL, 'terminal'],
    [TabType.BROWSER, 'browser'],
    [TabType.COMPUTER, 'computer'],
    [TabType.FILE, 'tab'],
    [TabType.ARTIFACT, 'tab'],
    [TabType.USAGE, 'tab'],
  ] as const)('gives tab type %s the kind %s', (type, kind) => {
    expect(tabMentionKind(type)).toBe(kind)
    expect(isTabMentionKind(kind)).toBe(true)
  })

  it('takes no other kind for a tab', () => {
    expect(MENTION_KINDS.filter(isTabMentionKind).sort()).toEqual(['agent', 'browser', 'computer', 'tab', 'terminal'])
  })
})

describe('mentionUri helpers and bounds', () => {
  it('preserves interior slashes in file paths while neutralizing word-leading slashes', () => {
    expect(sanitizeMentionLabel('src/components/App.tsx')).toBe('src/components/App.tsx')
    expect(sanitizeMentionLabel('/compact now')).toBe('／compact now')
  })

  it('formats Markdown links for files, dirs, and entities with percent-encoded filenames', () => {
    expect(formatMentionMarkdown('file', 'docs/a,b (1).md', 'docs/a,b (1).md')).toBe(
      '[docs/a,b (1).md](leapmux:file/docs/a%2Cb%20%281%29.md)',
    )
    expect(formatMentionMarkdown('dir', 'src/lib', 'src/lib')).toBe(
      '[src/lib/](leapmux:dir/src/lib)',
    )
    expect(formatMentionMarkdown('file', 'src/app.ts', 'src/app.ts', undefined, { inCommandArgs: true })).toBe(
      'src/app.ts',
    )
    expect(formatMentionMarkdown('agent', 'ag_1', 'Worker 1', { worker: 'wk_1' }, { inCommandArgs: true })).toBe(
      'leapmux:agent/ag_1,worker=wk_1',
    )
  })

  it('keeps dots that belong to bare addresses and preserves unusual POSIX names as text', () => {
    const raw = formatLeapMuxMentionHref('file', 'notes.')
    expect.soft(scanBareMentionUris(raw)[0]?.parsed.id).toBe('notes.')
    expect.soft(formatPathMentionMarkdown('file', 'a\\b', '/home/a\\b')).toBe('@a\\b')
    const longName = '界'.repeat(70)
    expect(formatPathMentionMarkdown('file', longName, `/${longName}`)).toBe(`@${longName}`)
  })

  it('enforces max URI and label lengths', () => {
    const tooLong = `leapmux:file/${'a'.repeat(MENTION_MAX_URI_LENGTH)}`
    expect(parseLeapMuxMentionHref(tooLong)).toBeNull()
    expect(() => formatLeapMuxMentionHref('file', 'a'.repeat(MENTION_MAX_URI_LENGTH))).toThrow(`Mention URI exceeds ${MENTION_MAX_URI_LENGTH} bytes`)

    const longLabel = sanitizeMentionLabel('x'.repeat(MENTION_MAX_LABEL_LENGTH + 20))
    expect(Array.from(longLabel)).toHaveLength(MENTION_MAX_LABEL_LENGTH)
    expect(longLabel.endsWith('…')).toBe(true)
  })
})
