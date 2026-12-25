/**
 * The menus and the quick button of a place: a checkout, a folder, or a scratch folder. A row of the tab tree uses
 * them, and so does the row of a workspace that shares its row with its only place.
 */
import type { Accessor, Component, JSX } from 'solid-js'
import type { BranchRefActions } from './branchActions'
import type { CheckoutTabActions } from './BranchContextMenu'
import type { NewTabActions, WorkspaceStartActions } from './workspaceStartActions'
import type { CheckoutDescriptor, CheckoutPlace, DirectoryDescriptor, MergeablePlace } from './workspaceTabTree.model'
import type { DropdownTriggerProps } from '~/components/common/DropdownMenu'
import type { CheckoutPinsStore, ResolvedPin } from '~/stores/checkoutPins.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { Tab } from '~/stores/tab.types'
import Plus from 'lucide-solid/icons/plus'
import { Show, useContext } from 'solid-js'
import { DisabledReasonMenuItem } from '~/components/common/DisabledReasonMenuItem'
import { IconButton } from '~/components/common/IconButton'
import { showWarnToast } from '~/components/common/Toast'
import { createStableContext } from '~/lib/createStableContext'
import { CheckoutPinsContext } from '~/stores/checkoutPins.store'
import { primaryAction } from '../tree/sidebarActions.css'
import { bindBranchActions, WORKER_OFFLINE_BRANCH_REASON, WORKER_OFFLINE_NEW_TAB_REASON } from './branchActions'
import { BranchContextMenu } from './BranchContextMenu'
import { repoOriginUrlFromKey } from './branchKeys'
import { FolderContextMenu } from './FolderContextMenu'
import { bindNewTabActions } from './workspaceStartActions'
import { buildBranchRef } from './workspaceTabTree.model'

/** What the menus of the places in one workspace need. */
export interface PlaceActions {
  workspaceId: Accessor<string>
  archived: Accessor<boolean | undefined>
  /** Every live tab of the workspace. */
  tabs: Accessor<Tab[]>
  repoGitStore: ReturnType<typeof createRepoGitStore>
  isLocalWorker: (workerId: string) => boolean
  isWorkerKnownOnline?: ((workerId: string) => boolean) | undefined
  branchActions?: BranchRefActions | undefined
  startActions?: WorkspaceStartActions | undefined
  /** The actions on all tabs of a checkout, or undefined when the workspace holds nothing else. */
  checkoutTabActions?: ((place: CheckoutPlace) => CheckoutTabActions | undefined) | undefined
}

export const PlaceActionsContext = createStableContext<PlaceActions>('workspace/placeMenus#placeActions')

export function usePlaceActions(): PlaceActions {
  const actions = useContext(PlaceActionsContext)
  if (!actions)
    throw new Error('A place menu has no PlaceActionsContext.')
  return actions
}

/** `reason` while the Worker is known to be offline. */
export function offlineReason(
  isOnline: ((workerId: string) => boolean) | undefined,
  workerId: string,
  reason: string,
): string | undefined {
  if (!isOnline || isOnline(workerId))
    return undefined
  return reason
}

export function folderMenuActionsFor(
  workspaceId: string,
  workerId: string,
  dir: string,
  startActions: WorkspaceStartActions | undefined,
  checkoutPinId?: string,
): NewTabActions | undefined {
  if (!startActions || !workerId || !dir)
    return undefined
  return bindNewTabActions(startActions, () => ({
    workspaceId,
    workerId,
    checkoutPinId,
    workingDir: dir,
  }))
}

/** Open the launcher in a place, or undefined when no tab can start there now. */
export function newTabHere(actions: PlaceActions, place: MergeablePlace): (() => void) | undefined {
  if (actions.archived() || actions.isWorkerKnownOnline?.(place.workerId) === false)
    return undefined
  return folderMenuActionsFor(
    actions.workspaceId(),
    place.workerId,
    place.kind === 'checkout'
      ? place.gitToplevel
      : place.dir,
    actions.startActions,
    place.pinIds?.[0],
  )?.onNewAgentAdvanced
}

