import type { Component } from 'solid-js'
import type { SidebarCommonProps } from './useSidebarCore'

import { onCleanup } from 'solid-js'
import { workspaceLabel } from '~/components/workspace/workspaceLabel'
import { dragOverlay as wsDragOverlay } from '~/components/workspace/workspaceList.css'
import { Sidebar } from '~/generated/proto/leapmux/v1/section_pb'
import { CollapsibleSidebar } from './CollapsibleSidebar'
import { useSectionDrag } from './SectionDragContext'
import { useSidebarCore } from './useSidebarCore'

type LeftSidebarProps = SidebarCommonProps

export const LeftSidebar: Component<LeftSidebarProps> = (props) => {
  const { addExternalDragHandler, addExternalOverlayRenderer } = useSectionDrag()

  const {
    wsOps,
    buildSectionDefs,
    expandSectionRef,
  } = useSidebarCore(props, Sidebar.LEFT)

  // ---------------------------------------------------------------------------
  // DnD
  // ---------------------------------------------------------------------------

  // Register workspace DnD handlers with the unified SectionDragProvider.
  // This allows workspace dragging to work through the shared DragDropProvider
  // instead of requiring a separate nested provider (which would shadow section DnD).
  //
  // Registered HERE but global in effect, and that matters because Workspaces
  // and Archived can live on opposite sides. One
  // `SectionDragProvider` wraps both sidebars (see AppShell), and
  // `handleWorkspaceDragEnd` resolves its sections from the store rather than
  // from this sidebar -- so it serves a row dragged in either one, and
  // `RightSidebar` deliberately registers nothing (a second registration would
  // run the same handler twice per drop).
  //
  // The property this depends on: LeftSidebar is always mounted. A layout that
  // rendered the right sidebar alone would leave every workspace drag with no
  // handler and no error.
  const disposeWsDragHandler = addExternalDragHandler(wsOps.handleWorkspaceDragEnd)
  // oxlint-disable-next-line solid/reactivity -- overlay renderer is called from DragOverlay, not a tracked scope
  const disposeWsOverlayRenderer = addExternalOverlayRenderer((draggable) => {
    if (!draggable)
      return null
    const id = String(draggable.id)
    if (!id.startsWith('ws-'))
      return null
    const wsId = id.slice(3)
    const workspace = props.workspaces.find(w => w.id === wsId)
    return workspace
      ? <div class={wsDragOverlay}>{workspaceLabel(props.workspaceTitles.titleOf(workspace), () => props.view?.forWorkspace(wsId) ?? [])}</div>
      : null
  })
  onCleanup(() => {
    disposeWsDragHandler()
    disposeWsOverlayRenderer()
  })

  return (
    <CollapsibleSidebar
      sections={buildSectionDefs()}
      side="left"
      isCollapsed={props.isCollapsed}
      onExpand={props.onExpand}
      {...(props.initialOpenSections !== undefined
        ? { initialOpenSections: props.initialOpenSections }
        : {})}
      {...(props.initialSectionSizes !== undefined
        ? { initialSectionSizes: props.initialSectionSizes }
        : {})}
      {...(props.onSectionStateChange !== undefined
        ? { onStateChange: props.onSectionStateChange }
        : {})}
      expandSectionRef={expandSectionRef}
    />
  )
}
