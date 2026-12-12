import type { PDFInput } from '../helpers/pdfPathProof'
import { globSync, readFileSync } from 'node:fs'
import { isAbsolute, join } from 'node:path'
import { isObject } from '../../../src/lib/jsonPick'
import { assertPrivateNativePath } from '../helpers/nativePrivatePath'
import { readPDFPath } from '../helpers/pdfPathProof'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { getGlobalState } from '../helpers/server'

interface CodexPDFCheckpoint {
  sessionId: string
  pdfInput: Omit<PDFInput, 'nativePath'>
  pdfPath: string
  answer: string
}

function matchesCheckpointInput(text: string, checkpoint: CodexPDFCheckpoint): boolean {
  try {
    return readPDFPath(text, checkpoint.pdfInput) === checkpoint.pdfPath
  }
  catch {
    return false
  }
}

/** Read the user path and its successful completion from one native turn. */
export function hasCodexPDFCheckpoint(rollout: string, checkpoint: CodexPDFCheckpoint): boolean {
  const lines = rollout.trimEnd().split('\n')
  if (!lines[0])
    return false
  const first: unknown = JSON.parse(lines[0])
  if (!isObject(first) || first.type !== 'session_meta' || !isObject(first.payload) || first.payload.id !== checkpoint.sessionId)
    return false

  let turn: { id: string, matchedPrompt: boolean } | undefined
  for (const line of lines.slice(1)) {
    const record: unknown = JSON.parse(line)
    if (!isObject(record) || !isObject(record.payload))
      continue
    const { payload } = record
    if (record.type === 'event_msg' && payload.type === 'task_started') {
      turn = typeof payload.turn_id === 'string' && payload.turn_id
        ? { id: payload.turn_id, matchedPrompt: false }
        : undefined
    }
    if (!turn)
      continue

    if (record.type === 'response_item' && payload.type === 'message' && payload.role === 'user' && Array.isArray(payload.content)) {
      turn.matchedPrompt ||= payload.content.some(part =>
        isObject(part) && part.type === 'input_text' && typeof part.text === 'string'
        && matchesCheckpointInput(part.text, checkpoint),
      )
    }
    if (record.type === 'event_msg' && payload.type === 'task_complete' && payload.turn_id === turn.id) {
      if (turn.matchedPrompt && payload.error == null && payload.last_agent_message === checkpoint.answer)
        return true
      turn = undefined
    }
    else if (record.type === 'event_msg' && payload.type === 'turn_aborted' && (payload.turn_id == null || payload.turn_id === turn.id)) {
      turn = undefined
    }
  }
  return false
}

/** Wait for Codex to write the attachment turn before the test stops the Worker. */
export async function waitForCodexPDFCheckpoint(codexHome: string, checkpoint: CodexPDFCheckpoint): Promise<void> {
  const { sessionId } = checkpoint
  if (!isAbsolute(codexHome) || !/^[\da-f]{8}(?:-[\da-f]{4}){3}-[\da-f]{12}$/i.test(sessionId))
    throw new Error('The Codex checkpoint requires an absolute profile directory and a native session ID.')
  const runDir = getGlobalState().tmpDir
  assertPrivateNativePath(codexHome, runDir)
  await retryUntilPass(() => {
    const paths = globSync(`sessions/*/*/*/rollout-*-${sessionId}.jsonl`, { cwd: codexHome })
    if (paths.length !== 1)
      throw new Error(`Expected one Codex rollout for session ${sessionId}, found ${paths.length}.`)
    const path = join(codexHome, paths[0]!)
    assertPrivateNativePath(path, codexHome)
    if (!hasCodexPDFCheckpoint(readFileSync(path, 'utf8'), checkpoint))
      throw new Error('The Codex rollout does not contain the completed PDF turn.')
  })
}
