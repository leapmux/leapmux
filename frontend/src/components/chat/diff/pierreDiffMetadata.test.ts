import type { StructuredPatchHunk } from './diffTypes'
import { attachResolvedThemes, createHighlighter, renderDiffWithHighlighter } from '@pierre/diffs'
import { describe, expect, it } from 'vitest'
import { PIERRE_TOKENIZE_MAX_LINE_LENGTH } from '~/lib/pierreConstants'
import { loadSyntaxTheme } from '~/lib/syntaxThemes'
import { replacedWholeHunks } from './diffCompute'
import { buildPlainDiffLayout, structuredHunksToFileDiffMetadata } from './pierreDiffMetadata'

async function renderThroughPierre(diff: ReturnType<typeof structuredHunksToFileDiffMetadata>) {
  const hl = await createHighlighter('highlights')
  const light = await loadSyntaxTheme('github-light')
  const dark = await loadSyntaxTheme('github-dark')
  attachResolvedThemes([
    {
      name: 'github-light',
      type: 'light',
      colors: {},
      zed: light,
      fg: '#24292e',
      bg: '#ffffff',
    } as never,
    {
      name: 'github-dark',
      type: 'dark',
      colors: {},
      zed: dark,
      fg: '#e1e4e8',
      bg: '#24292e',
    } as never,
  ], hl)
  return renderDiffWithHighlighter(diff, hl, {
    theme: { light: 'github-light', dark: 'github-dark' },
    useTokenTransformer: false,
    tokenizeMaxLineLength: 1000,
    lineDiffType: 'word-alt',
    preferredDiffLib: '@pierre/patches',
    maxLineDiffLength: 1000,
  })
}

