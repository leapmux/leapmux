import type { Component } from 'solid-js'
import Copy from 'lucide-solid/icons/copy'
import { Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { MentionInChatMenuItem } from '~/components/common/MentionInChatMenuItem'
import { copyTextToClipboard } from '~/lib/clipboard'
import { formatPathMentionMarkdown } from '~/lib/mentions/mentionUri'
import { menuSectionHeader } from '~/styles/shared.css'
import { LocalPathMenuItems } from './LocalPathMenuItems'
import { menuItem } from './workspaceMenuItem'

/** The checkout identified by this group of repository actions. */
export interface RepositoryCheckout {
  workerId?: string | undefined
  /** Working-tree root. What every action here acts on. */
  gitToplevel: string
  /** Origin URL, or empty for a repository with no remote. */
  originUrl: string
  /** Whether the worker holding this checkout is THIS machine. */
  isLocal: boolean
}

export interface RepositoryMenuItemsProps {
  checkout: () => RepositoryCheckout
  allowMention?: boolean
}

/**
 * The `Repository` section: everything a user can do to one checkout without
 * changing it.
 *
 * Four surfaces render exactly this block -- the workspace row menu, the
 * branch row menu, the repository row menu, and each per-checkout submenu the
 * last two open -- so a user learns it once and knows all four. It was one
 * surface with three items before, and the other three had none.
 *
 * Its test ids are CONSTANT, not per-surface. One block is in the DOM at a
 * time: `RepositoryTargetMenu` puts each target's actions inside a `SubMenu`,
 * which mounts its children only while that submenu is open, and every surface
 * renders no block at all while its own menu is closed. The per-surface prefix
 * this took before was threaded through three components to prevent a
 * collision that cannot occur, and no test read any of its values.
 *
 * Archived workspaces keep clipboard and local-app actions.
 *
 * It stands the application probe up ITSELF rather than taking one as a prop.
 * Three surfaces used to do that at three different levels -- one hoisted for a
 * whole menu, one per checkout, one in a wrapper component whose only job was
 * to hold the hook -- so "where is the probe" had three answers. Here it has
 * one, and it costs nothing extra: every surface renders this block only while
 * its own menu is open, and the detected list itself lives in one module signal
 * that every instance reads.
 */
export const RepositoryMenuItems: Component<RepositoryMenuItemsProps> = (props) => {
  const toplevel = () => props.checkout().gitToplevel
  const copyItem = (label: string, text: () => string) => menuItem(
    <>
      <Icon icon={Copy} size="sm" />
      {label}
    </>,
    () => void copyTextToClipboard(text()),
  )

  return (
    <>
      <li class={menuSectionHeader}>Repository</li>
      <Show when={props.allowMention !== false && toplevel()}>
        <MentionInChatMenuItem
          source={props.checkout()}
          text={(destination) => {
            const absPath = toplevel()
            const displayPath = destination.formatSourcePath(absPath)
            const workerId = props.checkout().workerId
            const destWorkerId = 'workerId' in destination
              ? (destination as { workerId?: string }).workerId
              : undefined
            const params = workerId && destWorkerId && workerId !== destWorkerId
              ? { worker: workerId }
              : undefined
            return formatPathMentionMarkdown('dir', displayPath, absPath, params)
          }}
          testId="repository-mention-button"
        />
      </Show>

      {/* Hidden with no origin: there is no URL to copy. */}
      <Show when={props.checkout().originUrl}>
        {url => copyItem('Copy Repository URL', url)}
      </Show>

      {/* NOT gated on locality, unlike the three below. A remote worker's
          path is exactly the thing a user wants on the clipboard -- to paste
          into an ssh session on the machine that has it. */}
      {copyItem('Copy Repository Path', toplevel)}

      {/* These open the LOCAL file manager or the LOCAL application, so a
          remote worker's absolute path either does not exist here or --
          worse -- exists and is a different directory. */}
      <LocalPathMenuItems
        path={toplevel}
        isLocal={() => props.checkout().isLocal}
        testIdPrefix="repository"
      />
    </>
  )
}
