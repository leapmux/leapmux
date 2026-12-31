import type { Theme } from '@pierre/highlights/core'
import type { MarkdownRenderOutput } from '~/lib/markdownProcessor'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import {
  _resetHighlightsWasmForTest,
  _setHighlightsWasmAvailableForTest,
  ensureHighlightsWasm,
} from '~/lib/highlightsEngine'
import {
  FRAGMENT_LINK_ATTRIBUTE,
  MARKDOWN_ANCHOR_ATTRIBUTE,
  MARKDOWN_LINE_END_ATTRIBUTE,
  MARKDOWN_LINE_START_ATTRIBUTE,
} from '~/lib/linkFragments'
import { LOCAL_IMAGE_ATTRIBUTE, LOCAL_IMAGE_CLASS, LOCAL_IMAGE_WIDTH_ATTRIBUTE, LOCAL_LINK_ATTRIBUTE } from '~/lib/localLinks'
import { createMarkdownProcessor, plainMarkdownProcessor, renderPlainOrSource, renderWithPlainFallback } from '~/lib/markdownProcessor'
import {
  collectRenderedMarkdownHtml,
  MARKDOWN_DETAILS_ATTRIBUTE,
  plainRenderedMarkdown,
  RICH_SLOT_ATTRIBUTE,
} from '~/lib/markdownSegments'
import { MARKDOWN_SOURCE_FALLBACK_ATTRIBUTE, MARKDOWN_SOURCE_FALLBACK_NOTICE } from '~/lib/markdownSourceFallback'
import { BLOCKED_IMAGE_CHIP_TEXT } from '~/lib/rehypeBlockRemoteImages'
import { _collectSyntaxStylesForTest } from '~/lib/syntaxStyleClass'
import { loadSyntaxPair, loadSyntaxTheme, syntaxPairFor } from '~/lib/syntaxThemes'
import { syntaxThemePair } from '~/lib/syntaxThemeState'
import { DEFAULT_THEME_ID } from '~/styles/themes'
import { raiseStackOverflowFor } from '~/test-support/markdownParseOverflow'
import { expectHtmlDoc } from '~/test-support/markdownTestHelpers'
import { UNTRUSTED_LINK_ATTRIBUTE } from './untrustedLinkAttribute'

type Processor = Parameters<typeof renderWithPlainFallback>[0]

// Every processor exported here must apply the same hardening tail: the
// highlighted one feeds the worker, and the plain one feeds the failure
// fallback and the worker's render when WASM is unavailable. Hardening one but
// not the other would leave the vector open on whichever path rendered the body.
let sharedProcessors: Promise<[string, (md: string) => string][]> | null = null

function processors(): Promise<[string, (md: string) => string][]> {
  sharedProcessors ??= (async () => {
    await ensureHighlightsWasm()
    const themes = await loadSyntaxPair(syntaxThemePair())
    const highlighted = createMarkdownProcessor(themes)
    return [
      [
        'createMarkdownProcessor',
        (md: string) => String(highlighted.processSync(md)),
      ],
      [
        'plainMarkdownProcessor',
        (md: string) => String(plainMarkdownProcessor.processSync(md)),
      ],
    ]
  })()
  return sharedProcessors
}

describe('renderWithPlainFallback', () => {
  it('returns the processor output, parsed, when it succeeds', () => {
    const ok = {
      processSync: (t: string) => `<pre class="highlights">${t}</pre>`,
    } as unknown as Processor
    expect(renderWithPlainFallback(ok, 'const x = 1')).toEqual({
      document: plainRenderedMarkdown('<pre class="highlights">const x = 1</pre>'),
      parsed: true,
    })
  })

  it('degrades to a plain (un-highlighted) render, parsed, when the processor throws', () => {
    const throwing = {
      processSync: () => {
        throw new Error('highlighter boom')
      },
    } as unknown as Processor
    const output = renderWithPlainFallback(throwing, '```js\nconst x = 1\n```')
    const html = expectHtmlDoc(output)
    expect(html).toContain('const x = 1')
    expect(html).not.toContain('class="highlights')
    // The plain processor parsed the body, so a retry with the highlighter may color it.
    expect(output.parsed).toBe(true)
  })

  it('warns in development when it falls back', () => {
    // This path takes the WHOLE document down to un-highlighted plain, so it
    // is strictly more severe than the per-block catch beside it -- and that
    // one already dev-warns. Silently swallowing the broader failure left every
    // message in a conversation degraded with no console trace.
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const throwing = {
        processSync: () => {
          throw new Error('highlighter disposed')
        },
      } as unknown as Processor

      renderWithPlainFallback(throwing, 'hello')

      expect(warn).toHaveBeenCalledOnce()
      expect(String(warn.mock.calls[0]?.[0])).toContain('falling back to plain')
    }
    finally {
      warn.mockRestore()
    }
  })

  it('shows the escaped source at once when the parse overflows the stack, with no second parse', () => {
    // The plain processor shares the parser, so a retry would overflow the same way.
    const plain = vi.spyOn(plainMarkdownProcessor, 'processSync')
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const overflowing = {
        processSync: () => {
          throw new RangeError('Maximum call stack size exceeded')
        },
      } as unknown as Processor

      const output = renderWithPlainFallback(overflowing, '> > deep <b>raw</b>')
      const html = expectHtmlDoc(output)

      expect(html).toContain(MARKDOWN_SOURCE_FALLBACK_ATTRIBUTE)
      expect(html).toContain(MARKDOWN_SOURCE_FALLBACK_NOTICE)
      expect(html).not.toContain('<b>')
      expect(plain).not.toHaveBeenCalled()
      expect(output.parsed).toBe(false)
    }
    finally {
      plain.mockRestore()
      warn.mockRestore()
    }
  })

  it('shows the escaped source at once when SpiderMonkey reports the overflow, with no second parse', () => {
    // Firefox throws an InternalError, "too much recursion", where V8 and
    // JavaScriptCore throw a RangeError.
    const plain = vi.spyOn(plainMarkdownProcessor, 'processSync')
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const overflowing = {
        processSync: () => {
          const error = new Error('too much recursion')
          error.name = 'InternalError'
          throw error
        },
      } as unknown as Processor

      const output = renderWithPlainFallback(overflowing, '> > deep')
      const html = expectHtmlDoc(output)

      expect(html).toContain(MARKDOWN_SOURCE_FALLBACK_ATTRIBUTE)
      expect(plain).not.toHaveBeenCalled()
      expect(output.parsed).toBe(false)
    }
    finally {
      plain.mockRestore()
      warn.mockRestore()
    }
  })

  it('shows the escaped source at once for the overflow message of JavaScriptCore', () => {
    const plain = vi.spyOn(plainMarkdownProcessor, 'processSync')
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const overflowing = {
        processSync: () => {
          throw new RangeError('Maximum call stack size exceeded.')
        },
      } as unknown as Processor

      const output = renderWithPlainFallback(overflowing, '> > deep')
      const html = expectHtmlDoc(output)

      expect(html).toContain(MARKDOWN_SOURCE_FALLBACK_ATTRIBUTE)
      expect(plain).not.toHaveBeenCalled()
      expect(output.parsed).toBe(false)
    }
    finally {
      plain.mockRestore()
      warn.mockRestore()
    }
  })

  it('renders plain Markdown for a RangeError that is not a stack overflow', () => {
    // The highlighted pipeline can exceed the longest string on a huge body
    // ("Invalid string length"). The plain processor makes no token spans, so it
    // can still render the body.
    const plain = vi.spyOn(plainMarkdownProcessor, 'processSync')
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const failing = {
        processSync: () => {
          throw new RangeError('Invalid string length')
        },
      } as unknown as Processor

      const output = renderWithPlainFallback(failing, '# heading')
      const html = expectHtmlDoc(output)

      expect(html).toContain('<h1 data-md-anchor="heading">heading</h1>')
      expect(html).not.toContain(MARKDOWN_SOURCE_FALLBACK_ATTRIBUTE)
      expect(plain).toHaveBeenCalledOnce()
      expect(output.parsed).toBe(true)
    }
    finally {
      plain.mockRestore()
      warn.mockRestore()
    }
  })

  // The overflow test reads the name and the message, so it must not take every
  // RangeError or InternalError, nor a value that only looks like one, for an overflow.
  it.each([
    [
      'an InternalError that is not an overflow',
      () => Object.assign(new Error('allocation size overflow'), { name: 'InternalError' }),
    ],
    [
      'an error of another name with the overflow message',
      () => new TypeError('Maximum call stack size exceeded'),
    ],
    [
      'a thrown value that is not an Error',
      () => ({ name: 'RangeError', message: 'Maximum call stack size exceeded' }),
    ],
    [
      'a thrown string',
      () => 'too much recursion',
    ],
  ])('renders plain Markdown for %s', (_label, thrown) => {
    const plain = vi.spyOn(plainMarkdownProcessor, 'processSync')
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const failing = {
        processSync: () => {
          throw thrown()
        },
      } as unknown as Processor

      const output = renderWithPlainFallback(failing, '# heading')
      const html = expectHtmlDoc(output)

      expect(html).toContain('<h1 data-md-anchor="heading">heading</h1>')
      expect(html).not.toContain(MARKDOWN_SOURCE_FALLBACK_ATTRIBUTE)
      expect(plain).toHaveBeenCalledOnce()
      expect(output.parsed).toBe(true)
    }
    finally {
      plain.mockRestore()
      warn.mockRestore()
    }
  })

  it('logs the same warning for a parse failure in both processors', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const plain = vi.spyOn(plainMarkdownProcessor, 'processSync').mockImplementation(() => {
      throw new RangeError('Maximum call stack size exceeded')
    })
    try {
      const overflowing = {
        processSync: () => {
          throw new RangeError('Maximum call stack size exceeded')
        },
      } as unknown as Processor

      renderWithPlainFallback(overflowing, 'a')
      renderPlainOrSource('a')

      expect(warn).toHaveBeenCalledTimes(2)
      expect(warn.mock.calls[0]?.[0]).toBe(warn.mock.calls[1]?.[0])
    }
    finally {
      plain.mockRestore()
      warn.mockRestore()
    }
  })

  it('shows the escaped source when the plain processor throws too', () => {
    const plain = vi.spyOn(plainMarkdownProcessor, 'processSync').mockImplementation(() => {
      throw new Error('plugin failure')
    })
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const throwing = {
        processSync: () => {
          throw new Error('highlighter disposed')
        },
      } as unknown as Processor

      const output = renderWithPlainFallback(throwing, '# heading')
      const html = expectHtmlDoc(output)

      expect(html).toContain(MARKDOWN_SOURCE_FALLBACK_ATTRIBUTE)
      expect(html).toContain('# heading')
      expect(html).not.toContain('<h1>')
      expect(plain).toHaveBeenCalledOnce()
      expect(output.parsed).toBe(false)
    }
    finally {
      plain.mockRestore()
      warn.mockRestore()
    }
  })

  it('stays quiet when the processor succeeds', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const ok = {
        processSync: (t: string) => `<p>${t}</p>`,
      } as unknown as Processor

      renderWithPlainFallback(ok, 'hello')

      expect(warn).not.toHaveBeenCalled()
    }
    finally {
      warn.mockRestore()
    }
  })
})

