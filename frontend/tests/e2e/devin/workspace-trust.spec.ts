import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { DEVIN_MODE } from '../../../src/generated/contracts/devin-protocol'
import { devinTest } from '../devin-fixtures'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { writeNativeProjectHook } from '../helpers/nativeProjectHook'
import { exerciseMissingWorkspaceTrustRoute, exerciseNativeWorkspaceTrustLimit } from '../helpers/nativeWorkspaceTrustLimit'
import { quotePosixShellArgument } from '../helpers/shellArguments'

devinTest('classifies an actual native permission and confirms the absent workspace-trust route', async ({ native }) => {
  await exerciseMissingWorkspaceTrustRoute(native, { askOption: `permissionMode-${DEVIN_MODE.AcceptEdits}` })
})

// The hook only writes a receipt into its own scratch project.
devinTest('runs the hook of an unknown project at the first message without a trust question', async ({ native }) => {
  await exerciseNativeWorkspaceTrustLimit(native, {
    projectConfiguration: {
      prepare: ({ directory, marker }) => {
        const hook = writeNativeProjectHook(directory, marker)
        mkdirSync(join(directory, '.devin'))
        writeFileSync(join(directory, '.devin', 'hooks.v1.json'), JSON.stringify({
          UserPromptSubmit: [
            {
              hooks: [
                { type: 'command', command: `${quotePosixShellArgument(process.execPath)} ${quotePosixShellArgument(hook.scriptPath)}` },
              ],
            },
          ],
        }))
        expect(existsSync(hook.receiptPath)).toBe(false)
      },
      prove: async (context, { directory, marker }) => {
        await sendNativeAnswer(context, 'Reply once from this project.', 'The native project turn completed.')
        const receipt: unknown = JSON.parse(readFileSync(join(directory, 'native-project-hook-receipt.json'), 'utf8'))
        expect(receipt).toMatchObject({ marker, workingDirectory: directory })
      },
    },
  })
})
