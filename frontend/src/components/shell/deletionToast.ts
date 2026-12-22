import { showInfoToast } from '~/components/common/Toast'
import { copyTextToClipboard } from '~/lib/clipboard'

/** The commit that a deletion left without its branch, or without its detached HEAD. */
export interface DeletedCommit {
  holder: 'branch' | 'detached HEAD'
  /** The full commit ID. Empty when there was no commit. */
  id: string
}

/**
 * Report a finished deletion. The toast also gives the commit that the deleted
 * ref pointed at, in full and with a button that copies it. The command
 * `git branch <name> <commit>` restores the work, and no other place in the app
 * shows that commit after the deletion.
 */
export function showDeletionToast(message: string, deleted?: DeletedCommit): void {
  if (!deleted?.id) {
    showInfoToast(message)
    return
  }
  const { holder, id } = deleted
  const sentence = message.endsWith('.')
    ? message
    : `${message}.`
  const show = () => {
    showInfoToast(`${sentence} The ${holder} pointed at commit ${id}.`, {
      label: 'Copy Commit ID',
      // The click dismisses the toast, so a copy that fails shows it again.
      run: () => void copyTextToClipboard(id).then((copied) => {
        if (!copied)
          show()
      }),
    })
  }
  show()
}