describe('renderPlainOrSource', () => {
  it('renders plain Markdown without syntax highlighting, parsed', () => {
    const output = renderPlainOrSource('# heading\n\n```js\nconst x = 1\n```')
    const html = expectHtmlDoc(output)
    expect(html).toContain('<h1 data-md-anchor="heading">heading</h1>')
    expect(html).toContain('language-js')
    expect(html).not.toContain('class="highlights')
    expect(output.parsed).toBe(true)
  })

  it('lowercases uppercase fence languages on the plain processor', () => {
    const html = String(plainMarkdownProcessor.processSync('```TS\nconst x = 1\n```'))
    expect(html).toContain('class="language-ts"')
    expect(html).not.toContain('class="language-TS"')

    const mermaidOut = renderPlainOrSource('```MERMAID\nflowchart LR\n  A --> B\n```')
    expect(mermaidOut.document.kind).toBe('rich')
    if (mermaidOut.document.kind === 'rich')
      expect(mermaidOut.document.segments[0]?.kind).toBe('mermaid')

    const carouselOut = renderPlainOrSource('````CAROUSEL\nSlide 1\n````')
    expect(carouselOut.document.kind).toBe('rich')
    if (carouselOut.document.kind === 'rich')
      expect(carouselOut.document.segments[0]?.kind).toBe('carousel')
  })

  it('shows the escaped source when the parser throws, and never throws itself', () => {
    const plain = vi.spyOn(plainMarkdownProcessor, 'processSync').mockImplementation(() => {
      throw new RangeError('Maximum call stack size exceeded')
    })
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      let output: MarkdownRenderOutput = {
        document: plainRenderedMarkdown(''),
        parsed: true,
      }
      expect(() => {
        output = renderPlainOrSource('<script>alert(1)</script>')
      }).not.toThrow()
      const html = expectHtmlDoc(output)
      expect(html).toContain(MARKDOWN_SOURCE_FALLBACK_ATTRIBUTE)
      expect(html).not.toContain('<script>')
      expect(output.parsed).toBe(false)
    }
    finally {
      plain.mockRestore()
      warn.mockRestore()
    }
  })
})

describe('createMarkdownProcessor with @pierre/highlights', () => {
  afterEach(() => {
    _resetHighlightsWasmForTest()
  })

  it('highlights a supported fence, preserves language-* on code, and degrades an unknown fence to plain text', async () => {
    await ensureHighlightsWasm()
    const themes = await loadSyntaxPair(syntaxThemePair())
    const processor = createMarkdownProcessor(themes)

    const md = '```python\nprint(1)\n```\n\n```not-a-language\nstill shown\n```'
    const html = expectHtmlDoc(renderWithPlainFallback(processor, md))

    expect(html).toContain('class="highlights"')
    expect(html).toContain('class="language-python"')
    expect(html).toContain('class="language-not-a-language"')
    expect(html).toContain('>print<')
    const classes = [
      ...html.matchAll(/class="(hl-[0-9a-z-]+)"/g),
    ].map(m => m[1]!)
    expect(classes.length).toBeGreaterThan(0)
    const styles = _collectSyntaxStylesForTest()
    expect(Object.values(styles).some(decl => decl.includes('--hls-light:'))).toBe(true)
    expect(Object.values(styles).some(decl => decl.includes('--hls-dark:'))).toBe(true)
    // Unknown language renders as one unsplit plain token rather than failing the document.
    expect(html).toMatch(/<span class="hl-[0-9a-z-]+">still shown<\/span>/)
  })

  it('highlights a blockquoted fence', async () => {
    await ensureHighlightsWasm()
    const themes = await loadSyntaxPair(syntaxThemePair())
    const processor = createMarkdownProcessor(themes)

    const md = '> ```python\n> print(1)\n> ```'
    const html = expectHtmlDoc(renderWithPlainFallback(processor, md))

    expect(html).toContain('class="highlights"')
    expect(html).toContain('class="language-python"')
    expect(html).toContain('>print<')
  })

  it('highlights an ansi fence using the active theme ANSI palette', async () => {
    const ESC = String.fromCharCode(27)
    await ensureHighlightsWasm()
    const themes = await loadSyntaxPair(syntaxThemePair())
    const processor = createMarkdownProcessor(themes)
    const md = `\`\`\`ansi\n${ESC}[32mgreen${ESC}[0m plain\n\`\`\``

    const html = expectHtmlDoc(renderWithPlainFallback(processor, md))

    expect(html).toContain('class="highlights"')
    expect(html).toContain('class="language-ansi"')
    expect(html).toContain('>green<')
    const greenClass = html.match(/<span class="(hl-[0-9a-z-]+)">green</)?.[1]
    expect(greenClass).toBeDefined()
    const lightHalf = await loadSyntaxTheme(syntaxPairFor(DEFAULT_THEME_ID).light)
    const ansiGreen = lightHalf.style['terminal.ansi.green']!
    expect(_collectSyntaxStylesForTest()[greenClass!]).toContain(ansiGreen)
  })

  it('highlights a mixed-CASE fence by lower-casing the language', async () => {
    await ensureHighlightsWasm()
    const themes = await loadSyntaxPair(syntaxThemePair())
    const processor = createMarkdownProcessor(themes)

    const md = '```Python\nprint(1)\n```'
    const html = expectHtmlDoc(renderWithPlainFallback(processor, md))

    expect(html).toContain('class="highlights"')
    expect(html).toContain('class="language-python"')
    expect(html).toContain('>print<')
  })

  it('leaves a block unhighlighted when WASM is unavailable without throwing', async () => {
    const themes = await loadSyntaxPair(syntaxThemePair())
    _setHighlightsWasmAvailableForTest(false)
    const processor = createMarkdownProcessor(themes)

    const html = String(processor.processSync('```python\nprint(1)\n```'))

    expect(html).toContain('<pre><code class="language-python">print(1)\n</code></pre>')
    expect(html).not.toContain('class="highlights"')
  })

  it('isolates a per-block tokenization error and dev-warns while highlighting the remaining blocks', async () => {
    await ensureHighlightsWasm()
    const realThemes = await loadSyntaxPair(syntaxThemePair())
    let calls = 0
    const flakyThemes = {
      get light(): Theme {
        calls += 1
        if (calls === 1)
          throw new Error('boom: single block tokenize failure')
        return realThemes.light
      },
      dark: realThemes.dark,
    }
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const processor = createMarkdownProcessor(flakyThemes)
      const html = String(processor.processSync('```json\n{"a":1}\n```\n\n```python\nprint(1)\n```'))

      // Block 1 degraded to plain without aborting the document.
      expect(html).toContain('<pre><code class="language-json">{"a":1}\n</code></pre>')
      // Block 2 still highlighted cleanly.
      expect(html).toContain('<pre class="highlights"><code class="language-python">')
      expect(html).toContain('>print<')
      expect(warn).toHaveBeenCalledWith(
        expect.stringContaining('failed to highlight a code block'),
        expect.any(Error),
      )
    }
    finally {
      warn.mockRestore()
    }
  })
})