describe('structuredHunksToFileDiffMetadata', () => {
  it('builds expandable full-file metadata with collapsedBefore and collapsedAfter when originalFile matches', async () => {
    const origLines = Array.from({ length: 20 }, (_, i) => `const l${i + 1} = ${i + 1}`)
    const originalFile = `${origLines.join('\n')}\n`
    const hunks: StructuredPatchHunk[] = [
      {
        oldStart: 4,
        oldLines: 3,
        newStart: 4,
        newLines: 3,
        lines: [
          ' const l4 = 4',
          '-const l5 = 5',
          '+const l5 = 50',
          ' const l6 = 6',
        ],
      },
      {
        oldStart: 14,
        oldLines: 3,
        newStart: 14,
        newLines: 4,
        lines: [
          ' const l14 = 14',
          '-const l15 = 15',
          '+const l15 = 150',
          '+const extra = 1',
          ' const l16 = 16',
        ],
      },
    ]

    const meta = structuredHunksToFileDiffMetadata({
      hunks,
      unpairedChanges: false,
      truncated: false,
      filePath: 'src/demo.ts',
      originalFile,
      resolvedLang: 'typescript',
    })

    expect(meta.isPartial).toBe(false)
    expect(meta.type).toBe('change')
    expect(meta.lang).toBe('typescript')
    expect(meta.deletionLines).toHaveLength(20)
    expect(meta.additionLines).toHaveLength(21)
    expect(meta.hunks).toHaveLength(2)
    expect(meta.hunks[0]).toMatchObject({
      collapsedBefore: 3,
      deletionLineIndex: 3,
      additionLineIndex: 3,
      splitLineStart: 3,
      splitLineCount: 3,
      unifiedLineStart: 3,
      unifiedLineCount: 4,
    })
    expect(meta.hunks[1]).toMatchObject({
      collapsedBefore: 7,
      deletionLineIndex: 13,
      additionLineIndex: 13,
      splitLineStart: 3 + 3 + 7,
      splitLineCount: 4,
      unifiedLineStart: 3 + 4 + 7,
      unifiedLineCount: 5,
    })
    // Trailing 4 lines (lines 17..20) fold into splitLineCount and unifiedLineCount.
    expect(meta.splitLineCount).toBe(3 + 3 + 7 + 4 + 4)
    expect(meta.unifiedLineCount).toBe(3 + 4 + 7 + 5 + 4)

    const expectedNewLines = origLines.flatMap((line, i) => {
      if (i === 4)
        return ['const l5 = 50']
      if (i === 14)
        return ['const l15 = 150', 'const extra = 1']
      return [line]
    })
    const expectedNewFile = `${expectedNewLines.join('\n')}\n`
    expect(meta.deletionLines.join('')).toBe(originalFile)
    expect(meta.additionLines.join('')).toBe(expectedNewFile)
    expect(meta.deletionCharacterCount).toBe(originalFile.length)
    expect(meta.additionCharacterCount).toBe(expectedNewFile.length)

    const rendered = await renderThroughPierre(meta)
    expect(rendered.code.additionLines.length).toBe(21)
    expect(rendered.code.deletionLines.length).toBe(20)
  })

  it('returns empty partial metadata when hunks is empty', () => {
    for (const originalFile of [undefined, 'line 1\nline 2\n']) {
      const meta = structuredHunksToFileDiffMetadata({
        hunks: [],
        unpairedChanges: false,
        truncated: false,
        filePath: 'src/empty.ts',
        ...(originalFile !== undefined
          ? { originalFile }
          : {}),
        resolvedLang: 'typescript',
      })

      expect(meta.isPartial).toBe(true)
      expect(meta.type).toBe('change')
      expect(meta.hunks).toEqual([])
      expect(meta.deletionLines).toEqual([])
      expect(meta.additionLines).toEqual([])
      expect(meta.deletionCharacterCount).toBe(0)
      expect(meta.additionCharacterCount).toBe(0)
      expect(meta.splitLineCount).toBe(0)
      expect(meta.unifiedLineCount).toBe(0)
    }
  })

  it('normalizes oldStart/newStart 1 -> 0 for replacedWholeHunks new and deleted files without corrupting zero-context edits after line 1', async () => {
    const createdMeta = structuredHunksToFileDiffMetadata({
      hunks: replacedWholeHunks('', 'line 1\nline 2\n'),
      unpairedChanges: false,
      truncated: false,
      filePath: 'new.ts',
      originalFile: '',
      resolvedLang: 'typescript',
    })
    expect(createdMeta.isPartial).toBe(false)
    expect(createdMeta.type).toBe('new')
    expect(createdMeta.hunks[0]).toMatchObject({
      deletionStart: 0,
      deletionCount: 0,
      additionStart: 1,
      additionCount: 2,
      collapsedBefore: 0,
    })

    const deletedMeta = structuredHunksToFileDiffMetadata({
      hunks: replacedWholeHunks('old 1\nold 2\n', ''),
      unpairedChanges: false,
      truncated: false,
      filePath: 'gone.ts',
      originalFile: 'old 1\nold 2\n',
      resolvedLang: 'typescript',
    })
    expect(deletedMeta.isPartial).toBe(false)
    expect(deletedMeta.type).toBe('deleted')
    expect(deletedMeta.hunks[0]).toMatchObject({
      deletionStart: 1,
      deletionCount: 2,
      additionStart: 0,
      additionCount: 0,
      collapsedBefore: 0,
    })

    // Zero-context deletion of line 2 after line 1 (`@@ -2,1 +1,0 @@`): must NOT rewrite newStart=1 -> 0!
    const zeroCtxDel = structuredHunksToFileDiffMetadata({
      hunks: [
        {
          oldStart: 2,
          oldLines: 1,
          newStart: 1,
          newLines: 0,
          lines: ['-line2'],
        },
      ],
      unpairedChanges: false,
      truncated: false,
      filePath: 'a.ts',
      originalFile: 'line1\nline2\nline3\n',
      resolvedLang: 'typescript',
    })
    expect(zeroCtxDel.isPartial).toBe(false)
    expect(zeroCtxDel.hunks[0]).toMatchObject({
      deletionStart: 2,
      deletionCount: 1,
      additionStart: 1,
      additionCount: 0,
      collapsedBefore: 1,
    })
    expect(zeroCtxDel.deletionLines).toEqual(['line1\n', 'line2\n', 'line3\n'])
    expect(zeroCtxDel.additionLines).toEqual(['line1\n', 'line3\n'])

    // Zero-context insertion after line 1 (`@@ -1,0 +2,1 @@`): must NOT rewrite oldStart=1 -> 0!
    const zeroCtxIns = structuredHunksToFileDiffMetadata({
      hunks: [
        {
          oldStart: 1,
          oldLines: 0,
          newStart: 2,
          newLines: 1,
          lines: ['+inserted'],
        },
      ],
      unpairedChanges: false,
      truncated: false,
      filePath: 'a.ts',
      originalFile: 'line1\nline2\n',
      resolvedLang: 'typescript',
    })
    expect(zeroCtxIns.isPartial).toBe(false)
    expect(zeroCtxIns.hunks[0]).toMatchObject({
      deletionStart: 1,
      deletionCount: 0,
      additionStart: 2,
      additionCount: 1,
      collapsedBefore: 1,
    })
    expect(zeroCtxIns.deletionLines).toEqual(['line1\n', 'line2\n'])
    expect(zeroCtxIns.additionLines).toEqual(['line1\n', 'inserted\n', 'line2\n'])

    await renderThroughPierre(createdMeta)
    await renderThroughPierre(deletedMeta)
    await renderThroughPierre(zeroCtxDel)
    await renderThroughPierre(zeroCtxIns)
  })

  it('aligns @@ -0,0 +1,2 @@ insertions before line 1 with trailing context from originalFile', async () => {
    const originalFile = 'const existing1 = 1\nconst existing2 = 2\n'
    const meta = structuredHunksToFileDiffMetadata({
      hunks: [
        {
          oldStart: 0,
          oldLines: 0,
          newStart: 1,
          newLines: 2,
          lines: ['+const head1 = 1', '+const head2 = 2'],
        },
      ],
      unpairedChanges: false,
      truncated: false,
      filePath: 'src/prepended.ts',
      originalFile,
      resolvedLang: 'typescript',
    })

    expect(meta.isPartial).toBe(false)
    expect(meta.type).toBe('change')
    expect(meta.deletionLines).toEqual(['const existing1 = 1\n', 'const existing2 = 2\n'])
    expect(meta.additionLines).toEqual([
      'const head1 = 1\n',
      'const head2 = 2\n',
      'const existing1 = 1\n',
      'const existing2 = 2\n',
    ])
    expect(meta.hunks).toHaveLength(1)
    expect(meta.hunks[0]).toMatchObject({
      deletionStart: 0,
      deletionCount: 0,
      deletionLines: 0,
      deletionLineIndex: 0,
      additionStart: 1,
      additionCount: 2,
      additionLines: 2,
      additionLineIndex: 0,
      collapsedBefore: 0,
      splitLineStart: 0,
      splitLineCount: 2,
      unifiedLineStart: 0,
      unifiedLineCount: 2,
    })
    // Trailing 2 lines from originalFile fold into both split and unified totals.
    expect(meta.splitLineCount).toBe(4)
    expect(meta.unifiedLineCount).toBe(4)
    expect(meta.deletionCharacterCount).toBe(originalFile.length)
    expect(meta.additionCharacterCount).toBe(`const head1 = 1\nconst head2 = 2\n${originalFile}`.length)

    const rendered = await renderThroughPierre(meta)
    expect(rendered.code.deletionLines).toHaveLength(2)
    expect(rendered.code.additionLines).toHaveLength(4)
  })

  it('falls back to isPartial: true when originalFile is missing, startLineNumber > 1, originalFile is too short, or interior gaps drift', () => {
    const hunk: StructuredPatchHunk = {
      oldStart: 5,
      oldLines: 2,
      newStart: 5,
      newLines: 2,
      lines: ['-a', '+b', ' c'],
    }

    // Missing originalFile -> partial
    expect(structuredHunksToFileDiffMetadata({
      hunks: [hunk],
      unpairedChanges: false,
      truncated: false,
    }).isPartial).toBe(true)

    // DiffOriginalContext starting after line 1 -> partial
    expect(structuredHunksToFileDiffMetadata({
      hunks: [hunk],
      unpairedChanges: false,
      truncated: false,
      originalFile: {
        startLineNumber: 3,
        lines: ['3', '4', 'a', 'c'],
      },
    }).isPartial).toBe(true)

    // Short originalFile -> partial
    expect(structuredHunksToFileDiffMetadata({
      hunks: [hunk],
      unpairedChanges: false,
      truncated: false,
      originalFile: '1\n2\n',
    }).isPartial).toBe(true)

    // Monotonic interior gap drift between two hunks -> partial
    const drifted: StructuredPatchHunk[] = [
      {
        oldStart: 1,
        oldLines: 1,
        newStart: 1,
        newLines: 1,
        lines: ['-a', '+b'],
      },
      // Old gap is 3 lines (2..4), new gap is 5 lines (2..6) -> mismatch!
      {
        oldStart: 5,
        oldLines: 1,
        newStart: 7,
        newLines: 1,
        lines: ['-x', '+y'],
      },
    ]
    expect(structuredHunksToFileDiffMetadata({
      hunks: drifted,
      unpairedChanges: false,
      truncated: false,
      originalFile: 'a\n2\n3\n4\nx\n',
    }).isPartial).toBe(true)

    // Cancelling interior gap drift across three hunks (+2 then -2, net trailing offset 0) -> partial
    const cancellingDrift: StructuredPatchHunk[] = [
      {
        oldStart: 1,
        oldLines: 1,
        newStart: 1,
        newLines: 1,
        lines: ['-1', '+1a'],
      },
      // Old gap is 2 lines (2..3), new gap is 4 lines (2..5) -> +2 drift.
      {
        oldStart: 4,
        oldLines: 1,
        newStart: 6,
        newLines: 1,
        lines: ['-4', '+4a'],
      },
      // Old gap is 4 lines (5..8), new gap is 2 lines (7..8) -> -2 drift, so trailing offsets match at 0.
      {
        oldStart: 9,
        oldLines: 1,
        newStart: 9,
        newLines: 1,
        lines: ['-9', '+9a'],
      },
    ]
    expect(structuredHunksToFileDiffMetadata({
      hunks: cancellingDrift,
      unpairedChanges: false,
      truncated: false,
      originalFile: Array.from({ length: 12 }, (_, i) => `${i + 1}\n`).join(''),
    }).isPartial).toBe(true)
  })

  it('emits separate unpaired ChangeContent blocks for wholeReplacement and ansi diffs', async () => {
    const hunks: StructuredPatchHunk[] = [
      {
        oldStart: 1,
        oldLines: 2,
        newStart: 1,
        newLines: 2,
        lines: ['-old 1', '-old 2', '+new 1', '+new 2'],
      },
    ]

    const normal = structuredHunksToFileDiffMetadata({
      hunks,
      unpairedChanges: false,
      truncated: false,
      resolvedLang: 'typescript',
    })
    expect(normal.isPartial).toBe(true)
    expect(normal.hunks[0]?.hunkContent).toEqual([
      {
        type: 'change',
        deletions: 2,
        deletionLineIndex: 0,
        additions: 2,
        additionLineIndex: 0,
      },
    ])

    const whole = structuredHunksToFileDiffMetadata({
      hunks,
      unpairedChanges: true,
      truncated: false,
      resolvedLang: 'typescript',
    })
    expect(whole.hunks[0]?.hunkContent).toEqual([
      {
        type: 'change',
        deletions: 2,
        deletionLineIndex: 0,
        additions: 0,
        additionLineIndex: 0,
      },
      {
        type: 'change',
        deletions: 0,
        deletionLineIndex: 2,
        additions: 2,
        additionLineIndex: 0,
      },
    ])

    const esc = String.fromCharCode(27)
    const ansiHunks: StructuredPatchHunk[] = [
      {
        oldStart: 1,
        oldLines: 2,
        newStart: 1,
        newLines: 2,
        lines: [
          `-${esc}[31mold red${esc}[0m`,
          `-${esc}[32m${esc}[0m`,
          `+${esc}[32mnew green${esc}[0m`,
          `+${esc}[33m${esc}[0m`,
        ],
      },
    ]
    const ansi = structuredHunksToFileDiffMetadata({
      hunks: ansiHunks,
      unpairedChanges: false,
      truncated: false,
      filePath: 'out.log',
      resolvedLang: 'ansi',
    })
    expect(ansi.lang).toBe('ansi')
    expect(ansi.hunks[0]?.hunkContent).toEqual([
      {
        type: 'change',
        deletions: 2,
        deletionLineIndex: 0,
        additions: 0,
        additionLineIndex: 0,
      },
      {
        type: 'change',
        deletions: 0,
        deletionLineIndex: 2,
        additions: 2,
        additionLineIndex: 0,
      },
    ])
    const renderedAnsi = await renderThroughPierre(ansi)
    expect(renderedAnsi.code.deletionLines).toHaveLength(2)
    expect(renderedAnsi.code.additionLines).toHaveLength(2)
  })

  it('sets noEOFCR flags when originalFile lacks a final newline and changes cacheKey when in-hunk or outside-hunk content changes', () => {
    const hunks: StructuredPatchHunk[] = [
      {
        oldStart: 1,
        oldLines: 2,
        newStart: 1,
        newLines: 2,
        lines: ['-a', '+b', ' tail'],
      },
    ]
    const m1 = structuredHunksToFileDiffMetadata({
      hunks,
      unpairedChanges: false,
      truncated: false,
      originalFile: 'a\ntail',
    })
    expect(m1.hunks[0]?.noEOFCRDeletions).toBe(true)
    expect(m1.hunks[0]?.noEOFCRAdditions).toBe(true)
    expect(m1.deletionLines[1]).toBe('tail')

    const m2 = structuredHunksToFileDiffMetadata({
      hunks: [
        {
          oldStart: 1,
          oldLines: 2,
          newStart: 1,
          newLines: 2,
          lines: ['-a', '+c', ' tail'],
        },
      ],
      unpairedChanges: false,
      truncated: false,
      originalFile: 'a\ntail',
    })
    expect(m1.cacheKey).not.toBe(m2.cacheKey)

    // Identical hunks with differing outside-hunk lines of equal length must
    // still produce distinct cache keys.
    const contextHunk: StructuredPatchHunk[] = [
      {
        oldStart: 4,
        oldLines: 1,
        newStart: 4,
        newLines: 1,
        lines: ['-line 4', '+line 4 mod'],
      },
    ]
    const outside1 = structuredHunksToFileDiffMetadata({
      hunks: contextHunk,
      unpairedChanges: false,
      truncated: false,
      filePath: 'src/ctx.ts',
      originalFile: 'line 1\nline 2\nline 3\nline 4\nline 5\n',
      resolvedLang: 'typescript',
    })
    const outside2 = structuredHunksToFileDiffMetadata({
      hunks: contextHunk,
      unpairedChanges: false,
      truncated: false,
      filePath: 'src/ctx.ts',
      originalFile: 'line 1\nline X\nline 3\nline 4\nline 5\n',
      resolvedLang: 'typescript',
    })
    expect(outside1.isPartial).toBe(false)
    expect(outside2.isPartial).toBe(false)
    expect(outside1.hunks).toEqual(outside2.hunks)
    expect(outside1.cacheKey).not.toBe(outside2.cacheKey)
  })

  it('strips embedded newlines and carriage returns from hunk bodies and originalFile lines before rendering through Pierre', async () => {
    const meta = structuredHunksToFileDiffMetadata({
      hunks: [
        {
          oldStart: 2,
          oldLines: 2,
          newStart: 2,
          newLines: 2,
          lines: [
            ' ctx\r\nembedded',
            '-old\nline',
            '+new\rline\nextra',
          ],
        },
      ],
      unpairedChanges: false,
      truncated: false,
      filePath: 'src/embedded.ts',
      originalFile: {
        startLineNumber: 1,
        lines: ['first\r\nline', 'ctx\r\nembedded', 'old\nline'],
      },
      resolvedLang: 'typescript',
    })

    expect(meta.deletionLines.every(line => !line.slice(0, -1).includes('\n') && !line.includes('\r'))).toBe(true)
    expect(meta.additionLines.every(line => !line.slice(0, -1).includes('\n') && !line.includes('\r'))).toBe(true)

    const rendered = await renderThroughPierre(meta)
    expect(rendered.code.deletionLines).toHaveLength(3)
    expect(rendered.code.additionLines).toHaveLength(3)
  })

  it('sets noEOFCRDeletions without stripping addition newline when appending after an EOF context line', async () => {
    const meta = structuredHunksToFileDiffMetadata({
      hunks: [
        {
          oldStart: 1,
          oldLines: 2,
          newStart: 1,
          newLines: 3,
          lines: [' a', ' b', '+c'],
        },
      ],
      unpairedChanges: false,
      truncated: false,
      filePath: 'src/append.ts',
      originalFile: 'a\nb',
      resolvedLang: 'typescript',
    })

    expect(meta.hunks[0]?.noEOFCRDeletions).toBe(true)
    expect(meta.hunks[0]?.noEOFCRAdditions).toBe(false)
    expect(meta.deletionLines).toEqual(['a\n', 'b'])
    expect(meta.additionLines).toEqual(['a\n', 'b\n', 'c\n'])

    const rendered = await renderThroughPierre(meta)
    expect(rendered.code.deletionLines).toHaveLength(2)
    expect(rendered.code.additionLines).toHaveLength(3)
  })

  it('keeps pre-cut gaps expandable on truncated diffs without emitting a trailing gap', async () => {
    const origLines = Array.from({ length: 20 }, (_, i) => `const l${i + 1} = ${i + 1}`)
    const originalFile = `${origLines.join('\n')}\n`
    const meta = structuredHunksToFileDiffMetadata({
      hunks: [
        {
          oldStart: 5,
          oldLines: 2,
          newStart: 5,
          newLines: 2,
          lines: [' const l5 = 5', '-const l6 = 6', '+const l6 = 60'],
        },
      ],
      unpairedChanges: false,
      truncated: true,
      filePath: 'src/trunc.ts',
      originalFile,
      resolvedLang: 'typescript',
    })

    expect(meta.isPartial).toBe(false)
    expect(meta.hunks[0]?.collapsedBefore).toBe(4)
    expect(meta.deletionLines).toHaveLength(6)
    expect(meta.additionLines).toHaveLength(6)
    expect(meta.splitLineCount).toBe(6)
    expect(meta.unifiedLineCount).toBe(7)

    const rendered = await renderThroughPierre(meta)
    expect(rendered.code.deletionLines).toHaveLength(6)
    expect(rendered.code.additionLines).toHaveLength(6)
  })
})

