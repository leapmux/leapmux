import type { Accessor, JSX } from 'solid-js'
import type { NewTabTarget } from './AppShellDialogs'
import type {
  SidebarSectionWiringProps,
  SidebarSharedOptionalProps,
  SidebarSharedRequiredProps,
  SidebarWorkspaceConfirmProps,
  SidebarWorkspaceListProps,
} from './sidebarProps'
import type { TabContext } from './tabContext'
import type { useTerminalOperations } from './useTerminalOperations'
import { mergeProps, splitProps } from 'solid-js'
import { LeftSidebar } from '~/components/shell/LeftSidebar'
import { RightSidebar } from '~/components/shell/RightSidebar'

export interface SidebarElementsOpts
  extends SidebarSharedRequiredProps,
  SidebarSharedOptionalProps,
  SidebarSectionWiringProps,
  SidebarWorkspaceListProps,
  SidebarWorkspaceConfirmProps {
  getCurrentTabContext: () => TabContext
  getFilesTerminalTarget: () => (NewTabTarget & Pick<TabContext, 'workerId' | 'workingDir'>) | undefined
  isActiveWorkspaceArchived: boolean
  termOps: ReturnType<typeof useTerminalOperations>
}

interface SidebarDisplayOpts {
  isCollapsed: Accessor<boolean>
  onExpand: () => void
  saveSidebarState?: () => void
  initialOpenSections?: Record<string, boolean>
  initialSectionSizes?: Record<string, number>
  onStateChange?: (open: Record<string, boolean>, sizes: Record<string, number>) => void
}

// buildCommonSidebarProps builds the prop bag shared by both
// LeftSidebar and RightSidebar. The two components accept the same
// ~30 props (worker/tab context, file-tree handlers, sidebar
// collapse state, workspace store wiring, etc.); collecting them
// here means a new shared prop is added in one place, and the call
// sites JSX-spread the result.
//
// EVERY reactive value is a getter, for the same reason `sidebarOpts` in
// AppShell makes them getters one hop up: reading them eagerly here undid that.
// A plain read happens in whatever reactive scope calls this, so the sidebar
// was re-CREATED -- not updated -- on every change to the focused tab's
// context, the todo list, a turn ending, a worker list refresh. A remount tears
// down live DOM, which is why an open tree/branch context menu would vanish
// mid-click: the element the user was clicking got detached under them.
//
// Solid's JSX spread accesses props lazily, so the getters keep the components
// mounted and let each one re-render only the part that actually changed.
export function buildCommonSidebarProps(opts: SidebarElementsOpts, display?: SidebarDisplayOpts) {
  // Hoisted so the getters below hand back a STABLE reference. Building the
  // closure inside the getter would mint a new function on every read, and a
  // consumer that keys off the prop -- `<Show when={props.onOpenTerminal}>`,
  // any memo over it -- would see a change that never happened.
  const filesTerminalTarget = () => opts.isActiveWorkspaceArchived || opts.inspectingDraft
    ? undefined
    : opts.getFilesTerminalTarget()
  const openTerminal = (dirPath: string) => {
    const target = filesTerminalTarget()
    if (target)
      void opts.termOps.handleOpenTerminal(dirPath, target)
  }
  // mergeProps, not a hand-written forward list.
  //
  // mergeProps forwards every pass-through prop lazily. A reactive field
  // added to SidebarElementsOpts therefore keeps the sidebar mounted when
  // its value changes.
  //
  // Derived getters read the current tab and archive state. Sidebar consumers
  // receive only the public props they need.
  // Captured rather than returned inline so `solid/reactivity` can see what the
  // merged object is and check its use; returning the call directly leaves the
  // rule unable to analyse it.
  //
  // mergeProps skips an undefined value and answers from the earlier source, so a
  // derived getter cannot withdraw a prop that `opts` also holds. The merge
  // therefore leaves that prop out of `opts`.
  const [, passThrough] = splitProps(opts, ['onFileOpenAsChild', 'onOpenArtifactAsChild', 'onOpenArtifactGroupAsChild'])
  const commonProps = mergeProps(passThrough, {
    get isCollapsed() { return display?.isCollapsed() ?? false },
    onExpand: display?.onExpand ?? (() => {}),
    ...(display?.initialOpenSections !== undefined
      ? { initialOpenSections: display.initialOpenSections }
      : {}),
    ...(display?.initialSectionSizes !== undefined
      ? { initialSectionSizes: display.initialSectionSizes }
      : {}),
    ...(display?.onStateChange !== undefined
      ? { onSectionStateChange: display.onStateChange }
      : {}),
    get workerId() { return opts.getCurrentTabContext().workerId },
    get workingDir() { return opts.getCurrentTabContext().workingDir },
    get gitToplevel() { return opts.getCurrentTabContext().gitToplevel },
    get homeDir() { return opts.getCurrentTabContext().homeDir },
    get workspaceArchived() { return opts.workspaceArchived ?? opts.isActiveWorkspaceArchived },
    get allowFileMention() { return !opts.isActiveWorkspaceArchived },
    get onFileOpenAsChild() {
      return opts.isActiveWorkspaceArchived || opts.inspectingDraft
        ? undefined
        : opts.onFileOpenAsChild
    },
    get onOpenArtifactGroupAsChild() {
      return opts.isActiveWorkspaceArchived ? undefined : opts.onOpenArtifactGroupAsChild
    },
    get onOpenArtifactAsChild() {
      return opts.isActiveWorkspaceArchived ? undefined : opts.onOpenArtifactAsChild
    },
    get onOpenTerminal() {
      return filesTerminalTarget()
        ? openTerminal
        : undefined
    },
  })
  return commonProps
}

export function createLeftSidebarElement(opts: SidebarElementsOpts, display?: SidebarDisplayOpts): JSX.Element {
  return <LeftSidebar {...buildCommonSidebarProps(opts, display)} />
}

export function createRightSidebarElement(opts: SidebarElementsOpts, display?: SidebarDisplayOpts): JSX.Element {
  return <RightSidebar {...buildCommonSidebarProps(opts, display)} />
}
