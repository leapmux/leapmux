import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import {
  BROWSER_PICK_APPROXIMATE_NOTE,
  BROWSER_PICK_FENCE_INFO,
  BROWSER_PICK_INSTRUCTION_PREFIX,
  BROWSER_PICK_MAX_ERRORS,
} from '~/generated/contracts/browser-pick'
import {
  formatPickElementLabel,
  parsePickSourceLocation,
  parseUserBrowserPickSegments,
  sanitizePickUrlForDisplay,
} from './browserPickBlock'

const SAMPLE_BLOCK = [
  'Please tighten the padding on this button:',
  '',
  '```leapmux-browser-pick',
  'tab: tab-1 page: p1 pick: pick-42 url: https://user:secret@app.example:8443/settings?token=abc#frag',
  'element: button "Save \\"now\\"" ref=e7',
  'locator: css=[data-testid="save"]',
  'path: main > form.settings > div.actions',
  'source: src/SaveBar.tsx:12:7 SaveBar (react)',
  'box: 10,21 120x32',
  'styles: display: flex; color: rgb(0, 0, 0)',
  'errors: TypeError: x is undefined',
  'errors: Warning: missing key',
  'html: <button data-testid="save">',
  '  Save',
  '</button>',
  '```',
  'Use `leapmux browser … e7 --tab tab-1 --page p1` to act on the element. Run `leapmux browser screenshot e7 --tab tab-1 --page p1` to save an image. See `leapmux guide browser`.',
  '',
  'Thanks!',
].join('\n')

