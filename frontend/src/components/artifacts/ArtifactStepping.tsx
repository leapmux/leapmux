import type { Accessor } from 'solid-js'
import type { ArtifactGroupLeafNode } from './artifactGroupData'
import ChevronLeft from 'lucide-solid/icons/chevron-left'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import { createMemo } from 'solid-js'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { viewerStep } from '~/components/common/viewerStep'
import { leafArtifactId } from './artifactGroupTreeState'
import { artifactStepping } from './artifacts.css'

/** The place of an artifact in the list that the user steps through. */
export interface ArtifactStepping {
  /** The zero-based place in the list. */
  index: number
  total: number
  hasPrev: boolean
  hasNext: boolean
  onSelect: (index: number) => void
}

export function createArtifactStepping(
  leaves: Accessor<readonly ArtifactGroupLeafNode[]>,
  currentId: Accessor<string | undefined>,
  show: (leaf: ArtifactGroupLeafNode) => void,
): Accessor<ArtifactStepping | undefined> {
  return createMemo(() => {
    const id = currentId()
    const list = leaves()
    const index = list.findIndex(leaf => leafArtifactId(leaf) === id)
    if (index < 0)
      return undefined
    const prev = list[index - 1]
    const next = list[index + 1]
    return {
      index,
      total: list.length,
      hasPrev: !!prev,
      hasNext: !!next,
      onSelect: (target: number) => {
        const leaf = list[target]
        if (leaf && target !== index)
          show(leaf)
      },
    }
  })
}

export function handleArtifactStepKey(
  event: KeyboardEvent,
  stepping: ArtifactStepping | undefined,
  allowAltArrows = false,
) {
  const by = viewerStep(event, allowAltArrows)
  if (!stepping || !by)
    return
  // Also at the end of the list, because Alt with an arrow key leaves the page in a browser.
  event.preventDefault()
  stepping.onSelect(stepping.index + by)
}

/** The buttons that step through the artifacts of a group, with the place between them. */
export function ArtifactSteppingControls(props: { stepping: ArtifactStepping }) {
  return (
    <span class={artifactStepping}>
      <IconButton
        icon={ChevronLeft}
        size="lg"
        title="Previous Item"
        state={props.stepping.hasPrev
          ? IconButtonState.Enabled
          : IconButtonState.Disabled}
        onClick={() => props.stepping.onSelect(props.stepping.index - 1)}
      />
      <span>{`${props.stepping.index + 1} / ${props.stepping.total}`}</span>
      <IconButton
        icon={ChevronRight}
        size="lg"
        title="Next Item"
        state={props.stepping.hasNext
          ? IconButtonState.Enabled
          : IconButtonState.Disabled}
        onClick={() => props.stepping.onSelect(props.stepping.index + 1)}
      />
    </span>
  )
}
