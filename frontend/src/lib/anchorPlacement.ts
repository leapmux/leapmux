import type { ReviewCommentAnchor } from '~/generated/proto/leapmux/v1/git_pb'
import type { FileDiffBase, FileViewMode } from '~/stores/tab.types'
import { ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { isFileDiffBase } from '~/stores/tab.types'

/** One version of a file. `reviewed` is the version that the user marked as viewed. */
type FileVersion = 'working' | 'head' | 'staged' | 'merge-base' | 'reviewed'
type RefView = Exclude<FileViewMode, 'unified-diff' | 'split-diff'>

/** What a file viewer can show: one version, or a diff of a left and a right version. */
export type FileView = RefView | FileDiffBase | 'reviewed-vs-working'

/** What a file viewer shows now. */
export interface ShownFileView {
  view: FileView
  /** The base branch of the merge base. Empty means the default one. */
  baseRef: string
  /** Whether no viewer can show the reviewed version any more, because the user viewed the present one. */
  isReviewGone: boolean
}

interface LineRange {
  start: number
  end: number
}

/** Where the card of an anchor stands. One version has no left side, so its lines are `additions`. */
export interface AnchorPlacement {
  side: 'deletions' | 'additions'
  /** The line above the card. It is 0 for a damaged anchor without a line. */
  lineNumber: number
  /** The lines that the anchor marks. An anchor on both sides of a diff has the old lines first. */
  ranges: (LineRange & { side: 'deletions' | 'additions' })[]
}

/** The text that a view has of the versions that it shows. */
export interface ShownText {
  /** The text of a line. Undefined for a line that the view does not have, or has only in part. */
  lineAt: (side: 'deletions' | 'additions', line: number) => string | undefined
  /** Whether the view can lack lines of its versions. */
  isCut: boolean
}

function isRefView(name: string): name is RefView {
  return name === 'working' || name === 'head' || name === 'staged' || name === 'merge-base'
}

/** The view in which the user wrote an anchor. Undefined for an anchor that is not about lines of a file. */
export function writtenView(anchor: ReviewCommentAnchor | undefined): FileView | undefined {
  const target = anchor?.target
  if (target?.case === 'fileLines') {
    // Older comments say `base`, or nothing for the working file.
    const name = target.value.diffBase === 'base' ? 'merge-base' : target.value.diffBase
    return isRefView(name) ? name : 'working'
  }
  if (target?.case === 'fileDiff') {
    const name = target.value.diffBase
    // A comment of the command line specifies no diff. It counts the lines of the whole branch.
    return isFileDiffBase(name) || name === 'reviewed-vs-working' ? name : 'merge-base-vs-working'
  }
  return undefined
}

/** The versions on the left and on the right of a view. One version stands on the right. */
function sidesOf(view: FileView): { left?: FileVersion, right: FileVersion } {
  const [first, second] = view.split('-vs-') as [FileVersion, FileVersion?]
  return second ? { left: first, right: second } : { right: first }
}

/** The lines that an anchor marks in each version that it needs. The card stands below the last one. */
function neededLines(anchor: ReviewCommentAnchor | undefined): (LineRange & { version: FileVersion })[] {
  const view = writtenView(anchor)
  const target = anchor?.target
  if (!view || (target?.case !== 'fileLines' && target?.case !== 'fileDiff'))
    return []
  const { left, right } = sidesOf(view)
  const range = (start: number, end: number) => ({ start, end: Math.max(start, end) })
  if (target.case === 'fileLines')
    return [{ version: right, ...range(target.value.startLine, target.value.endLine) }]
  const { side, oldStartLine, oldEndLine, newStartLine, newEndLine } = target.value
  return [
    ...(side === ReviewCommentSide.OLD || side === ReviewCommentSide.BOTH ? [{ version: left!, ...range(oldStartLine, oldEndLine) }] : []),
    ...(side === ReviewCommentSide.OLD ? [] : [{ version: right, ...range(newStartLine, newEndLine) }]),
  ]
}

/** Whether an anchor is about lines of a merge base, which depend on the base branch. */
export function needsMergeBase(anchor: ReviewCommentAnchor | undefined): boolean {
  return neededLines(anchor).some(({ version }) => version === 'merge-base')
}

/**
 * Where a draft comment, the editor of a new one, or a side chat shows in a view. Undefined when the view does not show
 * each version that the anchor needs. A line number means the same line in each view of the same version, and another line in another one.
 *
 * The card stands on the side that shows its version, and not on the side where the user wrote it: HEAD is on the
 * right of `merge-base-vs-head`, and on the left of `head-vs-working`.
 *
 * `baseRef` is the base branch of a merge base. A draft comment does not record one. An undefined `baseRef` therefore
 * matches each base branch.
 *
 * A quote finds its own text in each view and has no line, so it has no placement.
 */
export function anchorPlacement(anchor: ReviewCommentAnchor | undefined, baseRef: string | undefined, shown: ShownFileView): AnchorPlacement | undefined {
  const { left, right } = sidesOf(shown.view)
  const isShownAs = (version: FileVersion, side: FileVersion | undefined) => {
    if (version === side)
      return version !== 'merge-base' || baseRef === undefined || baseRef === shown.baseRef
    // No view has the reviewed version after the user viewed the file again, so a card on its lines would show nowhere.
    // The diff of the branch has the nearest older version. The line can differ there.
    return version === 'reviewed' && shown.isReviewGone && shown.view === 'merge-base-vs-working' && side === 'merge-base'
  }
  const ranges: AnchorPlacement['ranges'] = []
  for (const { version, start, end } of neededLines(anchor)) {
    if (isShownAs(version, right))
      ranges.push({ side: 'additions', start, end })
    else if (isShownAs(version, left))
      ranges.push({ side: 'deletions', start, end })
    else
      return undefined
  }
  const last = ranges.at(-1)
  return last && { side: last.side, lineNumber: last.end, ranges }
}

/** The lines of one version in a patch. `mark` starts a line that only this version has. */
function patchSide(patch: string, mark: '-' | '+'): string {
  // An empty line without its leading space is an unchanged line whose trailing white space got lost.
  return patch.split(/\r?\n/).filter(line => [' ', mark].includes(line[0] ?? ' ')).map(line => line.slice(1)).join('\n')
}

/**
 * Removes the differences between two copies of the same lines: the line ends, trailing white space, and the number of
 * replacement characters for bytes that are no UTF-8. The app writes one for each broken part, and the command line
 * writes one for the whole run.
 */
function comparableText(text: string): string {
  return text.split('\n').map(line => line.trimEnd()).join('\n').replace(/\uFFFD+/g, '\uFFFD')
}

/**
 * Whether the lines that an anchor marks still hold the text that the user selected. True also while the view cannot
 * tell, and for an empty quote.
 *
 * A quote on one version can be a part of its lines, and a quote that the app cut at a size limit is the start of them. A
 * quote on both sides of a diff is a patch, and each side holds its own lines.
 */
export function holdsQuote(quote: string, { ranges }: AnchorPlacement, shown: ShownText): boolean {
  const quotes = ranges.length > 1 ? [patchSide(quote, '-'), patchSide(quote, '+')] : [quote]
  return ranges.every(({ side, start, end }, index) => {
    // The command line quotes the byte order mark of a file, which `trim` removes also.
    const wanted = comparableText(quotes[index] ?? '').trim()
    if (!wanted)
      return true
    const lines: string[] = []
    for (let line = Math.max(start, 1); line <= end; line++) {
      const text = shown.lineAt(side, line)
      if (text === undefined)
        return shown.isCut
      lines.push(text)
    }
    const text = comparableText(lines.join('\n'))
    // An ellipsis in a quote can stand for text that the selection or the display left out.
    let from = 0
    return wanted.split('…').every((piece) => {
      const part = piece.trimEnd()
      const at = text.indexOf(part, from)
      from = at + part.length
      return at >= 0
    })
  })
}

/** The view that shows the version of a card alone. Undefined for the reviewed version, which only a diff shows. */
export function plainViewOf(anchor: ReviewCommentAnchor | undefined): RefView | undefined {
  const [needed, second] = neededLines(anchor)
  return needed && !second && needed.version !== 'reviewed' ? needed.version : undefined
}

/** The modes of a file tab that show a view. No tab stores the diff since the last review. */
export function fileModesOf(view: Exclude<FileView, 'reviewed-vs-working'>, layout: 'unified' | 'split'): { fileViewMode: FileViewMode, fileDiffBase?: FileDiffBase } {
  return isFileDiffBase(view)
    ? { fileViewMode: layout === 'split' ? 'split-diff' : 'unified-diff', fileDiffBase: view }
    : { fileViewMode: view }
}
