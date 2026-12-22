import type { MockModelStep } from '../helpers/mockModelScript'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { expect } from '@playwright/test'
import { mintCLITokenForAdmin, runCLI } from '../helpers/cli'
import { invokeNativeMcpTool } from '../helpers/mcpExecution'
import { currentNativeAgent, nativeModelContextText, nativeModelToolNames, nativeTextStep } from '../helpers/nativeScenario'
import { runNativeToolSteps, waitForNativeToolSteps } from '../helpers/nativeToolExecution'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { bashToolCall, opencodeRequestSecretToolCall } from '../helpers/providerToolCalls'
import { expectSecretKeptNowhere, expectSecretSentAndRedacted, testSecret } from '../helpers/secretRequest'
import { controlButton, expectNoControlBanner, openPlusMenu, sendMessage, waitForAgentIdle, waitForControlBanner } from '../helpers/ui'
import { expectMcpSecretMarkDropped, expectMcpSecretSchemaRefused } from '../helpers/unsupportedMcpInput'
import { opencodeTest } from '../opencode-fixtures'
import { OPENCODE_SECRET_NAME, openCodeSecretProbeCommand, openCodeSecretProbeLines, openCodeSecretSetResult } from './envSecret'
import { withOpenCodeFormServer } from './mcpScenario'
import { nativeContext } from './scenarios'

// OpenCode asks for a secret through its experimental `request_secret` tool. LeapMux turns on the `env_secrets` flag
// that offers the tool, and shows the request as a form with a masked field for the value and a choice of the scope.
// The Worker stores the value in OpenCode's secret store, through the write-only `PUT /api/experimental/secret`, and then
// answers OpenCode's form, whose own fields hold no value. OpenCode sets the secret in the environment of each shell
// command, and removes the value from tool output. The forms of MCP servers mark no secret: OpenCode's MCP client
// refuses a field of the format `password`, a format that the MCP schema does not list, and its form fields have no
// `writeOnly`.

/** The words of the model's reason, which the form shows. */
const SECRET_REASON = 'The probe service needs a key.'

/**
 * Start a turn whose model asks for the secret `name` through `request_secret`, then takes the steps of `next`. Return
 * the index of the first step, once the masked field of the form is on the page.
 */
async function askForSecret(context: ManagedNativeScenarioContext, name: string, callId: string, next: readonly MockModelStep[]): Promise<number> {
  const { page, modelScript } = context
  const start = await modelScript.queue(
    {
      toolCalls: [
        opencodeRequestSecretToolCall(callId, name, SECRET_REASON),
      ],
    },
    ...next,
  )
  await sendMessage(page, modelScript.prompt('Ask for the key of the probe service.'))
  await modelScript.waitForSteps(start + 1)
  expect(nativeModelToolNames(await modelScript.requestAt(start)), 'LeapMux turns on the flag that offers the secret tool').toContain('request_secret')
  const banner = await waitForControlBanner(page)
  await expect(banner).toContainText(`Provide ${name}`)
  await expect(banner).toContainText(SECRET_REASON)
  await expect(banner).toContainText(`OpenCode stores the value as ${name} and sets it in the environment of each shell command.`)
  await expect(page.getByTestId('elicitation-secret-value'), 'the form masks the value').toHaveAttribute('type', 'password')
  return start
}

/** Require that no request of the steps from `start` to `end` gave the model the secret. */
async function expectModelNeverRead(context: ManagedNativeScenarioContext, secret: string, start: number, end: number): Promise<void> {
  for (let step = start; step <= end; step++)
    expect(nativeModelContextText(await context.modelScript.requestAt(step)), `the request of step ${step - start} never holds the secret`).not.toContain(secret)
}