describe('parseUserBrowserPickSegments', () => {
  it('parses prose, structured pick fields, multi-line html, and trailing instruction', () => {
    const segments = parseUserBrowserPickSegments(SAMPLE_BLOCK)
    expect(segments).toHaveLength(3)
    expect(segments[0]).toEqual({ kind: 'markdown', text: 'Please tighten the padding on this button:' })
    expect(segments[2]).toEqual({ kind: 'markdown', text: 'Thanks!' })
    expect(segments[1]).toEqual({
      kind: 'pick',
      pick: {
        tabId: 'tab-1',
        pageId: 'p1',
        pickId: 'pick-42',
        url: 'https://user:secret@app.example:8443/settings?token=abc#frag',
        role: 'button',
        name: 'Save "now"',
        ref: 'e7',
        locator: 'css=[data-testid="save"]',
        elementPath: 'main > form.settings > div.actions',
        source: 'src/SaveBar.tsx:12:7 SaveBar (react)',
        box: '10,21 120x32',
        styles: 'display: flex; color: rgb(0, 0, 0)',
        errors: ['TypeError: x is undefined', 'Warning: missing key'],
        outerHtml: '<button data-testid="save">\n  Save\n</button>',
        instruction: 'Use `leapmux browser … e7 --tab tab-1 --page p1` to act on the element. Run `leapmux browser screenshot e7 --tab tab-1 --page p1` to save an image. See `leapmux guide browser`.',
      },
    })
  })

  it('handles variable backtick fence lengths and nested triple backticks in html', () => {
    const block = [
      '``````leapmux-browser-pick',
      'tab: tab-2 page:  url: http://localhost:5173/',
      'element: generic ref=e1',
      'html: <pre>```',
      'not the end',
      '````</pre>',
      '``````',
    ].join('\n')
    const segments = parseUserBrowserPickSegments(block)
    expect(segments).toHaveLength(1)
    expect(segments[0]).toMatchObject({
      kind: 'pick',
      pick: {
        tabId: 'tab-2',
        pageId: '',
        pickId: '',
        ref: 'e1',
        role: 'generic',
        name: '',
        outerHtml: '<pre>```\nnot the end\n````</pre>',
        instruction: '',
      },
    })
  })

  it('leaves malformed or unclosed pick blocks as markdown without dropping text', () => {
    const unclosed = '```leapmux-browser-pick\ntab: tab-1 page: p1 url: http://x/\nelement: button ref=e1'
    expect(parseUserBrowserPickSegments(unclosed)).toEqual([
      { kind: 'markdown', text: unclosed },
    ])

    const malformed = '```leapmux-browser-pick\nnot a valid header\n```'
    expect(parseUserBrowserPickSegments(malformed)).toEqual([
      { kind: 'markdown', text: malformed },
    ])
  })

  it('handles many repeated unclosed fences in linear time and still parses a later valid block', () => {
    const repeatedUnclosed = Array.from({ length: 10_000 }).fill('````leapmux-browser-pick').join('\n')
    const trailingPick = [
      '```leapmux-browser-pick',
      'tab: tab-9 page: p2 url: http://localhost:5173/ok',
      'element: button "Go" ref=e9',
      '```',
    ].join('\n')
    const input = `${repeatedUnclosed}\n${trailingPick}`

    const segments = parseUserBrowserPickSegments(input)

    expect(segments).toHaveLength(2)
    expect(segments[0]).toEqual({ kind: 'markdown', text: repeatedUnclosed })
    expect(segments[1]).toMatchObject({
      kind: 'pick',
      pick: {
        tabId: 'tab-9',
        pageId: 'p2',
        ref: 'e9',
        role: 'button',
        name: 'Go',
      },
    })
  })

  it('ignores leapmux-browser-pick examples nested inside outer markdown code fences', () => {
    const outerBacktick = [
      'Example:',
      '````markdown',
      '```leapmux-browser-pick',
      'tab: tab-1 page: p1 url: http://localhost:5173/',
      'element: button "Save" ref=e1',
      '```',
      '````',
      '',
      '```leapmux-browser-pick',
      'tab: tab-2 page: p2 url: http://localhost:5173/real',
      'element: button "Real" ref=e2',
      '```',
    ].join('\n')
    const backtickSegments = parseUserBrowserPickSegments(outerBacktick)
    expect(backtickSegments).toHaveLength(2)
    expect(backtickSegments[0]).toEqual({
      kind: 'markdown',
      text: [
        'Example:',
        '````markdown',
        '```leapmux-browser-pick',
        'tab: tab-1 page: p1 url: http://localhost:5173/',
        'element: button "Save" ref=e1',
        '```',
        '````',
      ].join('\n'),
    })
    expect(backtickSegments[1]).toMatchObject({
      kind: 'pick',
      pick: { tabId: 'tab-2', name: 'Real' },
    })

    const outerTilde = [
      '~~~markdown',
      '```leapmux-browser-pick',
      'tab: tab-1 page: p1 url: http://localhost:5173/',
      'element: button "Quoted" ref=e1',
      '```',
      '~~~',
    ].join('\n')
    expect(parseUserBrowserPickSegments(outerTilde)).toEqual([
      { kind: 'markdown', text: outerTilde },
    ])
  })

  it('decodes Go %q unicode, hex, and control escapes in element names', () => {
    const block = [
      '```leapmux-browser-pick',
      'tab: tab-1 page: p1 url: http://localhost:5173/',
      'element: button "Hello\\u00a0World\\u200b\\x41\\a\\b\\f\\n\\r\\v\\U0001f600" ref=e1',
      '```',
    ].join('\n')
    const segments = parseUserBrowserPickSegments(block)
    expect(segments).toHaveLength(1)
    expect(segments[0]).toMatchObject({
      kind: 'pick',
      pick: {
        name: 'Hello\u00A0World\u200BA\u0007\b\f\n\r\v\u{1F600}',
      },
    })
  })

  it('parses headers without pickId even when the URL contains " pick: "', () => {
    const block = [
      '```leapmux-browser-pick',
      'tab: tab-1 page: p1 url: http://localhost:5173/?q=foo pick: bar',
      'element: button "Ok" ref=e1',
      '```',
    ].join('\n')
    const segments = parseUserBrowserPickSegments(block)
    expect(segments).toHaveLength(1)
    expect(segments[0]).toMatchObject({
      kind: 'pick',
      pick: {
        tabId: 'tab-1',
        pageId: 'p1',
        pickId: '',
        url: 'http://localhost:5173/?q=foo pick: bar',
      },
    })
  })
})

describe('formatPickElementLabel', () => {
  it('formats trimmed role and name consistently and falls back to element', () => {
    expect(formatPickElementLabel('button', 'Save')).toBe('button "Save"')
    expect(formatPickElementLabel('  link  ', '  Docs  ')).toBe('link "Docs"')
    expect(formatPickElementLabel('', 'Save')).toBe('element "Save"')
    expect(formatPickElementLabel('  ', '  ')).toBe('element')
    expect(formatPickElementLabel('img', '')).toBe('img')
  })
})

describe('sanitizePickUrlForDisplay', () => {
  it('strips credentials, query, and fragment and rejects non-http schemes', () => {
    expect(sanitizePickUrlForDisplay('https://user:pass@app.example:8443/settings?token=1#frag')).toEqual({
      host: 'app.example:8443',
      path: '/settings',
    })
    expect(sanitizePickUrlForDisplay('http://localhost:5173/')).toEqual({
      host: 'localhost:5173',
      path: '',
    })
    expect(sanitizePickUrlForDisplay('javascript:alert(1)')).toBeNull()
    expect(sanitizePickUrlForDisplay('file:///etc/passwd')).toBeNull()
    expect(sanitizePickUrlForDisplay('http://doc-1.doc.leapmux.invalid/index.html')).toBeNull()
    expect(sanitizePickUrlForDisplay('https://doc-2.doc.leapmux.internal.../report.html')).toBeNull()
  })
})

