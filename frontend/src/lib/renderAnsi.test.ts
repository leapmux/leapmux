import { createMemo, createRoot } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { containsAnsi, stripAnsi, stripAnsiPrefix } from './ansiControls'
import * as highlightsEngine from './highlightsEngine'
import { escapeHtml, renderAnsi } from './renderAnsi'
import { _resetSyntaxStyleClassesForTest } from './syntaxStyleClass'
import { readInjectedSyntaxRules } from './syntaxStyleClass.testkit'
import { syntaxPairFor } from './syntaxThemes'
import * as syntaxThemes from './syntaxThemes'
import { setSyntaxThemePair } from './syntaxThemeState'

const ESC = '\x1B'
const RED = `${ESC}[31m`
const GREEN = `${ESC}[32m`
const RESET = `${ESC}[0m`
const SPAN_TAG_RE = /<span/g

describe('containsAnsi', () => {
  it('detects a foreground color escape', () => {
    expect(containsAnsi(`${RED}hello${RESET}`)).toBe(true)
  })

  it('detects a bare style escape with no parameters', () => {
    expect(containsAnsi(`${ESC}[m`)).toBe(true)
  })

  it('detects a lone reset SGR escape', () => {
    expect(containsAnsi(`${ESC}[0m`)).toBe(true)
  })

  it('detects a multi-parameter SGR escape (e.g. bold + bright red)', () => {
    expect(containsAnsi(`${ESC}[1;91mhello${RESET}`)).toBe(true)
  })

  it('detects a 256-color SGR escape', () => {
    expect(containsAnsi(`${ESC}[38;5;196mred${RESET}`)).toBe(true)
  })

  it('detects a truecolor (24-bit) SGR escape', () => {
    expect(containsAnsi(`${ESC}[38;2;255;0;0mred${RESET}`)).toBe(true)
  })

  it('detects a lone bold SGR escape', () => {
    expect(containsAnsi(`${ESC}[1mbold${RESET}`)).toBe(true)
  })

  it('detects a lone underline SGR escape', () => {
    expect(containsAnsi(`${ESC}[4munderline${RESET}`)).toBe(true)
  })

  it('returns false for plain text', () => {
    expect(containsAnsi('hello world')).toBe(false)
  })

  it('returns false for an empty string', () => {
    expect(containsAnsi('')).toBe(false)
  })

  it('detects non-SGR CSI control escapes that the stripper removes', () => {
    expect(containsAnsi(`${ESC}[A`)).toBe(true)
    expect(containsAnsi(`${ESC}[2K`)).toBe(true)
  })

  it('detects OSC control escapes that the stripper removes', () => {
    expect(containsAnsi(`${ESC}]8;;https://example.com${ESC}\\link${ESC}]8;;${ESC}\\`)).toBe(true)
  })
})

