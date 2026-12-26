import type { Component } from 'solid-js'
import type { RoleCatalog } from './roleLaunch'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { MemoryRoleView } from '~/generated/proto/leapmux/v1/memory_pb'
import Sparkle from 'lucide-solid/icons/sparkle'
import { SelectMenu } from '~/components/common/SelectMenu'
import { manageRoles, NO_ROLE } from '~/components/memory/roleMenu'
import * as contextCss from './LauncherContextBar.css'
import { roleDetail } from './roleLaunch'

/** The role of a new agent. */
export const RoleChip: Component<{
  roles: readonly MemoryRoleView[]
  /** Empty without a role. */
  value: string
  catalogOf: (provider: AgentProvider) => RoleCatalog | undefined
  onSelect: (roleId: string) => void
  onClose?: (() => void) | undefined
}> = props => (
  <div class={contextCss.chipItem}>
    <SelectMenu
      variant="chip"
      ariaLabel="Role"
      icon={Sparkle}
      value={props.value}
      customized={props.value !== ''}
      options={[
        { value: '', label: NO_ROLE, pinned: true },
        ...props.roles.map(({ roleId, role }, i) => ({
          value: roleId,
          label: role?.name ?? '',
          detail: { text: () => role ? roleDetail(role, props.catalogOf(role.provider)) : '' },
          dividerBefore: i === 0,
        })),
      ]}
      emptyLabel={NO_ROLE}
      data-testid="launcher-role"
      onChange={props.onSelect}
      onClose={props.onClose}
      footer={(
        <button type="button" role="menuitem" data-testid="launcher-manage-roles" onClick={() => manageRoles(props.roles, props.value)}>Manage Roles…</button>
      )}
    />
  </div>
)