describe('remote-image blocking in both processors', () => {
  it('replaces a remote image with the placeholder (never an <img src="https://...">)', async () => {
    for (const [name, render] of await processors()) {
      const html = render('![diagram](https://evil.example/x.png?leak=secret)')
      expect(html, name).not.toContain('<img')
      expect(html, name).not.toContain('src=')
      expect(html, name).toContain(BLOCKED_IMAGE_CHIP_TEXT)
      // The alt text (the writer's own description) is the fallback and must survive.
      expect(html, name).toContain('>diagram<')
      // ...and the URL is reachable only through a deliberate click, hardened by the
      // sibling link pass rather than a second URL policy.
      expect(html, name).toContain('href="https://evil.example/x.png?leak=secret"')
      expect(html, name).toContain('rel="noopener noreferrer nofollow"')
    }
  })

  it('blocks a protocol-relative src, and does not leave it clickable', async () => {
    for (const [name, render] of await processors()) {
      const html = render('![shot](//evil.example/x.png)')
      expect(html, name).not.toContain('<img')
      expect(html, name).toContain(BLOCKED_IMAGE_CHIP_TEXT)
      expect(html, name).toContain('shot')
      // rehypeMarkdownLinks unwraps the non-http(s) href, so the label is plain text.
      expect(html, name).not.toContain('href="//evil.example/x.png"')
    }
  })

  it('keeps a local image inside an external link hardened as an external anchor wrapping the local image marker', async () => {
    for (const [name, render] of await processors()) {
      const html = render('[![Logo](./logo.svg)](https://example.com)')
      expect(html, name).toContain('href="https://example.com"')
      expect(html, name).toContain(`${UNTRUSTED_LINK_ATTRIBUTE}=""`)
      expect(html, name).toContain(`class="${LOCAL_IMAGE_CLASS}"`)
      expect(html, name).toContain(`${LOCAL_IMAGE_ATTRIBUTE}="./logo.svg"`)
      expect(html, name).not.toContain('<img')
      expect(html, name).not.toContain('src=')
    }
  })

  it('keeps a local image inside a local link wrapped by the local-link marker span', async () => {
    for (const [name, render] of await processors()) {
      const html = render('[![Thumb](./thumb.png)](./doc.md)')
      expect(html, name).toContain(`${LOCAL_LINK_ATTRIBUTE}="./doc.md"`)
      expect(html, name).toContain(`class="${LOCAL_IMAGE_CLASS}"`)
      expect(html, name).toContain(`${LOCAL_IMAGE_ATTRIBUTE}="./thumb.png"`)
      expect(html, name).not.toContain('<a')
      expect(html, name).not.toContain('<img')
    }
  })

  it('passes data: and blob: images through untouched', async () => {
    for (const [name, render] of await processors()) {
      const data = render('![shot](data:image/png;base64,iVBORw0KGgo=)')
      expect(data, name).toContain('<img src="data:image/png;base64,iVBORw0KGgo=" alt="shot">')
      expect(data, name).not.toContain(BLOCKED_IMAGE_CHIP_TEXT)

      const blob = render('![shot](blob:http://localhost:3000/9a1f-uuid)')
      expect(blob, name).toContain('<img src="blob:http://localhost:3000/9a1f-uuid" alt="shot">')
      expect(blob, name).not.toContain(BLOCKED_IMAGE_CHIP_TEXT)
    }
  })

  // Disallowed raw HTML elements must never become DOM elements (only explicitly
  // allowlisted tags are constructed as MDAST nodes, and raw `<img>` routes
  // through `rehypeBlockRemoteImages` just like Markdown images). This pins the
  // exfiltration boundary so `<video>`, `<source>`, `<iframe>`, `<svg>`, etc.
  // stay escaped literal text and raw remote `<img>` never emits an `<img` tag.
  it('never renders disallowed raw HTML into elements and routes raw remote <img> through the blocker', async () => {
    const disallowedVectors = [
      '<video src="https://evil.example/v.mp4" autoplay></video>',
      '<picture><source srcset="https://evil.example/s.png"></picture>',
      '<audio src="https://evil.example/a.mp3"></audio>',
      '<iframe src="https://evil.example/f"></iframe>',
      '<svg><image href="https://evil.example/svg.png"/></svg>',
      '<embed src="https://evil.example/e">',
      '<object data="https://evil.example/o"></object>',
      '<input type="image" src="https://evil.example/i.png">',
      '<script>alert(1)</script>',
      '<style>body{background:url(https://evil.example/s.png)}</style>',
    ]
    for (const [name, render] of await processors()) {
      for (const vector of disallowedVectors) {
        const html = render(vector)
        expect(html, `${name}: ${vector}`).not.toMatch(/<(?:img|video|source|audio|iframe|svg|image|embed|object|input|picture|script|style)\b/i)
        expect(html, `${name}: ${vector}`).toContain('&#x3C;')
      }

      const rawRemoteImg = render('<img src="https://evil.example/raw.png" alt="Raw" onerror="alert(1)">')
      expect(rawRemoteImg, name).not.toContain('<img')
      expect(rawRemoteImg, name).not.toContain('src=')
      expect(rawRemoteImg, name).not.toContain('onerror')
      expect(rawRemoteImg, name).toContain(BLOCKED_IMAGE_CHIP_TEXT)
      expect(rawRemoteImg, name).toContain('>Raw<')
    }
  })

  // The other half of the rule above: dropping the run silently was the bug.
  it('keeps a bare angle-bracket run as readable text', async () => {
    for (const [name, render] of await processors()) {
      expect(render('Replace <old-token> with the new one'), name)
        .toContain('Replace &#x3C;old-token> with the new one')
      expect(render('Support a<b and c>d'), name).toContain('Support a&#x3C;b and c>d')
    }
  })

  it('blocks remote images on the renderWithPlainFallback path when highlighting throws', () => {
    // The fallback render must not become a hole in the policy.
    const throwing = {
      processSync: () => {
        throw new Error('highlighter boom')
      },
    } as unknown as Processor
    const html = expectHtmlDoc(renderWithPlainFallback(throwing, '![diagram](https://evil.example/x.png)'))
    expect(html).not.toContain('<img')
    expect(html).toContain(BLOCKED_IMAGE_CHIP_TEXT)
  })
})

describe('link hardening in both processors', () => {
  it('gives an http(s) link target=_blank and the full rel token set', async () => {
    for (const [name, render] of await processors()) {
      const html = render('[docs](https://example.com/a?b=c)')
      expect(html, name).toContain('href="https://example.com/a?b=c"')
      expect(html, name).toContain('target="_blank"')
      expect(html, name).toContain('rel="noopener noreferrer nofollow"')
      expect(html, name).not.toContain('noopener,')
    }
  })

  it('strips native title attributes from http(s) links', async () => {
    for (const [name, render] of await processors()) {
      const html = render('[docs](https://example.com/a "Spoofed title")')
      expect(html, name).toContain('href="https://example.com/a"')
      expect(html, name).toContain('target="_blank"')
      expect(html, name).toContain('rel="noopener noreferrer nofollow"')
      expect(html, name).toContain(`${UNTRUSTED_LINK_ATTRIBUTE}=""`)
      expect(html, name).not.toContain('title=')
    }
  })

  it('strips native title attributes from surviving inline data and blob images', async () => {
    for (const [name, render] of await processors()) {
      const dataHtml = render('[![logo](data:image/png;base64,iVBORw0KGgo= "Spoofed img title")](https://evil.example)')
      expect(dataHtml, name).toContain('<img src="data:image/png;base64,iVBORw0KGgo=" alt="logo">')
      expect(dataHtml, name).not.toContain('title=')

      const blobHtml = render('![shot](blob:http://localhost:3000/9a1f-uuid "Blob title")')
      expect(blobHtml, name).toContain('<img src="blob:http://localhost:3000/9a1f-uuid" alt="shot">')
      expect(blobHtml, name).not.toContain('title=')
    }
  })

  it('marks every surviving link untrusted, so a click reaches the prompt', async () => {
    for (const [name, render] of await processors()) {
      expect(render('[https://good.example](https://evil.example)'), name)
        .toContain(`${UNTRUSTED_LINK_ATTRIBUTE}=""`)
      expect(render('[x](javascript:alert(1))'), name).not.toContain('<a ')
    }
  })

  it('hardens every http(s) link in a document, not just the first', async () => {
    for (const [name, render] of await processors()) {
      const html = render('[one](https://a.example) and [two](http://b.example)')
      expect(html.match(/rel="noopener noreferrer nofollow"/g) ?? [], name).toHaveLength(2)
    }
  })

  it('turns local file and directory links into data-local-link spans while preserving formatted children', async () => {
    const cases: Array<[string, string, string]> = [
      ['[readme](./README.md)', './README.md', '>readme<'],
      ['[`src/app.ts`](src/app.ts)', 'src/app.ts', '<code>src/app.ts</code>'],
      ['[**docs**](../docs/)', '../docs/', '<strong>docs</strong>'],
      ['[abs](/tmp/a.txt)', '/tmp/a.txt', '>abs<'],
      ['[uri](file:///tmp/a.txt)', 'file:///tmp/a.txt', '>uri<'],
    ]
    for (const [name, render] of await processors()) {
      for (const [md, href, expectedChild] of cases) {
        const html = render(md)
        expect(html, `${name}: ${md}`).toContain(`<span ${LOCAL_LINK_ATTRIBUTE}="${href}">`)
        expect(html, `${name}: ${md}`).toContain(expectedChild)
        expect(html, `${name}: ${md}`).not.toContain('<a')
        expect(html, `${name}: ${md}`).not.toContain('href=')
        expect(html, `${name}: ${md}`).not.toContain(UNTRUSTED_LINK_ATTRIBUTE)
      }
    }
  })

  it('unwraps non-http(s), non-local, and dangerous links to plain text', async () => {
    for (const [name, render] of await processors()) {
      for (const href of [
        'mailto:a@b.example',
        'tel:+15551234',
        'javascript:alert(1)',
        '//evil.example/x',
        'file://evil.example/x',
        'file:////evil.example/share/x',
        '\\\\\\\\srv\\\\share\\\\x',
        '/\\evil.example/share/x',
        '%5c%5cevil.example%5cshare%5cx',
        'HttPs://a.example',
        '#',
        '#foo%00bar',
        '#foo%0Abar',
        'javascript%3aalert(1)',
        'x://evil.example/a',
        'example.com:8080/x',
      ]) {
        const html = render(`[label](${href})`)
        expect(html, `${name}: ${href}`).not.toContain('<a')
        expect(html, `${name}: ${href}`).not.toContain(LOCAL_LINK_ATTRIBUTE)
        expect(html, `${name}: ${href}`).not.toContain(FRAGMENT_LINK_ATTRIBUTE)
        expect(html, `${name}: ${href}`).not.toContain(href)
        expect(html, `${name}: ${href}`).toContain('label')
      }
    }
  })

  it('hardens a link with empty text instead of dropping it', async () => {
    for (const [name, render] of await processors()) {
      const html = render('[](https://example.com/x)')
      expect(html, name).toContain('href="https://example.com/x"')
      expect(html, name).toContain('target="_blank"')
      expect(html, name).toContain('rel="noopener noreferrer nofollow"')
      expect(html, name).toContain('></a>')
    }
  })

  it('leaves a document with no links untouched', async () => {
    for (const [name, render] of await processors()) {
      const html = render('plain text with no link at all')
      expect(html, name).toContain('plain text with no link at all')
      expect(html, name).not.toContain('<a')
    }
  })
})

