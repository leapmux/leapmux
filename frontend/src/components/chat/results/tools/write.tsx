import type { JSX } from 'solid-js'
import FilePlus from 'lucide-solid/icons/file-plus'
import { pluralize } from '~/lib/plural'
import { toolInputText } from '../../toolStyles.css'
import { countLines } from '../collapse'
import { fileChangeRenderer } from './fileChanges'
import { ToolPath } from './titleParts'

/** The "(N lines)" form a one-file write keeps: the file, and how much of it the call states. */
export function renderWriteTitle(path: string | undefined, content: string | undefined, cwd?: string, homeDir?: string): JSX.Element | null {
  if (!path)
    return null
  const lineCount = content
    ? countLines(content)
    : 0
  const lineStr = lineCount > 0
    ? ` (${pluralize(lineCount, 'line')})`
    : ''
  return (
    <>
      <ToolPath path={path} cwd={cwd} homeDir={homeDir} />
      <span class={toolInputText}>{lineStr}</span>
    </>
  )
}

export const writeRenderer = fileChangeRenderer<'write'>({
  icon: FilePlus,
  label: 'Write',
  // A write states how much of the file it carries, which no other file-change kind
  // does. Only an `add` states it: the count comes from the new text, and a change
  // that replaces part of a file has no whole-file count to report.
  title(call, context) {
    const single = call.request.changes[0]
    return single?.operation === 'add'
      ? renderWriteTitle(single.filePath, single.newStr, context?.workingDir, context?.homeDir)
      : null
  },
})
