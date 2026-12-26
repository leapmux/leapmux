import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { LOCAL_LINK_ATTRIBUTE, parseLocalLinkHref } from '~/lib/localLinks'
import { plainMarkdownProcessor, renderWithPlainFallback } from '~/lib/markdownProcessor'
import { collectRenderedMarkdownHtml } from '~/lib/markdownSegments'
import { preprocessAntigravityPlannerMarkdown } from './plannerMarkdown'

interface PlannerMarkdownCase {
  name: string
  input: string
  expected: string
  why?: string
}

function countLocalLinks(html: string): number {
  return (html.match(new RegExp(`${LOCAL_LINK_ATTRIBUTE}="`, 'g')) ?? []).length
}

function renderPreprocessedHtml(raw: string): string {
  const preprocessed = preprocessAntigravityPlannerMarkdown(raw)
  const output = renderWithPlainFallback(plainMarkdownProcessor, preprocessed)
  return collectRenderedMarkdownHtml(output.document).join('\n')
}

describe('preprocessAntigravityPlannerMarkdown', () => {
  const fixturePath = resolve(dirname(fileURLToPath(import.meta.url)), '../../../../../../../testdata/antigravity_planner_markdown_conformance.json')
  const fixture = JSON.parse(readFileSync(fixturePath, 'utf8')) as { cases: PlannerMarkdownCase[] }

  it('loads the shared conformance corpus', () => {
    expect(fixture.cases.length).toBeGreaterThan(0)
  })

  it.each(fixture.cases)('matches corpus case: $name', ({ input, expected }) => {
    expect(preprocessAntigravityPlannerMarkdown(input)).toBe(expected)
  })

  describe('markdown pipeline integration', () => {
    it('renders agent-embed and cci links as interactive local-link spans', () => {
      const html = renderPreprocessedHtml([
        '<agent-embed src="file:///tmp/my report (1).html"></agent-embed>',
        'Inspect [row.ts](cci:7://file:///workspace/row.ts:24:0-29:0).',
      ].join('\n\n'))

      expect(html).toContain(`<span ${LOCAL_LINK_ATTRIBUTE}="file:///tmp/my%20report%20%281%29.html"`)
      expect(html).toContain('my report (1).html')
      expect(html).toContain(`<span ${LOCAL_LINK_ATTRIBUTE}="file:///workspace/row.ts:24:0-29:0"`)
      expect(html).not.toContain('cci:7://')
      expect(html).not.toContain('agent-embed')

      const zeroRangeMarkdown = preprocessAntigravityPlannerMarkdown('[whole](cci:7://file:///workspace/row.ts:0:0-0:0) [range](cci:7://file:///workspace/row.ts:0:0-5:0)')
      expect(zeroRangeMarkdown).toBe('[whole](file:///workspace/row.ts) [range](file:///workspace/row.ts:1:0-5:0)')
      expect(parseLocalLinkHref('file:///workspace/row.ts')?.path).toBe('/workspace/row.ts')
      const parsedZeroRange = parseLocalLinkHref('file:///workspace/row.ts:1:0-5:0')
      expect(parsedZeroRange?.pathWithoutLineSuffix).toBe('/workspace/row.ts')
      expect(parsedZeroRange?.colonLineRange).toEqual({ startLine: 1, endLine: 5 })
    })

    it('blocks disguised links, file links, headings, emphasis, and trailing backslashes from credential-card attributes', () => {
      const externalHtml = renderPreprocessedHtml('<credential-card kind="env" label="Key [evil](https://evil.example)" env-var="API_KEY" />')
      expect(externalHtml).not.toMatch(/<a\b[^>]*>evil<\/a>/)
      expect(externalHtml).toContain('[evil](')
      expect(externalHtml).not.toContain('%5C')

      const fileHtml = renderPreprocessedHtml('<credential-card kind="env" label="Key [evil](file:///etc/passwd)" env-var="API_KEY" />')
      expect(fileHtml).not.toContain('<a ')
      expect(fileHtml).not.toContain(LOCAL_LINK_ATTRIBUTE)

      const formattingHtml = renderPreprocessedHtml('<credential-card kind="env" env-var="K" reason="*em*\n# Heading" />')
      expect(formattingHtml).not.toMatch(/<h1\b/)
      expect(formattingHtml).not.toContain('<em>')

      const leadingBacktickHtml = renderPreprocessedHtml('<credential-card kind="env" env-var="` [evil](https://evil.example)" />')
      expect(leadingBacktickHtml).toContain('<code>` [evil](https://evil.example)</code>')
      expect(leadingBacktickHtml).not.toContain('<a ')

      const trailingBacktickHtml = renderPreprocessedHtml('<credential-card kind="env" env-var="foo`" />')
      expect(trailingBacktickHtml).toContain('<code>foo`</code>')

      const backslashAndEntityHtml = renderPreprocessedHtml('<credential-card kind="env" label="Trail\\" env-var="K" reason="A\\*em* &amp; &lt;b&gt;" />')
      expect(backslashAndEntityHtml).not.toContain('<em>')
      expect(backslashAndEntityHtml).toContain('Trail\\ (<code>K</code>)')
      expect(backslashAndEntityHtml).toContain('A\\*em* &#x26;amp; &#x26;lt;b&#x26;gt;')
    })

    it('blocks link breakout and HTML entity spoofing on hostile agent-embed filenames and keeps a single local-link span', () => {
      const breakoutHtml = renderPreprocessedHtml('<agent-embed src="file:///tmp/x](https:%2F%2Fevil.example)[y.html" />')
      expect(breakoutHtml).not.toContain('<a ')
      expect(countLocalLinks(breakoutHtml)).toBe(1)

      const encodedBracketsHtml = renderPreprocessedHtml('<agent-embed src="file:///tmp/%5Breport%5D_v1.html" />')
      expect(encodedBracketsHtml).not.toContain('<a ')
      expect(countLocalLinks(encodedBracketsHtml)).toBe(1)

      const encodedUnderscoresHtml = renderPreprocessedHtml('<agent-embed src="file:///tmp/%5Breport%5D_v1_final.html" />')
      expect(encodedUnderscoresHtml).not.toContain('<a ')
      expect(encodedUnderscoresHtml).not.toContain('<em>')
      expect(encodedUnderscoresHtml).toContain('[report]_v1_final.html')
      expect(countLocalLinks(encodedUnderscoresHtml)).toBe(1)

      const encodedScriptHtml = renderPreprocessedHtml('<agent-embed src="file:///tmp/%3Cscript%3E.html" />')
      expect(encodedScriptHtml).not.toContain('<script>')
      expect(encodedScriptHtml).toContain(`${LOCAL_LINK_ATTRIBUTE}="file:///tmp/%3Cscript%3E.html"`)

      const entityHashHtml = renderPreprocessedHtml('<agent-embed src="file:///etc/passwd&num;.html" />')
      expect(entityHashHtml).not.toContain('file:///etc/passwd#')
      expect(entityHashHtml).toContain(`${LOCAL_LINK_ATTRIBUTE}="file:///etc/passwd%26num;.html"`)

      const entityQueryHtml = renderPreprocessedHtml('<agent-embed src="file:///etc/passwd&quest;x=.html" />')
      expect(entityQueryHtml).not.toContain('file:///etc/passwd?')
      expect(entityQueryHtml).toContain(`${LOCAL_LINK_ATTRIBUTE}="file:///etc/passwd%26quest;x=.html"`)
    })

    it('keeps custom tags literal inside inline code and fenced code blocks', () => {
      const html = renderPreprocessedHtml([
        'Inline `<plugin-card catalog-id="a/b/c"></plugin-card>` example.',
        '',
        '```html',
        '<credential-card kind="env" env-var="SECRET" />',
        '<!-- GOAL_COMPLETE -->',
        '```',
      ].join('\n'))

      expect(html).toContain('<code>&#x3C;plugin-card catalog-id="a/b/c">&#x3C;/plugin-card></code>')
      expect(html).toContain('<pre>')
      expect(html).toContain('credential-card')
      expect(html).toContain('GOAL_COMPLETE')
    })
  })
})