describe('renderAnsi', () => {
  beforeEach(() => {
    _resetSyntaxStyleClassesForTest()
    setSyntaxThemePair(syntaxPairFor('default'))
    highlightsEngine._setHighlightsWasmAvailableForTest(null)
    highlightsEngine._resetHighlightsWasmForTest()
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
    setSyntaxThemePair(syntaxPairFor('default'))
    highlightsEngine._setHighlightsWasmAvailableForTest(null)
    highlightsEngine._resetHighlightsWasmForTest()
  })

  it('produces a <pre><code> wrapper for ANSI-bearing input', () => {
    const html = renderAnsi(`${RED}error${RESET}`)
    expect(html).toMatch(/<pre[^>]*>/)
    expect(html).toMatch(/<\/pre>/)
    expect(html).toContain('error')
  })

  it('produces a <pre class="highlights"> root for colored text', () => {
    const html = renderAnsi(`${RED}red text${RESET}`)
    expect(html).toContain('<pre class="highlights"><code>')
    expect(html).toContain('red text')
  })

  it('injects --hls-light and --hls-dark rules for colored text', () => {
    renderAnsi(`${RED}red${RESET}`)
    const rules = readInjectedSyntaxRules()
    expect(rules).toContain('--hls-light:')
    expect(rules).toContain('--hls-dark:')
  })

  it('preserves surrounding text when ANSI is mixed with plain content', () => {
    const html = renderAnsi(`prefix ${GREEN}ok${RESET} suffix`)
    expect(html).toContain('prefix')
    expect(html).toContain('ok')
    expect(html).toContain('suffix')
  })

  it('produces output for plain text without ANSI sequences', () => {
    const html = renderAnsi('plain output')
    expect(html).toMatch(/<pre[^>]*>/)
    expect(html).toContain('plain output')
  })

  it('escapes HTML characters in content via the highlights path', () => {
    const html = renderAnsi('<script>alert("xss")</script>')
    expect(html).not.toContain('<script>')
    expect(html).toContain('&lt;script&gt;')
  })

  it('emits at least one styled span per color across a multi-color string', () => {
    const html = renderAnsi(`${RED}red${RESET} ${GREEN}green${RESET}`)
    expect(html).toContain('red')
    expect(html).toContain('green')
    const spanCount = (html.match(SPAN_TAG_RE) || []).length
    expect(spanCount).toBeGreaterThanOrEqual(2)
  })

  it('injects --hls-*-bg and font-style/weight/decoration variables for SGR sequences', () => {
    renderAnsi(`${ESC}[1;3;4;41mstyled bg${RESET}`)
    const rules = readInjectedSyntaxRules()
    expect(rules).toContain('--hls-light-bg:')
    expect(rules).toContain('--hls-dark-bg:')
    expect(rules).toContain('--hls-light-font-weight:bold')
    expect(rules).toContain('--hls-light-font-style:italic')
    expect(rules).toContain('--hls-light-text-decoration:underline')
  })

  it('does not include the raw ESC character in rendered HTML', () => {
    const html = renderAnsi(`${RED}colored${RESET}`)
    expect(html.includes('\x1B')).toBe(false)
  })

  it('strips non-SGR CSI controls before rendering', () => {
    const html = renderAnsi(`before${ESC}[2Kafter${ESC}[A`)
    expect(html.includes(ESC)).toBe(false)
    expect(html).toContain('before')
    expect(html).toContain('after')
  })

  it('strips OSC controls before rendering while preserving visible text', () => {
    const html = renderAnsi(`before${ESC}]8;;https://example.com${ESC}\\link${ESC}]8;;${ESC}\\after`)
    expect(html.includes(ESC)).toBe(false)
    expect(html).toContain('before')
    expect(html).toContain('link')
    expect(html).toContain('after')
  })

  it('falls back to plain <pre><code> when WASM is not ready and updates reactively when ready', () => {
    vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>(() => {})))
    highlightsEngine._resetHighlightsWasmForTest({ skipSyncInit: true })

    createRoot((dispose) => {
      const output = createMemo(() => renderAnsi(`${RED}red${RESET}`))
      expect(output()).toBe('<pre><code>red</code></pre>')

      highlightsEngine._resetHighlightsWasmForTest()
      expect(output()).toContain('<pre class="highlights"><code>')
      expect(output()).toContain('class="hl-')
      dispose()
    })
  })

  it('falls back to plain <pre><code> when an active theme is not loaded synchronously yet', () => {
    vi.spyOn(syntaxThemes, 'getLoadedSyntaxTheme').mockReturnValue(undefined)
    const html = renderAnsi(`${RED}<b>red</b>${RESET}`)
    expect(html).toBe('<pre><code>&lt;b&gt;red&lt;/b&gt;</code></pre>')
  })

  describe('fallback on tokenizer error', () => {
    it('falls back to escaped HTML when tokenizeLines throws', () => {
      vi.spyOn(highlightsEngine, 'tokenizeLines').mockImplementation(() => {
        throw new Error('wasm failure')
      })

      const html = renderAnsi('<b>bold</b>')
      expect(html).toBe('<pre><code>&lt;b&gt;bold&lt;/b&gt;</code></pre>')
    })

    it('strips terminal controls from fallback HTML', () => {
      vi.spyOn(highlightsEngine, 'tokenizeLines').mockImplementation(() => {
        throw new Error('wasm failure')
      })

      const html = renderAnsi(`before${ESC}[2K<script>after</script>`)
      expect(html.includes(ESC)).toBe(false)
      expect(html).toContain('before&lt;script&gt;after&lt;/script&gt;')
    })
  })
})