describe('parsePickSourceLocation', () => {
  it('separates file line column from component and framework suffix', () => {
    expect(parsePickSourceLocation('src/SaveBar.tsx:12:7 SaveBar (react)')).toEqual({
      fileRef: 'src/SaveBar.tsx:12:7',
      suffix: 'SaveBar (react)',
    })
    expect(parsePickSourceLocation('src/App.svelte (svelte)')).toEqual({
      fileRef: 'src/App.svelte',
      suffix: '(svelte)',
    })
    expect(parsePickSourceLocation('src/App.tsx')).toEqual({
      fileRef: 'src/App.tsx',
      suffix: '',
    })
  })

  it('preserves file paths containing spaces when no :line suffix is present', () => {
    expect(parsePickSourceLocation('src/My Components/App.tsx')).toEqual({
      fileRef: 'src/My Components/App.tsx',
      suffix: '',
    })
    expect(parsePickSourceLocation('src/My Components/App.tsx (react)')).toEqual({
      fileRef: 'src/My Components/App.tsx',
      suffix: '(react)',
    })
    expect(parsePickSourceLocation('src/My Components/App.tsx SaveBar (react) (approximate: stale)')).toEqual({
      fileRef: 'src/My Components/App.tsx',
      suffix: 'SaveBar (react) (approximate: stale)',
    })
    expect(parsePickSourceLocation('src/My App.tsx')).toEqual({
      fileRef: 'src/My App.tsx',
      suffix: '',
    })
  })
})

interface ConformancePick {
  pageId: string
  pickId?: string
  url: string
  role: string
  name?: string
  ref: string
  locator?: string
  elementPath?: string
  source?: {
    file: string
    line?: number
    column?: number
    component?: string
    framework?: string
    approximate?: boolean
  }
  box?: { x: number, y: number, width: number, height: number }
  styles?: Array<{ property: string, value: string }>
  recentErrors?: Array<{ text: string }>
  outerHtml?: string
}

interface ConformanceExpectedParsed {
  tabId: string
  pageId: string
  pickId: string
  url: string
  role: string
  name: string
  ref: string
  locator?: string
  path?: string
  source?: string
  sourceLocation?: {
    fileRef: string
    filePath: string
    line?: number
    column?: number
    component?: string
    framework?: string
    approximate: boolean
  }
  box?: string
  styles?: string
  errors: string[]
  html?: string
}

interface ConformanceCase {
  name: string
  tabId: string
  pick: ConformancePick
  expectedParsed: ConformanceExpectedParsed
}

function oneLine(s: string): string {
  return s.replace(/\r\n|\r|\n/g, ' ')
}

function goQuote(s: string): string {
  let out = '"'
  for (const ch of s) {
    const code = ch.codePointAt(0)!
    if (ch === '\\')
      out += '\\\\'
    else if (ch === '"')
      out += '\\"'
    else if (code === 0x00A0 || code < 0x20 || code === 0x7F)
      out += `\\u${code.toString(16).padStart(4, '0')}`
    else
      out += ch
  }
  return `${out}"`
}

function longestBacktickRun(s: string): number {
  let longest = 0
  let run = 0
  for (const ch of s) {
    if (ch === '`') {
      run++
      if (run > longest)
        longest = run
    }
    else {
      run = 0
    }
  }
  return longest
}

