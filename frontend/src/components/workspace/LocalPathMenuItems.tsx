import type { Component } from 'solid-js'
import { Show } from 'solid-js'
import { revealInFileManager } from '~/api/platformBridge'
import { ExternalAppMenuItems } from '~/components/common/ExternalAppMenuItems'
import { SubMenu } from '~/components/common/SubMenu'
import { useExternalApps } from '~/hooks/useExternalApps'
import { menuItem } from './workspaceMenuItem'

export interface LocalPathMenuItemsProps {
  path: () => string
  isLocal: () => boolean
  /** Override when the external-app probe should run (defaults to `isLocal`). */
  probeEnabled?: (() => boolean) | undefined
  revealTestId?: string | undefined
  testIdPrefix: string
}

/**
 * Local-machine path actions (`Reveal in file manager`, preferred external
 * app, and `Open in…` submenu), shared by `RepositoryMenuItems` and
 * `FolderContextMenu`.
 */
export const LocalPathMenuItems: Component<LocalPathMenuItemsProps> = (props) => {
  const apps = useExternalApps(() => (props.probeEnabled
    ? props.probeEnabled()
    : props.isLocal()))

  return (
    <Show when={props.isLocal()}>
      {menuItem('Reveal in file manager', () => void revealInFileManager(props.path()), props.revealTestId)}

      {/* Kept when the remembered application is the file manager, unlike
          the row above it: "Reveal in file manager" selects the directory
          inside its parent, while this opens the directory itself. */}
      <Show when={apps.preferred()}>
        {app => menuItem(`Open in ${app().displayName}`, () => apps.launch(app().id, props.path()))}
      </Show>

      <Show when={apps.apps().length > 0}>
        <SubMenu
          label="Open in…"
          data-testid={`${props.testIdPrefix}-open-in`}
          popoverTestId={`${props.testIdPrefix}-open-in-popover`}
        >
          <ExternalAppMenuItems
            apps={apps.apps}
            preferredId={apps.preferredId}
            onSelect={id => apps.launch(id, props.path())}
            onRefresh={() => void apps.refresh()}
            refreshing={apps.refreshing}
            testIdPrefix={props.testIdPrefix}
          />
        </SubMenu>
      </Show>
    </Show>
  )
}
