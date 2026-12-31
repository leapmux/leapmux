import type { Component } from 'solid-js'
import type { ContextMenuTargetProps } from '~/components/common/DropdownMenu'
import type { FileSaveActions } from '~/components/common/fileSaveActions'
import type { MenuInfoRow } from '~/components/common/MenuInfoRows'
import type { PathFlavor } from '~/lib/paths'
import type { PopoverPositionOptions } from '~/lib/popoverPosition'
import Copy from 'lucide-solid/icons/copy'
import CornerDownRight from 'lucide-solid/icons/corner-down-right'
import Download from 'lucide-solid/icons/download'
import TerminalIcon from 'lucide-solid/icons/terminal'
import { createMemo, createSignal, getOwner, runWithOwner, Show } from 'solid-js'
import { isTauriApp } from '~/api/platformBridge'
import { RelativeTimeAgo } from '~/components/chat/RelativeTime'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { createFileSaveActions } from '~/components/common/fileSaveActions'
import { Icon } from '~/components/common/Icon'
import { MentionInChatMenuItem } from '~/components/common/MentionInChatMenuItem'
import { MenuInfoButton } from '~/components/common/MenuInfoRows'
import { moreHorizontalTrigger } from '~/components/common/moreHorizontalTrigger'
import { copyTextToClipboard } from '~/lib/clipboard'
import { formatBytes } from '~/lib/formatBytes'
import { prettifyJson } from '~/lib/jsonFormat'
import { formatPathMentionMarkdown } from '~/lib/mentions/mentionUri'
import { isFilesystemRoot, parentDirectory, relativizePath } from '~/lib/paths'

/**
 * Shared file/dir actions context menu. Hosts the size/modified info block,
 * Mention / Open terminal / Copy path / Copy relative path / Save as /
 * Save to Downloads / Download as a single three-dot menu, used by both
 * `DirectoryTree` and the file viewer surfaces.
 *
 * Items are gated by the callbacks / props that are actually provided:
 *   - `size` or `modTime` → the info block, then a separator
 *   - `allowMention`  → "Mention in chat"
 *   - `isDir && onOpenTerminal` → "Open a terminal tab here"
 *   - always           → "Copy path"
 *   - `rootPath`       → "Copy relative path"
 *   - `!isDir`         → "Download" (web) or "Save as..." + "Save to Downloads" (desktop)
 */
export interface FileActionsMenuProps extends ContextMenuTargetProps {
  workerId: string
  path: string
  flavor: PathFlavor
  isDir?: boolean
  rootPath?: string
  homeDir?: string
  /**
   * Size in bytes, shown for a file. Omit when the caller has no stat for the
   * path -- the info block is skipped rather than showing a guess. A directory
   * never shows a size: what a filesystem reports for one is its own inode
   * size, not the size of its contents.
   */
  size?: number
  /** Modification time as RFC3339. Omit when the caller has no stat. */
  modTime?: string
  allowMention?: boolean | undefined
  /** The file viewer's checkout when it already resolved the file's location. */
  selectionCheckout?: string | undefined
  /** Optional handler for "Open terminal" — only shown for directories. */
  onOpenTerminal?: (dirPath: string) => void
  onOpenAsChild?: ((path: string) => void) | undefined
  /** CSS class applied to the trigger IconButton. */
  triggerClass?: string
  /** data-testid for the trigger IconButton (default: 'file-actions-trigger'). */
  triggerTestId?: string
  /**
   * Prefix used for menu-item `data-testid` attributes. Default
   * `file-actions`; callers can override (e.g. DirectoryTree uses
   * `tree`) so tests can assert on stable IDs without coupling to
   * this component's internals.
   *
   * Items produced: `{prefix}-info-button`, `{prefix}-mention-button`,
   * `{prefix}-open-terminal-button`, `{prefix}-copy-path-button`,
   * `{prefix}-copy-relative-path-button`, `{prefix}-download-button`
   * (web), `{prefix}-save-as-button` + `{prefix}-save-to-downloads-button`
   * (desktop).
   */
  itemTestIdPrefix?: string
  /** Positioning options passed through to DropdownMenu. */
  placement?: PopoverPositionOptions
  /**
   * Shared save/download actions. When omitted, the menu creates its
   * own instance. Pass an external one to share busy state with another
   * surface (e.g. FileViewer's unsupported-card buttons) so clicking a
   * save in one place disables it in the other.
   */
  actions?: FileSaveActions
}

