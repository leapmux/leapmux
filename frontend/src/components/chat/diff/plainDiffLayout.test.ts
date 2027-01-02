import type { ElementContent, Element as HastElement } from 'hast'
import type { StructuredPatchHunk } from './diffTypes'
import type { StructuredHunksToFileDiffParams } from './pierreDiffMetadata'
import type {
  PlainDiffLayout,
  PlainDiffLayoutOptions,
  PlainDiffLineKind,
  PlainDiffSeparatorItem,
  PlainDiffSlot,
  PlainDiffSplitItem,
  PlainDiffUnifiedItem,
  PlainDiffUnifiedSlot,
} from './plainDiffLayout'
import {
  attachResolvedThemes,
  createHighlighter,
  DEFAULT_RENDER_RANGE,
  DiffHunksRenderer,
  DiffLayout,
  DiffModel,
  LineCuts,
  renderDiffWithHighlighter,
  RowSource,
} from '@pierre/diffs'
import { describe, expect, it } from 'vitest'
import {
  PIERRE_COLLAPSED_CONTEXT_THRESHOLD,
  PIERRE_TOKENIZE_MAX_LINE_LENGTH,
} from '~/lib/pierreConstants'
import { loadSyntaxTheme } from '~/lib/syntaxThemes'
import { replacedWholeHunks } from './diffCompute'
import { structuredHunksToFileDiffMetadata } from './pierreDiffMetadata'
import { buildPlainDiffLayout, buildPlainDiffLayoutFromHunks } from './plainDiffLayout'

function readHastText(node: ElementContent, skipExpandButton: boolean): string {
  if (node.type === 'text')
    return node.value
  if (node.type !== 'element')
    return ''
  if (skipExpandButton && node.properties?.['data-expand-line'] !== undefined)
    return ''
  let out = ''
  for (const child of node.children)
    out += readHastText(child, skipExpandButton)
  return out
}

function hasExpandButton(node: ElementContent): boolean {
  if (node.type !== 'element')
    return false
  if (node.properties?.['data-expand-line'] !== undefined)
    return true
  return node.children.some(hasExpandButton)
}

function mapPierreLineKind(lineType: unknown): PlainDiffLineKind {
  if (lineType === 'change-addition')
    return 'addition'
  if (lineType === 'change-deletion')
    return 'deletion'
  return 'context'
}

function expandPierreColumn(
  specs: readonly { gutter: HastElement, content: HastElement }[],
): Array<PlainDiffSeparatorItem | { kind: 'slot', slot: PlainDiffSlot }> {
  const out: Array<PlainDiffSeparatorItem | { kind: 'slot', slot: PlainDiffSlot }> = []
  for (const spec of specs) {
    const gProps = spec.gutter.properties ?? {}
    const cProps = spec.content.properties ?? {}
    if (gProps['data-separator'] !== undefined) {
      const label = readHastText(spec.gutter, false)
      const countMatch = /(\d+)\s+unmodified\s+line/.exec(label)
      out.push({
        kind: 'separator',
        count: countMatch
          ? Number(countMatch[1])
          : 0,
        first: gProps['data-separator-first'] !== undefined,
        last: gProps['data-separator-last'] !== undefined,
      })
      continue
    }
    if (gProps['data-gutter-buffer'] === 'buffer') {
      const size = Number(gProps['data-buffer-size'] ?? 1)
      for (let i = 0; i < size; i++) {
        out.push({
          kind: 'slot',
          slot: { kind: 'buffer' },
        })
      }
      continue
    }
    if (cProps['data-no-newline'] !== undefined) {
      out.push({
        kind: 'slot',
        slot: {
          kind: 'no-newline',
          lineKind: mapPierreLineKind(cProps['data-line-type']),
        },
      })
      continue
    }
    const rawText = readHastText(spec.content, true)
    const text = rawText === '\n'
      ? ''
      : rawText.endsWith('\n')
        ? rawText.slice(0, -1)
        : rawText
    out.push({
      kind: 'slot',
      slot: {
        kind: 'line',
        lineNumber: String(gProps['data-column-number'] ?? ''),
        unifiedIndex: Number(String(cProps['data-line-index']).split(',')[0]),
        ...(cProps['data-alt-line'] !== undefined
          ? {
              alternateLineNumber: String(cProps['data-alt-line']),
            }
          : {}),
        lineKind: mapPierreLineKind(cProps['data-line-type']),
        text,
        cut: hasExpandButton(spec.content),
      },
    })
  }
  return out
}

