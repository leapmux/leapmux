import { existsSync } from 'node:fs'
import { expect } from '@playwright/test'
import { grokTest } from '../grok-fixtures'
import { expandNativeResultView } from '../helpers/nativeResultView'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { computedNativeToolOutput } from '../helpers/nativeToolOutput'
import { expectUnchangedNativeRecord, presentPreviewMarkers, proveNativeToolOutputFilePaths } from '../helpers/nativeToolOutputFilePaths'
import { captureNativeToolOutput } from '../helpers/nativeToolOutputScenario'
import { openWorkspace } from '../helpers/ui'
import { openProviderAgent } from '../helpers/workspace'
import { grokModelOutputPath, readGrokTruncatedOutput } from './outputFilePaths'
import { GROK_AGENT, nativeContext } from './scenarios'

/**
 * Grok Build 2.0.15 keeps the whole output of a long command in a tool output file, and only its model reads the path:
 * the model's tool result names the file, while the result that Grok sends LeapMux keeps the tail of the output and
 * an empty `output_file`. LeapMux therefore shows the tail and no output path.
 */
grokTest('keeps the native tail of a long output without an output path that only the model reads', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }, testInfo) => {
  const opened = await openProviderAgent(leapmuxServer, authenticatedEmptyWorkspace.workspaceId, GROK_AGENT, {
    optionValues: { approvalMode: 'always-approve' },
  })
  await openWorkspace(page, authenticatedEmptyWorkspace.workspaceId)
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  expect((await currentNativeAgent(context)).id).toBe(opened.agentId)
  const home = leapmuxServer.agentEnv.GROK_HOME
  if (!home)
    throw new Error('The native Grok output scenario requires its private profile.')
  const output = computedNativeToolOutput({ lineCount: 6000, padding: 48 })
  const capture = await captureNativeToolOutput(context, testInfo, {
    output,
    callId: 'native-grok-build-output-path',
    proof: async (capture) => {
      const path = grokModelOutputPath(capture.request, capture.call.id, home)
      expect(existsSync(path)).toBe(true)
      await testInfo.attach('grok-model-output-path', { body: path, contentType: 'text/plain' })
    },
  })
  const native = readGrokTruncatedOutput(capture.snapshot, capture.nativeCallId)
  expect(native.previewText).toContain(output.lastMarker)
  expect(native.previewText).not.toContain(output.omittedMarker)
  await proveNativeToolOutputFilePaths({
    context,
    callId: capture.nativeCallId,
    previewText: native.previewText,
    previewMarkers: presentPreviewMarkers(native.previewText, output),
    absentMarkers: [output.omittedMarker],
    paths: [],
    status: 'completed',
    prepareView: expandNativeResultView,
    workerProof: () => expectUnchangedNativeRecord(context, capture.agent, snapshot => readGrokTruncatedOutput(snapshot, capture.nativeCallId).record.frame, native.record.frame),
  })
})
