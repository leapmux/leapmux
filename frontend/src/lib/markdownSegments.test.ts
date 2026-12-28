import type { RenderedMarkdown } from './markdownSegments'
import { describe, expect, it } from 'vitest'
import {
  collectRenderedMarkdownHtml,
  isValidRenderedMarkdown,
  mermaidDiagrams,
  plainRenderedMarkdown,
  renderedMarkdownCharLength,
  RICH_SLOT_ATTRIBUTE,
} from './markdownSegments'

describe('markdownSegments', () => {
  it('wraps plain HTML and computes char lengths and collected HTML fragments across rich segments, nestedSlots, and carousel slides', () => {
    expect(RICH_SLOT_ATTRIBUTE).toBe('data-md-rich-slot')

    const plain = plainRenderedMarkdown('<p>Hello</p>')
    expect(plain).toEqual({ kind: 'html', html: '<p>Hello</p>' })
    expect(renderedMarkdownCharLength(plain)).toBe(12)
    expect(collectRenderedMarkdownHtml(plain)).toEqual(['<p>Hello</p>'])
    expect(collectRenderedMarkdownHtml(plainRenderedMarkdown(''))).toEqual([])

    const rich: RenderedMarkdown = {
      kind: 'rich',
      segments: [
        {
          kind: 'html',
          html: '<blockquote><div data-md-rich-slot="0"></div></blockquote>',
          nestedSlots: {
            0: {
              kind: 'mermaid',
              source: 'flowchart LR\nA-->B',
              sourceHtml: '<pre class="highlights"><code>flow</code></pre>',
              open: false,
            },
          },
        },
        {
          kind: 'carousel',
          open: false,
          slides: [
            {
              segments: [
                { kind: 'html', html: '<p>Slide 1</p>' },
              ],
            },
            {
              segments: [
                {
                  kind: 'mermaid',
                  source: 'pie\n"A":1',
                  sourceHtml: '<pre class="highlights"><code>pie</code></pre>',
                  open: false,
                },
              ],
            },
          ],
        },
      ],
    }

    const expectedChars = '<blockquote><div data-md-rich-slot="0"></div></blockquote>'.length
      + '0'.length
      + 'flowchart LR\nA-->B'.length
      + '<pre class="highlights"><code>flow</code></pre>'.length
      + '<p>Slide 1</p>'.length
      + 'pie\n"A":1'.length
      + '<pre class="highlights"><code>pie</code></pre>'.length

    expect(mermaidDiagrams(rich.segments).map(segment => segment.source)).toEqual(['flowchart LR\nA-->B', 'pie\n"A":1'])
    expect(mermaidDiagrams([])).toEqual([])
    expect(renderedMarkdownCharLength(rich)).toBe(expectedChars)
    expect(collectRenderedMarkdownHtml(rich)).toEqual([
      '<blockquote><div data-md-rich-slot="0"></div></blockquote>',
      '<pre class="highlights"><code>flow</code></pre>',
      '<p>Slide 1</p>',
      '<pre class="highlights"><code>pie</code></pre>',
    ])
    expect(isValidRenderedMarkdown(rich, expectedChars)).toBe(true)
    expect(isValidRenderedMarkdown(rich, expectedChars - 1)).toBe(false)
  })

  it('rejects depth > 1 carousels, oversized payloads, and malformed shapes', () => {
    const nestedCarousel = {
      kind: 'rich',
      segments: [
        {
          kind: 'carousel',
          open: false,
          slides: [
            {
              segments: [
                {
                  kind: 'carousel',
                  open: false,
                  slides: [
                    {
                      segments: [
                        { kind: 'html', html: '<p>too deep</p>' },
                      ],
                    },
                  ],
                },
              ],
            },
          ],
        },
      ],
    }
    expect(isValidRenderedMarkdown(nestedCarousel, 10_000)).toBe(false)

    // Carousel inside nestedSlots inside a carousel slide is also depth > 1.
    const nestedSlotCarouselInsideSlide = {
      kind: 'rich',
      segments: [
        {
          kind: 'carousel',
          open: false,
          slides: [
            {
              segments: [
                {
                  kind: 'html',
                  html: '<div data-md-rich-slot="0"></div>',
                  nestedSlots: {
                    0: {
                      kind: 'carousel',
                      open: false,
                      slides: [
                        {
                          segments: [
                            { kind: 'html', html: '<p>too deep</p>' },
                          ],
                        },
                      ],
                    },
                  },
                },
              ],
            },
          ],
        },
      ],
    }
    expect(isValidRenderedMarkdown(nestedSlotCarouselInsideSlide, 10_000)).toBe(false)

    // Carousel inside top-level nestedSlots (depth 0 -> 1) IS valid.
    const topLevelNestedCarousel = {
      kind: 'rich',
      segments: [
        {
          kind: 'html',
          html: '<blockquote><div data-md-rich-slot="0"></div></blockquote>',
          nestedSlots: {
            0: {
              kind: 'carousel',
              open: false,
              slides: [
                {
                  segments: [
                    { kind: 'html', html: '<p>ok</p>' },
                  ],
                },
              ],
            },
          },
        },
      ],
    }
    expect(isValidRenderedMarkdown(topLevelNestedCarousel, 10_000)).toBe(true)

    const badValues: unknown[] = [
      null,
      undefined,
      'string',
      [],
      { kind: 'html', html: 123 },
      {
        kind: 'html',
        html: 'x'.repeat(20),
      },
      { kind: 'unknown' },
      { kind: 'rich', segments: 'not-array' },
      {
        kind: 'rich',
        segments: [
          { kind: 'mermaid', source: 'a', sourceHtml: 'b' },
        ],
      },
      {
        kind: 'rich',
        segments: [
          {
            kind: 'html',
            html: '<p>a</p>',
            nestedSlots: {
              0: { kind: 'html', html: 'bad' },
            },
          },
        ],
      },
      {
        kind: 'rich',
        segments: [
          {
            kind: 'carousel',
            open: false,
            slides: [
              { segments: 'bad' },
            ],
          },
        ],
      },
    ]
    for (const bad of badValues)
      expect(isValidRenderedMarkdown(bad, 10)).toBe(false)
  })

  it('validates optional lineStart/lineEnd on rich segments and anchors on RenderedMarkdown', () => {
    const validHtml: RenderedMarkdown = {
      kind: 'html',
      html: '<h1 data-md-anchor="title">Title</h1>',
      anchors: { title: 1, l123: 10 },
    }
    expect(isValidRenderedMarkdown(validHtml, 100)).toBe(true)
    expect(isValidRenderedMarkdown(validHtml, renderedMarkdownCharLength(validHtml))).toBe(true)
    expect(isValidRenderedMarkdown(validHtml, renderedMarkdownCharLength(validHtml) - 1)).toBe(false)

    const validRich: RenderedMarkdown = {
      kind: 'rich',
      anchors: { overview: 1 },
      segments: [
        {
          kind: 'mermaid',
          source: 'graph LR\nA-->B',
          sourceHtml: '<pre><code>graph</code></pre>',
          open: false,
          lineStart: 3,
          lineEnd: 6,
        },
      ],
    }
    expect(isValidRenderedMarkdown(validRich, 1_000)).toBe(true)

    expect(isValidRenderedMarkdown({
      kind: 'html',
      html: '<p>x</p>',
      anchors: { constructor: 1, prototype: 2 },
    }, 1_000)).toBe(true)

    const protoAnchors = JSON.parse('{"kind":"html","html":"<p>x</p>","anchors":{"__proto__":1}}')
    const invalidCases: unknown[] = [
      protoAnchors,
      {
        kind: 'html',
        html: '<p>x</p>',
        anchors: { foo: 0 },
      },
      {
        kind: 'html',
        html: '<p>x</p>',
        anchors: { foo: 1.5 },
      },
      { kind: 'html', html: '<p>x</p>', anchors: 'bad' },
      {
        kind: 'rich',
        segments: [
          {
            kind: 'mermaid',
            source: 'a',
            sourceHtml: 'b',
            open: false,
            lineStart: 5,
            lineEnd: 4,
          },
        ],
      },
      {
        kind: 'rich',
        segments: [
          {
            kind: 'mermaid',
            source: 'a',
            sourceHtml: 'b',
            open: false,
            lineStart: 0,
            lineEnd: 4,
          },
        ],
      },
      {
        kind: 'rich',
        segments: [
          {
            kind: 'mermaid',
            source: 'a',
            sourceHtml: 'b',
            open: false,
            lineStart: 2,
          },
        ],
      },
    ]
    for (const bad of invalidCases)
      expect(isValidRenderedMarkdown(bad, 1_000)).toBe(false)
  })
})
