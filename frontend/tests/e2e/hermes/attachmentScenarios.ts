import type { AttachmentKind } from '../../../src/generated/contracts/attachment-media'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { basename } from 'node:path'
import { expect } from '@playwright/test'
import { expectAttachmentOutcome, sendWithAttachment } from '../helpers/attachments'
import { assertPrivateNativePath } from '../helpers/nativePrivatePath'
import { runNativeToolTurn } from '../helpers/nativeToolExecution'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { bashToolCall } from '../helpers/providerToolCalls'
import { getGlobalState } from '../helpers/server'
import { expectUserMessage } from '../helpers/ui'

/** The words with which Hermes states where it stored a file that it does not put into the prompt. */
const SAVED_PATH = 'available on disk at `?([^`\\n]+?)`?\\. '

/**
 * Prove that the agent can use every byte of a file that Hermes keeps on the disk.
 *
 * Hermes gives the model the path of the stored copy. The scripted model runs a command that calculates the digest of
 * that copy, so the result proves the bytes that the tool of the agent read.
 */
export async function exerciseStoredAttachment(context: ManagedNativeScenarioContext, kind: Exclude<AttachmentKind, 'image'>, fileName: string): Promise<void> {
  const sourcePath = await expectAttachmentOutcome(context.page, kind, { supported: true, fileName })
  const source = readFileSync(sourcePath)
  const callId = `hermes-attachment-${kind}`
  const script = 'const c=require("node:crypto"),f=require("node:fs");process.stdout.write("SHA256:"+c.createHash("sha256").update(f.readFileSync(process.argv[1])).digest("hex"))'
  const { resultRequest } = await runNativeToolTurn(context, {
    toolCalls: [
      bashToolCall(context.provider, callId, `node -e '${script}' "{{savedPath}}"`),
    ],
    captures: { savedPath: SAVED_PATH },
    prompt: 'Calculate the digest of the attached file.',
    answer: 'The tool read the attached file.',
    send: sendWithAttachment,
  })
  expect(nativeToolResult(resultRequest, callId)).toContain(`SHA256:${createHash('sha256').update(source).digest('hex')}`)
  const savedPath = new RegExp(SAVED_PATH).exec(JSON.stringify(resultRequest.body))?.[1]
  if (!savedPath)
    throw new Error('The native request states no stored path of the attachment.')
  assertPrivateNativePath(savedPath, getGlobalState().tmpDir)
  expect(basename(savedPath)).toContain(fileName.slice(0, fileName.lastIndexOf('.')))
  expect(readFileSync(savedPath)).toEqual(source)
  await context.page.reload()
  await expectUserMessage(context.page, fileName)
}
