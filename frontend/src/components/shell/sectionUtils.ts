import type { LucideIcon } from 'lucide-solid'
import type { Section } from '~/generated/proto/leapmux/v1/section_pb'
import Archive from 'lucide-solid/icons/archive'
import Bell from 'lucide-solid/icons/bell'
import FileChartColumn from 'lucide-solid/icons/file-chart-column'
import Folder from 'lucide-solid/icons/folder'
import FolderTree from 'lucide-solid/icons/folder-tree'
import Layers from 'lucide-solid/icons/layers'
import ListChecks from 'lucide-solid/icons/list-checks'
import ListTree from 'lucide-solid/icons/list-tree'
import Monitor from 'lucide-solid/icons/monitor'
import { SectionType } from '~/generated/proto/leapmux/v1/section_pb'

/** Whether the section type is a workspace section (can contain workspaces). */
export function isWorkspaceSection(sectionType: SectionType): boolean {
  return sectionType === SectionType.WORKSPACES_IN_PROGRESS
    || sectionType === SectionType.WORKSPACES_CUSTOM
    || sectionType === SectionType.WORKSPACES_ARCHIVED
}

/** Map section type to a test ID slug. */
export function sectionTypeTestId(sectionType: SectionType): string {
  switch (sectionType) {
    case SectionType.WORKSPACES_IN_PROGRESS: return 'workspaces_in_progress'
    case SectionType.WORKSPACES_CUSTOM: return 'workspaces_custom'
    case SectionType.WORKSPACES_ARCHIVED: return 'workspaces_archived'
    case SectionType.FILES: return 'files'
    case SectionType.TODOS: return 'todos'
    case SectionType.WORKERS: return 'workers'
    case SectionType.BACKGROUND_TASKS: return 'background_tasks'
    case SectionType.NEEDS_ATTENTION: return 'needs_attention'
    case SectionType.ARTIFACTS: return 'artifacts'
    default: return String(sectionType)
  }
}

/**
 * Whether a workspace can be mutated: create agents and terminals, rename it.
 *
 * Archival is the ONE thing that blocks mutation, and this signature says so.
 * The `workspace` parameter it used to take was never read for its
 * `createdBy` -- a vestige of the removed sharing model, used only as a
 * presence check -- and it forced every caller that holds an archived FLAG but
 * no workspace object to invent one.
 */
export function isWorkspaceMutatable(isArchived: boolean): boolean {
  return !isArchived
}

/** Map section to its icon. */
export function getSectionIcon(section: Section): LucideIcon {
  switch (section.sectionType) {
    case SectionType.WORKSPACES_IN_PROGRESS:
      return Layers
    case SectionType.WORKSPACES_ARCHIVED:
      return Archive
    case SectionType.FILES:
      return FolderTree
    case SectionType.TODOS:
      return ListChecks
    case SectionType.WORKERS:
      return Monitor
    case SectionType.BACKGROUND_TASKS:
      return ListTree
    case SectionType.NEEDS_ATTENTION:
      return Bell
    case SectionType.ARTIFACTS:
      return FileChartColumn
    default:
      return Folder
  }
}
