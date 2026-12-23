import { useAuth } from '~/context/AuthContext'
import { usePreferences } from '~/context/PreferencesContext'
import { promptForLogOut } from '~/lib/logOutPrompt'

export interface LogOut {
  /**
   * Ask what the sign-out needs to know, and sign out. Resolves true when the
   * account ended in this page, and false when the user cancelled or the session
   * stayed.
   */
  run: () => Promise<boolean>
  /** Whether `run` asks about the data first. The label of the control then ends in an ellipsis. */
  asks: () => boolean
}

/** One sign-out for the whole page, because two menus can offer Log Out at the same time. */
let running: Promise<boolean> | null = null

/**
 * Sign out because the user asked for it. Every control that does so goes through
 * here, so that each one asks the same question and applies the same stored choice.
 *
 * Only this path deletes data. A session that expired, or that somebody ended from
 * another device, ends without a question and deletes nothing more than the cached
 * messages and code.
 */
export function useLogOut(): LogOut {
  const auth = useAuth()
  const preferences = usePreferences()

  const logOut = async (): Promise<boolean> => {
    const scope = auth.workerTrustScope()
    const answer = await promptForLogOut(preferences.dataAtLogOut(), scope.signal)
    // The session of the question can be gone, also in favor of a new one.
    if (answer === null || scope.signal.aborted || auth.workerTrustScope() !== scope)
      return false
    // Before the sign-out, while the settings of the account can still be written.
    if (answer.remember)
      preferences.setDataAtLogOut(answer.deleteData ? 'delete' : 'keep')
    return await auth.logout({ deleteData: answer.deleteData }) === 'signed-out'
  }

  return {
    run: () => {
      running ??= logOut().finally(() => {
        running = null
      })
      return running
    },
    asks: () => preferences.dataAtLogOut() === 'ask',
  }
}
