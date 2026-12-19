import type { NativeMessageSnapshot } from '../helpers/nativeMessages'
import type { NativeOutputReceipt } from '../helpers/nativeToolOutputFilePaths'
import { hermesToolOutcome } from '../../../src/components/chat/providers/hermes/protocol'
import { hermesToolAnswer } from '../../../src/components/chat/providers/hermes/toolAnswer'
import { isFilesystemPath } from '../../../src/lib/paths'
import { readNativeToolOutputRecord } from '../helpers/nativeMessages'

/** Read the native result of one command, and the file in which Hermes keeps the whole output. */
export function readHermesNativeOutput(snapshot: NativeMessageSnapshot, callId: string): NativeOutputReceipt {
  const record = readNativeToolOutputRecord(snapshot, {
    callId,
    spanId: callId,
    accepts: frame => hermesToolOutcome(frame)?.id === callId,
  })
  const answer = hermesToolAnswer(hermesToolOutcome(record.frame)?.content)
  const path = answer.value?.full_output_path
  const previewText = answer.value?.output
  if (!isFilesystemPath(path) || !/[\\/]cache[\\/]terminal-output[\\/][\w-]+\.log$/u.test(path) || typeof previewText !== 'string')
    throw new Error('The native Hermes result states no file of its output.')
  return {
    paths: [path],
    previewText,
    frame: record.frame,
    content: record.message.content,
  }
}