describe('rich blocks (mermaid and carousel)', () => {
  let sharedRichProcessors: Promise<Array<readonly [string, (md: string) => MarkdownRenderOutput]>> | null = null

  function richProcessors(): Promise<Array<readonly [string, (md: string) => MarkdownRenderOutput]>> {
    sharedRichProcessors ??= (async () => {
      await ensureHighlightsWasm()
      const themes = await loadSyntaxPair(syntaxThemePair())
      const highlighted = createMarkdownProcessor(themes)
      return [
        [
          'createMarkdownProcessor',
          (md: string) => renderWithPlainFallback(highlighted, md),
        ] as const,
        [
          'plainMarkdownProcessor',
          (md: string) => renderPlainOrSource(md),
        ] as const,
      ]
    })()
    return sharedRichProcessors
  }

  it('keeps the fast path for plain Markdown and splits top-level mermaid and carousel blocks into typed segments', async () => {
    for (const [name, run] of await richProcessors()) {
      const plain = run('# Hello\n\nPlain prose.')
      expect(plain.document, name).toEqual(plainRenderedMarkdown('<h1 data-md-anchor="hello">Hello</h1>\n<p>Plain prose.</p>'))

      const md = [
        'Intro paragraph.',
        '',
        '```mermaid',
        'flowchart LR',
        '  A --> B',
        '```',
        '',
        '````carousel',
        'Slide 1 prose',
        '<!-- slide -->',
        '```mermaid',
        'pie',
        '  "A": 50',
        '```',
        '````',
        '',
        'Outro paragraph.',
      ].join('\n')

      const out = run(md)
      expect(out.parsed, name).toBe(true)
      expect(out.document.kind, name).toBe('rich')
      if (out.document.kind !== 'rich')
        continue

      const segs = out.document.segments
      expect(segs.map(s => s.kind), name).toEqual(['html', 'mermaid', 'carousel', 'html'])

      const mermaidSeg = segs[1]!
      expect(mermaidSeg.kind).toBe('mermaid')
      if (mermaidSeg.kind === 'mermaid') {
        expect(mermaidSeg.source).toBe('flowchart LR\n  A --> B')
        expect(mermaidSeg.open).toBe(false)
        expect(mermaidSeg.sourceHtml).toContain('<pre')
        if (name === 'createMarkdownProcessor')
          expect(mermaidSeg.sourceHtml).toContain('class="highlights"')
      }

      const carouselSeg = segs[2]!
      expect(carouselSeg.kind).toBe('carousel')
      if (carouselSeg.kind === 'carousel') {
        expect(carouselSeg.open).toBe(false)
        expect(carouselSeg.slides).toHaveLength(2)
        expect(carouselSeg.slides[0]!.segments).toEqual([
          { kind: 'html', html: '<p>Slide 1 prose</p>' },
        ])
        expect(carouselSeg.slides[1]!.segments[0]?.kind).toBe('mermaid')
      }
    }
  })

  it('marks unclosed streaming mermaid and carousel fences open: true', async () => {
    for (const [name, run] of await richProcessors()) {
      const openMermaid = run('```mermaid\nflowchart LR\n  A --> B')
      expect(openMermaid.document.kind, name).toBe('rich')
      if (openMermaid.document.kind === 'rich') {
        const seg = openMermaid.document.segments[0]
        expect(seg?.kind === 'mermaid' && seg.open, name).toBe(true)
      }

      const openCarousel = run('````carousel\nSlide 1\n<!-- slide -->\nSlide 2')
      expect(openCarousel.document.kind, name).toBe('rich')
      if (openCarousel.document.kind === 'rich') {
        const seg = openCarousel.document.segments[0]
        expect(seg?.kind === 'carousel' && seg.open, name).toBe(true)
      }
    }
  })

  it('resolves document-level link references and footnotes across mermaid/carousel boundaries while isolating definitions across carousel slides', async () => {
    const md = [
      'Read [the spec][spec] and note[^doc].',
      '',
      '```mermaid',
      'flowchart LR',
      '  A --> B',
      '```',
      '',
      '````carousel',
      'Slide one [ref][1]',
      '',
      '[1]: https://slide-one.example',
      '<!-- slide -->',
      'Slide two [ref][1]',
      '',
      '[1]: https://slide-two.example',
      '````',
      '',
      '[spec]: https://spec.example',
      '[^doc]: Top-level footnote.',
    ].join('\n')

    for (const [name, run] of await richProcessors()) {
      const out = run(md)
      expect(out.document.kind, name).toBe('rich')
      if (out.document.kind !== 'rich')
        continue
      const [firstHtml, , carouselSeg, tailHtml] = out.document.segments
      expect(firstHtml?.kind === 'html' && firstHtml.html, name).toContain('href="https://spec.example"')
      expect(tailHtml?.kind === 'html' && tailHtml.html, name).toContain('Top-level footnote.')
      expect(carouselSeg?.kind).toBe('carousel')
      if (carouselSeg?.kind === 'carousel') {
        const s0 = carouselSeg.slides[0]!.segments[0]
        const s1 = carouselSeg.slides[1]!.segments[0]
        expect(s0?.kind === 'html' && s0.html, name).toContain('href="https://slide-one.example"')
        expect(s0?.kind === 'html' && s0.html, name).not.toContain('slide-two.example')
        expect(s1?.kind === 'html' && s1.html, name).toContain('href="https://slide-two.example"')
        expect(s1?.kind === 'html' && s1.html, name).not.toContain('slide-one.example')
      }
    }
  })

  it('caps carousel nesting at depth 1 and runs the full security hardening tail inside every slide', async () => {
    const md = [
      '`````carousel',
      '![leak](https://evil.example/a.png)',
      '[ext](https://example.com "Spoof")',
      '[js](javascript:alert(1))',
      '<img src="https://evil.example/raw.png">',
      '<!-- slide -->',
      '````carousel',
      'Nested slide',
      '````',
      '`````',
    ].join('\n')

    for (const [name, run] of await richProcessors()) {
      const out = run(md)
      expect(out.document.kind, name).toBe('rich')
      if (out.document.kind !== 'rich')
        continue
      const carousel = out.document.segments[0]
      expect(carousel?.kind).toBe('carousel')
      if (carousel?.kind !== 'carousel')
        continue

      const slide0 = carousel.slides[0]!.segments[0]
      expect(slide0?.kind).toBe('html')
      if (slide0?.kind === 'html') {
        expect(slide0.html, name).not.toContain('<img')
        expect(slide0.html, name).toContain(BLOCKED_IMAGE_CHIP_TEXT)
        expect(slide0.html, name).toContain('rel="noopener noreferrer nofollow"')
        expect(slide0.html, name).not.toContain('title=')
        expect(slide0.html, name).not.toContain('javascript:')
        expect(slide0.html, name).not.toContain('src=')
      }

      // Inner carousel stays plain code HTML rather than recursing to depth 2.
      const slide1 = carousel.slides[1]!.segments[0]
      expect(slide1?.kind, name).toBe('html')
      if (slide1?.kind === 'html')
        expect(slide1.html, name).toContain('Nested slide')
    }
  })

  it('extracts nested mermaid and carousel blocks inside blockquotes/lists into empty nestedSlots and strips forged data-md-rich-slot attributes', async () => {
    const md = [
      '> ```mermaid',
      '> flowchart LR',
      '>   A --> B',
      '> ```',
      '',
      '- ````carousel',
      '  Slide A',
      '  ````',
      '',
      `<div ${RICH_SLOT_ATTRIBUTE}="0">forged</div>`,
    ].join('\n')

    for (const [name, run] of await richProcessors()) {
      const out = run(md)
      expect(out.document.kind, name).toBe('rich')
      if (out.document.kind !== 'rich')
        continue
      expect(out.document.segments).toHaveLength(1)
      const htmlSeg = out.document.segments[0]!
      expect(htmlSeg.kind).toBe('html')
      if (htmlSeg.kind !== 'html')
        continue

      // Empty slot elements (no duplicate <pre> inside the placeholder div).
      expect(htmlSeg.html, name).toContain(`<div ${RICH_SLOT_ATTRIBUTE}="0"></div>`)
      expect(htmlSeg.html, name).toContain(`<div ${RICH_SLOT_ATTRIBUTE}="1"></div>`)
      expect(htmlSeg.html, name).not.toContain('<pre')
      // Forged slot attribute on raw `<div>` is dropped; only the inner prose survives.
      expect(htmlSeg.html, name).not.toContain(`<div>forged</div>`)
      expect(htmlSeg.html, name).toContain('<div><p>forged</p></div>')
      expect(htmlSeg.html, name).not.toContain(`${RICH_SLOT_ATTRIBUTE}="0">forged`)

      expect(htmlSeg.nestedSlots?.['0']?.kind).toBe('mermaid')
      expect(htmlSeg.nestedSlots?.['1']?.kind).toBe('carousel')
    }
  })

  it('degrades a stack overflow inside a carousel slide to escaped source (parsed: false) with no second parse', () => {
    const slidePayload = 'deep slide content'
    const fullDoc = `\`\`\`\`carousel\n${slidePayload}\n\`\`\`\``
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const prototype = Object.getPrototypeOf(plainMarkdownProcessor) as {
      processSync: (value: unknown) => unknown
    }
    const origProcessSync = prototype.processSync
    const spy = vi.spyOn(prototype, 'processSync').mockImplementation(function (this: unknown, input: unknown) {
      if (typeof input === 'object' && input !== null && (input as { value?: unknown }).value === slidePayload)
        throw new RangeError('Maximum call stack size exceeded')
      return origProcessSync.call(this, input)
    })
    try {
      const out = renderWithPlainFallback(plainMarkdownProcessor as unknown as Processor, fullDoc)
      expect(out.parsed).toBe(false)
      const html = expectHtmlDoc(out)
      expect(html).toContain(MARKDOWN_SOURCE_FALLBACK_ATTRIBUTE)
      expect(html).toContain(slidePayload)
      // Top-level call + 1 recursive slide call; no fallback second top-level parse.
      expect(spy).toHaveBeenCalledTimes(2)
    }
    finally {
      spy.mockRestore()
      warn.mockRestore()
    }

    // Top-level raiseStackOverflowFor compatibility still holds.
    const warn2 = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const overflowSpy = raiseStackOverflowFor(plainMarkdownProcessor, fullDoc)
    try {
      const out = renderWithPlainFallback(plainMarkdownProcessor as unknown as Processor, fullDoc)
      expect(out.parsed).toBe(false)
      expect(expectHtmlDoc(out)).toContain(MARKDOWN_SOURCE_FALLBACK_ATTRIBUTE)
      expect(overflowSpy).toHaveBeenCalledTimes(1)
    }
    finally {
      overflowSpy.mockRestore()
      warn2.mockRestore()
    }
  })
})

