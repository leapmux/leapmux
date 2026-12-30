import type { StructuredPatchHunk } from '~/components/chat/diff'
import type { RequestedFileChange, RequestedFileChanges, RequestedFileText } from '~/components/chat/model/controlPrompt'
import type { FileEditDiff } from '~/components/chat/model/fileEditDiff'
import { isNoNewlineMarker, parseUnifiedDiffCached } from '~/components/chat/diff'
import { applyPatchFileChanges } from '~/components/chat/model/applyPatch'
import { fileEditDiffFromHunks, fileEditDiffFromOldNew, fileEditDiffFromWholeFile, normalizeStructuredPatchHunks } from '~/components/chat/model/fileEditDiff'
import { isProseFile, showHiddenCharacters, showHiddenInCode } from '~/lib/hiddenCharacters'
import { relativizePath } from '~/lib/paths'
import { PIERRE_TOKENIZE_MAX_LINE_LENGTH } from '~/lib/pierreConstants'

/** One file of a call, as the user looks at it before the approval. Each text has its hidden characters visible. */
export interface RequestedFile {
  operation: RequestedFileChange['operation']
  /** Empty for a patch that nobody can read. */
  path: string
  previousPath?: string
  /** The change as the chat draws it. */
  difference?: FileEditDiff
  /** The change as the agent sent it. It replaces the difference when the chat would draw only a part of it. */
  raw?: string
  /** The change applies to every place with the old text, and the difference shows it once. */
  isEverywhere?: boolean
  /** What the lines do not say. */
  notes: string[]
  /** False when the agent does not say what happens to the file. */
  isKnown: boolean
}

type ShownText = Pick<RequestedFile, 'difference' | 'isEverywhere' | 'raw' | 'notes'>

/** The user approves each line, so the view must not leave one out. */
const EVERY_LINE = { drawnLineLimit: Number.POSITIVE_INFINITY }

/** The lines of a difference that change the file itself, and not its text, such as a new mode. */
const FILE_HEADER = /^(?:old mode|new mode|deleted file mode|rename |copy |Binary )/m
const DELETED_FILE = /^deleted file mode.*\n?/m
/** A line that the chat reads after the first `@@` of a difference. It drops any other one, such as the header of a second file. */
const HUNK_LINE = /^(?:@@ |[-+ ]|\\ |$)/

const ENDS_WITH_BREAK = 'The file ends with a line break now.'
const ENDS_WITHOUT_BREAK = 'The file ends without a line break now.'

/** The chat cuts such a line, and only a small mark says so. */
function hasCutLine(text: string): boolean {
  return text.split('\n').some(line => line.length > PIERRE_TOKENIZE_MAX_LINE_LENGTH)
}

/** The rule for the hidden characters in the text of a file. A space of another kind is a mistake in code, and not in prose. */
function signsFor(path: string): (text: string) => string {
  return isProseFile(path) ? showHiddenCharacters : showHiddenInCode
}

/**
 * The signs in a patch that states its files itself. Each section has the rule of its file, and a path is always code.
 * Only a line feed ends a line of a patch. The `^` of a regular expression also matches behind a return and behind some
 * other characters, so a text of the file could select the rule there.
 */
export function signPatch(patch: string): string {
  const sections: string[][] = [[]]
  for (const line of patch.split('\n')) {
    if (/^\*\*\* (?:Add|Delete|Update) File: /.test(line))
      sections.push([])
    sections.at(-1)!.push(line)
  }
  return sections.map((lines, i) => {
    let path = ''
    for (const line of lines)
      path = /^\*\*\* (?:(?:Add|Delete|Update) File|Move to): (.*)\r?$/.exec(line)?.[1] ?? path
    const text = lines.map(line => line.startsWith('*** ') ? signHeader(line) : line).join('\n')
    // With its line feed, because a line end of Windows has one sign for both characters.
    return signsFor(path)(i < sections.length - 1 ? `${text}\n` : text)
  }).join('')
}

/** A return at the end belongs to the line end, whose sign comes later. */
function signHeader(line: string): string {
  return line.endsWith('\r')
    ? `${showHiddenInCode(line.slice(0, -1))}\r`
    : showHiddenInCode(line)
}

/**
 * Texts with visible hidden characters, which `sign` makes. When every line ends with `\r\n`, one note says it in place
 * of a mark at each line. Otherwise the marks show, because a change of the line endings is invisible without them.
 * `lines` are the parts that count for this.
 */
function visibleTexts(sign: (text: string) => string, texts: string[], lines = texts): { texts: string[], notes: string[] } {
  const endings = lines.map(text => new Set(text.match(/\r?\n/g) ?? []))
  const isUniform = endings.length > 0 && endings.every(kinds => kinds.size === 1 && kinds.has('\r\n'))
  return {
    texts: texts.map(text => sign(isUniform ? text.replaceAll('\r\n', '\n') : text)),
    notes: isUniform ? ['Each line ends with \\r\\n.'] : [],
  }
}

