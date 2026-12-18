import type { NativeMessageSnapshot } from '../helpers/nativeMessages'
import type { ComputedNativeToolOutput } from '../helpers/nativeToolOutput'
import type { NativeOutputReceipt } from '../helpers/nativeToolOutputFilePaths'
import { isObject, pickObject } from '../../../src/lib/jsonPick'
import { isFilesystemPath } from '../../../src/lib/paths'
import { openCodeNativeToolRecords } from './nativeToolRecords'

/**
 * The cut note of a truncated native shell output. OpenCode 2.5.1 keeps the start and the end of the output and puts
 * the note in a paragraph of its own between them (cutNote in packages/core/src/shell.ts).
 */
const SHELL_CUT_NOTE = /(?:^|\n\n)\[([^\n[\]]* cut(?: \([^\n()]+\))?); full output saved to ([^\n]+?)\](?=\n\n|$)/g

/** The cut notes of a native preview: what each one states was cut, and the file that it names. */
function shellCutNotes(previewText: string): { cut: string, path: string }[] {
  return [
    ...previewText.matchAll(SHELL_CUT_NOTE),
  ].map(([, cut, path]) => ({ cut: cut!, path: path! }))
}

/** Read the original completed native result without resolving any supplements. */
export function readOpenCodeNativeOutput(snapshot: NativeMessageSnapshot, callId: string): NativeOutputReceipt {
  const endings = openCodeNativeToolRecords(snapshot, callId).filter(record => record.finished)
  if (endings.length !== 1 || !endings[0])
    throw new Error('The native output query requires one completed tool result.')
  const { frame, message, data } = endings[0]
  const previewText = Array.isArray(data.content)
    ? data.content.flatMap(item => isObject(item) && item.type === 'text' && typeof item.text === 'string'
        ? [item.text]
        : []).join('\n')
    : ''
  const metadata = pickObject(data, 'metadata')
  let path = metadata?.outputPath
  if (path === undefined && metadata?.truncated === true) {
    const notes = shellCutNotes(previewText)
    if (notes.length !== 1)
      throw new Error(`The truncated native shell preview requires one cut note, not ${notes.length}.`)
    path = notes[0]!.path
  }
  if (!isFilesystemPath(path))
    throw new Error('The native OpenCode result has no exact filesystem output pointer.')
  return {
    paths: [path],
    previewText,
    frame,
    content: message.content,
  }
}

/**
 * Native v2 shell previews keep the start and the end of a truncated output, and the cut note states the line range
 * between them. The absent line is the middle line of that range, so the proof holds for any length of output that
 * OpenCode read, also when the end of the preview is not the end of the computed output.
 */
export function openCodeCutWindowMarkers(output: Pick<ComputedNativeToolOutput, 'lineMarker'>, previewText: string): { absentMarker: string } {
  const notes = shellCutNotes(previewText)
  const range = notes.length === 1
    ? /^(?:part of )?lines (\d+)-(\d+) of \d+ cut /.exec(notes[0]!.cut)
    : null
  if (!range)
    throw new Error('The truncated native shell preview requires one cut note with a line range.')
  const first = Number(range[1])
  const last = Number(range[2])
  // The first and the last line of the range can be cut in part, so the range needs one more line between them.
  if (last - first < 2)
    throw new Error('The cut note of the native shell preview states too few lines to name a line that it cut whole.')
  // The note counts lines from 1, and the computed output numbers its lines from 0.
  return { absentMarker: `${output.lineMarker}${Math.floor((first + last) / 2) - 1}:` }
}