async function projectViaPierreDiffLayout(
  meta: ReturnType<typeof structuredHunksToFileDiffMetadata>,
  view: 'unified' | 'split',
  expandedHunks: Map<number, { fromStart: number, fromEnd: number }> = new Map(),
): Promise<PlainDiffLayout> {
  const model = DiffModel.fromDiff(meta)
  let rows: RowSource
  if (meta.lang === 'ansi') {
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
    const rendered = renderDiffWithHighlighter(meta, hl, {
      theme: { light: 'github-light', dark: 'github-dark' },
      useTokenTransformer: false,
      tokenizeMaxLineLength: PIERRE_TOKENIZE_MAX_LINE_LENGTH,
      lineDiffType: 'word-alt',
      preferredDiffLib: '@pierre/patches',
      maxLineDiffLength: 1000,
    })
    rows = new RowSource({
      deletionRows: rendered.code.deletionLines,
      additionRows: rendered.code.additionLines,
      additionLines: meta.additionLines,
    })
  }
  else {
    rows = new RowSource({
      deletionRows: [],
      additionRows: [],
      additionLines: [],
    })
  }

  const lineCuts = new LineCuts()
  lineCuts.setLimit(PIERRE_TOKENIZE_MAX_LINE_LENGTH)
  const layout = new DiffLayout(
    {
      diffStyle: view,
      expandUnchanged: false,
      expansionLineCount: 10,
      collapsedContextThreshold: PIERRE_COLLAPSED_CONTEXT_THRESHOLD,
      hunkSeparators: 'line-info',
      lineDiffType: 'word-alt',
      maxLineDiffLength: 1000,
      canHydrateContext: false,
    },
    lineCuts,
  )
  const host = new DiffHunksRenderer({
    diffStyle: view,
    diffIndicators: 'bars',
    lineDiffType: 'word-alt',
    disableBackground: false,
    overflow: 'wrap',
    disableLineNumbers: false,
    disableFileHeader: true,
    hunkSeparators: 'line-info',
    collapsedContextThreshold: PIERRE_COLLAPSED_CONTEXT_THRESHOLD,
    expansionLineCount: 10,
  })
  const result = layout.layout({
    host,
    model,
    rows,
    renderRange: DEFAULT_RENDER_RANGE,
    expandedHunks,
    deletionAnnotations: {},
    additionAnnotations: {},
    annotationSlotName: () => '',
    includeTrailingNewline: false,
    showNoNewlineMarkers: true,
  })

  const lineNumWidth = `${String(result.totalLines).length}ch`
  if (
    result.columns.unified === undefined
    && result.columns.deletions === undefined
    && result.columns.additions === undefined
  ) {
    return view === 'split'
      ? { mode: 'split', items: [], lineNumWidth }
      : { mode: 'unified', items: [], lineNumWidth }
  }
  const singleColumn = result.columns.unified
    ?? (result.columns.deletions === undefined
      ? result.columns.additions
      : result.columns.additions === undefined
        ? result.columns.deletions
        : undefined)
  if (singleColumn !== undefined) {
    const items: PlainDiffUnifiedItem[] = expandPierreColumn(singleColumn).map(entry =>
      entry.kind === 'separator'
        ? entry
        : { kind: 'row', slot: entry.slot as PlainDiffUnifiedSlot },
    )
    return { mode: 'unified', items, lineNumWidth }
  }

  const leftEntries = expandPierreColumn(result.columns.deletions ?? [])
  const rightEntries = expandPierreColumn(result.columns.additions ?? [])
  expect(leftEntries).toHaveLength(rightEntries.length)
  const items: PlainDiffSplitItem[] = leftEntries.map((left, idx) => {
    const right = rightEntries[idx]!
    if (left.kind === 'separator') {
      expect(right).toEqual(left)
      return left
    }
    if (right.kind === 'separator')
      throw new Error('unexpected split separator mismatch')
    return { kind: 'row', left: left.slot, right: right.slot }
  })
  return { mode: 'split', items, lineNumWidth }
}

