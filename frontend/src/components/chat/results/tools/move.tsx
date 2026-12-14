import type { JSX } from 'solid-js'
import FileSymlink from 'lucide-solid/icons/file-symlink'
import { toolInputText } from '../../toolStyles.css'
import { fileChangeRenderer } from './fileChanges'
import { ToolPath } from './titleParts'

/**
 * A move's title while it runs: the source, an arrow, and the destination.
 *
 * Each span carries its class, as `renderReadTitle` gives its own path one.
 * `ToolUseLayout` wraps a STRING title in `toolInputText` and leaves a JSX title
 * alone, so unclassed spans reached the header with no monospace face and no
 * one-line clip -- and two long paths then wrapped the header onto extra rows.
 */
export function renderMoveTitle(source: string | undefined, destination: string | undefined, context?: { workingDir?: string | undefined, homeDir?: string | undefined }): JSX.Element | null {
  if (!source && !destination)
    return null
  if (!source || !destination) {
    const only = source || destination!
    return <ToolPath path={only} cwd={context?.workingDir} homeDir={context?.homeDir} />
  }
  return (
    <>
      <ToolPath path={source} cwd={context?.workingDir} homeDir={context?.homeDir} />
      <span class={toolInputText}>{' → '}</span>
      <ToolPath path={destination} cwd={context?.workingDir} homeDir={context?.homeDir} />
    </>
  )
}

export const moveRenderer = fileChangeRenderer<'move'>({
  icon: FileSymlink,
  label: 'Move',
  // Both ends of the move, while it RUNS. Once the result lands, the shared title
  // states what the file operation became, which is what the reader then needs.
  title(call, context) {
    if (call.result)
      return null
    const single = call.request.changes[0]
    return renderMoveTitle(single?.previousPath, single?.filePath, context)
  },
})
