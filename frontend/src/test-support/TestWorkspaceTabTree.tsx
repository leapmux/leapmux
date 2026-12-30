import type { Component } from 'solid-js'
import type { PlaceActions } from '~/components/workspace/placeMenus'
import type { WorkspaceTabTreeProps } from '~/components/workspace/WorkspaceTabTree'
import type { WorkspaceTreeInputs } from '~/components/workspace/workspaceTree'
import { PlaceActionsContext } from '~/components/workspace/placeMenus'
import { WorkspaceTabTree } from '~/components/workspace/WorkspaceTabTree'
import { createWorkspaceTree } from '~/components/workspace/workspaceTree'

export interface TestWorkspaceTabTreeProps extends Omit<WorkspaceTabTreeProps, 'tree'>,
  Pick<WorkspaceTreeInputs, 'tileOrder' | 'resolvePendingReason' | 'isWorkerKnownOnline'>,
  Partial<Pick<PlaceActions, 'branchActions' | 'startActions'>> {
  isLocalWorkerFn: (workerId: string) => boolean
}

/** A tab tree with its own places and menus, as the row of its workspace supplies them in the app. */
export const TestWorkspaceTabTree: Component<TestWorkspaceTabTreeProps> = (props) => {
  const tree = createWorkspaceTree(props)
  const actions: PlaceActions = {
    workspaceId: () => props.workspaceId,
    archived: () => props.archived,
    tabs: () => props.tabs,
    get repoGitStore() { return props.repoGitStore },
    isLocalWorker: workerId => props.isLocalWorkerFn(workerId),
    get isWorkerKnownOnline() { return props.isWorkerKnownOnline },
    get branchActions() { return props.branchActions },
    get startActions() { return props.startActions },
  }
  return (
    <PlaceActionsContext.Provider value={actions}>
      <WorkspaceTabTree {...props} tree={tree()} />
    </PlaceActionsContext.Provider>
  )
}
