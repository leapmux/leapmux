import type { Locator, Page } from '@playwright/test'
import type { MockModelRequestRecord } from './mockModelScript'
import type { ManagedNativeScenarioContext } from './nativeScenario'
import { expect } from '@playwright/test'
import { elicitationFieldKey } from '../../../src/components/chat/controls/elicitationForm'
import { accountStorageKey, PREFIX_CONTROL_STATE, storageAccountFor } from '../../../src/lib/browserStorage'
import { isObject, pickObject } from '../../../src/lib/jsonPick'
import { MCP_FORM_SERVER_NAME, MCP_SECRET_FIELD, MCP_SECRET_FIELD_TITLE } from './mcpFormServer'
import { readMcpServerReceipt } from './mcpServerReceipt'
import { nativeModelContextText, nativeTextStep, nativeToolOutcome } from './nativeScenario'
import { mcpToolCall } from './providerToolCalls'
import { expectSecretSentAndRedacted } from './secretRequest'
import { waitForStoredEntry } from './storage'
import { controlActions, messageBubbles, sendMessage, waitForAgentIdle } from './ui'

/** Fill the disposable MCP server's form with values that expose false and zero. */
export async function fillMcpProbeForm(page: Page): Promise<Locator> {
  const form = page.getByTestId('elicitation-form').filter({ visible: true })
  await expect(form).toBeVisible()
  await form.getByLabel('Count *').fill('0')
  await form.getByRole('button', { name: 'Enabled *', exact: true }).click()
  await page.getByRole('menuitemradio', { name: 'No', exact: true }).click()
  await form.getByRole('button', { name: 'Color *', exact: true }).click()
  await page.getByRole('menuitemradio', { name: 'Blue', exact: true }).click()
  return form
}

/**
 * The answers that `fillMcpProbeForm` gives, as the saved control answer stores them.
 * Each value is the JSON text of the field value: the count 0, the boolean false, and the color constant "b" (Blue).
 */
const MCP_PROBE_FORM_CHOICES: Readonly<Record<string, string>> = {
  [elicitationFieldKey('count')]: '0',
  [elicitationFieldKey('enabled')]: 'false',
  [elicitationFieldKey('color')]: '"b"',
}

/** Whether a saved control answer holds every answer that `fillMcpProbeForm` gives. */
export function mcpProbeFormDraftSaved(record: unknown): boolean {
  const choices = isObject(record)
    ? pickObject(record, 'choices')
    : null
  return choices !== null && Object.entries(MCP_PROBE_FORM_CHOICES).every(([key, value]) => choices[key] === value)
}

/**
 * Wait until the answers of `fillMcpProbeForm` reach durable browser storage.
 * Call it before a `page.reload()` that must restore the form.
 *
 * The page saves each answer through a write queue. The last click of the fill returns before the queue commits its row.
 * A reload that overtakes the commit loses that answer, and the form restores without it. So the wait polls the stored
 * rows through `waitForStoredEntry`. The caller lacks the agent ID, so the wait reads every control answer row of the
 * account.
 */
export async function waitForMcpProbeFormDraft(page: Page, hubUrl: string, userId: string): Promise<void> {
  const account = storageAccountFor(new URL(hubUrl).origin, userId)
  await waitForStoredEntry(page, accountStorageKey(account, PREFIX_CONTROL_STATE), mcpProbeFormDraftSaved, 'the probe form answers must be persisted before the reload')
}

/** Require the answers of `fillMcpProbeForm` in the form that the page restored after a reload. */
export async function expectMcpProbeFormRestored(form: Locator): Promise<void> {
  await expect(form.getByLabel('Count *')).toHaveValue('0')
  await expect(form.getByRole('button', { name: 'Enabled *', exact: true })).toHaveText('No')
  await expect(form.getByRole('button', { name: 'Color *', exact: true })).toHaveText('Blue')
}

/** What one round trip of the probe form runs. */
export interface McpProbeFormRoundTrip {
  /** The ID of the native call of the `ask` tool. */
  callId: string
  /** The name under which the agent's configuration registers the probe form server. The default is `MCP_FORM_SERVER_NAME`. */
  server?: string
  /** Answer the permission request of the MCP tool, for a provider that asks before the tool runs. */
  approveTool?: () => Promise<void>
  /** Reload the page after the fill, and require the restored answers before the submit. */
  reloadBeforeSubmit: boolean
  /** The form to fill in place of the probe settings, such as the secret form. */
  form?: McpProbeFormSurface
}

/** How a round trip fills one form, and how it requires the answers after a reload. */
export interface McpProbeFormSurface {
  /** Fill the visible form, and return its locator. */
  fill: (page: Page) => Promise<Locator>
  /**
   * Wait for the answers in durable storage, and require them in the form after a reload. A form without it cannot
   * reload before the submit: the browser keeps a secret in memory only, so no reload restores it.
   */
  restore?: {
    waitForDraft: (page: Page, hubUrl: string, userId: string) => Promise<void>
    expectRestored: (form: Locator) => Promise<void>
  }
}

/** The probe settings: the form of the probe server without the secret option. */
const MCP_PROBE_SETTINGS_SURFACE: McpProbeFormSurface = {
  fill: fillMcpProbeForm,
  restore: { waitForDraft: waitForMcpProbeFormDraft, expectRestored: expectMcpProbeFormRestored },
}

