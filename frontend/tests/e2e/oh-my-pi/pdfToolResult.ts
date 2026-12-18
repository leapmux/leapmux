import type { NativeToolResultReader } from '../helpers/nativeScenario'
import { readPlainPDFToolResult } from '../helpers/pdfPathProof'

/**
 * The notice that omp 19.6.0 appends to the output of a bash call that ran in a fork of its busy session shell
 * (`bash.ts`, `FORK_STATE_LOST_NOTICE`). A call forks while a background job still holds the shell, such as the
 * command that a steer moved to the background. A blank line separates the notice from the output.
 */
export const OMP_FORK_STATE_LOST_NOTICE = '\n\n[shell busy; state not kept]'

/** Read the output of an omp bash call, without the notice of a forked shell. */
export const readOhMyPiPDFToolResult: NativeToolResultReader = (request, callId) => {
  const { text } = readPlainPDFToolResult(request, callId)
  return {
    text: text.endsWith(OMP_FORK_STATE_LOST_NOTICE)
      ? text.slice(0, -OMP_FORK_STATE_LOST_NOTICE.length)
      : text,
  }
}