describe('reviewable Markdown blocks', () => {
  it.each(['flat', 'quoted'])('retains external table definitions in the %s saved preview', (placement) => {
    const rows = ['| Check |', '| --- |', '| [Run results][ci] |']
    const table = placement === 'quoted'
      ? rows.map(line => `> ${line}`).join('\n')
      : rows.join('\n')
    const text = `${table}\n\n[unused]: https://example.com/unused\n[ci]: https://example.com/build`
    const document = renderPlainOrSource(text, { artifactBlocks: true }).document
    if (document.kind !== 'rich')
      throw new Error('The reviewable table is missing.')
    const segment = document.segments.flatMap(segment => segment.kind === 'html'
      ? Object.values(segment.nestedSlots ?? {})
      : [segment]).find(slot => slot.kind === 'table')
    if (!segment)
      throw new Error('The saved table source is missing.')
    expect(segment.artifact.source).toBe(placement === 'quoted'
      ? table.slice(2)
      : table)
    expect(segment.sourceHtml).toContain('https://example.com/build')
    const preview = segment.artifact.markdownPreview ?? ''
    expect(preview).not.toContain('https://example.com/unused')
    expect(collectRenderedMarkdownHtml(renderPlainOrSource(preview).document).join('')).toContain('href="https://example.com/build"')
  })

  it.each([
    ['csv', ' ', '\n'],
    ['tsv', '\t\n\t', '\n'],
    ['csv', 'Name,Time', '\r'],
  ])('keeps valid %s data in a finalized fence', (kind, body, newline) => {
    const text = [`\`\`\`${kind}`, body, '```'].join(newline)
    const document = renderPlainOrSource(text, { artifactBlocks: true }).document
    expect(document).toMatchObject({
      kind: 'rich',
      segments: [
        {
          kind: 'table',
          artifact: { kind, source: body },
        },
      ],
    })
  })

  it('keeps exact UTF-8 offsets and creates independent slots for identical tables', () => {
    const table = '| Name | Time |\r\n| --- | --- |\r\n| A | 2 |'
    const text = `🙂\r\n\r\n${table}\r\n\r\n${table}`
    const doc = renderPlainOrSource(text, { artifactBlocks: true }).document
    expect(doc.kind).toBe('rich')
    if (doc.kind !== 'rich')
      return
    const tables = doc.segments.filter(segment => segment.kind === 'table')
    expect(tables).toHaveLength(2)
    const bytes = new TextEncoder().encode(text)
    for (const segment of tables) {
      const { startByte, endByte, source } = segment.artifact
      expect(new TextDecoder().decode(bytes.slice(startByte, endByte))).toBe(table)
      expect(source).toBe(table)
      expect(segment.sourceHtml).toContain('<table>')
    }
    expect(tables[0]?.artifact.startByte).not.toBe(tables[1]?.artifact.startByte)
    expect(renderPlainOrSource(text).document.kind).toBe('html')
  })

  it('keeps exact nested source while supplying standalone Markdown for every nested visual', () => {
    const text = [
      '> - Review',
      '>',
      '>   ~~~~mermaid',
      '>   graph LR',
      '>     A["List > Queue"] --> B',
      '>   ~~~~',
      '>',
      '>   ~~~~carousel',
      '>   > A literal slide quote.',
      '>   ---',
      '>   Next slide.',
      '>   ~~~~',
      '>',
      '>   | State | Value |',
      '>   | --- | --- |',
      '>   | Queue | **ready** |',
    ].join('\r\n')
    const document = renderPlainOrSource(text, { artifactBlocks: true }).document
    if (document.kind !== 'rich')
      throw new Error('The nested visual slots are missing.')
    const slots = document.segments.flatMap(segment => segment.kind === 'html'
      ? Object.values(segment.nestedSlots ?? {})
      : [])
    expect(slots.map(slot => slot.kind)).toEqual(['mermaid', 'carousel', 'table'])
    const bytes = new TextEncoder().encode(text)
    for (const slot of slots) {
      const artifact = slot.artifact
      expect(artifact).toBeDefined()
      if (!artifact)
        continue
      expect(new TextDecoder().decode(bytes.slice(artifact.startByte, artifact.endByte))).toBe(artifact.source)
      expect(artifact.source).toContain('\r\n>   ')
    }
    const preview = slots.map(slot => slot.artifact?.markdownPreview)
    expect(preview[0]).toContain('  A["List > Queue"] --> B')
    expect(preview[1]).toContain('> A literal slide quote.')
    const table = renderPlainOrSource(preview[2] ?? '').document
    expect(table).toMatchObject({
      kind: 'html',
      html: expect.stringContaining('<strong>ready</strong>'),
    })
  })

  it.each(['csv', 'tsv'])('requires a closing %s fence when a quote ends', (language) => {
    const source = [
      `> \`\`\`${language}`,
      '> name,value',
      '> A,3',
      '',
      'After the quote.',
    ].join('\n')
    const document = renderPlainOrSource(source, { artifactBlocks: true }).document
    expect(document.kind).toBe('html')
  })

  it.each([
    ['', 'The table requires a header.'],
    [
      'a'.repeat(MAX_ARTIFACT_MARKUP_BYTES + 1),
      `The table exceeds the ${MAX_ARTIFACT_MARKUP_BYTES}-byte limit.`,
    ],
  ])('explains why a completed delimited block cannot be saved', (source, diagnostic) => {
    const document = renderPlainOrSource(`\`\`\`csv\n${source}\n\`\`\``, { artifactBlocks: true }).document
    expect(document.kind).toBe('html')
    if (document.kind === 'html')
      expect(document.html).toContain(diagnostic)
  })

  it('uses parsed fence content in a quote and leaves incomplete fences in code view', () => {
    const text = [
      '> ```csv',
      '> name,value',
      '> A,3',
      '> ```',
      '',
      '```tsv',
      'name\tvalue',
    ].join('\n')
    const doc = renderPlainOrSource(text, { artifactBlocks: true }).document
    expect(doc.kind).toBe('rich')
    if (doc.kind !== 'rich')
      return
    const slots = doc.segments.flatMap(segment => segment.kind === 'html'
      ? Object.values(segment.nestedSlots ?? {})
      : [])
    expect(slots).toMatchObject([
      {
        kind: 'table',
        artifact: { kind: 'csv', source: 'name,value\nA,3' },
      },
    ])
    expect(doc.segments.some(segment => segment.kind === 'table')).toBe(false)
  })
})

