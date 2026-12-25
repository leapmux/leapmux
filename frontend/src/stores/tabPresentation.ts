import type { ArtifactViewMode, FileDiffBase, FileDisplayMode, FileOpenSource, FileTab, FileViewMode } from './tab.types'
import type { DiffViewPreference } from '~/context/PreferencesContext'
import { TabArtifactViewMode, TabDisplayMode, TabFileDiffBase, TabFileViewMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'

// The browser interprets presentation enums. Wire value zero (UNSPECIFIED)
// supplies no preference.
const DISPLAY_MODES = createModeCodec<FileDisplayMode, TabDisplayMode>({
  render: TabDisplayMode.RENDER,
  source: TabDisplayMode.SOURCE,
  split: TabDisplayMode.SPLIT,
})
const FILE_VIEW_MODES = createModeCodec<FileViewMode, TabFileViewMode>({
  'working': TabFileViewMode.WORKING,
  'head': TabFileViewMode.HEAD,
  'staged': TabFileViewMode.STAGED,
  'merge-base': TabFileViewMode.MERGE_BASE,
  'unified-diff': TabFileViewMode.UNIFIED_DIFF,
  'split-diff': TabFileViewMode.SPLIT_DIFF,
})
const FILE_DIFF_BASES = createModeCodec<FileDiffBase, TabFileDiffBase>({
  'head-vs-working': TabFileDiffBase.HEAD_VS_WORKING,
  'head-vs-staged': TabFileDiffBase.HEAD_VS_STAGED,
  'merge-base-vs-working': TabFileDiffBase.MERGE_BASE_VS_WORKING,
  'merge-base-vs-head': TabFileDiffBase.MERGE_BASE_VS_HEAD,
})
const ARTIFACT_VIEW_MODES = createModeCodec<ArtifactViewMode, TabArtifactViewMode>({
  preview: TabArtifactViewMode.PREVIEW,
  data: TabArtifactViewMode.DATA,
  source: TabArtifactViewMode.SOURCE,
  compare: TabArtifactViewMode.COMPARE,
})

function createModeCodec<Mode extends string, ProtocolMode extends number>(values: Record<Mode, ProtocolMode>) {
  const reverse = new Map<number, Mode>()
  for (const mode of Object.keys(values) as Mode[])
    reverse.set(values[mode], mode)
  return {
    encode: (mode: Mode): ProtocolMode => values[mode],
    decode: (value: number | undefined): Mode | undefined => value === undefined
      ? undefined
      : reverse.get(value),
  }
}

export const encodeDisplayMode = DISPLAY_MODES.encode
export const decodeDisplayMode = DISPLAY_MODES.decode
export const encodeFileViewMode = FILE_VIEW_MODES.encode
export const decodeFileViewMode = FILE_VIEW_MODES.decode
export const encodeFileDiffBase = FILE_DIFF_BASES.encode
export const decodeFileDiffBase = FILE_DIFF_BASES.decode
export const encodeArtifactViewMode = ARTIFACT_VIEW_MODES.encode
export const decodeArtifactViewMode = ARTIFACT_VIEW_MODES.decode

/** The modes of a new file tab. `diffView` is the preferred layout of a diff. */
export function initialFileModes(openSource: FileOpenSource | undefined, diffView: DiffViewPreference): {
  fileViewMode: NonNullable<FileTab['fileViewMode']>
  fileDiffBase?: FileDiffBase | undefined
} {
  const diffMode: FileViewMode = diffView === 'split'
    ? 'split-diff'
    : 'unified-diff'
  if (openSource === 'branch')
    return { fileViewMode: diffMode, fileDiffBase: 'merge-base-vs-working' }
  if (openSource === 'staged')
    return { fileViewMode: diffMode, fileDiffBase: 'head-vs-staged' }
  if (openSource === 'changed' || openSource === 'unstaged')
    return { fileViewMode: diffMode, fileDiffBase: 'head-vs-working' }
  return { fileViewMode: 'working' }
}

function isDiffMode(mode: FileViewMode): boolean {
  return mode === 'unified-diff' || mode === 'split-diff'
}

/** Whether two modes show the same content. The layout of a diff does not count. */
export function showsSameFileContent(left: FileViewMode, right: FileViewMode): boolean {
  return left === right || (isDiffMode(left) && isDiffMode(right))
}