export const FileActionsMenu: Component<FileActionsMenuProps> = (props) => {
  const tid = (suffix: string) => `${props.itemTestIdPrefix ?? 'file-actions'}-${suffix}`

  // Lazy ownership of FileSaveActions: allocate on first open of the
  // dropdown so DirectoryTree rows (thousands of them, the vast majority
  // never opened) don't pay the per-row signal + context cost up front.
  // Skipped entirely when the caller injects `props.actions` (FileViewer
  // shares its own instance with the unsupported-card buttons) or for
  // directory rows where the save items don't render.
  //
  // `usePreferences()` inside `createFileSaveActions` needs the component
  // owner; click/toggle handlers run as plain DOM events without one, so
  // we capture the owner here and re-enter it on first use.
  const componentOwner = getOwner()
  const [menuOpen, setMenuOpen] = createSignal(false)
  // Whether the menu has ever opened. The items mount at the first open and
  // stay: a reopen mounts nothing again. See the `<Show>` around the items.
  const [everOpened, setEverOpened] = createSignal(false)
  let ownedActions: FileSaveActions | null = null
  const ensureOwnedActions = (): FileSaveActions => {
    if (!ownedActions) {
      ownedActions = runWithOwner(componentOwner, () => createFileSaveActions({
        workerId: () => props.workerId,
        path: () => props.path,
        flavor: () => props.flavor,
      }))!
    }
    return ownedActions
  }
  const actions = (): FileSaveActions => props.actions ?? ensureOwnedActions()
  // Reading `actions().op()` here triggers `ensureOwnedActions`. Only the
  // `disabled` binding of a save item reads it, and the items mount at the
  // first open, so a menu that never opens allocates nothing.
  const busy = () => actions().op() !== null

  // A directory's own byte count says nothing about what it holds, so only a
  // file offers a size.
  const showSize = () => !props.isDir && props.size !== undefined
  // A memo, not a plain function: the row values are real JSX, so every call
  // CONSTRUCTS a `RelativeTimeAgo` -> `Tooltip` -> `Icon` tree, mounts its
  // effects and subscribes it to the shared tick. `MenuInfoButton` reads the
  // list twice (once to decide whether to render, once to render), and a menu
  // that opened once keeps its items mounted while closed, so an unmemoized
  // builder paid for a whole discarded component tree per opened row on every
  // turn-end stat refresh.
  const infoRows = createMemo((): MenuInfoRow[] => {
    // Gated on `menuOpen()`, and it must be the MEMO rather than a `<Show>`
    // around the block: `createMemo` runs its body at setup, outside the
    // `<Show>` that mounts the items. An ungated builder therefore mounted a
    // `RelativeTime` -> `Tooltip` tree and a 15-second tick subscriber for
    // EVERY tree row, the vast majority of which are never opened. A `<Show>`
    // would have hidden the DOM and kept both. The gate is `menuOpen()`, not
    // the first open, because the items stay mounted after a close.
    if (!menuOpen())
      return []
    const rows: MenuInfoRow[] = []
    if (showSize()) {
      rows.push({
        label: 'Size:',
        value: formatBytes(props.size!),
      })
    }
    if (props.modTime)
      rows.push({ label: 'Modified:', value: <RelativeTimeAgo timestamp={props.modTime} /> })
    return rows
  })

  const infoJson = () => prettifyJson({
    path: props.path,
    size: showSize()
      ? props.size
      : undefined,
    modified: props.modTime || undefined,
  })

  return (
    <DropdownMenu
      {...(props.placement !== undefined
        ? { placement: props.placement }
        : {})}
      // The items and the info block mount before the popover shows, so it
      // never paints a frame without them, and its first position fits them.
      // The close still waits for `toggle`, which drops the info block once the
      // popover has hidden.
      onBeforeToggle={(opening) => {
        if (!opening)
          return
        setEverOpened(true)
        setMenuOpen(true)
      }}
      onToggle={setMenuOpen}
      {...(props.contextMenuFor !== undefined
        ? { contextMenuFor: props.contextMenuFor }
        : {})}
      trigger={moreHorizontalTrigger({
        ...(props.triggerClass !== undefined
          ? { class: props.triggerClass }
          : {}),
        'data-testid': props.triggerTestId ?? 'file-actions-trigger',
      })}
    >
      {/*
        The items mount at the first open. `DropdownMenu` renders its children
        while the popover is closed, and each item costs an icon, a button and
        its bindings. Every directory tree row holds one of these menus, and a
        directory that opens again mounts its rows again. The user opens few of
        these menus.
      */}
      <Show when={everOpened()}>
        <MenuInfoButton
          rows={infoRows()}
          copyText={infoJson}
          toastMessage={props.isDir ? 'Directory info copied to clipboard' : 'File info copied to clipboard'}
          data-testid={tid('info-button')}
        />
        {/* Paired with the block above, so the separator disappears with it. */}
        <Show when={infoRows().length > 0}>
          <hr />
        </Show>
        <Show when={props.allowMention}>
          <MentionInChatMenuItem
            source={{
              workerId: props.workerId,
              gitToplevel: props.selectionCheckout,
              workingDir: props.isDir
                ? props.path
                : parentDirectory(props.path, props.flavor),
            }}
            text={(destination) => {
              const displayPath = destination.formatSourcePath(props.path)
              const destWorkerId = 'workerId' in destination
                ? (destination as { workerId?: string }).workerId
                : undefined
              const params = props.workerId && destWorkerId && props.workerId !== destWorkerId
                ? { worker: props.workerId }
                : undefined
              return formatPathMentionMarkdown(props.isDir ? 'dir' : 'file', displayPath, props.path, params)
            }}
            testId={tid('mention-button')}
          />
        </Show>
        <Show when={!props.isDir && props.onOpenAsChild}>
          <button role="menuitem" type="button" data-testid={tid('open-as-child')} onClick={() => props.onOpenAsChild?.(props.path)}>
            <Icon icon={CornerDownRight} size="sm" />
            Open as Child Tab…
          </button>
        </Show>
        <Show when={props.isDir && props.onOpenTerminal}>
          <button
            type="button"
            role="menuitem"
            data-testid={tid('open-terminal-button')}
            onClick={() => props.onOpenTerminal?.(props.path)}
          >
            <Icon icon={TerminalIcon} size="sm" />
            Open a Terminal Tab Here
          </button>
        </Show>
        <button
          type="button"
          role="menuitem"
          data-testid={tid('copy-path-button')}
          onClick={() => void copyTextToClipboard(props.path)}
        >
          <Icon icon={Copy} size="sm" />
          Copy Path
        </button>
        {/*
          Hidden for a ROOT base. Every absolute path is under `/` (or `C:\`),
          so `relativizePath` deliberately refuses it and answers the absolute
          path -- byte for byte what "Copy path" above already copies. The
          directory picker's tree is rooted at the filesystem root, so without
          this the menu offers two items that do the same thing.
        */}
        <Show when={props.rootPath !== undefined && !isFilesystemRoot(props.rootPath, props.flavor)}>
          <button
            type="button"
            role="menuitem"
            data-testid={tid('copy-relative-path-button')}
            onClick={() => {
              const rel = relativizePath(props.path, props.rootPath!, props.homeDir, props.flavor)
              void copyTextToClipboard(rel)
            }}
          >
            <Icon icon={Copy} size="sm" />
            Copy Relative Path
          </button>
        </Show>
        <Show when={!props.isDir}>
          <Show
            when={isTauriApp()}
            fallback={(
              <button
                type="button"
                role="menuitem"
                data-testid={tid('download-button')}
                disabled={busy()}
                onClick={() => actions().handleDownload()}
              >
                <Icon icon={Download} size="sm" />
                Download
              </button>
            )}
          >
            <button
              type="button"
              role="menuitem"
              data-testid={tid('save-as-button')}
              disabled={busy()}
              onClick={() => actions().handleSaveAs()}
            >
              <Icon icon={Download} size="sm" />
              Save As…
            </button>
            <button
              type="button"
              role="menuitem"
              data-testid={tid('save-to-downloads-button')}
              disabled={busy()}
              onClick={() => actions().handleSaveToDownloads()}
            >
              <Icon icon={Download} size="sm" />
              Save to Downloads
            </button>
          </Show>
        </Show>
      </Show>
    </DropdownMenu>
  )
}
