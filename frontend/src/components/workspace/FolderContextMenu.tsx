import type { Component, JSX } from 'solid-js'
import type { ContextMenuTargetProps, DropdownTriggerProps } from '~/components/common/DropdownMenu'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import Copy from 'lucide-solid/icons/copy'
import { createSignal, Show } from 'solid-js'
import { revealInFileManager } from '~/api/platformBridge'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { ExternalAppMenuItems } from '~/components/common/ExternalAppMenuItems'
import { Icon } from '~/components/common/Icon'
import { MentionInChatMenuItem } from '~/components/common/MentionInChatMenuItem'
import { rowContextMenuTrigger } from '~/components/common/moreHorizontalTrigger'
import { NewTabMenuItems } from '~/components/common/NewTabMenuItems'
import { SubMenu } from '~/components/common/SubMenu'
import { useAvailableProviders } from '~/hooks/useAvailableProviders'
import { useAvailableShells } from '~/hooks/useAvailableShells'
import { useExternalApps } from '~/hooks/useExternalApps'
import { copyTextToClipboard } from '~/lib/clipboard'
import { formatFileMention } from '~/lib/quoteUtils'
import { menuItem } from './workspaceMenuItem'

export interface FolderMenuActions {
  onNewAgent: (provider?: AgentProvider) => void
  onNewAgentAdvanced: () => void
  onNewTerminalWithShell: (shell?: string) => void
  onNewTerminalAdvanced: () => void
}

export interface FolderContextMenuProps extends ContextMenuTargetProps {
  'workerId': string
  'dir': string
  'isLocal': boolean
  'archived'?: boolean | undefined
  'disabledReason'?: string | undefined
  'actions'?: FolderMenuActions | undefined
  'trigger'?: (triggerProps: DropdownTriggerProps) => JSX.Element
  'data-testid'?: string
}

/**
 * Context menu for a non-git `DirectoryPlace` row (and non-git cross-context
 * child pills): New agent / terminal here, Mention in chat, Copy path, and
 * local file manager / external app actions.
 */
export const FolderContextMenu: Component<FolderContextMenuProps> = (props) => {
  const [menuOpen, setMenuOpen] = createSignal(false)
  const listWorkerId = () => props.workerId
  const { providers } = useAvailableProviders(listWorkerId, menuOpen)
  const { shells, defaultShell } = useAvailableShells(listWorkerId, menuOpen)
  const apps = useExternalApps(() => menuOpen() && props.isLocal)

  const providerProps = () => {
    const list = menuOpen()
      ? providers()
      : undefined
    return list !== undefined
      ? { availableProviders: list }
      : {}
  }

  return (
    <DropdownMenu
      trigger={props.trigger ?? rowContextMenuTrigger({ 'data-testid': 'folder-row-menu-trigger' })}
      {...(props.contextMenuFor !== undefined
        ? { contextMenuFor: props.contextMenuFor }
        : {})}
      onToggle={setMenuOpen}
      data-testid={props['data-testid'] ?? 'folder-context-menu'}
    >
      <Show when={!props.archived && props.actions}>
        {actions => (
          <>
            <NewTabMenuItems
              {...providerProps()}
              availableShells={shells()}
              defaultShell={defaultShell()}
              {...(props.disabledReason !== undefined
                ? { disabledReason: props.disabledReason }
                : {})}
              onNewAgent={provider => actions().onNewAgent(provider)}
              onNewAgentAdvanced={() => actions().onNewAgentAdvanced()}
              onNewTerminalWithShell={shell => actions().onNewTerminalWithShell(shell)}
              onNewTerminalAdvanced={() => actions().onNewTerminalAdvanced()}
            />
            <hr />
          </>
        )}
      </Show>

      <Show when={menuOpen() && !props.archived && props.dir}>
        <MentionInChatMenuItem
          source={{
            workerId: props.workerId,
            gitToplevel: props.dir,
          }}
          text={destination => formatFileMention(destination.formatSourcePath(props.dir))}
          testId="folder-mention-button"
        />
      </Show>

      {menuItem(
        <>
          <Icon icon={Copy} size="sm" />
          Copy path
        </>,
        () => void copyTextToClipboard(props.dir),
        'folder-copy-path',
      )}

      <Show when={props.isLocal}>
        {menuItem('Reveal in file manager', () => void revealInFileManager(props.dir), 'folder-reveal-button')}

        <Show when={apps.preferred()}>
          {app => menuItem(`Open in ${app().displayName}`, () => apps.launch(app().id, props.dir))}
        </Show>

        <Show when={apps.apps().length > 0}>
          <SubMenu
            label="Open in…"
            data-testid="folder-open-in"
            popoverTestId="folder-open-in-popover"
          >
            <ExternalAppMenuItems
              apps={apps.apps}
              preferredId={apps.preferredId}
              onSelect={id => apps.launch(id, props.dir)}
              onRefresh={() => void apps.refresh()}
              refreshing={apps.refreshing}
              testIdPrefix="folder"
            />
          </SubMenu>
        </Show>
      </Show>
    </DropdownMenu>
  )
}