function formatCanonicalPickBlock(tabId: string, pick: ConformancePick): string {
  const lines: string[] = []
  const tab = oneLine(tabId)
  const page = oneLine(pick.pageId).trim()
  const pickId = oneLine(pick.pickId ?? '').trim()
  const ref = oneLine(pick.ref)
  lines.push(pickId
    ? `tab: ${tab} page: ${page} pick: ${pickId} url: ${oneLine(pick.url)}`
    : `tab: ${tab} page: ${page} url: ${oneLine(pick.url)}`)
  const element = pick.name
    ? `${oneLine(pick.role)} ${goQuote(oneLine(pick.name))}`
    : oneLine(pick.role)
  lines.push(`element: ${element.trim()} ref=${ref}`)
  if (pick.locator)
    lines.push(`locator: ${oneLine(pick.locator)}`)
  if (pick.elementPath)
    lines.push(`path: ${oneLine(pick.elementPath)}`)
  if (pick.source?.file) {
    let src = oneLine(pick.source.file)
    if ((pick.source.line ?? 0) > 0) {
      src += `:${pick.source.line}`
      if ((pick.source.column ?? 0) > 0)
        src += `:${pick.source.column}`
    }
    if (pick.source.component)
      src += ` ${oneLine(pick.source.component)}`
    if (pick.source.framework)
      src += ` (${oneLine(pick.source.framework)})`
    if (pick.source.approximate)
      src += BROWSER_PICK_APPROXIMATE_NOTE
    lines.push(`source: ${src}`)
  }
  if (pick.box) {
    lines.push(
      `box: ${Math.round(pick.box.x)},${Math.round(pick.box.y)} ${Math.round(pick.box.width)}x${Math.round(pick.box.height)}`,
    )
  }
  if (pick.styles && pick.styles.length > 0)
    lines.push(`styles: ${pick.styles.map(s => `${oneLine(s.property)}: ${oneLine(s.value)}`).join('; ')}`)
  for (const err of (pick.recentErrors ?? []).slice(0, BROWSER_PICK_MAX_ERRORS))
    lines.push(`errors: ${oneLine(err.text)}`)
  if (pick.outerHtml)
    lines.push(`html: ${pick.outerHtml}`)

  const content = lines.join('\n')
  const fence = '`'.repeat(Math.max(3, longestBacktickRun(content) + 1))
  const target = page
    ? `--tab ${tab} --page ${page}`
    : `--tab ${tab}`
  return `${fence}${BROWSER_PICK_FENCE_INFO}\n${content}\n${fence}\n${BROWSER_PICK_INSTRUCTION_PREFIX}… ${ref} ${target}\` to act on the element. Run \`leapmux browser screenshot ${ref} ${target}\` to save an image. See \`leapmux guide browser\`.`
}

const conformancePath = resolve(
  dirname(fileURLToPath(import.meta.url)),
  '../../../../../testdata/browser_pick_block_conformance.json',
)

describe('browser_pick_block_conformance', () => {
  const cases: ConformanceCase[] = JSON.parse(readFileSync(conformancePath, 'utf8')).cases

  it('loads the shared conformance corpus', () => {
    expect(cases.length).toBeGreaterThan(0)
  })

  for (const tc of cases) {
    it(`parses canonical block for ${tc.name} matching expectedParsed`, () => {
      const block = formatCanonicalPickBlock(tc.tabId, tc.pick)
      const segments = parseUserBrowserPickSegments(block)
      expect(segments).toHaveLength(1)
      expect(segments[0]?.kind).toBe('pick')
      if (segments[0]?.kind !== 'pick')
        return
      const { pick } = segments[0]
      expect(pick.tabId).toBe(tc.expectedParsed.tabId)
      expect(pick.pageId).toBe(tc.expectedParsed.pageId)
      expect(pick.pickId).toBe(tc.expectedParsed.pickId)
      expect(pick.url).toBe(tc.expectedParsed.url)
      expect(pick.role).toBe(tc.expectedParsed.role)
      expect(pick.name).toBe(tc.expectedParsed.name)
      expect(pick.ref).toBe(tc.expectedParsed.ref)
      expect(pick.locator).toBe(tc.expectedParsed.locator ?? '')
      expect(pick.elementPath).toBe(tc.expectedParsed.path ?? '')
      expect(pick.source).toBe(tc.expectedParsed.source ?? '')
      expect(pick.box).toBe(tc.expectedParsed.box ?? '')
      expect(pick.styles).toBe(tc.expectedParsed.styles ?? '')
      expect(pick.errors).toEqual(tc.expectedParsed.errors)
      expect(pick.outerHtml).toBe(tc.expectedParsed.html ?? '')
      expect(pick.instruction.startsWith(BROWSER_PICK_INSTRUCTION_PREFIX)).toBe(true)

      if (tc.expectedParsed.sourceLocation) {
        const expectedLoc = tc.expectedParsed.sourceLocation
        const expectedSuffixParts: string[] = []
        if (expectedLoc.component)
          expectedSuffixParts.push(expectedLoc.component)
        if (expectedLoc.framework)
          expectedSuffixParts.push(`(${expectedLoc.framework})`)
        if (expectedLoc.approximate)
          expectedSuffixParts.push(BROWSER_PICK_APPROXIMATE_NOTE.trim())
        expect(parsePickSourceLocation(pick.source)).toEqual({
          fileRef: expectedLoc.fileRef,
          suffix: expectedSuffixParts.join(' '),
        })
      }
    })
  }
})