/** Every line of a text with the mark of a difference. */
function markedLines(mark: string, text: string): string {
  return text === '' ? '' : `${text.replace(/\n$/, '').replaceAll(/^/gm, mark)}\n`
}

/** A passage of a file ends where the agent cut it. Without a line break, the view would say that the file ends there. */
function endedPassage(text: string): string {
  return text === '' || text.endsWith('\n')
    ? text
    : `${text}\n`
}

/**
 * What a replacement of a passage does with the lines around it. A line break at an end of a text is easy to miss, and
 * without it, a line can move into the comment before it.
 */
function lineBreakNotes(before: string, after: string): string[] {
  const breaks = (text: string) => ({ start: /^\r?\n/.test(text), end: text.endsWith('\n') })
  const [old, next] = [breaks(before), breaks(after)]
  if (before === '')
    return []
  if (after === '')
    return old.start && old.end ? ['The line before this text and the line after it become one line.'] : []
  return [
    ...(old.start && !next.start ? ['The line break at the start goes away, so the first line here joins the line before it.'] : []),
    ...(!old.start && next.start ? ['The new text starts with an additional line break.'] : []),
    ...(old.end && !next.end ? ['The line break at the end goes away, so the next line of the file joins the last one here.'] : []),
    ...(!old.end && next.end ? ['The new text ends with an additional line break.'] : []),
  ]
}

function shownReplacement(path: string, { before: old, after: next, everywhere, wholeFile }: Extract<RequestedFileText, { kind: 'replacement' }>): ShownText {
  const { texts: [before = '', after = ''], notes } = visibleTexts(signsFor(path), [old, next])
  const changesEnd = before !== '' && after !== '' && before.endsWith('\n') !== after.endsWith('\n')
  const isAsSent = wholeFile || changesEnd
  const difference = fileEditDiffFromOldNew(path, isAsSent ? before : endedPassage(before), isAsSent ? after : endedPassage(after))
  return {
    // The numbers of a passage would count from the start of the text, and not from the start of the file.
    difference: { ...difference, ...EVERY_LINE, ...(!wholeFile && { showLineNumbers: false }) },
    ...(hasCutLine(before) || hasCutLine(after) ? { raw: markedLines('-', before) + markedLines('+', after) } : {}),
    ...(everywhere && { isEverywhere: true }),
    notes: [
      ...(everywhere ? ['This changes every place with the old text.'] : []),
      ...(before === after ? ['The new text is the same as the old one.'] : []),
      ...(wholeFile
        ? changesEnd ? [after.endsWith('\n') ? ENDS_WITH_BREAK : ENDS_WITHOUT_BREAK] : []
        : lineBreakNotes(old, next)),
      ...notes,
    ],
  }
}

function shownWhole(path: string, operation: RequestedFileChange['operation'], text: string): ShownText {
  const { texts: [visible = ''], notes } = visibleTexts(signsFor(path), [text])
  const isDeleted = operation === 'delete'
  return {
    difference: { ...fileEditDiffFromWholeFile(path, visible, isDeleted ? 'delete' : 'add'), ...EVERY_LINE },
    ...(hasCutLine(visible) ? { raw: visible } : {}),
    notes: text === '' && !isDeleted ? ['The file has no text after this change.'] : notes,
  }
}

/** Whether the chat draws each line of a difference. It drops a line or a hunk that it cannot read. */
function drawsEveryLine(lines: string, hunks: readonly StructuredPatchHunk[]): boolean {
  const count = (lines: string[], marks: string) => lines.filter(line => marks.includes(line[0]!)).length
  return normalizeStructuredPatchHunks(hunks)?.length === hunks.length
    && lines.split('\n').every(line => HUNK_LINE.test(line))
    && hunks.every(hunk => count(hunk.lines, '- ') === hunk.oldLines && count(hunk.lines, '+ ') === hunk.newLines)
}

/** What a difference does with the line break at the end of the file. Its view does not say it. */
function fileEndNotes(body: string): string[] {
  const lines = body.split('\n')
  const unended = new Set(lines.flatMap((line, i) => isNoNewlineMarker(line) ? [lines[i - 1]?.[0]] : []))
  if (unended.has(' ') || unended.has('-') === unended.has('+'))
    return []
  return [unended.has('+') ? ENDS_WITHOUT_BREAK : ENDS_WITH_BREAK]
}

function shownHunks(path: string, operation: RequestedFileChange['operation'], hunks: string): ShownText {
  const start = Math.max(hunks.search(/^@@/m), 0)
  const { texts: [header = '', body = ''], notes } = visibleTexts(signsFor(path), [hunks.slice(0, start), hunks.slice(start)], hunks.slice(start).match(/^[ +-].*\r?\n/gm) ?? [])
  const parsed = parseUnifiedDiffCached(body)
  // Codex repeats the new path of a moved file below the hunks.
  const lines = body.replace(/\n+Moved to: (.*)\n*$/, (trailer, to: string) => to === path ? '' : trailer)
  const isComplete = parsed && drawsEveryLine(lines, parsed.hunks)
    && !FILE_HEADER.test(operation === 'delete' ? header.replace(DELETED_FILE, '') : header)
    && !hasCutLine(body)
  return isComplete
    ? { difference: { ...fileEditDiffFromHunks(path, parsed.hunks), ...EVERY_LINE }, notes: [...fileEndNotes(body), ...notes] }
    : { raw: header + body, notes }
}

