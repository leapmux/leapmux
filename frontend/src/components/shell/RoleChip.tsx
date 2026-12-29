import type { Component } from 'solid-js'
import type { RoleCatalog } from './roleLaunch'
import type { MemoryRoleView, RoleFile } from '~/generated/proto/leapmux/v1/memory_pb'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import Sparkle from 'lucide-solid/icons/sparkle'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import { createMemo, For, Show } from 'solid-js'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { ClippedText } from '~/components/common/ClippedText'
import {
  DropdownMenu,
  DropdownMenuCheckableItem,
  DropdownMenuDivider,
  DropdownMenuFooter,
  DropdownMenuList,
  DropdownMenuSectionHeader,
} from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import * as selectCss from '~/components/common/SelectMenu.css'
import * as memoryCss from '~/components/memory/memory.css'
import { roleFileFaultText } from '~/components/memory/MemoryLevels'
import { manageRoles, NO_ROLE, repositoryRoleName, repositoryRolesGroupLabel } from '~/components/memory/roleMenu'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import * as contextCss from './LauncherContextBar.css'
import { agentAtNumber, agentUnavailableReason, firstRoleAgent, roleAgentMenuSummary, roleDetail } from './roleLaunch'

export interface RoleChipProps {
  roles: readonly MemoryRoleView[]
  /** Roles read from `.leapmux/conf/roles.yaml` of the launcher's folder. */
  repositoryRoles?: readonly MemoryRoleView[] | undefined
  /** Metadata (and optional fault) for `.leapmux/conf/roles.yaml`. */
  repositoryFile?: RoleFile | undefined
  /** Empty without a role. */
  value: string
  /** 1-based number of the agent that will start for the selected multi-agent role. */
  selectedAgentNumber?: number | undefined
  /** Whether to show the **Agents of …** section for a selected multi-agent role (true in launcher, false in Automation form). */
  showAgents?: boolean | undefined
  /** Installed providers on the active Worker (`undefined` while loading). */
  installedProviders?: readonly AgentProvider[] | undefined
  /** Provider when the launcher cannot change programs (such as a fork). */
  lockedProvider?: AgentProvider | undefined
  /** Display name of the active Worker, for unavailability reasons. */
  workerName?: string | undefined
  catalogOf: (provider: AgentProvider) => RoleCatalog | undefined
  onSelect: (roleId: string) => void
  onSelectAgent?: ((agentNumber: number) => void) | undefined
  onOpen?: (() => void) | undefined
  onManage?: (() => void) | undefined
  onClose?: (() => void) | undefined
}

