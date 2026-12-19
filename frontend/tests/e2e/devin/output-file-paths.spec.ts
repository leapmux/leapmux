import type { NativeMessageSnapshot } from '../helpers/nativeMessages'
import type { NativeOutputReceipt } from '../helpers/nativeToolOutputFilePaths'
import { readFileSync } from 'node:fs'
import { expect } from '@playwright/test'
import { acpSupplementProtocol } from '../../../src/components/chat/providers/acp/toolSupplement'
import { DEVIN_OUTPUT_FILE_PATH, DEVIN_SUPPLEMENT } from '../../../src/generated/contracts/devin-protocol'
import { MESSAGE_SUPPLEMENT_FIELD } from '../../../src/generated/contracts/worker-vocab'
import { isObject, pickObject, pickString } from '../../../src/lib/jsonPick'
import { isFilesystemPath } from '../../../src/lib/paths'
import { devinTest } from '../devin-fixtures'
import { acpClosedToolCall, requireAcpToolSupplement } from '../helpers/acpToolFrame'
import { readNativeToolOutputRecord } from '../helpers/nativeMessages'
import { computedNativeToolOutput } from '../helpers/nativeToolOutput'
import { proveNativeOutputReceipt } from '../helpers/nativeToolOutputFilePaths'
import { captureNativeToolOutput } from '../helpers/nativeToolOutputScenario'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { applyPermissionPreset } from '../helpers/ui'

/** Read the path that the Worker took from the session store of Devin, and the text that Devin shows its client. */
function readDevinOutput(snapshot: NativeMessageSnapshot, callId: string): NativeOutputReceipt {
  const record = readNativeToolOutputRecord(snapshot, {
    callId,
    spanId: callId,
    accepts: frame => acpClosedToolCall(frame, callId, ['completed']),
  })
  const supplement = isObject(record.supplement)
    ? requireAcpToolSupplement(record.frame, record.supplement[MESSAGE_SUPPLEMENT_FIELD.Provider], 'Devin output file')
    : undefined
  const pointer = pickObject(supplement, DEVIN_SUPPLEMENT.OutputFilePath)
  const path = pointer?.[DEVIN_OUTPUT_FILE_PATH.Path]
  if (pointer?.[DEVIN_OUTPUT_FILE_PATH.SessionID] !== snapshot.agentSessionId || pointer[DEVIN_OUTPUT_FILE_PATH.ToolCallID] !== callId || !isFilesystemPath(path))
    throw new Error('The Devin result has no output file of its own session and call.')
  // The closing update states no content. An earlier update of the call states the output, and the Worker keeps it beside the
  // row.
  const content = record.frame.content ?? acpSupplementProtocol(supplement)?.content
  const previewText = Array.isArray(content)
    ? content.filter(isObject)
        .map(block => pickString(pickObject(block, 'content'), 'text'))
        .join('')
    : ''
  return {
    paths: [path],
    previewText,
    frame: record.frame,
    content: record.message.content,
  }
}

// Devin leaves lines out of a long output. It states the file with the whole output only to the model, so the Worker reads
// the path from the session store.
devinTest('keeps the native output path and the exact inline preview after reload', async ({ native }, testInfo) => {
  const output = computedNativeToolOutput({ lineCount: 8000, padding: 30 })
  await captureNativeToolOutput(native, testInfo, {
    output,
    callId: 'native-output-path',
    prepare: () => applyPermissionPreset(native.page, 'bypass'),
    proof: capture => proveNativeOutputReceipt(capture, testInfo, readDevinOutput, {
      previewMarkers: [output.firstMarker, output.lastMarker],
      extraProof: (receipt) => {
        const [path] = receipt.paths
        expect(nativeToolResult(capture.request, capture.call.id)).toContain(path)
        expect(readFileSync(path!, 'utf8').replaceAll('\r\n', '\n').trimEnd()).toBe(output.text)
      },
    }),
  })
})