describe('heading anchors and source lines', () => {
  it('converts fragment-only links into data-fragment-link spans with title stripped and preserves GFM footnotes without global IDs', () => {
    const md = [
      '[Jump](#foo "spoofed")',
      '',
      'See note[^1].',
      '',
      '[^1]: Footnote detail.',
    ].join('\n')
    const html = expectHtmlDoc(renderPlainOrSource(md))
    expect(html).toContain(`<span ${FRAGMENT_LINK_ATTRIBUTE}="#foo">Jump</span>`)
    expect(html).not.toContain('spoofed')
    expect(html).toContain(`<span ${FRAGMENT_LINK_ATTRIBUTE}="#user-content-fn-1" ${MARKDOWN_ANCHOR_ATTRIBUTE}="user-content-fnref-1">1</span>`)
    expect(html).toContain(`<li ${MARKDOWN_ANCHOR_ATTRIBUTE}="user-content-fn-1">`)
    expect(html).toContain(`<span ${FRAGMENT_LINK_ATTRIBUTE}="#user-content-fnref-1" data-footnote-backref="">`)
    expect(html).not.toMatch(/\bid=/u)
    expect(html).not.toContain('footnote-label')
    expect(html).not.toContain('aria-describedby')
  })

  it('assigns deduplicated heading anchors with a fresh slugger per render and omits empty slugs', () => {
    const md = '# Heading\n\n## Heading\n\n## L123\n\n# !!!'
    const first = expectHtmlDoc(renderPlainOrSource(md))
    const second = expectHtmlDoc(renderPlainOrSource(md))
    expect(first).toBe(second)
    expect(first).toContain(`<h1 ${MARKDOWN_ANCHOR_ATTRIBUTE}="heading">Heading</h1>`)
    expect(first).toContain(`<h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="heading-1">Heading</h2>`)
    expect(first).toContain(`<h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="l123">L123</h2>`)
    expect(first).toContain('<h1>!!!</h1>')
  })

  it('emits source-line attributes, rich-slot line bounds, and anchor maps only when sourceLines is true, never inside carousel slides', () => {
    const md = [
      '# Top',
      '',
      'Paragraph line.',
      '',
      '```mermaid',
      'flowchart LR',
      '  A --> B',
      '```',
      '',
      '````carousel',
      '# Slide Heading',
      '<!-- slide -->',
      'Slide two',
      '````',
      '',
      'Note[^1].',
      '',
      '[^1]: Footnote body.',
    ].join('\n')

    const withoutLines = renderPlainOrSource(md, { artifactBlocks: false, sourceLines: false }).document
    expect(withoutLines.anchors).toBeUndefined()
    expect(withoutLines.kind).toBe('rich')
    if (withoutLines.kind === 'rich') {
      for (const seg of withoutLines.segments) {
        if (seg.kind === 'html')
          expect(seg.html).not.toContain(MARKDOWN_LINE_START_ATTRIBUTE)
        else
          expect(seg.lineStart).toBeUndefined()
      }
    }

    const withLines = renderPlainOrSource(md, { sourceLines: true }).document
    expect(withLines.anchors).toEqual({
      'top': 1,
      'user-content-fnref-1': 16,
      'user-content-fn-1': 18,
    })
    expect(withLines.kind).toBe('rich')
    if (withLines.kind === 'rich') {
      const firstHtml = withLines.segments[0]
      expect(firstHtml?.kind).toBe('html')
      if (firstHtml?.kind === 'html') {
        expect(firstHtml.html).toContain(`<h1 ${MARKDOWN_ANCHOR_ATTRIBUTE}="top" ${MARKDOWN_LINE_START_ATTRIBUTE}="1" ${MARKDOWN_LINE_END_ATTRIBUTE}="1">Top</h1>`)
        expect(firstHtml.html).toContain(`<p ${MARKDOWN_LINE_START_ATTRIBUTE}="3" ${MARKDOWN_LINE_END_ATTRIBUTE}="3">Paragraph line.</p>`)
      }
      const mermaid = withLines.segments[1]
      expect(mermaid?.kind).toBe('mermaid')
      if (mermaid?.kind === 'mermaid') {
        expect(mermaid.lineStart).toBe(5)
        expect(mermaid.lineEnd).toBe(8)
      }
      const carousel = withLines.segments[2]
      expect(carousel?.kind).toBe('carousel')
      if (carousel?.kind === 'carousel') {
        expect(carousel.lineStart).toBe(10)
        expect(carousel.lineEnd).toBe(14)
        const slideSeg = carousel.slides[0]?.segments[0]
        expect(slideSeg?.kind).toBe('html')
        if (slideSeg?.kind === 'html') {
          expect(slideSeg.html).toContain(`${MARKDOWN_ANCHOR_ATTRIBUTE}="slide-heading"`)
          expect(slideSeg.html).not.toContain(MARKDOWN_LINE_START_ATTRIBUTE)
        }
      }
    }

    // Table rich slots (artifactBlocks=true) and nested rich-slot placeholders emit line bounds only when sourceLines=true.
    const tableAndNestedMd = [
      '| Col A | Col B |',
      '| --- | --- |',
      '| 1 | 2 |',
      '',
      '- item',
      '',
      '  ```mermaid',
      '  graph TD',
      '    A --> B',
      '  ```',
    ].join('\n')

    const artifactsNoLines = renderPlainOrSource(tableAndNestedMd, { artifactBlocks: true, sourceLines: false }).document
    expect(artifactsNoLines.kind).toBe('rich')
    if (artifactsNoLines.kind === 'rich') {
      const tableSeg = artifactsNoLines.segments.find(seg => seg.kind === 'table')
      expect(tableSeg?.kind).toBe('table')
      expect(tableSeg?.lineStart).toBeUndefined()
      expect(tableSeg?.lineEnd).toBeUndefined()
      const listHtml = artifactsNoLines.segments.find(seg => seg.kind === 'html')
      expect(listHtml?.kind).toBe('html')
      if (listHtml?.kind === 'html') {
        expect(listHtml.html).toContain('data-md-rich-slot="')
        expect(listHtml.html).not.toContain(MARKDOWN_LINE_START_ATTRIBUTE)
      }
    }

    const artifactsWithLines = renderPlainOrSource(tableAndNestedMd, { artifactBlocks: true, sourceLines: true }).document
    expect(artifactsWithLines.kind).toBe('rich')
    if (artifactsWithLines.kind === 'rich') {
      const tableSeg = artifactsWithLines.segments.find(seg => seg.kind === 'table')
      expect(tableSeg?.kind).toBe('table')
      expect(tableSeg?.lineStart).toBe(1)
      expect(tableSeg?.lineEnd).toBe(3)
      const listHtml = artifactsWithLines.segments.find(seg => seg.kind === 'html')
      expect(listHtml?.kind).toBe('html')
      if (listHtml?.kind === 'html') {
        expect(listHtml.html).toMatch(
          new RegExp(`data-md-rich-slot="[^"]+"[^>]*${MARKDOWN_LINE_START_ATTRIBUTE}="7"[^>]*${MARKDOWN_LINE_END_ATTRIBUTE}="10"`),
        )
      }
    }

    // Blocked remote images with fragment-only src must unwrap to plain text rather than becoming fragment links.
    const blockedFragImg = renderPlainOrSource('![diagram](#summary)').document
    const blockedImgHtml = expectHtmlDoc(blockedFragImg)
    expect(blockedImgHtml).not.toContain('data-fragment-link')
    expect(blockedImgHtml).toContain('diagram')

    // Headings named `Constructor` and `Prototype` are recorded in `doc.anchors` when `sourceLines` is enabled.
    const ctorDoc = renderPlainOrSource('## Constructor\n\n## Prototype\n', { sourceLines: true }).document
    expect(ctorDoc.anchors).toEqual({
      constructor: 1,
      prototype: 3,
    })

    // Nested closed 0-slide carousels omit source-line attributes on their mount placeholder.
    const emptyNestedCarousel = [
      '- outer item',
      '',
      '  ````carousel',
      '  ````',
    ].join('\n')
    const emptyCarouselDoc = renderPlainOrSource(emptyNestedCarousel, { sourceLines: true }).document
    expect(emptyCarouselDoc.kind).toBe('rich')
    if (emptyCarouselDoc.kind === 'rich') {
      const htmlSeg = emptyCarouselDoc.segments.find(seg => seg.kind === 'html')
      expect(htmlSeg?.kind).toBe('html')
      if (htmlSeg?.kind === 'html')
        expect(htmlSeg.html).not.toMatch(new RegExp(`data-md-rich-slot="[^"]+"[^>]*${MARKDOWN_LINE_START_ATTRIBUTE}`))
    }
  })
})