/**
 * Round-trip the form of the probe server through the browser, and return the model request that holds the result:
 *
 * - Call the `ask` tool of the probe form server.
 * - Answer its form with values that expose false and zero.
 * - Require the accepted answers in the tool result that the model reads.
 *
 * The probe server returns `FORM_ROUND_TRIP_OK` only for the exact answers of `fillMcpProbeForm`.
 */
export async function exerciseMcpProbeFormRoundTrip(
  context: Pick<ManagedNativeScenarioContext, 'page' | 'modelScript' | 'provider' | 'textStep' | 'readToolResult' | 'leapmuxServer'>,
  options: McpProbeFormRoundTrip,
): Promise<MockModelRequestRecord> {
  const { page, modelScript } = context
  const server = options.server ?? MCP_FORM_SERVER_NAME
  const surface = options.form ?? MCP_PROBE_SETTINGS_SURFACE
  const userId = context.leapmuxServer.adminUserId
  if (options.reloadBeforeSubmit && !surface.restore)
    throw new Error('This form restores no answers after a reload, so it cannot reload before the submit.')
  if (options.reloadBeforeSubmit && !userId)
    throw new Error('A reload of the probe form needs the account that saves its answers.')
  const start = await modelScript.queue(
    {
      toolCalls: [
        mcpToolCall(context.provider, options.callId, { server, tool: 'ask', input: {} }),
      ],
    },
    nativeTextStep(context, 'The MCP probe form completed.'),
  )
  await sendMessage(page, modelScript.prompt(`Call the ${server} ask tool exactly once.`))
  await modelScript.waitForSteps(start + 1)
  await options.approveTool?.()
  const form = await surface.fill(page)
  if (options.reloadBeforeSubmit && surface.restore && userId) {
    // The page saves the last answer through a write queue. A reload that overtakes the write drops that answer.
    await surface.restore.waitForDraft(page, context.leapmuxServer.hubUrl, userId)
    await page.reload()
    await surface.restore.expectRestored(form)
  }
  await controlActions(page).getByRole('button', { name: 'Approve', exact: true }).click()
  await modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(page)
  const request = await modelScript.requestAt(start + 1)
  expect((await nativeToolOutcome(context, request, options.callId)).text, 'the model reads the accepted answers of the form').toContain('FORM_ROUND_TRIP_OK')
  await expect(messageBubbles(page).filter({ hasText: 'FORM_ROUND_TRIP_OK' }).first()).toBeVisible()
  await expect(form).toHaveCount(0)
  return request
}

/**
 * Fill the secret form of the probe server (`writeMcpFormServer` with `secret`) with `secret`, after LeapMux shows its
 * field masked.
 */
export async function fillMcpSecretForm(page: Page, secret: string): Promise<Locator> {
  const form = page.getByTestId('elicitation-form').filter({ visible: true })
  await expect(form).toBeVisible()
  const field = form.getByTestId(`elicitation-secret-${MCP_SECRET_FIELD}`)
  await expect(field, 'LeapMux masks the secret field').toHaveAttribute('type', 'password')
  await expect(field).toHaveAccessibleName(`${MCP_SECRET_FIELD_TITLE} *`)
  await field.fill(secret)
  return form
}

/** What one round trip of the secret form runs. */
export interface McpSecretFormRoundTrip {
  /** The ID of the native call of the `ask` tool. */
  callId: string
  /** The secret that the server of the run expects (`McpSecretForm.value`). */
  secret: string
  /** The receipt of the probe server, which records the answer that the server received. */
  receiptLog: string
  /** The name under which the agent's configuration registers the probe form server. The default is `MCP_FORM_SERVER_NAME`. */
  server?: string
  /** Answer the permission request of the MCP tool, for a provider that asks before the tool runs. */
  approveTool?: () => Promise<void>
}

/**
 * Round-trip the secret form of the probe server through the browser, and return the model request that holds the
 * result:
 *
 * - Call the `ask` tool of a probe form server that asks for the secret form.
 * - Require the masked field, type the secret, and approve the form.
 * - Require the accepted answer in the tool result that the model reads, and the exact secret in the one answer that
 *   the server received.
 * - Require that the model never reads the secret, and that LeapMux shows and stores it nowhere
 *   (`expectSecretSentAndRedacted`).
 */
export async function exerciseMcpSecretFormRoundTrip(
  context: Pick<ManagedNativeScenarioContext, 'page' | 'modelScript' | 'provider' | 'textStep' | 'readToolResult' | 'leapmuxServer'>,
  options: McpSecretFormRoundTrip,
): Promise<MockModelRequestRecord> {
  const request = await exerciseMcpProbeFormRoundTrip(context, {
    callId: options.callId,
    ...(options.server
      ? { server: options.server }
      : {}),
    ...(options.approveTool
      ? { approveTool: options.approveTool }
      : {}),
    reloadBeforeSubmit: false,
    form: {
      fill: page => fillMcpSecretForm(page, options.secret),
    },
  })
  expect(readMcpServerReceipt(options.receiptLog).elicitationReplies.map(reply => reply.kind === 'result'
    ? reply.result
    : reply), 'the server receives the secret once').toEqual([
    {
      action: 'accept',
      content: { [MCP_SECRET_FIELD]: options.secret },
    },
  ])
  expect(nativeModelContextText(request), 'the model never reads the secret').not.toContain(options.secret)
  await expectSecretSentAndRedacted(context, options.secret)
  return request
}
