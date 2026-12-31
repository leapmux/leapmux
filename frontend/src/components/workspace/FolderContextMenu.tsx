import type { Component, JSX } from 'solid-js'
import type { NewTabActions } from './workspaceStartActions'
import type { ContextMenuTargetProps, DropdownTriggerProps } from '~/components/common/DropdownMenu'
import Copy from 'lucide-solid/icons/copy'
import { createSignal, Show } from 'solid-js'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { MentionInChatMenuItem } from '~/components/common/MentionInChatMenuItem'
import { rowContextMenuTrigger } from '~/components/common/moreHorizontalTrigger'
import { copyTextToClipboard } from '~/lib/clipboard'
import { formatPathMentionMarkdown } from '~/lib/mentions/mentionUri'
import { LocalPathMenuItems } from './LocalPathMenuItems'
import { WorkerNewTabMenuItems } from './WorkerNewTabMenuItems'
import { menuItem } from './workspaceMenuItem'

export interface FolderContextMenuProps extends ContextMenuTargetProps {
  'locationItems'?: JSX.Element
  'workerId': string
  'dir': string
  'isLocal': boolean
  'archived'?: boolean | undefined
  'disabledReason'?: string | undefined
  'actions'?: NewTabActions | undefined
  'trigger'?: (triggerProps: DropdownTriggerProps) => JSX.Element
  'data-testid'?: string
}

/**
 * Context menu for a non-git `DirectoryPlace` row (and non-git cross-context
 * child location buttons): New agent / terminal here, Mention in chat, Copy path, and
 * local file manager / external app actions.
 */
export const FolderContextMenu: Component<FolderContextMenuProps> = (props) => {
  const [menuOpen, setMenuOpen] = createSignal(false)

  return (
    <DropdownMenu
      trigger={props.trigger ?? rowContextMenuTrigger({ 'data-testid': 'folder-row-menu-trigger' })}
      {...(props.contextMenuFor !== undefined
        ? { contextMenuFor: props.contextMenuFor }
        : {})}
      onToggle={setMenuOpen}
      data-testid={props['data-testid'] ?? 'folder-context-menu'}
    >
      {props.locationItems}
      <Show when={!props.archived && props.actions}>
        {actions => (
          <>
            <WorkerNewTabMenuItems
              workerId={props.workerId}
              enabled={menuOpen()}
              {...(props.disabledReason !== undefined
                ? { disabledReason: props.disabledReason }
                : {})}
              actions={actions()}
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
          text={(destination) => {
            const displayPath = destination.formatSourcePath(props.dir)
            const destWorkerId = 'workerId' in destination
              ? (destination as { workerId?: string }).workerId
              : undefined
            const params = props.workerId && destWorkerId && props.workerId !== destWorkerId
              ? { worker: props.workerId }
              : undefined
            return formatPathMentionMarkdown('dir', displayPath, props.dir, params)
          }}
          testId="folder-mention-button"
        />
      </Show>

      {menuItem(
        <>
          <Icon icon={Copy} size="sm" />
          Copy Path
        </>,
        () => void copyTextToClipboard(props.dir),
        'folder-copy-path',
      )}

      <LocalPathMenuItems
        path={() => props.dir}
        isLocal={() => props.isLocal}
        probeEnabled={() => menuOpen() && props.isLocal}
        revealTestId="folder-reveal-button"
        testIdPrefix="folder"
      />
    </DropdownMenu>
  )
}