describe('buildPlainDiffLayout', () => {
  it('sizes lineNumWidth from totalLines across the whole file and strips diff prefix characters', () => {
    const origLines = Array.from({ length: 120 }, (_, i) => `const l${i + 1} = ${i + 1}`)
    const params = {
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
      resolvedLang: 'typescript' as const,
    }
    const meta = structuredHunksToFileDiffMetadata(params)

    const unified = buildPlainDiffLayout(meta, 'unified')
    expect(unified).toEqual({
      mode: 'unified',
      lineNumWidth: '3ch',
      items: [
        {
          kind: 'separator',
          count: 3,
          first: true,
          last: false,
        },
        {
          kind: 'row',
          slot: expect.objectContaining({
            kind: 'line',
            lineNumber: '4',
            lineKind: 'context',
            text: 'const l4 = 4',
            cut: false,
          }),
        },
        {
          kind: 'row',
          slot: expect.objectContaining({
            kind: 'line',
            lineNumber: '5',
            lineKind: 'deletion',
            text: 'const l5 = 5',
            cut: false,
          }),
        },
        {
          kind: 'row',
          slot: expect.objectContaining({
            kind: 'line',
            lineNumber: '5',
            lineKind: 'addition',
            text: 'const l5 = 50',
            cut: false,
          }),
        },
        {
          kind: 'separator',
          count: 115,
          first: false,
          last: true,
        },
      ],
    })
    expect(buildPlainDiffLayoutFromHunks(params, 'unified')).toEqual(unified)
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

    const fullParams = {
      hunks,
      unpairedChanges: false,
      truncated: false,
      originalFile: `${origLines.join('\n')}\n`,
    }
    const fullMeta = structuredHunksToFileDiffMetadata(fullParams)
    const fullLayout = buildPlainDiffLayout(fullMeta, 'unified')
    expect(fullLayout.mode).toBe('unified')
    if (fullLayout.mode !== 'unified')
      return
    expect(buildPlainDiffLayoutFromHunks(fullParams, 'unified')).toEqual(fullLayout)
    // Leading 1-line gap (line 1), interior 1-line gaps (lines 3 & 5), and trailing 1-line gap (line 7) auto-expand.
    expect(fullLayout.items.filter(item => item.kind === 'separator')).toHaveLength(0)
    expect(fullLayout.items.map(item => (item.kind === 'row' && item.slot.kind === 'line'
      ? `${item.slot.lineNumber}:${item.slot.lineKind}:${item.slot.text}`
      : item.kind))).toEqual([
      '1:context:line 1',
      '2:deletion:line 2',
      '2:addition:LINE 2',
      '3:context:line 3',
      '4:deletion:line 4',
      '4:addition:LINE 4',
      '5:context:line 5',
      '6:deletion:line 6',
      '6:addition:LINE 6',
      '7:context:line 7',
    ])

    const partialParams = {
      hunks,
      unpairedChanges: false,
      truncated: false,
    }
    const partialMeta = structuredHunksToFileDiffMetadata(partialParams)
    const partialLayout = buildPlainDiffLayout(partialMeta, 'unified')
    expect(buildPlainDiffLayoutFromHunks(partialParams, 'unified')).toEqual(partialLayout)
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
    const newParams = {
      hunks: replacedWholeHunks('', 'a\nb\n'),
      unpairedChanges: false,
      truncated: false,
      originalFile: '',
    }
    const newMeta = structuredHunksToFileDiffMetadata(newParams)
    const newSplit = buildPlainDiffLayout(newMeta, 'split')
    expect(newSplit.mode).toBe('unified')
    expect(newSplit.items.every(item => item.kind === 'row')).toBe(true)
    expect(buildPlainDiffLayoutFromHunks(newParams, 'split')).toEqual(newSplit)

    const deletedParams = {
      hunks: replacedWholeHunks('a\nb\n', ''),
      unpairedChanges: false,
      truncated: false,
      originalFile: 'a\nb\n',
    }
    const deletedMeta = structuredHunksToFileDiffMetadata(deletedParams)
    const deletedSplit = buildPlainDiffLayout(deletedMeta, 'split')
    expect(deletedSplit.mode).toBe('unified')
    expect(deletedSplit.items.every(item => item.kind === 'row')).toBe(true)
    expect(buildPlainDiffLayoutFromHunks(deletedParams, 'split')).toEqual(deletedSplit)

    // Prepending lines to an existing file has type === 'change' so Pierre keeps split mode.
    const prependedParams = {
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
    }
    const prependedMeta = structuredHunksToFileDiffMetadata(prependedParams)
    const prependedSplit = buildPlainDiffLayout(prependedMeta, 'split')
    expect(prependedSplit.mode).toBe('split')
    expect(prependedSplit.items[0]).toEqual({
      kind: 'row',
      left: { kind: 'buffer' },
      right: expect.objectContaining({
        kind: 'line',
        lineNumber: '1',
        lineKind: 'addition',
        text: 'head',
        cut: false,
      }),
    })
    expect(buildPlainDiffLayoutFromHunks(prependedParams, 'split')).toEqual(prependedSplit)
  })

  it('emits noEOFCR rows matching Pierre in unified and split views', () => {
    const eofChangeParams = {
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
    }
    const eofChangeMeta = structuredHunksToFileDiffMetadata(eofChangeParams)
    const unified = buildPlainDiffLayout(eofChangeMeta, 'unified')
    expect(unified.items).toEqual([
      {
        kind: 'row',
        slot: expect.objectContaining({
          kind: 'line',
          lineNumber: '1',
          lineKind: 'deletion',
          text: 'old 1',
          cut: false,
        }),
      },
      {
        kind: 'row',
        slot: expect.objectContaining({
          kind: 'line',
          lineNumber: '2',
          lineKind: 'deletion',
          text: 'old 2',
          cut: false,
        }),
      },
      {
        kind: 'row',
        slot: { kind: 'no-newline', lineKind: 'deletion' },
      },
      {
        kind: 'row',
        slot: expect.objectContaining({
          kind: 'line',
          lineNumber: '1',
          lineKind: 'addition',
          text: 'new 1',
          cut: false,
        }),
      },
    ])
    expect(buildPlainDiffLayoutFromHunks(eofChangeParams, 'unified')).toEqual(unified)

    const split = buildPlainDiffLayout(eofChangeMeta, 'split')
    expect(split.items).toEqual([
      {
        kind: 'row',
        left: expect.objectContaining({
          kind: 'line',
          lineNumber: '1',
          lineKind: 'deletion',
          text: 'old 1',
          cut: false,
        }),
        right: expect.objectContaining({
          kind: 'line',
          lineNumber: '1',
          lineKind: 'addition',
          text: 'new 1',
          cut: false,
        }),
      },
      {
        kind: 'row',
        left: expect.objectContaining({
          kind: 'line',
          lineNumber: '2',
          lineKind: 'deletion',
          text: 'old 2',
          cut: false,
        }),
        right: { kind: 'buffer' },
      },
      {
        kind: 'row',
        left: { kind: 'no-newline', lineKind: 'deletion' },
        right: { kind: 'buffer' },
      },
    ])
    expect(buildPlainDiffLayoutFromHunks(eofChangeParams, 'split')).toEqual(split)

    // Appending after an EOF context line (`[' a', ' b', '+c']` on `'a\nb'`).
    const appendParams = {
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
    }
    const appendMeta = structuredHunksToFileDiffMetadata(appendParams)
    const appendUnified = buildPlainDiffLayout(appendMeta, 'unified')
    expect(appendUnified.mode === 'unified' && appendUnified.items.some(item => item.kind === 'row' && item.slot.kind === 'no-newline')).toBe(false)
    expect(buildPlainDiffLayoutFromHunks(appendParams, 'unified')).toEqual(appendUnified)

    const appendSplit = buildPlainDiffLayout(appendMeta, 'split')
    expect(appendSplit.items.at(-1)).toEqual({
      kind: 'row',
      left: { kind: 'no-newline', lineKind: 'deletion' },
      right: { kind: 'buffer' },
    })
    expect(buildPlainDiffLayoutFromHunks(appendParams, 'split')).toEqual(appendSplit)
  })

  it('truncates lines over PIERRE_TOKENIZE_MAX_LINE_LENGTH and strips ANSI escapes on ansi diffs', () => {
    const esc = String.fromCharCode(27)
    const longBody = 'z'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH + 50)
    const params = {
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
      resolvedLang: 'ansi' as const,
    }
    const meta = structuredHunksToFileDiffMetadata(params)

    const layout = buildPlainDiffLayout(meta, 'split')
    expect(layout.items).toEqual([
      {
        kind: 'row',
        left: expect.objectContaining({
          kind: 'line',
          lineNumber: '1',
          lineKind: 'deletion',
          text: 'z'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH),
          cut: true,
        }),
        right: { kind: 'buffer' },
      },
      {
        kind: 'row',
        left: { kind: 'buffer' },
        right: expect.objectContaining({
          kind: 'line',
          lineNumber: '1',
          lineKind: 'addition',
          text: 'short',
          cut: false,
        }),
      },
    ])
    expect(buildPlainDiffLayoutFromHunks(params, 'split')).toEqual(layout)

    // Permanent fallback mode (`cutLongLines: false`) preserves the full stripped line.
    const uncut = buildPlainDiffLayout(meta, 'split', { cutLongLines: false })
    expect(uncut.mode === 'split' && uncut.items[0]?.kind === 'row' && uncut.items[0].left).toEqual({
      kind: 'line',
      lineNumber: '1',
      lineKind: 'deletion',
      text: longBody,
      cut: false,
      unifiedIndex: 0,
    })

    // Raw ANSI length > PIERRE_TOKENIZE_MAX_LINE_LENGTH with visible length <= limit
    // still triggers `cut: true` to match Pierre's `LineCuts` raw-length check.
    const rawOverVisibleUnder = `${esc}[31m${'a'.repeat(10)}${esc}[0m`.repeat(70)
    expect(rawOverVisibleUnder.length).toBeGreaterThan(PIERRE_TOKENIZE_MAX_LINE_LENGTH)
    const ansiRawCutParams = {
      hunks: [
        {
          oldStart: 1,
          oldLines: 1,
          newStart: 1,
          newLines: 1,
          lines: [`-${rawOverVisibleUnder}`, '+ok'],
        },
      ],
      unpairedChanges: false,
      truncated: false,
      filePath: 'run.log',
      resolvedLang: 'ansi' as const,
    }
    const ansiRawCutMeta = structuredHunksToFileDiffMetadata(ansiRawCutParams)
    const ansiRawCutLayout = buildPlainDiffLayout(ansiRawCutMeta, 'unified')
    expect(ansiRawCutLayout.items[0]).toEqual({
      kind: 'row',
      slot: expect.objectContaining({
        kind: 'line',
        lineNumber: '1',
        lineKind: 'deletion',
        text: 'a'.repeat(700),
        cut: true,
      }),
    })
    expect(buildPlainDiffLayoutFromHunks(ansiRawCutParams, 'unified')).toEqual(ansiRawCutLayout)
  })

  it('returns an empty layout with 1ch gutter width for an empty diff', () => {
    const emptyParams = {
      hunks: [],
      unpairedChanges: false,
      truncated: false,
    }
    const emptyMeta = structuredHunksToFileDiffMetadata(emptyParams)
    expect(buildPlainDiffLayout(emptyMeta, 'unified')).toEqual({
      mode: 'unified',
      items: [],
      lineNumWidth: '1ch',
    })
    expect(buildPlainDiffLayoutFromHunks(emptyParams, 'unified')).toEqual({
      mode: 'unified',
      items: [],
      lineNumWidth: '1ch',
    })
    expect(buildPlainDiffLayout(emptyMeta, 'split')).toEqual({
      mode: 'split',
      items: [],
      lineNumWidth: '1ch',
    })
    expect(buildPlainDiffLayoutFromHunks(emptyParams, 'split')).toEqual({
      mode: 'split',
      items: [],
      lineNumWidth: '1ch',
    })
  })

  it('emits context and two-sided change noEOFCR rows accurately in unified and split views', () => {
    // Trailing context block lacking a final newline on both sides.
    const ctxEofParams = {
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
    }
    const ctxEofMeta = structuredHunksToFileDiffMetadata(ctxEofParams)
    expect(buildPlainDiffLayout(ctxEofMeta, 'unified').items.at(-1)).toEqual({
      kind: 'row',
      slot: { kind: 'no-newline', lineKind: 'context' },
    })
    expect(buildPlainDiffLayoutFromHunks(ctxEofParams, 'unified')).toEqual(buildPlainDiffLayout(ctxEofMeta, 'unified'))
    expect(buildPlainDiffLayout(ctxEofMeta, 'split').items.at(-1)).toEqual({
      kind: 'row',
      left: { kind: 'no-newline', lineKind: 'context' },
      right: { kind: 'no-newline', lineKind: 'context' },
    })
    expect(buildPlainDiffLayoutFromHunks(ctxEofParams, 'split')).toEqual(buildPlainDiffLayout(ctxEofMeta, 'split'))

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
    expect(buildPlainDiffLayout(bothChangeMeta, 'unified').items).toEqual([
      {
        kind: 'row',
        slot: expect.objectContaining({
          kind: 'line',
          lineNumber: '1',
          lineKind: 'deletion',
          text: 'old',
          cut: false,
        }),
      },
      {
        kind: 'row',
        slot: { kind: 'no-newline', lineKind: 'deletion' },
      },
      {
        kind: 'row',
        slot: expect.objectContaining({
          kind: 'line',
          lineNumber: '1',
          lineKind: 'addition',
          text: 'new',
          cut: false,
        }),
      },
      {
        kind: 'row',
        slot: { kind: 'no-newline', lineKind: 'addition' },
      },
    ])
    expect(buildPlainDiffLayout(bothChangeMeta, 'split').items.at(-1)).toEqual({
      kind: 'row',
      left: { kind: 'no-newline', lineKind: 'deletion' },
      right: { kind: 'no-newline', lineKind: 'addition' },
    })
  })

  it('auto-expands a 1-line leading gap before pure insertion and pure deletion hunks', () => {
    const pureInsParams = {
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
    }
    const pureInsMeta = structuredHunksToFileDiffMetadata(pureInsParams)
    const pureInsLayout = buildPlainDiffLayout(pureInsMeta, 'split')
    expect(pureInsLayout.items).toEqual([
      {
        kind: 'row',
        left: expect.objectContaining({
          kind: 'line',
          lineNumber: '1',
          lineKind: 'context',
          text: 'line 1',
          cut: false,
        }),
        right: expect.objectContaining({
          kind: 'line',
          lineNumber: '1',
          lineKind: 'context',
          text: 'line 1',
          cut: false,
        }),
      },
      {
        kind: 'row',
        left: { kind: 'buffer' },
        right: expect.objectContaining({
          kind: 'line',
          lineNumber: '2',
          lineKind: 'addition',
          text: 'inserted',
          cut: false,
        }),
      },
      {
        kind: 'row',
        left: expect.objectContaining({
          kind: 'line',
          lineNumber: '2',
          lineKind: 'context',
          text: 'line 2',
          cut: false,
        }),
        right: expect.objectContaining({
          kind: 'line',
          lineNumber: '3',
          lineKind: 'context',
          text: 'line 2',
          cut: false,
        }),
      },
    ])
    expect(buildPlainDiffLayoutFromHunks(pureInsParams, 'split')).toEqual(pureInsLayout)

    const pureDelParams = {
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
    }
    const pureDelMeta = structuredHunksToFileDiffMetadata(pureDelParams)
    const pureDelLayout = buildPlainDiffLayout(pureDelMeta, 'split')
    expect(pureDelLayout.items).toEqual([
      {
        kind: 'row',
        left: expect.objectContaining({
          kind: 'line',
          lineNumber: '1',
          lineKind: 'context',
          text: 'line 1',
          cut: false,
        }),
        right: expect.objectContaining({
          kind: 'line',
          lineNumber: '1',
          lineKind: 'context',
          text: 'line 1',
          cut: false,
        }),
      },
      {
        kind: 'row',
        left: expect.objectContaining({
          kind: 'line',
          lineNumber: '2',
          lineKind: 'deletion',
          text: 'line 2',
          cut: false,
        }),
        right: { kind: 'buffer' },
      },
      {
        kind: 'row',
        left: expect.objectContaining({
          kind: 'line',
          lineNumber: '3',
          lineKind: 'context',
          text: 'line 3',
          cut: false,
        }),
        right: expect.objectContaining({
          kind: 'line',
          lineNumber: '2',
          lineKind: 'context',
          text: 'line 3',
          cut: false,
        }),
      },
    ])
    expect(buildPlainDiffLayoutFromHunks(pureDelParams, 'split')).toEqual(pureDelLayout)
  })

  it('matches buildPlainDiffLayout in buildPlainDiffLayoutFromHunks for truncated, unpaired, embedded-newline, and noEOFCR diffs', () => {
    const cases: Array<{ params: StructuredHunksToFileDiffParams, view: 'unified' | 'split', cutLongLines?: boolean }> = [
      {
        view: 'unified',
        params: {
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
          filePath: 'trunc.ts',
          originalFile: `${Array.from({ length: 20 }, (_, i) => `const l${i + 1} = ${i + 1}`).join('\n')}\n`,
          resolvedLang: 'typescript',
        },
      },
      {
        view: 'split',
        params: {
          hunks: [
            {
              oldStart: 1,
              oldLines: 2,
              newStart: 1,
              newLines: 3,
              lines: [
                '-old 1',
                '-old 2',
                '+new 1',
                '+new 2',
                '+new 3',
              ],
            },
          ],
          unpairedChanges: true,
          truncated: false,
          filePath: 'replaced.ts',
          resolvedLang: 'typescript',
        },
      },
      {
        view: 'split',
        cutLongLines: false,
        params: {
          hunks: [
            {
              oldStart: 1,
              oldLines: 2,
              newStart: 1,
              newLines: 2,
              lines: [' ctx\r\nline', `-old\r${'x'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH + 50)}`, '+new\nline'],
            },
          ],
          unpairedChanges: false,
          truncated: false,
          filePath: 'eof.ts',
          originalFile: 'ctx\r\nline\nold',
          resolvedLang: 'typescript',
        },
      },
    ]

    for (const c of cases) {
      const meta = structuredHunksToFileDiffMetadata(c.params)
      const options = c.cutLongLines === undefined
        ? undefined
        : { cutLongLines: c.cutLongLines }
      expect(buildPlainDiffLayoutFromHunks(c.params, c.view, options)).toEqual(
        buildPlainDiffLayout(meta, c.view, options),
      )
    }
  })

  it('matches @pierre/diffs DiffLayout and LineCuts across unified and split diff fixtures', async () => {
    const esc = String.fromCharCode(27)
    const twentyLines = `${Array.from({ length: 20 }, (_, i) => `const l${i + 1} = ${i + 1}`).join('\n')}\n`
    const sevenLines = `${Array.from({ length: 7 }, (_, i) => `line ${i + 1}`).join('\n')}\n`
    const oneLineGapHunks: StructuredPatchHunk[] = [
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

    const fixtures: Array<{
      name: string
      params: StructuredHunksToFileDiffParams
      mutateMeta?: (meta: ReturnType<typeof structuredHunksToFileDiffMetadata>) => void
    }> = [
      {
        name: 'multi-hunk full file',
        params: {
          hunks: [
            {
              oldStart: 4,
              oldLines: 2,
              newStart: 4,
              newLines: 3,
              lines: [
                ' const l4 = 4',
                '-const l5 = 5',
                '+const l5 = 50',
                '+const l5b = 51',
              ],
            },
            {
              oldStart: 15,
              oldLines: 2,
              newStart: 16,
              newLines: 1,
              lines: ['-const l15 = 15', '-const l16 = 16', '+const l15 = 150'],
            },
          ],
          unpairedChanges: false,
          truncated: false,
          filePath: 'multi.ts',
          originalFile: twentyLines,
          resolvedLang: 'typescript',
        },
      },
      {
        name: '1-line auto-expanded gaps (full)',
        params: {
          hunks: oneLineGapHunks,
          unpairedChanges: false,
          truncated: false,
          originalFile: sevenLines,
        },
      },
      {
        name: '1-line gaps (partial)',
        params: {
          hunks: oneLineGapHunks,
          unpairedChanges: false,
          truncated: false,
        },
      },
      {
        name: 'new file',
        params: {
          hunks: replacedWholeHunks('', 'first\n\nthird\n'),
          unpairedChanges: false,
          truncated: false,
          originalFile: '',
        },
      },
      {
        name: 'deleted file',
        params: {
          hunks: replacedWholeHunks('first\n\nthird\n', ''),
          unpairedChanges: false,
          truncated: false,
          originalFile: 'first\n\nthird\n',
        },
      },
      {
        name: 'prepended edit',
        params: {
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
        },
      },
      {
        name: 'pure insertion with 1-line leading gap',
        params: {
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
        },
      },
      {
        name: 'pure deletion with 1-line leading gap',
        params: {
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
        },
      },
      {
        name: 'noEOFCR deletion change',
        params: {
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
        },
      },
      {
        name: 'noEOFCR append after EOF context',
        params: {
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
        },
      },
      {
        name: 'noEOFCR trailing context',
        params: {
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
        },
      },
      {
        name: 'noEOFCR both sides change',
        params: {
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
        },
        mutateMeta: (meta) => {
          meta.hunks[0]!.noEOFCRAdditions = true
        },
      },
      {
        name: 'unpaired whole replacement',
        params: {
          hunks: [
            {
              oldStart: 1,
              oldLines: 2,
              newStart: 1,
              newLines: 3,
              lines: [
                '-old 1',
                '-old 2',
                '+new 1',
                '+new 2',
                '+new 3',
              ],
            },
          ],
          unpairedChanges: true,
          truncated: false,
        },
      },
      {
        name: 'truncated full file',
        params: {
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
          originalFile: twentyLines,
        },
      },
      {
        name: 'long-line and ANSI raw-over-visible-under cut',
        params: {
          hunks: [
            {
              oldStart: 1,
              oldLines: 2,
              newStart: 1,
              newLines: 2,
              lines: [
                `-${esc}[31m${'a'.repeat(10)}${esc}[0m`.repeat(70),
                `-${esc}[33m${'z'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH + 40)}${esc}[0m`,
                `+${esc}[32mshort${esc}[0m`,
                '+',
              ],
            },
          ],
          unpairedChanges: false,
          truncated: false,
          filePath: 'run.log',
          resolvedLang: 'ansi',
        },
      },
      {
        name: 'empty diff',
        params: {
          hunks: [],
          unpairedChanges: false,
          truncated: false,
        },
      },
    ]

    for (const fixture of fixtures) {
      const meta = structuredHunksToFileDiffMetadata(fixture.params)
      fixture.mutateMeta?.(meta)
      for (const view of ['unified', 'split'] as const) {
        const expected = await projectViaPierreDiffLayout(meta, view)
        expect(buildPlainDiffLayout(meta, view), `${fixture.name} (${view})`).toEqual(expected)
        if (fixture.mutateMeta === undefined)
          expect(buildPlainDiffLayoutFromHunks(fixture.params, view), `${fixture.name} fromHunks (${view})`).toEqual(expected)
      }
    }
  })

  it('opens the gaps that hold a revealed line, with the rows and the separators of Pierre', async () => {
    const params: StructuredHunksToFileDiffParams = {
      hunks: [
        { oldStart: 100, oldLines: 1, newStart: 100, newLines: 2, lines: ['-line 100', '+LINE 100', '+added'] },
        { oldStart: 200, oldLines: 1, newStart: 201, newLines: 1, lines: ['-line 200', '+LINE 200'] },
      ],
      unpairedChanges: false,
      truncated: false,
      originalFile: Array.from({ length: 300 }, (_, i) => `line ${i + 1}`).join('\n'),
    }
    const meta = structuredHunksToFileDiffMetadata(params)
    const cases: [string, PlainDiffLayoutOptions['revealLines'], [number, { fromStart: number, fromEnd: number }][]][] = [
      ['no line', [], []],
      ['lines outside the gaps', [{ side: 'deletions', lineNumber: 0 }, { side: 'deletions', lineNumber: 100 }, { side: 'additions', lineNumber: 302 }], []],
      // Line 20 is 20 lines from the start, and 10 more lines show after it.
      ['a line near the start', [{ side: 'additions', lineNumber: 20 }], [[0, { fromStart: 30, fromEnd: 0 }]]],
      ['a line near the end', [{ side: 'deletions', lineNumber: 90 }], [[0, { fromStart: 0, fromEnd: 20 }]]],
      ['a line that an earlier one shows', [{ side: 'additions', lineNumber: 20 }, { side: 'additions', lineNumber: 25 }], [[0, { fromStart: 30, fromEnd: 0 }]]],
      // Line 50 is in the middle, so the gap opens from its start.
      ['a line in the middle', [{ side: 'additions', lineNumber: 50 }], [[0, { fromStart: 60, fromEnd: 0 }]]],
      ['a whole gap', [{ side: 'additions', lineNumber: 50 }, { side: 'additions', lineNumber: 75 }, { side: 'additions', lineNumber: 90 }], [[0, { fromStart: 99, fromEnd: 0 }]]],
      // An old line and a new line have the same number here, and are different lines.
      ['both versions after an added line', [{ side: 'deletions', lineNumber: 101 }, { side: 'additions', lineNumber: 200 }], [[1, { fromStart: 11, fromEnd: 11 }]]],
      ['the gap at the end of the file', [{ side: 'deletions', lineNumber: 280 }], [[2, { fromStart: 90, fromEnd: 0 }]]],
      ['the last line', [{ side: 'additions', lineNumber: 301 }], [[2, { fromStart: 100, fromEnd: 0 }]]],
    ]
    for (const [name, revealLines, expanded] of cases) {
      for (const view of ['unified', 'split'] as const) {
        const expected = await projectViaPierreDiffLayout(meta, view, new Map(expanded))
        expect(buildPlainDiffLayout(meta, view, { revealLines }), `${name} (${view})`).toEqual(expected)
        expect(buildPlainDiffLayoutFromHunks(params, view, { revealLines }), `${name} fromHunks (${view})`).toEqual(expected)
      }
    }
  })
})
