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
})