describe('<details> and <summary> rendering', () => {
  it('renders blank-line separated, compact, single-line, and open <details> blocks', async () => {
    for (const [name, render] of await processors()) {
      const withBlankLine = render([
        '<details>',
        '<summary>See **summary** with `code`</summary>',
        '',
        'Body **text** and a list:',
        '',
        '- item 1',
        '',
        '</details>',
      ].join('\n'))
      expect(withBlankLine, name).toContain(`<details ${MARKDOWN_DETAILS_ATTRIBUTE}="0">`)
      expect(withBlankLine, name).toContain('<summary>See <strong>summary</strong> with <code>code</code></summary>')
      expect(withBlankLine, name).toContain('<p>Body <strong>text</strong> and a list:</p>')
      expect(withBlankLine, name).toContain('<li>item 1</li>')

      const compact = render([
        '<details open>',
        '<summary>Compact</summary>',
        'Body **bold** without blank line',
        '</details>',
      ].join('\n'))
      expect(compact, name).toContain(`<details open ${MARKDOWN_DETAILS_ATTRIBUTE}="0">`)
      expect(compact, name).toContain('<summary>Compact</summary>')
      expect(compact, name).toContain('<p>Body <strong>bold</strong> without blank line</p>')

      const singleLine = render('<details><summary>One</summary>Inline **body**</details>')
      expect(singleLine, name).toContain(`<details ${MARKDOWN_DETAILS_ATTRIBUTE}="0">`)
      expect(singleLine, name).toContain('<summary>One</summary>')
      expect(singleLine, name).toContain('<p>Inline <strong>body</strong></p>')

      const noSummary = render('<details>\n\nBody only\n\n</details>')
      expect(noSummary, name).toContain(`<details ${MARKDOWN_DETAILS_ATTRIBUTE}="0">`)
      expect(noSummary, name).toContain('<summary>Details</summary>')
      expect(noSummary, name).toContain('<p>Body only</p>')
    }
  })

  it('keeps unclosed <details>, stray tags, and inline prose mentions as literal text', async () => {
    for (const [name, render] of await processors()) {
      const unclosed = render('<details>\n<summary>Streaming</summary>\n\nHalf-written **body**')
      expect(unclosed, name).not.toContain('<details')
      expect(unclosed, name).not.toContain('<summary')
      expect(unclosed, name).toContain('&#x3C;details>')
      expect(unclosed, name).toContain('&#x3C;summary>Streaming&#x3C;/summary>')
      expect(unclosed, name).toContain('<strong>body</strong>')

      const strayClose = render('</details>')
      expect(strayClose, name).not.toContain('<details')
      expect(strayClose, name).toContain('&#x3C;/details>')

      const straySummary = render('<summary>Orphan</summary>')
      expect(straySummary, name).not.toContain('<summary')
      expect(straySummary, name).toContain('&#x3C;summary>Orphan&#x3C;/summary>')

      const inlineProse = render('Currently, we render <details> and <summary> tags in messages.')
      expect(inlineProse, name).not.toContain('<details')
      expect(inlineProse, name).not.toContain('<summary')
      expect(inlineProse, name).toContain('&#x3C;details>')
      expect(inlineProse, name).toContain('&#x3C;summary>')
    }
  })

  it('strips disallowed attributes and keeps raw HTML inside <details> and <summary> escaped', async () => {
    const hostile = [
      '<details open onclick="alert(1)" style="color:red" id="evil" class="x" title="spoof">',
      '<summary onclick="alert(2)" title="spoof"><img src="https://evil.example/a.png">Safe</summary>',
      '<script>alert(3)</script>',
      '<video src="https://evil.example/v.mp4"></video>',
      '![remote](https://evil.example/b.png)',
      '</details>',
    ].join('\n')

    for (const [name, render] of await processors()) {
      const html = render(hostile)
      expect(html, name).toContain(`<details open ${MARKDOWN_DETAILS_ATTRIBUTE}="0">`)
      expect(html, name).not.toMatch(/onclick|style=|id="evil"|class="x"|title="spoof"/i)
      expect(html, name).not.toMatch(/<(?:img|script|video)\b/i)
      expect(html, name).toContain(BLOCKED_IMAGE_CHIP_TEXT)
      expect(html, name).toContain('Safe</summary>')
      expect(html, name).toContain('&#x3C;script>alert(3)&#x3C;/script>')
    }
  })

  it('ignores </details> inside fenced code blocks and inline code spans within compact <details>', () => {
    const md = [
      '<details>',
      '<summary>Code example</summary>',
      'Mention `</details>` inline.',
      '```html',
      '<details><summary>Inside fence</summary></details>',
      '```',
      'After fence.',
      '</details>',
    ].join('\n')
    const html = expectHtmlDoc(renderPlainOrSource(md))
    expect(html).toContain(`<details ${MARKDOWN_DETAILS_ATTRIBUTE}="0">`)
    expect(html).toContain('<code>&#x3C;/details></code>')
    expect(html).toContain('<code class="language-html">&#x3C;details>&#x3C;summary>Inside fence&#x3C;/summary>&#x3C;/details>\n</code>')
    expect(html).toContain('<p>After fence.</p>')
  })

  it('supports nested <details>, consecutive blocks, containers, rich slots, and source lines', () => {
    const nested = [
      '<details>',
      '<summary>Outer</summary>',
      '',
      '<details open>',
      '<summary>Inner</summary>',
      '',
      '## Hidden Heading',
      '',
      '```mermaid',
      'flowchart LR',
      '  A --> B',
      '```',
      '',
      '</details>',
      '',
      '</details>',
      '',
      '> <details>',
      '> <summary>Quoted</summary>',
      '> Quoted body',
      '> </details>',
    ].join('\n')

    const doc = renderPlainOrSource(nested, { sourceLines: true }).document
    expect(doc.kind).toBe('rich')
    expect(doc.anchors).toEqual({ 'hidden-heading': 7 })
    if (doc.kind === 'rich') {
      const htmlSeg = doc.segments.find(seg => seg.kind === 'html')
      expect(htmlSeg?.kind).toBe('html')
      if (htmlSeg?.kind === 'html') {
        expect(htmlSeg.html).toMatch(new RegExp(`<details[^>]*${MARKDOWN_DETAILS_ATTRIBUTE}="0"`))
        expect(htmlSeg.html).toMatch(new RegExp(`<details[^>]*open[^>]*${MARKDOWN_DETAILS_ATTRIBUTE}="1"`))
        expect(htmlSeg.html).toMatch(new RegExp(`<details[^>]*${MARKDOWN_DETAILS_ATTRIBUTE}="2"`))
        expect(htmlSeg.html).toContain(`${MARKDOWN_LINE_START_ATTRIBUTE}="1"`)
        expect(htmlSeg.html).toContain(`${MARKDOWN_LINE_END_ATTRIBUTE}="16"`)
        expect(htmlSeg.html).toContain('<blockquote')
        expect(htmlSeg.html).toContain(RICH_SLOT_ATTRIBUTE)
        expect(Object.values(htmlSeg.nestedSlots ?? {}).some(slot => slot.kind === 'mermaid')).toBe(true)
      }
    }

    // Consecutive blocks with no blank line between them render as two sibling `<details>`.
    const consecutive = [
      '<details><summary>First</summary>One</details>',
      '<details open><summary>Second</summary>Two</details>',
    ].join('\n')
    const consecutiveHtml = expectHtmlDoc(renderPlainOrSource(consecutive))
    expect(consecutiveHtml).toContain(`<details ${MARKDOWN_DETAILS_ATTRIBUTE}="0"><summary>First</summary><p>One</p></details>`)
    expect(consecutiveHtml).toContain(`<details open ${MARKDOWN_DETAILS_ATTRIBUTE}="1"><summary>Second</summary><p>Two</p></details>`)
  })

  it('caps deep <details> nesting without overflowing the stack', () => {
    const depth = 40
    const deep = `${'<details><summary>L</summary>\n'.repeat(depth)}leaf\n${'</details>\n'.repeat(depth)}`
    const html = expectHtmlDoc(renderPlainOrSource(deep))
    expect(html).toContain('<details ')
    expect(html).toContain('leaf')
  })

  it('handles attribute variants, self-closing or malformed tags, and summary edge cases', () => {
    // Uppercase, valued open attribute, multi-line opening tag, and whitespace in closing tag.
    const variants = [
      '<DETAILS OPEN="open"><SUMMARY>Upper</SUMMARY>Body</DETAILS >',
      '',
      '<details\n  open\n  data-extra="drop"\n><summary data-x=\'1\'>Multi</summary>Body</details>',
    ].join('\n')
    const variantsHtml = expectHtmlDoc(renderPlainOrSource(variants))
    expect(variantsHtml).toContain(`<details open ${MARKDOWN_DETAILS_ATTRIBUTE}="0"><summary>Upper</summary><p>Body</p></details>`)
    expect(variantsHtml).toContain(`<details open ${MARKDOWN_DETAILS_ATTRIBUTE}="1"><summary>Multi</summary><p>Body</p></details>`)
    expect(variantsHtml).not.toContain('data-extra')
    expect(variantsHtml).not.toContain('data-x')

    // Self-closing and malformed tags remain literal text.
    const selfClosing = expectHtmlDoc(renderPlainOrSource('<details/><summary/>'))
    expect(selfClosing).not.toContain('<details')
    expect(selfClosing).toContain('&#x3C;details/>&#x3C;summary/>')

    const malformed = expectHtmlDoc(renderPlainOrSource('<details attr="unterminated>Body</details>'))
    expect(malformed).not.toContain('<details')
    expect(malformed).toContain('&#x3C;details attr="unterminated>Body&#x3C;/details>')

    // Unclosed `<summary>` stays literal text in the body while `<details>` gets the default summary; a second `<summary>` stays literal text.
    const unclosedSummary = expectHtmlDoc(renderPlainOrSource('<details>\n<summary>No close\n\nBody\n</details>'))
    expect(unclosedSummary).toContain(`<details ${MARKDOWN_DETAILS_ATTRIBUTE}="0">`)
    expect(unclosedSummary).toContain('<summary>Details</summary>')
    expect(unclosedSummary).toContain('&#x3C;summary>No close')
    expect(unclosedSummary).toContain('<p>Body</p>')

    const duplicateSummary = expectHtmlDoc(renderPlainOrSource('<details><summary>First</summary><summary>Second</summary>Body</details>'))
    expect(duplicateSummary).toContain('<summary>First</summary>')
    expect(duplicateSummary).toContain('&#x3C;summary>Second&#x3C;/summary>Body')

    // Blank lines inside `<summary>` flatten into phrasing content without wrapping `<p>`.
    const spacedSummary = expectHtmlDoc(renderPlainOrSource('<details>\n<summary>\n\n**Bold** title\n\n</summary>\n\nBody\n</details>'))
    expect(spacedSummary).toContain('<summary><strong>Bold</strong> title</summary><p>Body</p>')
  })

  it('handles tilde fences, multi-line backtick spans, list items, unclosed outer + closed inner, trailing Markdown, and tables inside <details>', () => {
    const tildeAndCodeSpan = expectHtmlDoc(renderPlainOrSource([
      '<details>',
      '<summary>Fences</summary>',
      'Span `line1',
      'foo </details>',
      'line2` end.',
      '~~~html',
      '</details>',
      '~~~',
      '</details>',
    ].join('\n')))
    expect(tildeAndCodeSpan).toContain(`<details ${MARKDOWN_DETAILS_ATTRIBUTE}="0">`)
    expect(tildeAndCodeSpan).toContain('<code>line1 foo &#x3C;/details> line2</code>')
    expect(tildeAndCodeSpan).toContain('<code class="language-html">&#x3C;/details>\n</code>')

    // Unclosed outer `<details>` unwinds to literal text while the matched inner `<details>` still renders.
    const partialNest = expectHtmlDoc(renderPlainOrSource([
      '<details>',
      '<summary>Unclosed outer</summary>',
      '<details>',
      '<summary>Closed inner</summary>',
      'Inner body',
      '</details>',
    ].join('\n')))
    expect(partialNest).toContain('&#x3C;details>\n&#x3C;summary>Unclosed outer&#x3C;/summary>')
    expect(partialNest).toContain(`<details ${MARKDOWN_DETAILS_ATTRIBUTE}="0"><summary>Closed inner</summary><p>Inner body</p></details>`)

    // Trailing Markdown immediately after `</details>` without a blank line parses as Markdown.
    const trailing = expectHtmlDoc(renderPlainOrSource('<details><summary>A</summary>B</details>\nFollow-up **text**'))
    expect(trailing).toContain(`<details ${MARKDOWN_DETAILS_ATTRIBUTE}="0"><summary>A</summary><p>B</p></details>`)
    expect(trailing).toContain('<p>Follow-up <strong>text</strong></p>')

    // `<details>` inside a list item containing a GFM table produces a nested table slot when `artifactBlocks` is enabled.
    const listWithTable = renderPlainOrSource([
      '- <details>',
      '  <summary>Metrics</summary>',
      '',
      '  | Key | Val |',
      '  | --- | --- |',
      '  | a | 1 |',
      '',
      '  </details>',
    ].join('\n'), { artifactBlocks: true }).document
    expect(listWithTable.kind).toBe('rich')
    if (listWithTable.kind === 'rich') {
      const htmlSeg = listWithTable.segments.find(seg => seg.kind === 'html')
      expect(htmlSeg?.kind).toBe('html')
      if (htmlSeg?.kind === 'html') {
        expect(htmlSeg.html).toContain('<li>')
        expect(htmlSeg.html).toContain(`<details ${MARKDOWN_DETAILS_ATTRIBUTE}="0">`)
        expect(Object.values(htmlSeg.nestedSlots ?? {}).some(slot => slot.kind === 'table')).toBe(true)
      }
    }
  })
})