function shownPart(path: string, text: string): ShownText {
  const { texts: [visible = ''], notes } = visibleTexts(signsFor(path), [text])
  return {
    difference: { ...fileEditDiffFromWholeFile(path, endedPassage(visible), 'add'), ...EVERY_LINE, showLineNumbers: false },
    ...(hasCutLine(visible) ? { raw: visible } : {}),
    notes: ['The agent sends the new text of this part, and not the text that it replaces.', ...notes],
  }
}

function shownText({ operation, text }: RequestedFileChange, path: string): ShownText {
  switch (text?.kind) {
    case 'replacement':
      return shownReplacement(path, text)
    case 'whole':
      return shownWhole(path, operation, text.text)
    case 'hunks':
      return shownHunks(path, operation, text.hunks)
    case 'part':
      return shownPart(path, text.text)
    default:
      return { notes: [] }
  }
}

/** What an operation does with the file itself. */
const OPERATION_NOTES: Partial<Record<RequestedFileChange['operation'], string>> = {
  write: 'If the file exists, this text replaces all of its text.',
  delete: 'This deletes the file.',
  move: 'If a file exists at the new path, this one can replace it.',
}

function operationNotes(operation: RequestedFileChange['operation']): string[] {
  const note = OPERATION_NOTES[operation]
  return note ? [note] : []
}

function requestedFile(change: RequestedFileChange): RequestedFile {
  const { operation, previousPath, text } = change
  const path = showHiddenInCode(change.path)
  const { notes, ...shown } = shownText(change, path)
  return {
    operation,
    path,
    ...(previousPath && { previousPath: showHiddenInCode(previousPath) }),
    ...shown,
    notes: [
      // Without its text, nobody knows whether the tool writes the whole file.
      ...(operation === 'write' && !text ? [] : operationNotes(operation)),
      ...notes,
    ],
    // A deletion and a move say everything without a text.
    isKnown: text !== undefined || operation === 'delete' || operation === 'move',
  }
}

/** Whether the chat leaves out what a section of a patch says about the place of its lines. */
function hidesPlace(section: string): boolean {
  return /^@@ \S/m.test(section) || /^\*\*\* End of File/m.test(section) || (section.match(/^@@/gm)?.length ?? 0) > 1
}

/** The files of a patch that states them itself, or the patch as the agent sent it. */
function patchedFiles(patch: string): RequestedFile[] {
  const { texts: [visible = ''], notes } = visibleTexts(signPatch, [patch], patch.match(/^[ +-].*\r?\n/gm) ?? [])
  const files = applyPatchFileChanges(visible)
  const sections = visible.split(/^\*\*\* (?:Add|Delete|Update) File: .*\n/m).slice(1)
  if (!files || files.length !== sections.length)
    return [{ operation: 'edit', path: '', raw: visible, notes, isKnown: true }]
  return files.map((difference, i) => {
    // An added file replaces one that exists, because a patch does not say that the file must be new.
    const operation = difference.operation === 'add'
      ? 'write'
      : difference.operation ?? 'edit'
    const section = sections[i]!.replace(/^\*\*\* End Patch\n*/m, '')
    return {
      operation,
      path: difference.filePath,
      ...(difference.previousPath !== undefined && { previousPath: difference.previousPath }),
      difference: { ...difference, ...EVERY_LINE },
      ...(hidesPlace(section) || hasCutLine(section) ? { raw: section } : {}),
      notes: [...operationNotes(operation), ...notes],
      isKnown: true,
    }
  })
}

/** Every file that a call asks to change. Empty when the agent does not say which ones. */
export function requestedFiles({ changes, patch }: RequestedFileChanges): RequestedFile[] {
  return [
    ...changes.map(requestedFile),
    ...(patch === undefined ? [] : patchedFiles(patch)),
  ]
}

/**
 * Every file in one line, such as "src/a.ts" or "2 files: src/a.ts, /etc/hosts (deleted)". A path inside of `folder`,
 * the one of the agent, is short. So a complete path says that the file is somewhere else.
 */
export function requestedFilesText(files: readonly RequestedFile[], folder = ''): string {
  const short = (path: string) => {
    const relative = relativizePath(path, folder)
    return relative.startsWith('..')
      ? path
      : relative
  }
  const names = files.filter(({ path }) => path !== '').map(({ operation, path, previousPath }) => [
    previousPath && previousPath !== path ? `${short(previousPath)} → ${short(path)}` : short(path),
    ...(operation === 'delete' ? ['(deleted)'] : []),
  ].join(' '))
  const paths = new Set(names)
  if (paths.size === 0)
    return files.length > 0 ? 'A patch' : 'The agent does not say which files it changes.'
  return paths.size === 1
    ? names[0]!
    : `${paths.size} files: ${[...paths].join(', ')}`
}
