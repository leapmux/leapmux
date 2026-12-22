import { describe, expect, it } from 'bun:test'
import { contentPathToRoute, extractTipsFromMarkdown, githubHeadingSlug, renderTipsTypeScript, stripInlineMarkdown } from './generate-tips.mjs'

describe('generate-tips', () => {
  it('computes Goldmark-compatible GitHub heading slugs', () => {
    expect(githubHeadingSlug('Tiling: splits and grids')).toBe('tiling-splits-and-grids')
    expect(githubHeadingSlug('The Repository → Branch sidebar tree')).toBe('the-repository--branch-sidebar-tree')
    expect(githubHeadingSlug('Direct unary RPC (`leapmux rpc`)')).toBe('direct-unary-rpc-leapmux-rpc')
    expect(githubHeadingSlug('Catching up after time away ("New since")')).toBe('catching-up-after-time-away-new-since')
    expect(githubHeadingSlug('1. Ask an agent and validate its reply')).toBe('1-ask-an-agent-and-validate-its-reply')
  })

  it('strips inline Markdown and HTML tags including nested or unclosed fragments', () => {
    expect(stripInlineMarkdown('Hello <code>world</code>!')).toBe('Hello world!')
    expect(stripInlineMarkdown('Safe <scr<script>ipt> text')).toBe('Safe text')
    expect(stripInlineMarkdown('Prefix <script alert(1)')).toBe('Prefix')
    expect(stripInlineMarkdown('Stray > bracket')).toBe('Stray bracket')
  })

  it('maps content file paths to canonical site routes', () => {
    expect(contentPathToRoute('_index.md')).toBe('/')
    expect(contentPathToRoute('docs/workspace/workspaces.md')).toBe('/docs/workspace/workspaces/')
    expect(contentPathToRoute('docs/self-hosting/reverse-proxy/index.md')).toBe('/docs/self-hosting/reverse-proxy/')
    expect(contentPathToRoute('docs/workspace/_index.md')).toBe('/docs/workspace/')
  })

  it('extracts tips bound to preceding headings, deduplicates duplicate slugs, and ignores fenced code', () => {
    const md = [
      '---',
      'title: "Tabs & Layout"',
      '---',
      '',
      '## Tabs',
      '',
      '{{< tip-of-the-day >}}',
      'Press `⌘W` to close the active tab.',
      '{{< /tip-of-the-day >}}',
      '',
      '```markdown',
      '## Fake heading',
      '{{< tip-of-the-day >}}',
      'Ignored example inside fence.',
      '{{< /tip-of-the-day >}}',
      '```',
      '',
      '## Tabs',
      '',
      '{{< tip-of-the-day >}}',
      'Duplicate headings increment the anchor suffix.',
      '{{< /tip-of-the-day >}}',
      '',
      '### Custom override',
      '',
      '{{< tip-of-the-day anchor="custom-id" >}}',
      'Explicit anchors override the heading slug.',
      '{{< /tip-of-the-day >}}',
    ].join('\n')

    const tips = extractTipsFromMarkdown(md, 'docs/workspace/tabs.md')
    expect(tips).toEqual([
      {
        text: 'Press `⌘W` to close the active tab.',
        url: 'https://leapmux.dev/docs/workspace/tabs/#tabs',
        section: 'Tabs',
        source: 'docs/workspace/tabs.md:7',
      },
      {
        text: 'Duplicate headings increment the anchor suffix.',
        url: 'https://leapmux.dev/docs/workspace/tabs/#tabs-1',
        section: 'Tabs',
        source: 'docs/workspace/tabs.md:20',
      },
      {
        text: 'Explicit anchors override the heading slug.',
        url: 'https://leapmux.dev/docs/workspace/tabs/#custom-id',
        section: 'Custom override',
        source: 'docs/workspace/tabs.md:26',
      },
    ])
  })

  it('rejects empty, unclosed, and multi-paragraph tip shortcodes', () => {
    expect(() => extractTipsFromMarkdown('## A\n{{< tip-of-the-day >}}\n{{< /tip-of-the-day >}}', 'a.md'))
      .toThrow(/cannot be empty/)
    expect(() => extractTipsFromMarkdown('## A\n{{< tip-of-the-day >}}\nUnclosed', 'a.md'))
      .toThrow(/unclosed/)
    expect(() => extractTipsFromMarkdown('## A\n{{< tip-of-the-day >}}\nLine 1\n\nLine 2\n{{< /tip-of-the-day >}}', 'a.md'))
      .toThrow(/single paragraph/)
  })

  it('rejects bold text and links, which the app shows as plain characters', () => {
    const page = tip => `# A\n\n{{< tip-of-the-day >}}\n${tip}\n{{< /tip-of-the-day >}}\n`
    expect(() => extractTipsFromMarkdown(page('Click **Browser**.'), 'docs/a.md')).toThrow('renders no bold text and no link')
    expect(() => extractTipsFromMarkdown(page('See [Tabs](/docs/).'), 'docs/a.md')).toThrow('renders no bold text and no link')
    expect(extractTipsFromMarkdown(page('Run `a ** b`.'), 'docs/a.md')).toHaveLength(1)
  })

  it('validates dynamic shortcut tokens and ignores double brackets inside backtick spans', () => {
    const valid = extractTipsFromMarkdown(
      '## Quake\n{{< tip-of-the-day >}}\nToggle with [[cmd:terminal.toggleQuake]] or [[key:$mod+Enter]] (literal `[[ignored]]`).\n{{< /tip-of-the-day >}}',
      'docs/workspace/terminals.md',
    )
    expect(valid[0].text).toBe('Toggle with [[cmd:terminal.toggleQuake]] or [[key:$mod+Enter]] (literal `[[ignored]]`).')

    expect(() => extractTipsFromMarkdown('## A\n{{< tip-of-the-day >}}\nBad [[command:app.newAgent]] token.\n{{< /tip-of-the-day >}}', 'a.md'))
      .toThrow(/invalid shortcut token/)
    expect(() => extractTipsFromMarkdown('## A\n{{< tip-of-the-day >}}\nEmpty [[cmd:]] token.\n{{< /tip-of-the-day >}}', 'a.md'))
      .toThrow(/invalid shortcut token/)
    expect(() => extractTipsFromMarkdown('## A\n{{< tip-of-the-day >}}\nUnclosed [[cmd:app.newAgent token.\n{{< /tip-of-the-day >}}', 'a.md'))
      .toThrow(/invalid shortcut token/)
  })

  it('renders valid TypeScript module output', () => {
    const ts = renderTipsTypeScript([
      { text: 'Use `⇧⌘\\` to split.', url: 'https://leapmux.dev/docs/workspace/tabs/#tiling-splits-and-grids', section: 'Tiling: splits and grids' },
    ])
    expect(ts).toContain('export interface SiteTip')
    expect(ts).toContain('export const SITE_TIPS: readonly SiteTip[] = [')
    expect(ts).toContain('"Use `⇧⌘\\\\` to split."')
  })
})