/** The role of a new agent, including repository roles and the **Agents of …** list of a selected multi-agent role. */
export const RoleChip: Component<RoleChipProps> = (props) => {
  let popoverEl: HTMLElement | undefined
  const closeMenu = () => {
    try {
      popoverEl?.hidePopover()
    }
    catch {
      // Already closed or not supported in a test DOM without popover.
    }
  }
  const allRoles = createMemo(() => [...props.roles, ...(props.repositoryRoles ?? [])])
  const selectedRole = createMemo(() => allRoles().find(view => view.roleId === props.value))

  const triggerLabel = () => {
    if (!props.value)
      return NO_ROLE
    return selectedRole()?.role?.name || repositoryRoleName(props.value) || NO_ROLE
  }

  const repoGroupLabel = () => props.repositoryFile ? repositoryRolesGroupLabel(props.repositoryFile) : undefined
  const hasRepoSection = () => Boolean(
    props.repositoryFile && ((props.repositoryRoles?.length ?? 0) > 0 || props.repositoryFile.fault),
  )

  const multiAgents = createMemo(() => {
    if (props.showAgents === false)
      return undefined
    const view = selectedRole()
    const agents = view?.role?.agents
    if (!view || !agents || agents.length < 2)
      return undefined
    const machine = props.workerName || 'this machine'
    return {
      roleName: view.role?.name || repositoryRoleName(view.roleId),
      items: agents.map((agent, index) => {
        const number = index + 1
        const resolved = agentAtNumber(view, number, props.installedProviders)
        const wrongProvider = props.lockedProvider !== undefined
          && agent.provider !== AgentProvider.UNSPECIFIED
          && agent.provider !== props.lockedProvider
        const canStart = (resolved?.canStart ?? true) && !wrongProvider
        const summary = roleAgentMenuSummary(agent, props.catalogOf(agent.provider))
        const reason = wrongProvider
          ? `Uses ${agentProviderLabel(agent.provider)}`
          : canStart
            ? undefined
            : agentUnavailableReason(resolved?.reason, machine)
        return {
          number,
          label: summary.label,
          detail: reason ?? summary.detail,
          disabled: !canStart,
          checked: canStart && props.selectedAgentNumber === number,
        }
      }),
    }
  })

  const renderRoleItem = (view: MemoryRoleView) => {
    const detail = () => view.role
      ? roleDetail(view.role, props.catalogOf(firstRoleAgent(view.role)?.provider ?? AgentProvider.UNSPECIFIED))
      : ''
    return (
      <DropdownMenuCheckableItem
        kind="radio"
        label={view.role?.name || repositoryRoleName(view.roleId)}
        checked={props.value === view.roleId}
        {...(detail() ? { detail: () => detail() } : {})}
        data-testid={`loading-menu-option-${view.roleId}`}
        onSelect={() => {
          props.onSelect(view.roleId)
          closeMenu()
        }}
      />
    )
  }

  return (
    <div class={contextCss.chipItem}>
      <DropdownMenu
        as="div"
        structured
        aria-label="Role"
        class={selectCss.menu}
        data-testid="launcher-role"
        popoverRef={(el) => {
          popoverEl = el
        }}
        onToggle={(open) => {
          if (open)
            props.onOpen?.()
          else
            props.onClose?.()
        }}
        trigger={triggerProps => (
          <button
            type="button"
            class={selectCss.chipTrigger}
            data-customized={props.value !== '' ? 'true' : 'false'}
            aria-label={`Role: ${triggerLabel()}`}
            data-testid="launcher-role-trigger"
            {...triggerProps}
          >
            <Icon icon={Sparkle} size="xs" class={selectCss.triggerIcon} />
            <ClippedText text={triggerLabel()} />
            <Icon icon={ChevronDown} size="xs" class={selectCss.triggerChevron} />
          </button>
        )}
      >
        <DropdownMenuList aria-label="Role" class={selectCss.list}>
          <DropdownMenuCheckableItem
            kind="radio"
            label={NO_ROLE}
            checked={props.value === ''}
            data-testid="loading-menu-option-"
            onSelect={() => {
              props.onSelect('')
              closeMenu()
            }}
          />

          <Show when={props.roles.length > 0}>
            <DropdownMenuDivider />
            <For each={props.roles}>{renderRoleItem}</For>
          </Show>

          <Show when={hasRepoSection()}>
            <Show when={props.roles.length === 0}>
              <DropdownMenuDivider />
            </Show>
            <DropdownMenuSectionHeader>{repoGroupLabel()}</DropdownMenuSectionHeader>
            <For each={props.repositoryRoles ?? []}>{renderRoleItem}</For>
            <Show when={props.repositoryFile?.fault}>
              {fault => (
                <div class={memoryCss.repoFaultRow} role="alert" data-testid="launcher-role-file-fault">
                  <Icon icon={TriangleExclamationPoint} size="xs" />
                  <span>{roleFileFaultText(fault())}</span>
                </div>
              )}
            </Show>
          </Show>

          <Show when={multiAgents()}>
            {section => (
              <>
                <DropdownMenuSectionHeader>{`Agents of ${section().roleName}`}</DropdownMenuSectionHeader>
                <For each={section().items}>
                  {item => (
                    <DropdownMenuCheckableItem
                      kind="radio"
                      label={item.label}
                      checked={item.checked}
                      disabled={item.disabled}
                      {...(item.detail ? { detail: () => item.detail } : {})}
                      data-testid={`launcher-role-agent-${item.number}`}
                      onSelect={() => {
                        if (!item.disabled) {
                          props.onSelectAgent?.(item.number)
                          closeMenu()
                        }
                      }}
                    />
                  )}
                </For>
              </>
            )}
          </Show>
        </DropdownMenuList>

        <DropdownMenuFooter>
          <button
            type="button"
            role="menuitem"
            data-testid="launcher-manage-roles"
            onClick={() => {
              closeMenu()
              if (props.onManage)
                props.onManage()
              else
                manageRoles(allRoles(), props.value)
            }}
          >
            Manage Roles…
          </button>
        </DropdownMenuFooter>
      </DropdownMenu>
    </div>
  )
}
