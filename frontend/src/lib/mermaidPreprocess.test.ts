import { describe, expect, it } from 'vitest'
import {
  normalizeMermaidWindowsClickPaths,
  preprocessMermaidSource,
  stripMermaidSeriesOverrides,
} from './mermaidPreprocess'

function lineCount(text: string): number {
  return text.split('\n').length
}

describe('stripMermaidSeriesOverrides', () => {
  it('returns empty and plain diagrams unchanged', () => {
    expect(stripMermaidSeriesOverrides('')).toBe('')
    const plain = 'flowchart LR\n  A[Start] --> B[End]\n'
    expect(stripMermaidSeriesOverrides(plain)).toBe(plain)
  })

  it('strips pie, git, cScale, venn, and xyChart overrides from init and initialize directives', () => {
    const src = [
      '%%{init: {"flowchart": {"curve": "linear"}, "themeVariables": {"pie1": "#ff0000", "pie8": "#00ff00", "git0": "#111", "git7": "#222", "cScale0": "#333", "cScale8": "#444", "venn1": "#555", "venn8": "#666", "xyChart": {"plotColorPalette": "#f00, #0f0", "titleFontSize": 18}, "primaryColor": "#abcdef"}}}%%',
      '%%{initialize: {\'themeVariables\': {\'pie2\': \'#f00\'}}}%%',
      'pie',
      '  "A": 60',
      '  "B": 40',
    ].join('\n')

    const out = stripMermaidSeriesOverrides(src)
    expect(lineCount(out)).toBe(lineCount(src))
    expect(out).not.toContain('pie1')
    expect(out).not.toContain('pie2')
    expect(out).not.toContain('pie8')
    expect(out).not.toContain('git0')
    expect(out).not.toContain('git7')
    expect(out).not.toContain('cScale0')
    expect(out).not.toContain('cScale8')
    expect(out).not.toContain('venn1')
    expect(out).not.toContain('venn8')
    expect(out).not.toContain('plotColorPalette')
    expect(out).toContain('"flowchart":{"curve":"linear"}')
    expect(out).toContain('"titleFontSize":18')
    expect(out).toContain('"primaryColor":"#abcdef"')
    expect(out).toContain('pie\n  "A": 60')
  })

  it('handles multi-line directives and unclosed EOF init directives while preserving line count', () => {
    const multiLine = [
      '%%{init: {',
      '  "gantt": { "barHeight": 24 },',
      '  "themeVariables": {',
      '    "cScale0": "#ff0000"',
      '  }',
      '}}%%',
      'gantt',
      '  Task A :5d',
    ].join('\n')

    const outMulti = stripMermaidSeriesOverrides(multiLine)
    expect(lineCount(outMulti)).toBe(lineCount(multiLine))
    expect(outMulti).not.toContain('cScale0')
    expect(outMulti).toContain('"barHeight":24')

    const unclosedNoClose = 'pie\n  "A": 10\n%%{init: {"themeVariables": {"pie1": "#ff0000"}}'
    const outUnclosedNoClose = stripMermaidSeriesOverrides(unclosedNoClose)
    expect(lineCount(outUnclosedNoClose)).toBe(lineCount(unclosedNoClose))
    expect(outUnclosedNoClose).not.toContain('pie1')

    const unclosedBraceOnly = 'pie\n  "A": 10\n%%{init: {"themeVariables": {"pie1": "#ff0000"}}}'
    const outUnclosedBraceOnly = stripMermaidSeriesOverrides(unclosedBraceOnly)
    expect(lineCount(outUnclosedBraceOnly)).toBe(lineCount(unclosedBraceOnly))
    expect(outUnclosedBraceOnly).not.toContain('pie1')
  })

  it('strips series overrides from YAML frontmatter (unindented, indented, quoted keys, flow mappings, CRLF)', () => {
    const indentedBlock = [
      '  ---',
      '  title: Revenue Mix',
      '  displayMode: compact',
      '  config:',
      '    flowchart:',
      '      nodeSpacing: 40',
      '    "themeVariables":',
      '      "pie1": "#ff0000"',
      '      \'pie2\': \'#00ff00\'',
      '      xyChart:',
      '        plotColorPalette: "#f00, #0f0"',
      '        titleFontSize: 16',
      '      primaryColor: "#123456"',
      '  ---',
      '  pie',
      '    "A": 50',
    ].join('\r\n')

    const outBlock = stripMermaidSeriesOverrides(indentedBlock)
    expect(lineCount(outBlock)).toBe(lineCount(indentedBlock))
    expect(outBlock).toContain('\r\n')
    expect(outBlock).toContain('title: Revenue Mix')
    expect(outBlock).toContain('displayMode: compact')
    expect(outBlock).toContain('nodeSpacing: 40')
    expect(outBlock).toContain('titleFontSize: 16')
    expect(outBlock).toContain('primaryColor: "#123456"')
    expect(outBlock).not.toContain('pie1')
    expect(outBlock).not.toContain('pie2')
    expect(outBlock).not.toContain('plotColorPalette')

    const flowFrontmatter = [
      '---',
      'themeVariables: { "pie1": "#f00", \'git0\': \'#0f0\', xyChart: { plotColorPalette: "#f00", xAxis: 1 }, fontSize: 14 }',
      '---',
      'pie',
      '  "A": 50',
    ].join('\n')

    const outFlow = stripMermaidSeriesOverrides(flowFrontmatter)
    expect(lineCount(outFlow)).toBe(lineCount(flowFrontmatter))
    expect(outFlow).not.toContain('pie1')
    expect(outFlow).not.toContain('git0')
    expect(outFlow).not.toContain('plotColorPalette')
    expect(outFlow).toContain('fontSize: 14')
    expect(outFlow).toContain('xAxis: 1')
  })

  it('strips series overrides from tab-indented YAML frontmatter while preserving line count', () => {
    const tabIndented = [
      '\t---',
      '\ttitle: Tabbed Chart',
      '\tconfig:',
      '\t  themeVariables:',
      '\t    pie1: "#ff0000"',
      '\t    "pie2": "#00ff00"',
      '\t    xyChart:',
      '\t      plotColorPalette: "#f00, #0f0"',
      '\t      titleFontSize: 16',
      '\t    primaryColor: "#123456"',
      '\t---',
      '\tpie',
      '\t  "A": 60',
      '\t  "B": 40',
    ].join('\n')

    const out = stripMermaidSeriesOverrides(tabIndented)
    expect(lineCount(out)).toBe(lineCount(tabIndented))
    expect(out).not.toContain('pie1')
    expect(out).not.toContain('pie2')
    expect(out).not.toContain('plotColorPalette')
    expect(out).toContain('\ttitle: Tabbed Chart')
    expect(out).toContain('\t      titleFontSize: 16')
    expect(out).toContain('\t    primaryColor: "#123456"')
    expect(out).toContain('\t---\n\tpie\n\t  "A": 60')

    const tabRootFlow = [
      '\t---',
      '\t{ config: { themeVariables: { cScale0: "#ffffff" } } }',
      '\t---',
      '\ttimeline',
      '\t  2026 : Launch',
    ].join('\n')

    const outTabFlow = stripMermaidSeriesOverrides(tabRootFlow)
    expect(lineCount(outTabFlow)).toBe(lineCount(tabRootFlow))
    expect(outTabFlow).not.toContain('cScale0')
    expect(outTabFlow).toContain('\t---\n\t{}\n\t---')
  })

  it('strips series overrides from root-level and nested YAML flow mappings', () => {
    const rootFlow = [
      '---',
      '{ config: { themeVariables: { cScale0: "#ffffff" } } }',
      '---',
      'timeline',
      '  2026 : Launch',
    ].join('\n')

    const outRoot = stripMermaidSeriesOverrides(rootFlow)
    expect(lineCount(outRoot)).toBe(lineCount(rootFlow))
    expect(outRoot).not.toContain('cScale0')
    expect(outRoot).not.toContain('#ffffff')
    expect(outRoot).toContain('---\n{}\n---')
    expect(outRoot).toContain('timeline\n  2026 : Launch')

    const multiLineRootFlow = [
      '---',
      '# leading comment',
      '{',
      '  # comment with } inside',
      '  title: "Launch Plan", # keep title',
      '  config: {',
      '    flowchart: {',
      '      curve: "linear"',
      '    },',
      '    themeVariables: {',
      '      "cScale0": "#ffffff",',
      '      primaryColor: "#123456"',
      '    }',
      '  }',
      '}',
      '---',
      'timeline',
      '  2026 : Launch',
    ].join('\r\n')

    const outMulti = stripMermaidSeriesOverrides(multiLineRootFlow)
    expect(lineCount(outMulti)).toBe(lineCount(multiLineRootFlow))
    expect(outMulti).toContain('\r\n')
    expect(outMulti.replace(/\r\n/g, '')).not.toContain('\n')
    expect(outMulti).not.toContain('cScale0')
    expect(outMulti).not.toContain('#ffffff')
    expect(outMulti).toContain('title: "Launch Plan"')
    expect(outMulti).toContain('curve: "linear"')
    expect(outMulti).toContain('primaryColor: "#123456"')

    const rootTopLevelThemeVars = [
      '---',
      '{ title: "Mix", themeVariables: { pie1: "#ff0000", xyChart: { plotColorPalette: "#f00, #0f0", titleFontSize: 16 } } }',
      '---',
      'pie',
      '  "A": 50',
    ].join('\n')

    const outTopLevel = stripMermaidSeriesOverrides(rootTopLevelThemeVars)
    expect(lineCount(outTopLevel)).toBe(lineCount(rootTopLevelThemeVars))
    expect(outTopLevel).not.toContain('pie1')
    expect(outTopLevel).not.toContain('plotColorPalette')
    expect(outTopLevel).toContain('title: "Mix"')
    expect(outTopLevel).toContain('titleFontSize: 16')

    const nextLineFlow = [
      '---',
      'config:',
      '  { themeVariables: { cScale0: "#ffffff" } }',
      '---',
      'timeline',
      '  2026 : Launch',
    ].join('\n')

    const outNextLine = stripMermaidSeriesOverrides(nextLineFlow)
    expect(lineCount(outNextLine)).toBe(lineCount(nextLineFlow))
    expect(outNextLine).not.toContain('cScale0')
    expect(outNextLine).not.toContain('#ffffff')

    const cleanRootFlow = '---\n{ title: "Keep", config: { flowchart: { curve: "linear" } } }\n---\nflowchart LR\n  A --> B'
    expect(stripMermaidSeriesOverrides(cleanRootFlow)).toBe(cleanRootFlow)

    const malformedRootFlow = '---\n{ config: { themeVariables: { cScale0: "#fff"\n---\ntimeline\n  2026 : Launch'
    expect(() => stripMermaidSeriesOverrides(malformedRootFlow)).not.toThrow()
    expect(stripMermaidSeriesOverrides(malformedRootFlow)).toBe(malformedRootFlow)

    // Mid-token apostrophes and quotes inside unquoted plain scalars must not open quote mode.
    const rootFlowApostrophe = [
      '---',
      '{ title: Alice\'s Plan, config: { themeVariables: { cScale0: "#ffffff" } } }',
      '---',
      'timeline',
      '  2026 : Launch',
    ].join('\n')
    const outRootApostrophe = stripMermaidSeriesOverrides(rootFlowApostrophe)
    expect(lineCount(outRootApostrophe)).toBe(lineCount(rootFlowApostrophe))
    expect(outRootApostrophe).not.toContain('cScale0')
    expect(outRootApostrophe).not.toContain('#ffffff')
    expect(outRootApostrophe).toContain('title: Alice\'s Plan')

    const inlineFlowApostrophe = [
      '---',
      'config: { fontFamily: Bob\'s Font, url: https://example.com/a\'b, label: 5" screen, themeVariables: { pie1: "#ff0000", primaryColor: "#123456" } }',
      '---',
      'pie',
      '  "A": 50',
    ].join('\n')
    const outInlineApostrophe = stripMermaidSeriesOverrides(inlineFlowApostrophe)
    expect(lineCount(outInlineApostrophe)).toBe(lineCount(inlineFlowApostrophe))
    expect(outInlineApostrophe).not.toContain('pie1')
    expect(outInlineApostrophe).not.toContain('#ff0000')
    expect(outInlineApostrophe).toContain('fontFamily: Bob\'s Font')
    expect(outInlineApostrophe).toContain('url: https://example.com/a\'b')
    expect(outInlineApostrophe).toContain('label: 5" screen')
    expect(outInlineApostrophe).toContain('primaryColor: "#123456"')

    const multiLinePlainApostrophe = [
      '---',
      '{',
      '  title: Alice\'s',
      '    Plan,',
      '  config: { \'themeVariables\':{\'cScale0\':"#ffffff", primaryColor: "#abcdef"} }',
      '}',
      '---',
      'timeline',
      '  2026 : Launch',
    ].join('\n')
    const outMultiPlainApostrophe = stripMermaidSeriesOverrides(multiLinePlainApostrophe)
    expect(lineCount(outMultiPlainApostrophe)).toBe(lineCount(multiLinePlainApostrophe))
    expect(outMultiPlainApostrophe).not.toContain('cScale0')
    expect(outMultiPlainApostrophe).toContain('title: Alice\'s Plan')
    expect(outMultiPlainApostrophe).toContain('primaryColor: "#abcdef"')

    // Mid-token `{`/`[` and cross-container `]`/`}` inside plain scalars match Pele's C() parser.
    const plainScalarBrackets = [
      '---',
      '{ title: a[b, subtitle: a]b, arr: [a}b], config: { themeVariables: { cScale0: "#ff0000" } } }',
      '---',
      'timeline',
      '  2026 : Launch',
    ].join('\n')
    const outPlainBrackets = stripMermaidSeriesOverrides(plainScalarBrackets)
    expect(lineCount(outPlainBrackets)).toBe(lineCount(plainScalarBrackets))
    expect(outPlainBrackets).not.toContain('cScale0')
    expect(outPlainBrackets).toContain('title: a[b')
    expect(outPlainBrackets).toContain('subtitle: a]b')
    expect(outPlainBrackets).toContain('arr: [a}b]')

    // A mismatched closer immediately after a quoted token is invalid YAML and stays untouched.
    const malformedQuotedCloser = '---\n{ "a" ] , config: { themeVariables: { cScale0: "#ff0000" } } }\n---\ntimeline\n  2026 : Launch'
    expect(stripMermaidSeriesOverrides(malformedQuotedCloser)).toBe(malformedQuotedCloser)
  })

  it('strips multi-line YAML xyChart.plotColorPalette entries without leaving orphaned continuations', () => {
    const multiLinePalette = [
      '---',
      'config:',
      '  themeVariables:',
      '    xyChart:',
      '      plotColorPalette:',
      '        "#f00, #0f0"',
      '      titleFontSize: 16',
      '---',
      'xychart-beta',
      '  x-axis [a, b]',
      '  bar [10, 20]',
    ].join('\n')

    const outMulti = stripMermaidSeriesOverrides(multiLinePalette)
    expect(lineCount(outMulti)).toBe(lineCount(multiLinePalette))
    expect(outMulti).not.toContain('plotColorPalette')
    expect(outMulti).not.toContain('#f00')
    expect(outMulti).not.toContain('#0f0')
    expect(outMulti).toContain('titleFontSize: 16')

    const blockScalarPalette = [
      '---',
      'config:',
      '  themeVariables:',
      '    xyChart:',
      '      plotColorPalette: >-',
      '        "#f00,',
      '',
      '        #0f0',
      '      titleFontSize: 16',
      '---',
      'xychart-beta',
      '  x-axis [a, b]',
      '  bar [10, 20]',
    ].join('\n')

    const outBlock = stripMermaidSeriesOverrides(blockScalarPalette)
    expect(lineCount(outBlock)).toBe(lineCount(blockScalarPalette))
    expect(outBlock).not.toContain('plotColorPalette')
    expect(outBlock).not.toContain('#f00')
    expect(outBlock).not.toContain('#0f0')
    expect(outBlock).toContain('titleFontSize: 16')

    const multiLineQuotedPalette = [
      '---',
      'config:',
      '  themeVariables:',
      '    xyChart:',
      '      plotColorPalette: "#f00,',
      '        #0f0"',
      '      titleFontSize: 16',
      '---',
      'xychart-beta',
      '  x-axis [a, b]',
      '  bar [10, 20]',
    ].join('\n')

    const outQuoted = stripMermaidSeriesOverrides(multiLineQuotedPalette)
    expect(lineCount(outQuoted)).toBe(lineCount(multiLineQuotedPalette))
    expect(outQuoted).not.toContain('plotColorPalette')
    expect(outQuoted).not.toContain('#f00')
    expect(outQuoted).not.toContain('#0f0')
    expect(outQuoted).toContain('titleFontSize: 16')

    // Multi-line flow array on plotColorPalette with closing `]` at same or lesser indent (after and before sibling).
    const flowArrayAfterSibling = [
      '---',
      'config:',
      '  themeVariables:',
      '    xyChart:',
      '      titleFontSize: 16',
      '      plotColorPalette: [',
      '        "#f00",',
      '        "#0f0"',
      '      ]',
      '---',
      'xychart-beta',
      '  x-axis [a, b]',
      '  bar [10, 20]',
    ].join('\n')

    const outArrayAfter = stripMermaidSeriesOverrides(flowArrayAfterSibling)
    expect(lineCount(outArrayAfter)).toBe(lineCount(flowArrayAfterSibling))
    expect(outArrayAfter).not.toContain('plotColorPalette')
    expect(outArrayAfter).not.toContain('#f00')
    expect(outArrayAfter).not.toContain('#0f0')
    expect(outArrayAfter.slice(0, outArrayAfter.indexOf('xychart-beta'))).not.toContain(']')
    expect(outArrayAfter).toContain('titleFontSize: 16')

    const flowArrayBeforeSibling = [
      '---',
      'config:',
      '  themeVariables:',
      '    xyChart:',
      '      plotColorPalette: [ # not ] closed yet',
      '        "a]b",',
      '        Alice\'s,',
      '        "#0f0"',
      ']',
      '      titleFontSize: 16',
      '---',
      'xychart-beta',
      '  x-axis [a, b]',
      '  bar [10, 20]',
    ].join('\n')

    const outArrayBefore = stripMermaidSeriesOverrides(flowArrayBeforeSibling)
    expect(lineCount(outArrayBefore)).toBe(lineCount(flowArrayBeforeSibling))
    expect(outArrayBefore).not.toContain('plotColorPalette')
    expect(outArrayBefore).not.toContain('a]b')
    expect(outArrayBefore).not.toContain('#0f0')
    expect(outArrayBefore.slice(0, outArrayBefore.indexOf('xychart-beta'))).not.toContain(']')
    expect(outArrayBefore).toContain('      titleFontSize: 16')

    const nextLineFlowArray = [
      '---',
      'config:',
      '  themeVariables:',
      '    xyChart:',
      '      plotColorPalette:',
      '        [',
      '          "#f00",',
      '          "#0f0"',
      '      ]',
      '      titleFontSize: 16',
      '---',
      'xychart-beta',
      '  x-axis [a, b]',
      '  bar [10, 20]',
    ].join('\n')

    const outNextLineArray = stripMermaidSeriesOverrides(nextLineFlowArray)
    expect(lineCount(outNextLineArray)).toBe(lineCount(nextLineFlowArray))
    expect(outNextLineArray).not.toContain('plotColorPalette')
    expect(outNextLineArray).not.toContain('#f00')
    expect(outNextLineArray.slice(0, outNextLineArray.indexOf('xychart-beta'))).not.toContain(']')
    expect(outNextLineArray).toContain('      titleFontSize: 16')

    // Mid-token `{`/`[` inside stripped flow collections must not push phantom frames and eat siblings.
    const flowMidTokenBrace = [
      '---',
      'config:',
      '  themeVariables:',
      '    xyChart:',
      '      plotColorPalette: [',
      '        foo{bar,',
      '        "#0f0"',
      '      ]',
      '      titleFontSize: 16',
      '---',
      'xychart-beta',
      '  x-axis [a, b]',
      '  bar [10, 20]',
    ].join('\n')

    const outMidTokenBrace = stripMermaidSeriesOverrides(flowMidTokenBrace)
    expect(lineCount(outMidTokenBrace)).toBe(lineCount(flowMidTokenBrace))
    expect(outMidTokenBrace).not.toContain('plotColorPalette')
    expect(outMidTokenBrace).not.toContain('foo{bar')
    expect(outMidTokenBrace.slice(0, outMidTokenBrace.indexOf('xychart-beta'))).not.toContain(']')
    expect(outMidTokenBrace).toContain('      titleFontSize: 16')

    // Inline plain scalar, next-line plain scalar, nested block scalar, and sequence plain scalar
    // continuations starting with `[`/`{`/`"`/`'` must not enter flow/quote mode and eat siblings.
    const inlinePlainBracket = [
      '---',
      'config:',
      '  themeVariables:',
      '    xyChart:',
      '      plotColorPalette: red,',
      '        [green',
      '      titleFontSize: 16',
      '---',
      'xychart-beta',
      '  x-axis [a, b]',
      '  bar [10, 20]',
    ].join('\n')

    const outInlinePlain = stripMermaidSeriesOverrides(inlinePlainBracket)
    expect(lineCount(outInlinePlain)).toBe(lineCount(inlinePlainBracket))
    expect(outInlinePlain).not.toContain('plotColorPalette')
    expect(outInlinePlain).not.toContain('[green')
    expect(outInlinePlain).toContain('      titleFontSize: 16')

    const nextLinePlainQuote = [
      '---',
      'config:',
      '  themeVariables:',
      '    xyChart:',
      '      plotColorPalette:',
      '        red,',
      '        "green',
      '      titleFontSize: 16',
      '---',
      'xychart-beta',
      '  x-axis [a, b]',
      '  bar [10, 20]',
    ].join('\n')

    const outNextLinePlain = stripMermaidSeriesOverrides(nextLinePlainQuote)
    expect(lineCount(outNextLinePlain)).toBe(lineCount(nextLinePlainQuote))
    expect(outNextLinePlain).not.toContain('plotColorPalette')
    expect(outNextLinePlain).not.toContain('"green')
    expect(outNextLinePlain).toContain('      titleFontSize: 16')

    const nestedBlockScalarBracket = [
      '---',
      'config:',
      '  themeVariables:',
      '    pie1:',
      '      sub: |',
      '        line 1',
      '',
      '        [not-closed',
      '    primaryColor: "#123456"',
      '---',
      'pie',
      '  "A": 50',
    ].join('\n')

    const outNestedBlock = stripMermaidSeriesOverrides(nestedBlockScalarBracket)
    expect(lineCount(outNestedBlock)).toBe(lineCount(nestedBlockScalarBracket))
    expect(outNestedBlock).not.toContain('pie1')
    expect(outNestedBlock).not.toContain('[not-closed')
    expect(outNestedBlock).toContain('    primaryColor: "#123456"')

    const seqPlainScalarBracket = [
      '---',
      'config:',
      '  themeVariables:',
      '    pie1:',
      '      - red',
      '        [not-closed',
      '    primaryColor: "#123456"',
      '---',
      'pie',
      '  "A": 50',
    ].join('\n')

    const outSeqPlain = stripMermaidSeriesOverrides(seqPlainScalarBracket)
    expect(lineCount(outSeqPlain)).toBe(lineCount(seqPlainScalarBracket))
    expect(outSeqPlain).not.toContain('pie1')
    expect(outSeqPlain).not.toContain('[not-closed')
    expect(outSeqPlain).toContain('    primaryColor: "#123456"')

    // Block-sequence inline mapping holding a multi-line flow collection closing at `probeIndent <= lineIndent`.
    const seqInlineMappingFlow = [
      '---',
      'config:',
      '  themeVariables:',
      '    pie1:',
      '      - a: [',
      '          1',
      '    ]',
      '    primaryColor: "#123456"',
      '---',
      'pie',
      '  "A": 50',
    ].join('\n')

    const outSeqInlineMapping = stripMermaidSeriesOverrides(seqInlineMappingFlow)
    expect(lineCount(outSeqInlineMapping)).toBe(lineCount(seqInlineMappingFlow))
    expect(outSeqInlineMapping).not.toContain('pie1')
    expect(outSeqInlineMapping.slice(0, outSeqInlineMapping.indexOf('pie'))).not.toContain(']')
    expect(outSeqInlineMapping).toContain('    primaryColor: "#123456"')
  })

  it('preserves classDef, style, linkStyle, and sequence rect/box accents verbatim', () => {
    const src = [
      'sequenceDiagram',
      '  rect rgb(200, 220, 255)',
      '    box LightBlue Group',
      '      participant A',
      '      participant B',
      '    end',
      '    A->>B: Hello',
      '  end',
      'classDef warn fill:#ffeedd,stroke:#cc6600',
      'style A fill:#eef',
      'linkStyle 0 stroke:#0f766e',
    ].join('\n')

    expect(stripMermaidSeriesOverrides(src)).toBe(src)
  })

  it('ignores prototype-pollution payloads and never throws on malformed directives', () => {
    const polluted = '%%{init: {"__proto__": {"polluted": true}, "constructor": {"prototype": {"bad": 1}}, "themeVariables": {"cScale0": "#f00"}}}%%\ntimeline\n  2026 : Launch'
    const out = stripMermaidSeriesOverrides(polluted)
    expect(({} as { polluted?: unknown }).polluted).toBeUndefined()
    expect(({} as { bad?: unknown }).bad).toBeUndefined()
    expect(out).not.toContain('cScale0')
    expect(out).not.toContain('__proto__')

    const malformed = '%%{init: {broken\nflowchart LR\n  A --> B'
    expect(() => stripMermaidSeriesOverrides(malformed)).not.toThrow()
    expect(stripMermaidSeriesOverrides(malformed)).toBe(malformed)
  })

  it('handles deeply nested init JSON without stack overflow', () => {
    const deep = `%%{init: {"a":${'['.repeat(3_000)}${']'.repeat(3_000)},"themeVariables":{"pie1":"#ff0000"}}}%%\npie\n  "A": 50`
    const out = stripMermaidSeriesOverrides(deep)
    expect(out).not.toContain('pie1')
  })

  it('preserves YAML block scalars and multi-line quoted scalars containing themeVariables/pie1 text', () => {
    const withBlockTitle = [
      '---',
      'title: |',
      '  themeVariables:',
      '    pie1: "#ff0000"',
      '---',
      'pie',
      '  "A": 50',
    ].join('\n')
    expect(stripMermaidSeriesOverrides(withBlockTitle)).toBe(withBlockTitle)

    const withQuotedTitle = [
      '---',
      'title: "Overview',
      '  themeVariables:',
      '    pie1: #ff0000"',
      '---',
      'pie',
      '  "A": 50',
    ].join('\n')
    expect(stripMermaidSeriesOverrides(withQuotedTitle)).toBe(withQuotedTitle)
  })

  it('preserves unquoted flow keys containing internal colons alongside stripped keys', () => {
    const src = [
      '---',
      'themeVariables: { a:b: 1, pie1: "#ff0000" }',
      '---',
      'pie',
      '  "A": 50',
    ].join('\n')
    const out = stripMermaidSeriesOverrides(src)
    expect(out).not.toContain('pie1')
    expect(out).toContain('a:b: 1')
  })

  it('strips series keys encoded with YAML double-quoted hex and unicode escapes', () => {
    const src = [
      '---',
      'config:',
      '  themeVariables:',
      '    "pie\\x31": "#111111"',
      '    "pie\\U00000032": "#222222"',
      '    primaryColor: "#abcdef"',
      '---',
      'pie',
      '  "A": 50',
    ].join('\n')
    const out = stripMermaidSeriesOverrides(src)
    expect(out).not.toContain('#111111')
    expect(out).not.toContain('#222222')
    expect(out).toContain('primaryColor: "#abcdef"')
  })

  it('matches Pele frontmatter rules on leading empty ---/--- blocks and non-ASCII trailing whitespace', () => {
    const doubleOpen = [
      '---',
      '---',
      'config:',
      '  themeVariables:',
      '    pie1: "#ffffff"',
      '---',
      'pie',
      '  "A": 50',
    ].join('\n')
    expect(stripMermaidSeriesOverrides(doubleOpen)).not.toContain('pie1')

    const nbspClose = [
      '---\u00A0',
      'config:',
      '  themeVariables:',
      '    pie1: "#ffffff"',
      '---\u00A0',
      'pie',
      '  "A": 50',
    ].join('\n')
    expect(stripMermaidSeriesOverrides(nbspClose)).not.toContain('pie1')
  })
})