describe('allowlisted safe HTML rendering in both processors', () => {
  it('renders <br>, <hr>, formatting tags, safe blocks, and hardened raw <a>/<img> consistently', async () => {
    const md = [
      '<div align="center">',
      '  <a href="https://example.com"><img src="./badge.svg" width="120" alt="Badge"></a>',
      '</div>',
      '',
      '<hr>',
      '',
      'Press <kbd>Cmd</kbd>+<kbd>K</kbd><br>for H<sub>2</sub>O <!-- keep comment -->.',
    ].join('\n')
    for (const [name, render] of await processors()) {
      const html = render(md)
      expect(html, name).toContain('<div align="center">')
      expect(html, name).toContain(`href="https://example.com" target="_blank" rel="noopener noreferrer nofollow" ${UNTRUSTED_LINK_ATTRIBUTE}=""`)
      expect(html, name).toContain(`${LOCAL_IMAGE_ATTRIBUTE}="./badge.svg"`)
      expect(html, name).toContain(`${LOCAL_IMAGE_WIDTH_ATTRIBUTE}="120"`)
      expect(html, name).toContain('<hr>')
      expect(html, name).toContain('<kbd>Cmd</kbd>+<kbd>K</kbd><br>for H<sub>2</sub>O &#x3C;!-- keep comment -->.')
    }
  })
})

describe('formats beside a letter of a script without spaces in both processors', () => {
  it('closes a format between a sign and the letter', async () => {
    const md = '**굵게(bold)**은 *강조(x)*는 ~~취소(x)~~는 **「引用」**です'
    for (const [name, render] of await processors()) {
      expect(render(md), name).toContain('<strong>굵게(bold)</strong>은 <em>강조(x)</em>는 <del>취소(x)</del>는 <strong>「引用」</strong>です')
    }
  })

  it('strikes a text through only between double tildes', async () => {
    for (const [name, render] of await processors()) {
      const html = render('3~5분, 약 10~15분 걸린다 ~~취소~~')
      expect(html, name).toContain('3~5분, 약 10~15분 걸린다 <del>취소</del>')
    }
  })

  it('writes the letter as it is in the preview of a table', () => {
    const { document } = renderPlainOrSource('> | a |\n> | - |\n> | **굵게(bold)**은 ~~취소(x)~~는 |', { artifactBlocks: true })
    if (document.kind !== 'rich')
      throw new Error('The reviewable table is missing.')
    const table = document.segments
      .flatMap(segment => segment.kind === 'html'
        ? Object.values(segment.nestedSlots ?? {})
        : [segment])
      .find(slot => slot.kind === 'table')
    expect(table?.artifact?.markdownPreview).toContain('|**굵게(bold)**은 ~~취소(x)~~는|')
  })

  it('closes no format between a sign and a Latin letter', async () => {
    for (const [name, render] of await processors()) {
      expect(render('**a)**b'), name).toContain('**a)**b')
    }
  })
})

describe('leapmux: mention chips', () => {
  it('preserves linked images and keeps local and fragment links free of nested mention buttons', () => {
    const html = expectHtmlDoc(renderPlainOrSource('[leapmux:skill/review](./README.md) [leapmux:skill/test](#intro) [![Screenshot](./shot.png)](leapmux:agent/ag_1)'))
    expect.soft(html).not.toContain('data-leapmux-mention')
    expect(html).toContain('data-local-image')
  })

  it('converts validated leapmux: Markdown links into mention chip spans with escaped text children', () => {
    const html = expectHtmlDoc(renderPlainOrSource('Inspect [ChatInput.tsx](leapmux:file/src/ChatInput.tsx,worker=wk_1) and [Agent <script>](leapmux:agent/ag_1).'))
    expect(html).toContain('class="leapmux-mention-chip"')
    expect(html).toContain('data-leapmux-mention="file"')
    expect(html).toContain('data-mention-href="leapmux:file/src/ChatInput.tsx,worker=wk_1"')
    expect(html).toContain('data-leapmux-mention="agent"')
    expect(html).toContain('Agent &#x3C;script>')
    expect(html).not.toContain('<script>')
    expect(html).not.toContain('dataMdMentionChipToken')
    expect(html).not.toContain('data-md-mention-chip-token')
  })

  it('converts bare leapmux: URIs in prose while leaving code, pre, kbd, and invalid URIs literal', () => {
    const md = [
      'Run /review leapmux:file/src/app.ts,worker=wk_1.',
      '',
      'Literal inline `leapmux:file/src/app.ts` and <kbd>leapmux:agent/ag_1</kbd> and bad leapmux:file/../etc/passwd.',
      '',
      '```',
      'leapmux:agent/ag_2',
      '```',
    ].join('\n')
    const html = expectHtmlDoc(renderPlainOrSource(md))
    expect(html).toContain('<span class="leapmux-mention-chip" data-leapmux-mention="file" data-mention-href="leapmux:file/src/app.ts,worker=wk_1">src/app.ts</span>.')
    expect(html).toContain('<code>leapmux:file/src/app.ts</code>')
    expect(html).toContain('<kbd>leapmux:agent/ag_1</kbd>')
    expect(html).toContain('leapmux:file/../etc/passwd')
    expect(html).not.toContain('data-mention-href="leapmux:agent/ag_2"')
  })

  it('strips forged raw HTML mention attributes and classes', () => {
    const html = expectHtmlDoc(renderPlainOrSource('<span class="leapmux-mention-chip" data-leapmux-mention="agent" data-mention-href="leapmux:agent/evil" data-mention-unavailable="">Spoof</span>'))
    expect(html).not.toContain('data-leapmux-mention')
    expect(html).not.toContain('data-mention-href')
    expect(html).not.toContain('data-mention-unavailable')
    expect(html).not.toContain('leapmux-mention-chip')
    expect(html).toContain('Spoof')
  })
})