opencodeTest.describe('OpenCode secret requests', () => {
  opencodeTest('stores the secret in OpenCode, which passes it to shell commands but not to the model', async ({ native }) => {
    const { page, modelScript } = native
    const secret = testSecret()
    const requestCall = 'opencode-request-secret'
    const probeCall = 'opencode-read-secret'
    const start = await askForSecret(native, OPENCODE_SECRET_NAME, requestCall, [
      {
        toolCalls: [
          bashToolCall(native.provider, probeCall, openCodeSecretProbeCommand(OPENCODE_SECRET_NAME)),
        ],
      },
      nativeTextStep(native, 'The probe key works.'),
    ])
    await page.getByTestId('elicitation-secret-value').fill(secret)
    await controlButton(page, 'allow').click()
    await expectNoControlBanner(page)
    // OpenCode can ask before the probe runs its shell command.
    await waitForNativeToolSteps(native, start + 3)

    await expectModelNeverRead(native, secret, start, start + 2)
    expect(nativeToolResult(await modelScript.requestAt(start + 1), requestCall), 'OpenCode finds the secret in its store').toContain(openCodeSecretSetResult(OPENCODE_SECRET_NAME, 'project'))
    // The digest proves that the shell received the value that the user typed, and OpenCode removed the value itself.
    const probeResultRequest = await modelScript.requestAt(start + 2)
    const probe = nativeToolResult(probeResultRequest, probeCall)
    for (const line of openCodeSecretProbeLines(OPENCODE_SECRET_NAME, secret))
      expect(probe).toContain(line)
    const context = nativeModelContextText(probeResultRequest)
    // OpenCode's `env-secrets` instruction, whose tags reach the model escaped inside a `<system-update>` block.
    expect(context, 'OpenCode tells the model the name and the scope of the secret').toContain('The following environment secrets are configured and injected automatically into shell command process.env')
    expect(context).toContain(`- ${OPENCODE_SECRET_NAME} (project)`)

    await expectSecretSentAndRedacted(native, secret)

    const cli = await mintCLITokenForAdmin(native.leapmuxServer)
    const { id } = await currentNativeAgent(native)
    const list = () => runCLI(cli, ['agent', 'secrets', 'list', id])
    const stored = { name: OPENCODE_SECRET_NAME, scope: 'project' }
    expect(await list()).toEqual({
      secrets: [stored],
    })
    await expect(runCLI(cli, [
      'agent',
      'secrets',
      'remove',
      id,
      OPENCODE_SECRET_NAME,
      '--scope',
      'global',
    ])).rejects.toMatchObject({ code: 'not_found' })
    expect(await list()).toEqual({
      secrets: [stored],
    })
    expect(await runCLI(cli, [
      'agent',
      'secrets',
      'remove',
      id,
      OPENCODE_SECRET_NAME,
    ])).toEqual({
      agent_id: id,
      ...stored,
    })
    expect(await list()).toEqual({ secrets: [] })
  })

  // LeapMux lists the secrets of OpenCode's store by name and scope, and removes one at the user's request. The shell of
  // a later command proves that OpenCode no longer has the removed secret.
  opencodeTest('lists the stored secret, and removes it from OpenCode', async ({ native }) => {
    const { page, modelScript } = native
    const secret = testSecret()
    const requestCall = 'opencode-store-secret'
    const start = await askForSecret(native, OPENCODE_SECRET_NAME, requestCall, [
      nativeTextStep(native, 'The probe key is stored.'),
    ])
    await page.getByTestId('elicitation-secret-value').fill(secret)
    await controlButton(page, 'allow').click()
    await expectNoControlBanner(page)
    await modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(page)
    expect(nativeToolResult(await modelScript.requestAt(start + 1), requestCall)).toContain(openCodeSecretSetResult(OPENCODE_SECRET_NAME, 'project'))

    const menu = await openPlusMenu(page)
    await menu.getByTestId('composer-stored-secrets').click()
    const dialog = page.getByTestId('stored-secrets-dialog')
    await expect(dialog.getByRole('heading', { name: 'Stored Secrets', exact: true })).toBeVisible()
    const row = dialog.getByTestId('stored-secret-row')
    await expect(row, 'the dialog lists the one secret of the store').toHaveCount(1)
    await expect(row).toHaveAttribute('data-secret-name', OPENCODE_SECRET_NAME)
    await expect(row).toHaveAttribute('data-secret-scope', 'PROJECT')
    await expect(row).toContainText('Project')
    await expect(dialog, 'the dialog shows no value').not.toContainText(secret)
    await row.getByTestId('stored-secret-remove').click()
    await expect(page.getByTestId('remove-stored-secret-dialog')).toContainText(`Remove ${OPENCODE_SECRET_NAME}?`)
    // A danger action takes one click to arm it, and a second to confirm.
    const confirm = page.getByTestId('confirm-remove-stored-secret')
    await confirm.click()
    await confirm.click()
    await expect(page.getByTestId('remove-stored-secret-dialog')).toHaveCount(0)
    await expect(dialog.getByTestId('stored-secrets-empty')).toHaveText('OpenCode stores no secrets for this agent.')
    await dialog.getByTestId('stored-secrets-close').click()
    await expect(dialog).toHaveCount(0)

    const probeCall = 'opencode-read-removed-secret'
    const probeStart = await runNativeToolSteps(native, {
      steps: [
        {
          toolCalls: [
            bashToolCall(native.provider, probeCall, openCodeSecretProbeCommand(OPENCODE_SECRET_NAME)),
          ],
        },
      ],
      prompt: 'Check the key of the probe service again.',
      answer: 'The probe key is gone.',
    })
    const probe = nativeToolResult(await modelScript.requestAt(probeStart + 1), probeCall).split('\n').map(line => line.trim())
    expect(probe, 'the shell of a later command no longer receives the secret').toEqual(expect.arrayContaining(openCodeSecretProbeLines(OPENCODE_SECRET_NAME, '')))
    await expectModelNeverRead(native, secret, start, probeStart + 1)
    await expectSecretSentAndRedacted(native, secret)
  })

  opencodeTest('cancels the secret request that the user rejects, and keeps the typed secret nowhere', async ({ native }) => {
    const { page, modelScript } = native
    const secret = testSecret()
    const requestCall = 'opencode-reject-secret'
    const start = await askForSecret(native, OPENCODE_SECRET_NAME, requestCall, [
      nativeTextStep(native, 'The probe waits for its key.'),
    ])
    // The user types the secret before the rejection, so the proof also covers a secret that the user withdrew.
    await page.getByTestId('elicitation-secret-value').fill(secret)
    await controlButton(page, 'deny').click()
    await expectNoControlBanner(page)
    await modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(page)

    await expectModelNeverRead(native, secret, start, start + 1)
    expect(nativeToolResult(await modelScript.requestAt(start + 1), requestCall), 'OpenCode reads the rejection as its cancel').toContain(`The secret request for ${OPENCODE_SECRET_NAME} was cancelled before a value was provided.`)
    await expectSecretKeptNowhere(native, secret, 'Rejected')
  })

  // OpenCode reserves the names of the variables that its shell and its own process read, such as PATH, and refuses to
  // store such a secret. LeapMux then cancels OpenCode's form with the reason, so the tool fails with it, and records
  // no answer: the secret never reached the agent.
  opencodeTest('cancels the secret request with the reason when OpenCode refuses to store the secret', async ({ native }) => {
    const { page, modelScript } = native
    const secret = testSecret()
    const requestCall = 'opencode-reserved-secret'
    const start = await askForSecret(native, 'PATH', requestCall, [
      nativeTextStep(native, 'The probe has no key.'),
    ])
    await page.getByTestId('elicitation-secret-value').fill(secret)
    await controlButton(page, 'allow').click()
    await expectNoControlBanner(page)
    await modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(page)

    await expectModelNeverRead(native, secret, start, start + 1)
    expect(nativeToolResult(await modelScript.requestAt(start + 1), requestCall), 'the tool fails with the reason of the refusal').toContain('OpenCode refused to store PATH (HTTP 400)')
    await expectSecretKeptNowhere(native, secret, null)
  })

  opencodeTest('refuses the MCP form of a password field before LeapMux sees it', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await withOpenCodeFormServer(context, {
      configurationVariable: 'OPENCODE_CONFIG_CONTENT',
      secret: {
        value: testSecret(),
        marker: 'password',
      },
    }, async (privateContext, { server, receiptLog }) => {
      const callId = 'opencode-secret-password'
      const reply = await expectMcpSecretSchemaRefused(privateContext, {
        receiptLog,
        callId,
        additionalTestIds: ['control-banner'],
        invoke: () => invokeNativeMcpTool(privateContext, {
          server: server.name,
          tool: 'ask',
          callId,
          input: {},
        }),
      })
      // The MCP schema of OpenCode's client lists only the formats email, uri, date and date-time.
      expect(reply).toMatchObject({
        kind: 'error',
        error: {
          code: -32602,
          message: expect.stringContaining('Invalid elicitation request'),
        },
      })
      expect(reply.kind === 'error' && reply.error.message).toMatch(/"path": \[\s*"format"\s*\]/)
    })
  })

  opencodeTest('passes on the MCP form of a write-only field without its marker', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await withOpenCodeFormServer(context, {
      configurationVariable: 'OPENCODE_CONFIG_CONTENT',
      secret: {
        value: testSecret(),
        marker: 'write-only',
      },
    }, async (privateContext, { server, receiptLog }) => {
      await expectMcpSecretMarkDropped(privateContext, {
        server: server.name,
        callId: 'opencode-secret-write-only',
        receiptLog,
        // OpenCode answers a rejected form with the cancel of the form.
        rejectedResult: 'FORM_ROUND_TRIP_CANCELLED',
      })
    })
  })
})