describe('normalizeMermaidWindowsClickPaths', () => {
  it('normalizes quoted Windows drive-letter paths on click lines without touching other lines', () => {
    const src = [
      'flowchart LR',
      '  A["C:\\keep\\node-label.ts"] --> B',
      '  click["C:\\keep\\click-node.ts"] --> B',
      '  %% click A "C:\\comment\\ignored.ts"',
      '  click A "https://example.com" "C:\\keep\\tooltip.ts"',
      '  click A "C:\\repo\\app.ts"',
      '  A --> B; click B "C:\\repo\\semicolon.ts"',
      '  click C "C:\\notes\\a.md" "Open notes"',
      '  click D "C:\\\\repo\\\\app.ts"',
      '  click E "src\\notes\\test.ts"',
      '  click F "./docs/guide.md"',
      '  link MyClass "C:\\repo\\class.ts"',
      '  Person(p, "User", "Desc", $link="C:\\repo\\c4.ts")',
    ].join('\r\n')

    const out = normalizeMermaidWindowsClickPaths(src)
    expect(lineCount(out)).toBe(lineCount(src))
    expect(out).toContain('A["C:\\keep\\node-label.ts"]')
    expect(out).toContain('click["C:\\keep\\click-node.ts"]')
    expect(out).toContain('%% click A "C:\\comment\\ignored.ts"')
    expect(out).toContain('click A "https://example.com" "C:\\keep\\tooltip.ts"')
    expect(out).toContain('click A "C:/repo/app.ts"')
    expect(out).toContain('A --> B; click B "C:/repo/semicolon.ts"')
    expect(out).toContain('click C "C:/notes/a.md" "Open notes"')
    expect(out).toContain('click D "C:/repo/app.ts"')
    expect(out).toContain('click E "src/notes/test.ts"')
    expect(out).toContain('click F "./docs/guide.md"')
    expect(out).toContain('link MyClass "C:/repo/class.ts"')
    expect(out).toContain('Person(p, "User", "Desc", $link="C:/repo/c4.ts")')
  })
})

describe('preprocessMermaidSource', () => {
  it('applies series-override stripping and Windows click path normalization together', () => {
    const src = [
      '%%{init: {"themeVariables": {"pie1": "#ff0000"}}}%%',
      'flowchart LR',
      '  A --> B',
      '  click A "C:\\repo\\app.ts"',
    ].join('\n')

    const out = preprocessMermaidSource(src)
    expect(out).not.toContain('pie1')
    expect(out).toContain('click A "C:/repo/app.ts"')
  })
})
