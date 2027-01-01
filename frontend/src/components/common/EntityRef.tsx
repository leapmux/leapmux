import type { Accessor, Component, JSX, ParentComponent } from 'solid-js'
import type { IconSizeName } from '~/components/common/Icon'
import type { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import type { Tab } from '~/stores/tab.types'
import Folder from 'lucide-solid/icons/folder'
import { Show, useContext } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { TabTypeIcon } from '~/components/common/TabTypeIcon'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { WorkingTreeIcon } from '~/components/common/WorkingTree'
import { useIsMultiWorker } from '~/context/WorkerRegistryContext'
import { createStableContext } from '~/lib/createStableContext'
import { isArtifactsTab, isSideChatsTab, isUsageTab } from '~/stores/tab.types'
import { workerInfoStore } from '~/stores/workerInfo.store'
import * as styles from './EntityRef.css'

export { useIsMultiWorker }

/**
 * Tracks the Worker ID already visually indicated by an enclosing container
 * (such as a Checkout or Directory group in the Workspaces sidebar). Any
 * `<CheckoutRef>` or `<TabRef>` nested inside suppresses its own Worker icon
 * when its `workerId` matches `enclosingWorkerId`, and automatically displays
 * it when its `workerId` differs (e.g. a cross-Worker child tab).
 */
const WorkerDisplayScopeContext = createStableContext<Accessor<string | undefined>>(
  'components/common/WorkerDisplayScope',
)

export const WorkerDisplayScope: ParentComponent<{ workerId: string | undefined }> = (props) => {
  const accessor: Accessor<string | undefined> = () => props.workerId
  return (
    <WorkerDisplayScopeContext.Provider value={accessor}>
      {props.children}
    </WorkerDisplayScopeContext.Provider>
  )
}

function useEnclosingWorkerId(): string | undefined {
  return useContext(WorkerDisplayScopeContext)?.()
}

/**
 * Shared visibility rule for a Worker icon attached to a Checkout, Folder, or
 * Tab: visible when explicitly requested, or when the account has multiple
 * Workers AND the entity belongs to a Worker other than the nearest enclosing
 * `<WorkerDisplayScope>`.
 */
export function shouldShowWorkerIcon(workerId: string | undefined, explicitShow?: boolean): boolean {
  if (!workerId)
    return false
  if (explicitShow !== undefined)
    return explicitShow
  if (!useIsMultiWorker())
    return false
  return workerId !== useEnclosingWorkerId()
}

interface EntityRefRowProps {
  'icon': JSX.Element
  'text': string
  'clipLabel'?: boolean | undefined
  'class'?: string | undefined
  'labelClass'?: string | undefined
  'labelTestId'?: string | undefined
  'data-testid'?: string | undefined
  'children'?: JSX.Element
}

const EntityRefRow: Component<EntityRefRowProps> = props => (
  <span
    class={props.class
      ? `${styles.refRow} ${props.class}`
      : styles.refRow}
    {...(props['data-testid'] !== undefined
      ? { 'data-testid': props['data-testid'] }
      : {})}
  >
    {props.icon}
    <Show
      when={props.children}
      fallback={(
        <Show
          when={props.clipLabel}
          fallback={(
            <span
              class={props.labelClass
                ? `${styles.label} ${props.labelClass}`
                : styles.label}
              {...(props.labelTestId !== undefined
                ? { 'data-testid': props.labelTestId }
                : {})}
            >
              {props.text}
            </span>
          )}
        >
          <ClippedText
            text={props.text}
            class={props.labelClass}
            testId={props.labelTestId}
          />
        </Show>
      )}
    >
      {props.children}
    </Show>
  </span>
)

export interface WorkerRefProps {
  'workerId'?: string
  'label'?: string
  'icon'?: string
  'color'?: WorkerColor
  'os'?: string
  'size'?: IconSizeName
  'clipLabel'?: boolean
  'class'?: string
  'labelClass'?: string
  'data-testid'?: string
  'children'?: JSX.Element
}

export const WorkerRef: Component<WorkerRefProps> = (props) => {
  const size = (): IconSizeName => props.size ?? 'xs'
  const text = () => props.label ?? (props.workerId
    ? workerInfoStore.getName(props.workerId) || props.workerId
    : '')

  return (
    <EntityRefRow
      icon={(
        <WorkerIcon
          {...(props.workerId !== undefined
            ? { workerId: props.workerId }
            : {})}
          {...(props.icon !== undefined
            ? { icon: props.icon }
            : {})}
          {...(props.color !== undefined
            ? { color: props.color }
            : {})}
          {...(props.os !== undefined
            ? { os: props.os }
            : {})}
          size={size()}
        />
      )}
      text={text()}
      clipLabel={props.clipLabel}
      class={props.class}
      labelClass={props.labelClass}
      data-testid={props['data-testid']}
    >
      {props.children}
    </EntityRefRow>
  )
}

export type CheckoutKind = 'branch' | 'worktree' | 'folder'

export interface CheckoutRefIconsProps {
  kind: CheckoutKind
  workerId?: string
  size?: IconSizeName
  workerIconSize?: IconSizeName
  showWorker?: boolean
  iconLabel?: string
  workerIconOverride?: string
  workerColorOverride?: WorkerColor
  typeIconClass?: string
}

/**
 * Icon-only pair for a Checkout or Folder in `[TypeIcon] [WorkerIcon]` order.
 * Useful in grid rows that place the icon slot and label slot in separate cells.
 */
export const CheckoutRefIcons: Component<CheckoutRefIconsProps> = (props) => {
  const size = (): IconSizeName => props.size ?? 'sm'
  const workerSize = (): IconSizeName => props.workerIconSize ?? size()
  const showWorker = () => shouldShowWorkerIcon(props.workerId, props.showWorker)

  return (
    <span class={styles.iconPair}>
      <Show
        when={props.kind === 'folder'}
        fallback={(
          <WorkingTreeIcon
            isWorktree={props.kind === 'worktree'}
            size={size()}
            {...(props.typeIconClass !== undefined
              ? { class: props.typeIconClass }
              : {})}
            {...(props.iconLabel
              ? { label: props.iconLabel }
              : {})}
          />
        )}
      >
        <Icon
          icon={Folder}
          size={size()}
          {...(props.typeIconClass !== undefined
            ? { class: props.typeIconClass }
            : {})}
          {...(props.iconLabel
            ? { 'role': 'img', 'aria-label': props.iconLabel }
            : {})}
        />
      </Show>
      <Show when={showWorker()}>
        <WorkerIcon
          {...(props.workerId !== undefined
            ? { workerId: props.workerId }
            : {})}
          {...(props.workerIconOverride !== undefined
            ? { icon: props.workerIconOverride }
            : {})}
          {...(props.workerColorOverride !== undefined
            ? { color: props.workerColorOverride }
            : {})}
          size={workerSize()}
        />
      </Show>
    </span>
  )
}

export interface CheckoutRefProps extends CheckoutRefIconsProps {
  'label'?: string
  'clipLabel'?: boolean
  'class'?: string
  'labelClass'?: string
  'labelTestId'?: string
  'data-testid'?: string
  'children'?: JSX.Element
}

/**
 * Reusable Checkout or Folder reference: `[WorkingTreeIcon|Folder] [WorkerIcon?] Label`.
 */
export const CheckoutRef: Component<CheckoutRefProps> = props => (
  <EntityRefRow
    icon={(
      <CheckoutRefIcons
        kind={props.kind}
        {...(props.workerId !== undefined
          ? { workerId: props.workerId }
          : {})}
        {...(props.size !== undefined
          ? { size: props.size }
          : {})}
        {...(props.workerIconSize !== undefined
          ? { workerIconSize: props.workerIconSize }
          : {})}
        {...(props.showWorker !== undefined
          ? { showWorker: props.showWorker }
          : {})}
        {...(props.iconLabel !== undefined
          ? { iconLabel: props.iconLabel }
          : {})}
        {...(props.workerIconOverride !== undefined
          ? { workerIconOverride: props.workerIconOverride }
          : {})}
        {...(props.workerColorOverride !== undefined
          ? { workerColorOverride: props.workerColorOverride }
          : {})}
        {...(props.typeIconClass !== undefined
          ? { typeIconClass: props.typeIconClass }
          : {})}
      />
    )}
    text={props.label ?? ''}
    clipLabel={props.clipLabel}
    class={props.class}
    labelClass={props.labelClass}
    labelTestId={props.labelTestId}
    data-testid={props['data-testid']}
  >
    {props.children}
  </EntityRefRow>
)

export interface TabRefIconsProps {
  tab: Tab
  workerId?: string
  working?: boolean
  closing?: boolean
  size?: IconSizeName
  workerIconSize?: IconSizeName
  showWorker?: boolean
  typeIconClass?: string
}

/**
 * Icon-only pair for a Tab in `[TabTypeIcon] [WorkerIcon]` order.
 */
export const TabRefIcons: Component<TabRefIconsProps> = (props) => {
  const size = (): IconSizeName => props.size ?? 'sm'
  const workerSize = (): IconSizeName => props.workerIconSize ?? size()
  const resolvedWorkerId = () => {
    const tab = props.tab
    // Usage, Side Chats, and the Artifacts Library span Workers. Their host only stores the tab.
    if (isUsageTab(tab) || isSideChatsTab(tab) || isArtifactsTab(tab))
      return undefined
    return props.workerId ?? tab.workerId
  }
  const showWorker = () => shouldShowWorkerIcon(resolvedWorkerId(), props.showWorker)

  return (
    <span class={styles.iconPair}>
      <TabTypeIcon
        tab={props.tab}
        size={size()}
        {...(props.working !== undefined
          ? { working: props.working }
          : {})}
        {...(props.closing !== undefined
          ? { closing: props.closing }
          : {})}
        {...(props.typeIconClass !== undefined
          ? { class: props.typeIconClass }
          : {})}
      />
      <Show when={showWorker()}>
        <WorkerIcon
          workerId={resolvedWorkerId()!}
          size={workerSize()}
        />
      </Show>
    </span>
  )
}

export interface TabRefProps extends TabRefIconsProps {
  'label'?: string
  'clipLabel'?: boolean
  'class'?: string
  'labelClass'?: string
  'data-testid'?: string
  'children'?: JSX.Element
}

/**
 * Reusable Tab reference: `[TabTypeIcon] [WorkerIcon?] Label`.
 */
export const TabRef: Component<TabRefProps> = props => (
  <EntityRefRow
    icon={(
      <TabRefIcons
        tab={props.tab}
        {...(props.workerId !== undefined
          ? { workerId: props.workerId }
          : {})}
        {...(props.working !== undefined
          ? { working: props.working }
          : {})}
        {...(props.closing !== undefined
          ? { closing: props.closing }
          : {})}
        {...(props.size !== undefined
          ? { size: props.size }
          : {})}
        {...(props.workerIconSize !== undefined
          ? { workerIconSize: props.workerIconSize }
          : {})}
        {...(props.showWorker !== undefined
          ? { showWorker: props.showWorker }
          : {})}
        {...(props.typeIconClass !== undefined
          ? { typeIconClass: props.typeIconClass }
          : {})}
      />
    )}
    text={props.label ?? ''}
    clipLabel={props.clipLabel}
    class={props.class}
    labelClass={props.labelClass}
    data-testid={props['data-testid']}
  >
    {props.children}
  </EntityRefRow>
)