/** The quick button of a row that shows a place. A phone shows it always, and hides the menu button beside it. */
export const NewTabHereButton: Component<{ start: () => void }> = props => (
  <IconButton
    icon={Plus}
    size="md"
    class={primaryAction}
    title="New Tab Here"
    aria-label="New Tab Here"
    onPointerDown={e => e.stopPropagation()}
    onClick={(e) => {
      e.stopPropagation()
      props.start()
    }}
  />
)

export async function unpinLocation(pins: CheckoutPinsStore, workspaceId: string, ids: readonly string[]) {
  const accountCurrent = pins.captureAccount()
  try {
    await pins.removePins(workspaceId, ids)
    if (!accountCurrent())
      return
    document.querySelector<HTMLElement>(`[data-testid="workspace-item-${CSS.escape(workspaceId)}"] [data-testid="workspace-title"]`)?.closest('button')?.focus()
  }
  catch (error) {
    if (accountCurrent())
      showWarnToast('Could not unpin', error)
  }
}

export function pinExplanation(pin: ResolvedPin): string {
  switch (pin.state) {
    case 'replaced': {
      const reason = pin.mismatch || 'The folder or its Git metadata no longer matches this pin.'
      return `${reason} Restore the original folder or unpin and pin the current folder again.`
    }
    case 'missing':
      return 'The Worker cannot find the pinned folder. Restore it at the saved path, then retry.'
    case 'inaccessible':
      return 'The Worker cannot inspect this folder. Check its permissions and Git metadata, then retry.'
    case 'offline':
      return 'The Worker is offline. Reconnect it to verify this pin.'
    case 'unknown':
      return 'The Worker could not verify this pin. Check the connection and retry.'
    case 'loading':
      return 'The Worker is checking this pin.'
    case 'ready':
      return ''
  }
}

export async function retryPins(pins: CheckoutPinsStore, workspaceId: string, ids: string[]) {
  const accountCurrent = pins.captureAccount()
  await pins.resolvePins(ids)
  if (!accountCurrent())
    return
  const requested = new Set(ids)
  const unresolved = pins.forWorkspace(workspaceId).find(pin => requested.has(pin.pinId) && pin.state !== 'ready')
  if (unresolved)
    showWarnToast(pinExplanation(unresolved))
}

const LocationItems: Component<{
  workerId: string
  path: string
  pinIds?: string[] | undefined
  checkout?: boolean
  disabledReason?: string | undefined
  actions?: NewTabActions | undefined
}> = (props) => {
  const pins = useContext(CheckoutPinsContext)
  const place = usePlaceActions()
  const identity = () => props.pinIds?.[0]
  const needsPinRetry = () => {
    const ids = props.pinIds
    return !!ids?.length && !props.disabledReason && typeof pins?.ready === 'function' && !ids.some(id => pins.ready(id))
  }
  const change = async () => {
    if (!pins)
      return
    const workspace = place.workspaceId()
    const ids = props.pinIds
    if (ids?.length) {
      await unpinLocation(pins, workspace, ids)
      return
    }
    if (props.disabledReason)
      return
    const accountCurrent = pins.captureAccount()
    try {
      const result = await pins.preparePin(workspace, props.workerId, props.path)
      if (accountCurrent() && result.kind === 'unknown')
        showWarnToast('The Hub did not confirm the pin. Use Retry Pin Change in the workspace.')
    }
    catch (error) {
      if (accountCurrent())
        showWarnToast('Could not change the pin', error)
    }
  }
  return (
    <Show when={pins && !place.archived()}>
      <Show when={props.actions}>
        {actions => <DisabledReasonMenuItem reason={props.disabledReason} onClick={() => actions().onNewAgentAdvanced()}>New Tab Here</DisabledReasonMenuItem>}
      </Show>
      <Show when={identity() && props.checkout}>
        <DisabledReasonMenuItem reason={props.disabledReason} onClick={() => pins?.inspectPin(place.workspaceId(), identity()!)}>Inspect Changes</DisabledReasonMenuItem>
      </Show>
      <Show when={needsPinRetry()}>
        <button type="button" role="menuitem" onClick={() => pins && props.pinIds && void retryPins(pins, place.workspaceId(), props.pinIds)}>Retry</button>
      </Show>
      <DisabledReasonMenuItem
        reason={identity()
          ? undefined
          : props.disabledReason}
        onClick={() => void change()}
      >
        {identity()
          ? 'Unpin'
          : props.checkout ? 'Pin Checkout' : 'Pin Folder'}
      </DisabledReasonMenuItem>
      <hr />
    </Show>
  )
}