describe('renderAnsi shared token-style classes', () => {
  beforeEach(() => {
    _resetSyntaxStyleClassesForTest()
  })

  it('emits class-based hl-* token spans (no inline styles) and injects the rules', () => {
    const html = renderAnsi(`${GREEN}green${RESET} plain`)
    expect(html).toContain('class="hl-')
    expect(html).not.toContain('<span style=')
    const rules = readInjectedSyntaxRules()
    const classes = [
      ...html.matchAll(/class="(hl-[0-9a-z-]+)"/g),
    ].map(m => m[1])
    expect(classes.length).toBeGreaterThan(0)
    for (const className of new Set(classes))
      expect(rules).toContain(`.${className}{`)
    expect(rules).toContain('--hls-light')
  })

  it('keeps the visible payload intact across class conversion', () => {
    const raw = `${RED}red${RESET} tail`
    const html = renderAnsi(raw)
    const textOnly = html.replace(/<[^>]+>/g, '')
    expect(textOnly).toBe(stripAnsi(raw))
  })
})

describe('stripAnsi', () => {
  it('strips CSI controls beyond SGR while preserving printable text', () => {
    expect(stripAnsi(`${GREEN}ok${RESET}${ESC}[2K\rnext${ESC}[A`)).toBe('ok\rnext')
  })

  it('strips OSC controls while preserving surrounding text', () => {
    expect(stripAnsi(`before${ESC}]8;;https://example.com${ESC}\\link${ESC}]8;;${ESC}\\after`)).toBe('beforelinkafter')
  })

  it('strips BEL-terminated OSC and single-char escapes while preserving bare ESC', () => {
    expect(stripAnsi(`a${ESC}]0;title\x07b${ESC}Dc${ESC}x`)).toBe(`abc${ESC}x`)
  })
})

describe('stripAnsiPrefix', () => {
  it('returns empty string for empty input and non-positive or NaN limits', () => {
    expect(stripAnsiPrefix('', 10)).toBe('')
    expect(stripAnsiPrefix('plain', 0)).toBe('')
    expect(stripAnsiPrefix('plain', -3)).toBe('')
    expect(stripAnsiPrefix('plain', Number.NaN)).toBe('')
    expect(stripAnsiPrefix(`${RED}colored${RESET}`, 0)).toBe('')
    expect(stripAnsiPrefix(`${RED}colored${RESET}`, -3)).toBe('')
    expect(stripAnsiPrefix(`${RED}colored${RESET}`, Number.NaN)).toBe('')
  })

  it('handles no-ESC text under, at, and over maxLength', () => {
    expect(stripAnsiPrefix('abcdef', 10)).toBe('abcdef')
    expect(stripAnsiPrefix('abcdef', 6)).toBe('abcdef')
    expect(stripAnsiPrefix('abcdef', 3)).toBe('abc')
  })

  it('strips CSI, BEL/ST OSC, and single-char escapes while stopping at maxLength visible code units', () => {
    const input = `ab${RED}cd${RESET}${ESC}]0;title\x07ef${ESC}]8;;https://example.com${ESC}\\gh${ESC}Dij`
    expect(stripAnsiPrefix(input, 2)).toBe('ab')
    expect(stripAnsiPrefix(input, 4)).toBe('abcd')
    expect(stripAnsiPrefix(input, 7)).toBe('abcdefg')
    expect(stripAnsiPrefix(input, 100)).toBe('abcdefghij')
    expect(stripAnsiPrefix(input, Number.POSITIVE_INFINITY)).toBe('abcdefghij')
  })

  it('preserves bare unrecognized ESC sequences and slices oversized ANSI lines cleanly', () => {
    expect(stripAnsiPrefix(`a${ESC}xb${RED}cd${RESET}`, 4)).toBe(`a${ESC}xb`)
    expect(stripAnsiPrefix(`${ESC}[31m`, 5)).toBe('')
    expect(stripAnsiPrefix(`${ESC}[31`, 5)).toBe('')
    expect(stripAnsiPrefix(`${ESC}]0;unterminated`, 5)).toBe('')
    const huge = `${RED}${'x'.repeat(20)}${RESET}`.repeat(10_000)
    expect(stripAnsiPrefix(huge, 25)).toBe('x'.repeat(25))
  })
})

describe('escapeHtml', () => {
  it('escapes & < > so user-supplied text is safe to inject into HTML', () => {
    expect(escapeHtml('a & b')).toBe('a &amp; b')
    expect(escapeHtml('<script>')).toBe('&lt;script&gt;')
    expect(escapeHtml('1 < 2 && 3 > 2')).toBe('1 &lt; 2 &amp;&amp; 3 &gt; 2')
  })

  it('does not escape quotes or apostrophes (out of scope)', () => {
    expect(escapeHtml(`it's "quoted"`)).toBe(`it's "quoted"`)
  })

  it('returns the empty string unchanged', () => {
    expect(escapeHtml('')).toBe('')
  })
})
