import { computedNativeToolOutput } from '../helpers/nativeToolOutput'
import { proveNativeOutputReceipt } from '../helpers/nativeToolOutputFilePaths'
import { captureNativeToolOutput } from '../helpers/nativeToolOutputScenario'
import { openWorkspace } from '../helpers/ui'
import { openProviderAgent } from '../helpers/workspace'
import { opencodeTest } from '../opencode-fixtures'
import { openCodeCutWindowMarkers, readOpenCodeNativeOutput } from './outputFilePaths'
import { nativeContext, OPENCODE_AGENT } from './scenarios'

opencodeTest('keeps the native output path and exact inline preview after reload', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }, testInfo) => {
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await openProviderAgent(leapmuxServer, context.workspaceId, OPENCODE_AGENT, { directoryPrefix: 'native-output-path-opencode-' })
  await openWorkspace(page, context.workspaceId)
  const output = computedNativeToolOutput({ lineCount: 8000, padding: 30 })
  await captureNativeToolOutput(context, testInfo, {
    output,
    callId: 'native-output-path',
    // OpenCode keeps the start and the end of the output and states the cut lines in a note between them. The absence
    // check uses a line of that range, and the marker check uses the first and the last line that the preview holds.
    proof: (capture) => {
      const { previewText } = readOpenCodeNativeOutput(capture.snapshot, capture.nativeCallId)
      return proveNativeOutputReceipt(capture, testInfo, readOpenCodeNativeOutput, openCodeCutWindowMarkers(output, previewText))
    },
  })
})
