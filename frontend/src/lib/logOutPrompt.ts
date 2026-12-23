import type { LocalBusyWork } from '~/api/platformBridge'
import type { DataAtLogOut } from '~/lib/browserPreferences'
import { inspectBusyWorkOfLocalWorker } from '~/lib/localStopConfirm'
import { createLogger } from '~/lib/logger'

const log = createLogger('logOutPrompt')

/** What the user must decide before a sign-out. */
export interface LogOutQuestion {
  /** The work that the sign-out stops, or null when it stops none. Only LeapMux Desktop with a local Worker has any. */
  busyWork: LocalBusyWork | null
  /** Whether to ask what happens to the data of the account in this browser. */
  asksAboutData: boolean
}

export interface LogOutAnswer {
  /** Delete what this browser stores for the account. */
  deleteData: boolean
  /** Apply `deleteData` to each later sign-out without a question. */
  remember: boolean
}

/** Opens the dialog, and resolves the answer, or null when the user cancels. An abort of `signal` cancels too. */
export type LogOutPrompter = (question: LogOutQuestion, signal: AbortSignal) => Promise<LogOutAnswer | null>

let prompter: LogOutPrompter | null = null

/** Registers the dialog. `LogOutDialogHost` is the one caller. */
export function setLogOutPrompter(fn: LogOutPrompter | null): void {
  prompter = fn
}

/**
 * Ask what a sign-out needs to know, in one dialog, and resolve null when the
 * user cancels.
 *
 * Without a question there is no dialog, and the stored choice applies. A dialog
 * that cannot open must not keep anybody signed in. The sign-out then goes on and
 * keeps the data, because a deletion that nobody confirmed can destroy the only
 * copy of an unsent message.
 */
export async function promptForLogOut(dataAtLogOut: DataAtLogOut, signal: AbortSignal): Promise<LogOutAnswer | null> {
  const withoutQuestion: LogOutAnswer = { deleteData: dataAtLogOut === 'delete', remember: false }
  const busyWork = await inspectBusyWorkOfLocalWorker('logout')
  if (signal.aborted)
    return null
  const asksAboutData = dataAtLogOut === 'ask'
  if (!asksAboutData && busyWork === null)
    return withoutQuestion
  const open = prompter
  if (!open)
    return withoutQuestion
  try {
    const answer = await open({ busyWork, asksAboutData }, signal)
    return answer !== null && !asksAboutData
      ? withoutQuestion
      : answer
  }
  catch (err) {
    log.warn('the Log Out dialog failed; signing out without it', err)
    return withoutQuestion
  }
}
