import { describe, expect, it } from 'vitest'
import { diffSelectionRuns } from './selectionDiff'

function buildUnifiedDiffDom(): HTMLDivElement {
  const root = document.createElement('div')
  root.innerHTML = `
    <div data-code data-unified>
      <div data-line="2" data-alt-line="2" data-line-index="1,1" data-line-type="context">two\n</div>
      <div data-line="3" data-line-index="2,2" data-line-type="change-deletion">three\n</div>
      <div data-line="3" data-line-index="3,3" data-line-type="change-addition">THREE\n</div>
      <div data-line="4" data-line-index="4,4" data-line-type="change-addition">three and a half\n</div>
      <div data-line="5" data-alt-line="4" data-line-index="5,5" data-line-type="context">four\n</div>
      <div data-line="5" data-line-index="6,6" data-line-type="change-deletion">five\n</div>
    </div>
  `
  return root
}

function selectElements(startEl: Element, endEl: Element): Range {
  const range = document.createRange()
  range.setStart(startEl.firstChild!, 0)
  range.setEnd(endEl.firstChild!, endEl.firstChild!.textContent!.length)
  return range
}

describe('diffSelectionRuns', () => {
  it('preserves both oldLines and newLines with patch: true when spanning deletions, additions, and context', () => {
    const root = buildUnifiedDiffDom()
    const code = root.querySelector('[data-code]')!
    const lines = code.querySelectorAll('[data-line]')
    const range = selectElements(lines[0]!, lines[4]!)

    expect(diffSelectionRuns(code, [range], true)).toEqual([
      {
        text: ' two\n-three\n+THREE\n+three and a half\n four',
        patch: true,
        oldLines: { startLine: 2, endLine: 4 },
        newLines: { startLine: 2, endLine: 5 },
      },
    ])
  })

  it('returns oldLines and beforeChange for deletions + context only', () => {
    const root = buildUnifiedDiffDom()
    const code = root.querySelector('[data-code]')!
    const lines = code.querySelectorAll('[data-line]')
    const range = selectElements(lines[4]!, lines[5]!)

    expect(diffSelectionRuns(code, [range], true)).toEqual([
      {
        text: 'four\nfive',
        beforeChange: true,
        lines: { startLine: 4, endLine: 5 },
        oldLines: { startLine: 4, endLine: 5 },
      },
    ])
  })

  it('returns newLines without beforeChange for additions + context only', () => {
    const root = buildUnifiedDiffDom()
    const code = root.querySelector('[data-code]')!
    const lines = code.querySelectorAll('[data-line]')
    const range = selectElements(lines[2]!, lines[4]!)

    expect(diffSelectionRuns(code, [range], true)).toEqual([
      {
        text: 'THREE\nthree and a half\nfour',
        lines: { startLine: 3, endLine: 5 },
        newLines: { startLine: 3, endLine: 5 },
      },
    ])
  })

  it('omits file coordinates when hasFileCoordinates is false', () => {
    const root = buildUnifiedDiffDom()
    const code = root.querySelector('[data-code]')!
    const lines = code.querySelectorAll('[data-line]')
    const range = selectElements(lines[1]!, lines[2]!)

    expect(diffSelectionRuns(code, [range], false)).toEqual([
      {
        text: '-three\n+THREE',
        patch: true,
      },
    ])
  })

  it('skips inline comment overlays marked with data-selection-skip inside plain diffs', () => {
    const root = document.createElement('div')
    root.innerHTML = `
      <div data-selection-diff>
        <div data-plain-line data-line-num="3" data-plain-diff-change="deletion">three\n</div>
        <div data-inline-comment-overlay="" data-selection-skip="" data-no-tap-select="">Existing comment card</div>
        <div data-plain-line data-line-num="3" data-plain-diff-change="addition">THREE\n</div>
      </div>
    `
    const code = root.querySelector('[data-selection-diff]')!
    const rows = code.querySelectorAll('[data-plain-line]')
    const range = selectElements(rows[0]!, rows[1]!)

    expect(diffSelectionRuns(code, [range], true)).toEqual([
      {
        text: '-three\n+THREE',
        patch: true,
        oldLines: { startLine: 3, endLine: 3 },
        newLines: { startLine: 3, endLine: 3 },
      },
    ])
  })

  function buildSplitDiffDom(): HTMLDivElement {
    const root = document.createElement('div')
    root.innerHTML = `
      <pre data-diff>
        <code data-deletions>
          <div data-line="2" data-alt-line="2" data-line-index="1,1" data-line-type="context">two\n</div>
          <div data-line="3" data-line-index="2,2" data-line-type="change-deletion">three\n</div>
          <div data-line="4" data-alt-line="5" data-line-index="5,3" data-line-type="context">four\n</div>
          <div data-line="5" data-alt-line="6" data-line-index="6,4" data-line-type="context">five\n</div>
        </code>
        <code data-additions>
          <div data-line="2" data-alt-line="2" data-line-index="1,1" data-line-type="context">two\n</div>
          <div data-line="3" data-line-index="3,2" data-line-type="change-addition">THREE\n</div>
          <div data-line="4" data-line-index="4,3" data-line-type="change-addition">three and a half\n</div>
          <div data-line="5" data-alt-line="4" data-line-index="5,4" data-line-type="context">four\n</div>
          <div data-line="6" data-alt-line="5" data-line-index="6,5" data-line-type="context">five\n</div>
        </code>
      </pre>
    `
    return root
  }

  it('extracts patch, oldLines, newLines, and unified hunk text across split [data-deletions] and [data-additions]', () => {
    const root = buildSplitDiffDom()
    const pre = root.querySelector('pre[data-diff]')!
    const deletionLines = pre.querySelectorAll('[data-deletions] [data-line]')
    const additionLines = pre.querySelectorAll('[data-additions] [data-line]')
    const range = selectElements(deletionLines[0]!, additionLines[4]!)

    expect(diffSelectionRuns(pre, [range], true)).toEqual([
      {
        text: ' two\n-three\n+THREE\n+three and a half\n four\n five',
        patch: true,
        oldLines: { startLine: 2, endLine: 5 },
        newLines: { startLine: 2, endLine: 6 },
      },
    ])
  })

  it('attributes context-only split selections to beforeChange/oldLines on [data-deletions] and newLines on [data-additions]', () => {
    const root = buildSplitDiffDom()
    const pre = root.querySelector('pre[data-diff]')!
    const deletionLines = pre.querySelectorAll('[data-deletions] [data-line]')
    const additionLines = pre.querySelectorAll('[data-additions] [data-line]')

    const beforeRange = selectElements(deletionLines[2]!, deletionLines[3]!)
    expect(diffSelectionRuns(pre, [beforeRange], true)).toEqual([
      {
        text: 'four\nfive',
        beforeChange: true,
        lines: { startLine: 4, endLine: 5 },
        oldLines: { startLine: 4, endLine: 5 },
      },
    ])

    const afterRange = selectElements(additionLines[3]!, additionLines[4]!)
    expect(diffSelectionRuns(pre, [afterRange], true)).toEqual([
      {
        text: 'four\nfive',
        lines: { startLine: 5, endLine: 6 },
        newLines: { startLine: 5, endLine: 6 },
      },
    ])
  })

  it('handles plain split diffs with data-selection-diff-side for single-column context and cross-column mixed selections', () => {
    const root = document.createElement('div')
    root.innerHTML = `
      <div data-plain-diff-type="split">
        <div data-plain-line data-line-num="2" data-alt-line="2" data-line-index="1" data-selection-diff-side="before">two\n</div>
        <div data-plain-line data-line-num="2" data-alt-line="2" data-line-index="1" data-selection-diff-side="after">two\n</div>
        <div data-plain-line data-line-num="3" data-line-index="2" data-selection-diff-side="before" data-plain-diff-change="deletion">three\n</div>
        <div data-plain-line data-line-num="3" data-line-index="3" data-selection-diff-side="after" data-plain-diff-change="addition">THREE\n</div>
        <div data-plain-line data-line-num="4" data-alt-line="5" data-line-index="4" data-selection-diff-side="before">four\n</div>
        <div data-plain-line data-line-num="5" data-alt-line="4" data-line-index="4" data-selection-diff-side="after">four\n</div>
        <div data-plain-line data-line-num="5" data-alt-line="6" data-line-index="5" data-selection-diff-side="before">five\n</div>
        <div data-plain-line data-line-num="6" data-alt-line="5" data-line-index="5" data-selection-diff-side="after">five\n</div>
      </div>
    `
    const diff = root.querySelector('[data-plain-diff-type="split"]')!
    const beforeRows = diff.querySelectorAll('[data-selection-diff-side="before"]')
    const afterRows = diff.querySelectorAll('[data-selection-diff-side="after"]')

    // Context-only in before column skips interleaved after rows.
    const beforeContext = selectElements(beforeRows[2]!, beforeRows[3]!)
    expect(diffSelectionRuns(diff, [beforeContext], true)).toEqual([
      {
        text: 'four\nfive',
        beforeChange: true,
        lines: { startLine: 4, endLine: 5 },
        oldLines: { startLine: 4, endLine: 5 },
      },
    ])

    // Context-only in after column skips interleaved before rows.
    const afterContext = selectElements(afterRows[2]!, afterRows[3]!)
    expect(diffSelectionRuns(diff, [afterContext], true)).toEqual([
      {
        text: 'four\nfive',
        lines: { startLine: 5, endLine: 6 },
        newLines: { startLine: 5, endLine: 6 },
      },
    ])

    // Cross-column mixed selection returns patch + oldLines + newLines + unified hunk text.
    const mixedRange = selectElements(beforeRows[0]!, afterRows[2]!)
    expect(diffSelectionRuns(diff, [mixedRange], true)).toEqual([
      {
        text: ' two\n-three\n+THREE\n four',
        patch: true,
        oldLines: { startLine: 2, endLine: 4 },
        newLines: { startLine: 2, endLine: 5 },
      },
    ])
  })
})