describe('buildPlainDiffLayout', () => {
  it('sizes lineNumWidth from totalLines across the whole file and strips diff prefix characters', () => {
    const origLines = Array.from({ length: 120 }, (_, i) => `const l${i + 1} = ${i + 1}`)
    const meta = structuredHunksToFileDiffMetadata({
      hunks: [
        {
          oldStart: 4,
          oldLines: 2,
          newStart: 4,
          newLines: 2,
          lines: [
            ' const l4 = 4',
            '-const l5 = 5',
            '+const l5 = 50',
          ],
        },
      ],
      unpairedChanges: false,
      truncated: false,
      filePath: 'big.ts',
      originalFile: `${origLines.join('\n')}\n`,
      resolvedLang: 'typescript',
    })

    const unified = buildPlainDiffLayout(meta, 'unified', false)
    expect(unified.isSplit).toBe(false)
    expect(unified.lineNumWidth).toBe('3ch')
    expect(unified.items).toEqual([
      {
        kind: 'separator',
        count: 3,
        first: true,
        last: false,
      },
      {
        kind: 'unified',
        cell: {
          lineNumber: '4',
          changeKind: undefined,
          text: 'const l4 = 4',
          cut: false,
        },
      },
      {
        kind: 'unified',
        cell: {
          lineNumber: '5',
          changeKind: 'deletion',
          text: 'const l5 = 5',
          cut: false,
        },
      },
      {
        kind: 'unified',
        cell: {
          lineNumber: '5',
          changeKind: 'addition',
          text: 'const l5 = 50',
          cut: false,
        },
      },
      {
        kind: 'separator',
        count: 115,
        first: false,
        last: true,
      },
    ])
  })

  it('auto-expands single-line gaps when full originalFile context is present and keeps separators when partial', () => {
    const origLines = Array.from({ length: 7 }, (_, i) => `line ${i + 1}`)
    const hunks: StructuredPatchHunk[] = [
      {
        oldStart: 2,
        oldLines: 1,
        newStart: 2,
        newLines: 1,
        lines: ['-line 2', '+LINE 2'],
      },
      {
        oldStart: 4,
        oldLines: 1,
        newStart: 4,
        newLines: 1,
        lines: ['-line 4', '+LINE 4'],
      },
      {
        oldStart: 6,
        oldLines: 1,
        newStart: 6,
        newLines: 1,
        lines: ['-line 6', '+LINE 6'],
      },
    ]

    const fullMeta = structuredHunksToFileDiffMetadata({
      hunks,
      unpairedChanges: false,
      truncated: false,
      originalFile: `${origLines.join('\n')}\n`,
    })
    const fullLayout = buildPlainDiffLayout(fullMeta, 'unified', false)
    // Leading 1-line gap (line 1), interior 1-line gaps (lines 3 & 5), and trailing 1-line gap (line 7) auto-expand.
    expect(fullLayout.items.filter(item => item.kind === 'separator')).toHaveLength(0)
    expect(fullLayout.items.map(item => (item.kind === 'unified'
      ? `${item.cell.lineNumber}:${item.cell.changeKind ?? 'ctx'}:${item.cell.text}`
      : item.kind))).toEqual([
      '1:ctx:line 1',
      '2:deletion:line 2',
      '2:addition:LINE 2',
      '3:ctx:line 3',
      '4:deletion:line 4',
      '4:addition:LINE 4',
      '5:ctx:line 5',
      '6:deletion:line 6',
      '6:addition:LINE 6',
      '7:ctx:line 7',
    ])

    const partialMeta = structuredHunksToFileDiffMetadata({
      hunks,
      unpairedChanges: false,
      truncated: false,
    })
    const partialLayout = buildPlainDiffLayout(partialMeta, 'unified', false)
    expect(partialLayout.items.filter(item => item.kind === 'separator')).toEqual([
      {
        kind: 'separator',
        count: 1,
        first: true,
        last: false,
      },
      {
        kind: 'separator',
        count: 1,
        first: false,
        last: false,
      },
      {
        kind: 'separator',
        count: 1,
        first: false,
        last: false,
      },
    ])
  })

  it('matches Pierre split/single column rules for change, new, deleted, and prepended edits', () => {
    const newMeta = structuredHunksToFileDiffMetadata({
      hunks: replacedWholeHunks('', 'a\nb\n'),
      unpairedChanges: false,
      truncated: false,
      originalFile: '',
    })
    const newSplit = buildPlainDiffLayout(newMeta, 'split', false)
    expect(newSplit.isSplit).toBe(false)
    expect(newSplit.items.every(item => item.kind === 'unified')).toBe(true)

    const deletedMeta = structuredHunksToFileDiffMetadata({
      hunks: replacedWholeHunks('a\nb\n', ''),
      unpairedChanges: false,
      truncated: false,
      originalFile: 'a\nb\n',
    })
    const deletedSplit = buildPlainDiffLayout(deletedMeta, 'split', false)
    expect(deletedSplit.isSplit).toBe(false)
    expect(deletedSplit.items.every(item => item.kind === 'unified')).toBe(true)

    // Prepending lines to an existing file has type === 'change' so Pierre keeps split mode.
    const prependedMeta = structuredHunksToFileDiffMetadata({
      hunks: [
        {
          oldStart: 0,
          oldLines: 0,
          newStart: 1,
          newLines: 1,
          lines: ['+head'],
        },
      ],
      unpairedChanges: false,
      truncated: false,
      originalFile: 'existing 1\nexisting 2\n',
    })
    const prependedSplit = buildPlainDiffLayout(prependedMeta, 'split', false)
    expect(prependedSplit.isSplit).toBe(true)
    expect(prependedSplit.items[0]).toEqual({
      kind: 'split',
      left: null,
      right: {
        lineNumber: '1',
        changeKind: 'addition',
        text: 'head',
        cut: false,
      },
    })
  })

  it('emits noEOFCR rows matching Pierre in unified and split views', () => {
    const eofChangeMeta = structuredHunksToFileDiffMetadata({
      hunks: [
        {
          oldStart: 1,
          oldLines: 2,
          newStart: 1,
          newLines: 1,
          lines: ['-old 1', '-old 2', '+new 1'],
        },
      ],
      unpairedChanges: false,
      truncated: false,
      originalFile: 'old 1\nold 2',
    })
    const unified = buildPlainDiffLayout(eofChangeMeta, 'unified', false)
    expect(unified.items).toEqual([
      {
        kind: 'unified',
        cell: {
          lineNumber: '1',
          changeKind: 'deletion',
          text: 'old 1',
          cut: false,
        },
      },
      {
        kind: 'unified',
        cell: {
          lineNumber: '2',
          changeKind: 'deletion',
          text: 'old 2',
          cut: false,
        },
      },
      { kind: 'no-newline-unified', lineKind: 'deletion' },
      {
        kind: 'unified',
        cell: {
          lineNumber: '1',
          changeKind: 'addition',
          text: 'new 1',
          cut: false,
        },
      },
    ])

    const split = buildPlainDiffLayout(eofChangeMeta, 'split', false)
    expect(split.items).toEqual([
      {
        kind: 'split',
        left: {
          lineNumber: '1',
          changeKind: 'deletion',
          text: 'old 1',
          cut: false,
        },
        right: {
          lineNumber: '1',
          changeKind: 'addition',
          text: 'new 1',
          cut: false,
        },
      },
      {
        kind: 'split',
        left: {
          lineNumber: '2',
          changeKind: 'deletion',
          text: 'old 2',
          cut: false,
        },
        right: null,
      },
      {
        kind: 'no-newline-split',
        left: 'deletion',
        right: null,
      },
    ])

    // Appending after an EOF context line (`[' a', ' b', '+c']` on `'a\nb'`).
    const appendMeta = structuredHunksToFileDiffMetadata({
      hunks: [
        {
          oldStart: 1,
          oldLines: 2,
          newStart: 1,
          newLines: 3,
          lines: [' a', ' b', '+c'],
        },
      ],
      unpairedChanges: false,
      truncated: false,
      originalFile: 'a\nb',
    })
    const appendUnified = buildPlainDiffLayout(appendMeta, 'unified', false)
    expect(appendUnified.items.some(item => item.kind === 'no-newline-unified')).toBe(false)

    const appendSplit = buildPlainDiffLayout(appendMeta, 'split', false)
    expect(appendSplit.items.at(-1)).toEqual({
      kind: 'no-newline-split',
      left: 'deletion',
      right: null,
    })
  })

  it('truncates lines over PIERRE_TOKENIZE_MAX_LINE_LENGTH and strips ANSI escapes on ansi diffs', () => {
    const esc = String.fromCharCode(27)
    const longBody = 'z'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH + 50)
    const meta = structuredHunksToFileDiffMetadata({
      hunks: [
        {
          oldStart: 1,
          oldLines: 1,
          newStart: 1,
          newLines: 1,
          lines: [
            `-${esc}[31m${longBody}${esc}[0m`,
            `+${esc}[32mshort${esc}[0m`,
          ],
        },
      ],
      unpairedChanges: false,
      truncated: false,
      filePath: 'run.log',
      resolvedLang: 'ansi',
    })

    const layout = buildPlainDiffLayout(meta, 'split', true)
    expect(layout.items).toEqual([
      {
        kind: 'split',
        left: {
          lineNumber: '1',
          changeKind: 'deletion',
          text: 'z'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH),
          cut: true,
        },
        right: null,
      },
      {
        kind: 'split',
        left: null,
        right: {
          lineNumber: '1',
          changeKind: 'addition',
          text: 'short',
          cut: false,
        },
      },
    ])
  })

  it('returns an empty layout with 1ch gutter width for an empty diff', () => {
    const emptyMeta = structuredHunksToFileDiffMetadata({
      hunks: [],
      unpairedChanges: false,
      truncated: false,
    })
    expect(buildPlainDiffLayout(emptyMeta, 'unified', false)).toEqual({
      items: [],
      isSplit: false,
      lineNumWidth: '1ch',
    })
    expect(buildPlainDiffLayout(emptyMeta, 'split', false)).toEqual({
      items: [],
      isSplit: true,
      lineNumWidth: '1ch',
    })
  })

  it('emits context and two-sided change noEOFCR rows accurately in unified and split views', () => {
    // Trailing context block lacking a final newline on both sides.
    const ctxEofMeta = structuredHunksToFileDiffMetadata({
      hunks: [
        {
          oldStart: 1,
          oldLines: 2,
          newStart: 1,
          newLines: 2,
          lines: ['-old', '+new', ' tail'],
        },
      ],
      unpairedChanges: false,
      truncated: false,
      originalFile: 'old\ntail',
    })
    expect(buildPlainDiffLayout(ctxEofMeta, 'unified', false).items.at(-1)).toEqual({
      kind: 'no-newline-unified',
      lineKind: 'context',
    })
    expect(buildPlainDiffLayout(ctxEofMeta, 'split', false).items.at(-1)).toEqual({
      kind: 'no-newline-split',
      left: 'context',
      right: 'context',
    })

    // Change block where both deletions and additions lack a final newline.
    const bothChangeMeta = structuredHunksToFileDiffMetadata({
      hunks: [
        {
          oldStart: 1,
          oldLines: 1,
          newStart: 1,
          newLines: 1,
          lines: ['-old', '+new'],
        },
      ],
      unpairedChanges: false,
      truncated: false,
      originalFile: 'old',
    })
    bothChangeMeta.hunks[0]!.noEOFCRAdditions = true
    expect(buildPlainDiffLayout(bothChangeMeta, 'unified', false).items).toEqual([
      {
        kind: 'unified',
        cell: {
          lineNumber: '1',
          changeKind: 'deletion',
          text: 'old',
          cut: false,
        },
      },
      { kind: 'no-newline-unified', lineKind: 'deletion' },
      {
        kind: 'unified',
        cell: {
          lineNumber: '1',
          changeKind: 'addition',
          text: 'new',
          cut: false,
        },
      },
      { kind: 'no-newline-unified', lineKind: 'addition' },
    ])
    expect(buildPlainDiffLayout(bothChangeMeta, 'split', false).items.at(-1)).toEqual({
      kind: 'no-newline-split',
      left: 'deletion',
      right: 'addition',
    })
  })

  it('auto-expands a 1-line leading gap before pure insertion and pure deletion hunks', () => {
    const pureInsMeta = structuredHunksToFileDiffMetadata({
      hunks: [
        {
          oldStart: 1,
          oldLines: 0,
          newStart: 2,
          newLines: 1,
          lines: ['+inserted'],
        },
      ],
      unpairedChanges: false,
      truncated: false,
      originalFile: 'line 1\nline 2\n',
    })
    const pureInsLayout = buildPlainDiffLayout(pureInsMeta, 'split', false)
    expect(pureInsLayout.items).toEqual([
      {
        kind: 'split',
        left: {
          lineNumber: '1',
          changeKind: undefined,
          text: 'line 1',
          cut: false,
        },
        right: {
          lineNumber: '1',
          changeKind: undefined,
          text: 'line 1',
          cut: false,
        },
      },
      {
        kind: 'split',
        left: null,
        right: {
          lineNumber: '2',
          changeKind: 'addition',
          text: 'inserted',
          cut: false,
        },
      },
      {
        kind: 'split',
        left: {
          lineNumber: '2',
          changeKind: undefined,
          text: 'line 2',
          cut: false,
        },
        right: {
          lineNumber: '3',
          changeKind: undefined,
          text: 'line 2',
          cut: false,
        },
      },
    ])

    const pureDelMeta = structuredHunksToFileDiffMetadata({
      hunks: [
        {
          oldStart: 2,
          oldLines: 1,
          newStart: 1,
          newLines: 0,
          lines: ['-line 2'],
        },
      ],
      unpairedChanges: false,
      truncated: false,
      originalFile: 'line 1\nline 2\nline 3\n',
    })
    const pureDelLayout = buildPlainDiffLayout(pureDelMeta, 'split', false)
    expect(pureDelLayout.items).toEqual([
      {
        kind: 'split',
        left: {
          lineNumber: '1',
          changeKind: undefined,
          text: 'line 1',
          cut: false,
        },
        right: {
          lineNumber: '1',
          changeKind: undefined,
          text: 'line 1',
          cut: false,
        },
      },
      {
        kind: 'split',
        left: {
          lineNumber: '2',
          changeKind: 'deletion',
          text: 'line 2',
          cut: false,
        },
        right: null,
      },
      {
        kind: 'split',
        left: {
          lineNumber: '3',
          changeKind: undefined,
          text: 'line 3',
          cut: false,
        },
        right: {
          lineNumber: '2',
          changeKind: undefined,
          text: 'line 3',
          cut: false,
        },
      },
    ])
  })
})