/** The menu of a checkout. The caller renders it only when `branchActions` exist. */
export const CheckoutBranchMenu: Component<{
  checkout: CheckoutDescriptor
  branchActions: BranchRefActions
  tabActions?: CheckoutTabActions | undefined
  contextMenuFor?: () => HTMLElement | undefined
  trigger?: (props: DropdownTriggerProps) => JSX.Element
}> = (props) => {
  const actions = usePlaceActions()
  const disabledReason = () => offlineReason(
    actions.isWorkerKnownOnline,
    props.checkout.workerId,
    WORKER_OFFLINE_BRANCH_REASON,
  )
  const newTabActions = () => {
    const startActions = actions.startActions
    if (!startActions)
      return undefined
    // oxlint-disable-next-line solid/reactivity -- click-time target read for this checkout row
    return bindNewTabActions(startActions, () => ({
      workspaceId: actions.workspaceId(),
      workerId: props.checkout.workerId,
      workingDir: props.checkout.gitToplevel,
      checkoutPinId: props.checkout.pinIds?.[0],
    }))
  }
  return (
    <BranchContextMenu
      locationItems={<LocationItems checkout workerId={props.checkout.workerId} path={props.checkout.gitToplevel} pinIds={props.checkout.pinIds} actions={newTabActions()} disabledReason={disabledReason()} />}
      {...(props.contextMenuFor !== undefined
        ? { contextMenuFor: props.contextMenuFor }
        : {})}
      {...(props.trigger !== undefined
        ? { trigger: props.trigger }
        : {})}
      tabActions={props.tabActions}
      isWorktree={props.checkout.isWorktree}
      workerId={props.checkout.workerId}
      branchName={props.checkout.branchName ?? undefined}
      checkoutPath={props.checkout.gitToplevel}
      repository={() => ({
        workerId: props.checkout.workerId,
        gitToplevel: props.checkout.gitToplevel,
        originUrl: repoOriginUrlFromKey(props.checkout.repoKey),
        isLocal: actions.isLocalWorker(props.checkout.workerId),
      })}
      {...(disabledReason() !== undefined
        ? {
            disabledReason: disabledReason()!,
          }
        : {})}
      {...(props.checkout.branchName === null
        ? { branchMutationDisabledReason: 'This repository has no commits yet' }
        : {})}
      actions={bindBranchActions(
        props.branchActions,
        () => buildBranchRef(actions.workspaceId(), props.checkout, actions.tabs(), actions.repoGitStore),
      )}
      newTabActions={newTabActions()}
    />
  )
}

/** The menu of a folder without a repository, also of a scratch folder. */
export const DirectoryMenu: Component<{
  place: DirectoryDescriptor
  contextMenuFor?: () => HTMLElement | undefined
  trigger?: (props: DropdownTriggerProps) => JSX.Element
}> = (props) => {
  const actions = usePlaceActions()
  const disabledReason = () => offlineReason(actions.isWorkerKnownOnline, props.place.workerId, WORKER_OFFLINE_NEW_TAB_REASON)
  const folderActions = () => folderMenuActionsFor(
    actions.workspaceId(),
    props.place.workerId,
    props.place.dir,
    actions.startActions,
    props.place.pinIds?.[0],
  )
  return (
    <FolderContextMenu
      locationItems={<LocationItems workerId={props.place.workerId} path={props.place.dir} pinIds={props.place.pinIds} actions={folderActions()} disabledReason={disabledReason()} />}
      {...(props.contextMenuFor !== undefined
        ? { contextMenuFor: props.contextMenuFor }
        : {})}
      {...(props.trigger !== undefined
        ? { trigger: props.trigger }
        : {})}
      workerId={props.place.workerId}
      dir={props.place.dir}
      isLocal={actions.isLocalWorker(props.place.workerId)}
      archived={actions.archived()}
      disabledReason={disabledReason()}
      actions={folderActions()}
    />
  )
}
