import type { Locator, Page } from '@playwright/test'
import type { ModelScript } from './modelScriptFixture'
import type { ManagedNativeScenarioContext } from './nativeScenario'
import type { ControlRequest } from '~/stores/control.store'
import { readFileSync } from 'node:fs'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createComponent } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useControlResponseHandling } from '~/components/chat/controlResponseHandling'
import { createControlAnswerState } from '~/components/chat/controls/types'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { accountStorageKey, flushStorageWrites, hydrateStorageAccount, localStorageLoad, PREFIX_CONTROL_STATE, resetBrowserStorageForTests, setStorageAccount, storageAccountFor } from '~/lib/browserStorage'
import { afterLineIndent } from '~/lib/regexp'
import { requestInstanceId } from '~/stores/control.store'
import { ControlRequestContent } from '~/test-support/controlRequestBanner'
import { testControlRequest } from '~/test-support/controlRequests'
import { collectE2EFiles } from '~/test-support/e2eFiles'
import { fakeLocator } from '~/test-support/fakeLocator'
import { useTestStorage } from '~/test-support/persistentStorage'
import { frontendRoot, posixRelative } from '~/test-support/sourceTree'
import { TEST_USER_ID } from '~/test-support/testAccount'
import { exerciseMcpProbeFormRoundTrip, exerciseMcpSecretFormRoundTrip, mcpProbeFormDraftSaved } from './mcpProbeForm'
import { nativeToolResult } from './nativeToolResult'

/** The browser and model steps of a round trip, in order. */
const trip = vi.hoisted(() => ({
  events: [] as string[],
  body: 'FORM_ROUND_TRIP_OK',
  resultCallId: 'probe-call',
  queuedToolCalls: [] as string[],
  /** The answers that the receipt of the secret form records. */
  secretReplies: [] as unknown[],
}))

// The hub the fake context reports, and the storage account the app composes
// for the test user on it: the hub origin and the user id, not the bare id.
const HUB_URL = 'http://hub.test'
const TEST_ACCOUNT = storageAccountFor(new URL(HUB_URL).origin, TEST_USER_ID)
vi.mock('./ui', async importOriginal => ({
  ...await importOriginal<typeof import('./ui')>(),
  sendMessage: async (_page: unknown, text: string) => { trip.events.push(`send ${text}`) },
  waitForAgentIdle: async () => { trip.events.push('idle') },
  messageBubbles: () => ({
    filter: () => ({
      first: () => assertingLocator('result bubble'),
    }),
  }),
}))
vi.mock('./mcpServerReceipt', async importOriginal => ({
  ...await importOriginal<typeof import('./mcpServerReceipt')>(),
  readMcpServerReceipt: (path: string) => {
    trip.events.push(`receipt ${path}`)
    return { elicitationReplies: trip.secretReplies }
  },
}))
vi.mock('./secretRequest', () => ({
  expectSecretSentAndRedacted: async (_context: unknown, secret: string) => { trip.events.push(`secret proof ${secret}`) },
}))
vi.mock('./providerToolCalls', () => ({
  mcpToolCall: (_provider: unknown, id: string, request: { server: string, tool: string }) => ({ id, name: `${request.server}.${request.tool}`, arguments: {} }),
}))

// The saved control answer is on the asynchronous storage tier, which keeps no
// in-memory mirror, so the round trips below need a database.
useTestStorage()

// `useTestStorage` points the namespace at the TEST hub account. This file
// models the app on `HUB_URL`, which stores under the (hub, user) account, so
// the hook below replaces it through the production seam --
// `setStorageAccountForTests` composes only under the one TEST hub. Registered
// after the helper's, so it runs after.
beforeEach(async () => {
  await hydrateStorageAccount(TEST_ACCOUNT)
  setStorageAccount(TEST_ACCOUNT)
})

/**
 * Each test of `source` that reloads the page after `fillMcpProbeForm` with no
 * `waitForMcpProbeFormDraft` between the two.
 *
 * The scan splits the file at each test declaration, so a fill in one test and a
 * reload in the next never pair up. It reads the code alone: a comment that
 * mentions a reload, as the guide of `waitForMcpProbeFormDraft` does, is no reload.
 * It removes each block comment and each line that holds only a line comment. A
 * line comment after code stays, because `//` also occurs inside a string.
 */
function testsThatReloadBeforeTheDraftLands(source: string): number {
  const code = source.replace(/\/\*[\s\S]*?\*\//g, '').replace(afterLineIndent(/\/\/.*$/g), '')
  let count = 0
  for (const body of code.split(afterLineIndent(/\w*[Tt]est(?:\.\w+)?\(/))) {
    for (const fill of body.matchAll(/\bfillMcpProbeForm\(/g)) {
      const afterFill = body.slice(fill.index)
      const reload = afterFill.search(/\bpage\.reload\(/)
      if (reload !== -1 && !afterFill.slice(0, reload).includes('waitForMcpProbeFormDraft('))
        count++
    }
  }
  return count
}

describe('every E2E file that reloads after fillMcpProbeForm', () => {
  // The specs and the shared scenarios both fill the form, so the scan reads every E2E source that is not a unit test.
  const sources = collectE2EFiles().filter(file => file.endsWith('.ts') && !file.endsWith('.test.ts'))

  it('finds the files that fill the probe form, including the round trip scenario', () => {
    const fillers = sources.filter(file => readFileSync(file, 'utf8').includes('fillMcpProbeForm('))
    expect(fillers.map(file => posixRelative(frontendRoot, file))).toContain('tests/e2e/helpers/mcpProbeForm.ts')
  })

  it('waits for the form draft to reach durable storage first', () => {
    const offenders = sources
      .filter(file => testsThatReloadBeforeTheDraftLands(readFileSync(file, 'utf8')) > 0)
      .map(file => posixRelative(frontendRoot, file))
    expect(offenders).toEqual([])
  })
})

describe('testsThatReloadBeforeTheDraftLands', () => {
  const fill = '  const form = await fillMcpProbeForm(page)\n'
  const wait = '  await waitForMcpProbeFormDraft(page, userId)\n'
  const reload = '  await page.reload()\n'

  it('flags a reload that follows the fill directly', () => {
    expect(testsThatReloadBeforeTheDraftLands(`test('a', async () => {\n${fill}${reload}})\n`)).toBe(1)
  })

  it('accepts a reload that follows the wait', () => {
    expect(testsThatReloadBeforeTheDraftLands(`test('a', async () => {\n${fill}${wait}${reload}})\n`)).toBe(0)
  })

  it('accepts a test that never reloads', () => {
    expect(testsThatReloadBeforeTheDraftLands(`test('a', async () => {\n${fill}})\n`)).toBe(0)
  })

  it('does not pair a fill with the reload of the next test', () => {
    const source = `gooseTest('a', async () => {\n${fill}})\ngooseTest('b', async () => {\n${reload}})\n`
    expect(testsThatReloadBeforeTheDraftLands(source)).toBe(0)
  })

  it('ignores a reload that only a comment mentions', () => {
    const comments = '  /** Call it before a `page.reload()`. */\n  // await page.reload()\n'
    expect(testsThatReloadBeforeTheDraftLands(`test('a', async () => {\n${fill}${comments}${wait}${reload}})\n`)).toBe(0)
  })

  it('counts each test that reloads early', () => {
    const source = `test('a', async () => {\n${fill}${reload}})\ntest('b', async () => {\n${fill}${wait}${reload}})\ntest('c', async () => {\n${fill}${reload}})\n`
    expect(testsThatReloadBeforeTheDraftLands(source)).toBe(2)
  })
})

describe('mcpProbeFormDraftSaved', () => {
  const saved: Record<string, string> = { 'elicitation:"count"': '0', 'elicitation:"enabled"': 'false', 'elicitation:"color"': '"b"' }

  it('accepts a record that holds the three answers', () => {
    expect(mcpProbeFormDraftSaved({ choices: saved })).toBe(true)
  })

  it('accepts a record that also holds an unrelated choice', () => {
    expect(mcpProbeFormDraftSaved({
      choices: { ...saved, 'control-permissions-pill': 'once' },
      currentPage: 0,
    })).toBe(true)
  })

  it.each(['elicitation:"count"', 'elicitation:"enabled"', 'elicitation:"color"'])('rejects a record that lacks %s', (key) => {
    const { [key]: _removed, ...rest } = saved
    expect(mcpProbeFormDraftSaved({ choices: rest })).toBe(false)
  })

  it.each([
    [
      'the count',
      { 'elicitation:"count"': '1' },
    ],
    [
      'the boolean',
      { 'elicitation:"enabled"': 'true' },
    ],
    [
      'the color',
      { 'elicitation:"color"': '"r"' },
    ],
    [
      'the color as bare text',
      { 'elicitation:"color"': 'b' },
    ],
    [
      'the count as a number',
      { 'elicitation:"count"': 0 },
    ],
  ])('rejects a record with a wrong value for %s', (_name, override) => {
    expect(mcpProbeFormDraftSaved({
      choices: {
        ...saved,
        ...override,
      },
    })).toBe(false)
  })

  it.each([
    undefined,
    null,
    0,
    '',
    'choices',
    [],
    {},
    { choices: null },
    { choices: [] },
    { choices: 'x' },
  ])('rejects the non-record %j', (value) => {
    expect(mcpProbeFormDraftSaved(value)).toBe(false)
  })
})

describe('the saved answers of the probe form', () => {
  const schema = {
    type: 'object',
    required: ['count', 'enabled', 'color'],
    properties: {
      count: {
        type: 'integer',
        title: 'Count',
        minimum: 0,
        maximum: 3,
      },
      enabled: { type: 'boolean', title: 'Enabled' },
      color: {
        type: 'string',
        title: 'Color',
        oneOf: [
          { const: 'b', title: 'Blue' },
          { const: 'r', title: 'Red' },
        ],
      },
    },
  }
  const message = 'Choose the probe settings.'
  // An ACP elicitation, with the prompt that the Worker reads from it.
  const request: ControlRequest = testControlRequest({
    requestId: 'probe-form',
    agentId: 'agent-1',
    agentProvider: AgentProvider.DEVIN,
    prompt: {
      kind: 'elicitation',
      elicitation: { mode: 'form', message, schema },
    },
    payload: {
      method: 'elicitation/create',
      params: { mode: 'form', message, requestedSchema: schema },
    },
  })
  const answerKey = `${PREFIX_CONTROL_STATE}${request.agentId}:${requestInstanceId(request)}` as const

  /**
   * Mount the probe form with the persistence hook that the composer runs, and
   * wait for the restore of its saved answers to end.
   */
  async function mountForm() {
    const answerState = createControlAnswerState()
    const view = render(() => {
      useControlResponseHandling({
        agentId: request.agentId,
        controlRequests: [request],
        onSendMessage: vi.fn(),
      }, answerState, () => undefined, vi.fn())
      return createComponent(ControlRequestContent, { request, answerState })
    })
    await vi.waitFor(() => expect(answerState.ready()).toBe(true))
    return view
  }

  function fillCount() {
    fireEvent.input(screen.getByLabelText('Count *'), {
      target: { value: '0' },
    })
  }

  // JSDOM keeps popover children outside its accessibility tree, so the options are found with `hidden`.
  function chooseNo() {
    fireEvent.click(screen.getByRole('button', { name: 'Enabled *' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'No', hidden: true }))
  }

  function chooseBlue() {
    fireEvent.click(screen.getByRole('button', { name: 'Color *' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Blue', hidden: true }))
  }

  it('reads as saved only after the last answer reaches storage', async () => {
    await mountForm()
    fillCount()
    chooseNo()
    await flushStorageWrites()
    expect(mcpProbeFormDraftSaved(await localStorageLoad(answerKey))).toBe(false)

    chooseBlue()
    await flushStorageWrites()
    expect(mcpProbeFormDraftSaved(await localStorageLoad(answerKey))).toBe(true)
  })

  it('restores every answer into a form that mounts after the reload', async () => {
    const first = await mountForm()
    fillCount()
    chooseNo()
    chooseBlue()
    await flushStorageWrites()
    first.unmount()

    await mountForm()
    expect(screen.getByLabelText('Count *')).toHaveValue('0')
    expect(screen.getByRole('button', { name: 'Enabled *' })).toHaveTextContent('No')
    expect(screen.getByRole('button', { name: 'Color *' })).toHaveTextContent('Blue')
  })

  // This test states why `waitForMcpProbeFormDraft` exists. `App` flushes the
  // write queue on `pagehide`, which narrows the window but cannot close it: the
  // flush awaits the database connection before it opens a transaction. A click
  // that an unload follows within one IndexedDB round trip loses its answer,
  // and each earlier answer survives. That is the failure of the ACP form
  // specs: the count and the switch restored, and the color did not.
  // The test simulates the unload with `resetBrowserStorageForTests`, which
  // settles every pending write as failed. It does not run the `pagehide`
  // flush of `App`, so it cannot show whether the page closes this window.
  it('loses only the answer that an unload overtakes before the queue commits it', async () => {
    const first = await mountForm()
    fillCount()
    chooseNo()
    await flushStorageWrites()
    chooseBlue()
    // No await since the click: the write waits in the queue, as it does when
    // the reload starts a few milliseconds after the click.
    resetBrowserStorageForTests()
    await hydrateStorageAccount(TEST_ACCOUNT)
    setStorageAccount(TEST_ACCOUNT)
    first.unmount()

    await mountForm()
    expect(screen.getByLabelText('Count *')).toHaveValue('0')
    expect(screen.getByRole('button', { name: 'Enabled *' })).toHaveTextContent('No')
    expect(screen.getByRole('button', { name: 'Color *' })).toHaveTextContent('Select an option')
    expect(mcpProbeFormDraftSaved(await localStorageLoad(answerKey))).toBe(false)
  })
})

/** A fake locator that records each Playwright check and each click, and passes each check. */
function assertingLocator(name: string, children: Record<string, Locator> = {}): Locator {
  return fakeLocator((check) => {
    trip.events.push(`${name} ${check.expression}`)
    return true
  }, {
    getByLabel: (label: string) => children[label] ?? assertingLocator(`${name} > ${label}`),
    getByRole: (_role: string, options: { name: string }) => children[options.name] ?? assertingLocator(`${name} > ${options.name}`),
    getByTestId: (testId: string) => children[testId] ?? assertingLocator(`${name} > ${testId}`),
    filter: () => assertingLocator(name, children),
    fill: async (value: string) => { trip.events.push(`${name} fill ${value}`) },
    click: async () => { trip.events.push(`${name} click`) },
  })
}

/** The saved answers of `fillMcpProbeForm`: the count 0, the boolean false, and the color constant "b" (Blue). */
const SAVED_FORM_CHOICES = { 'elicitation:"count"': '0', 'elicitation:"enabled"': 'false', 'elicitation:"color"': '"b"' }

describe('exerciseMcpProbeFormRoundTrip', () => {
  beforeEach(() => {
    trip.events = []
    trip.body = 'FORM_ROUND_TRIP_OK'
    trip.resultCallId = 'probe-call'
    trip.queuedToolCalls = []
    trip.secretReplies = [
      {
        id: 'probe-form',
        kind: 'result',
        result: {
          action: 'accept',
          content: { key: 'sk-e2e-unit' },
        },
      },
    ]
  })

  function roundTripContext(adminUserId: string | undefined = TEST_USER_ID): ManagedNativeScenarioContext {
    const form = assertingLocator('form')
    const page = Object.assign({} as Page, {
      getByTestId: (testId: string) => testId === 'elicitation-form'
        ? form
        : assertingLocator(testId),
      getByRole: (_role: string, options: { name: string }) => assertingLocator(`menu ${options.name}`),
      reload: async () => {
        trip.events.push('reload')
        return null
      },
      // The fake storage holds the saved answers of the fill. A key read gets two arguments, and an entry read three.
      evaluate: async (_read: unknown, args: readonly unknown[]) => args.length === 3
        ? {
            v: { choices: SAVED_FORM_CHOICES },
          }
        : [`${accountStorageKey(TEST_ACCOUNT, PREFIX_CONTROL_STATE)}agent-1`],
    })
    const modelScript = {
      prompt: (text: string) => text,
      queue: async (...steps: { toolCalls?: { name: string }[] }[]) => {
        trip.events.push('queue')
        trip.queuedToolCalls = steps.flatMap(step => step.toolCalls ?? []).map(call => call.name)
        return 3
      },
      waitForSteps: async (count: number) => { trip.events.push(`steps ${count}`) },
      requestAt: async (index: number) => ({
        protocol: 'openai-chat-completions',
        path: '/v1/chat/completions',
        stepIndex: index,
        body: {
          messages: [
            { role: 'tool', tool_call_id: trip.resultCallId, content: trip.body },
          ],
        },
      }),
    } as unknown as ModelScript
    return {
      page,
      modelScript,
      provider: AgentProvider.DEVIN,
      providerAgent: { provider: AgentProvider.DEVIN, prefix: 'native-e2e' },
      workspaceId: 'workspace',
      leapmuxServer: {
        hubUrl: HUB_URL,
        adminToken: '',
        workerId: '',
        ...(adminUserId === undefined
          ? {}
          : { adminUserId }),
      },
    }
  }

  it('approves the tool, fills the form, and submits it, and returns the request after the call', async () => {
    const approveTool = async () => {
      trip.events.push('approve tool')
    }
    const request = await exerciseMcpProbeFormRoundTrip(roundTripContext(), { callId: 'probe-call', reloadBeforeSubmit: false, approveTool })
    expect(request.stepIndex).toBe(4)
    expect(trip.events.slice(0, 5)).toEqual([
      'queue',
      'send Call the form_probe ask tool exactly once.',
      'steps 4',
      'approve tool',
      'form to.be.visible',
    ])
    expect(trip.events).toContain('control-actions > Approve click')
    expect(trip.events).not.toContain('reload')
    expect(trip.events.slice(-4)).toEqual([
      'steps 5',
      'idle',
      'result bubble to.be.visible',
      'form to.have.count',
    ])
  })

  it('calls the ask tool of the form_probe server by default', async () => {
    await exerciseMcpProbeFormRoundTrip(roundTripContext(), { callId: 'probe-call', reloadBeforeSubmit: false })
    expect(trip.queuedToolCalls).toEqual(['form_probe.ask'])
  })

  it('calls the ask tool of the server that the option specifies', async () => {
    await exerciseMcpProbeFormRoundTrip(roundTripContext(), { callId: 'probe-call', server: 'input_probe', reloadBeforeSubmit: false })
    expect(trip.queuedToolCalls).toEqual(['input_probe.ask'])
    expect(trip.events).toContain('send Call the input_probe ask tool exactly once.')
    expect(trip.events).not.toContain('send Call the form_probe ask tool exactly once.')
  })

  it('reloads after the answers land, and requires the restored answers before the submit', async () => {
    await exerciseMcpProbeFormRoundTrip(roundTripContext(), { callId: 'probe-call', reloadBeforeSubmit: true })
    const reload = trip.events.indexOf('reload')
    const approve = trip.events.indexOf('control-actions > Approve click')
    expect(reload).toBeGreaterThan(trip.events.indexOf('menu Blue click'))
    expect(trip.events.slice(reload + 1, approve)).toEqual([
      'form > Count * to.have.value',
      'form > Enabled * to.have.text',
      'form > Color * to.have.text',
    ])
  })

  it('refuses a reload without the account that saves the answers, before it queues a step', async () => {
    await expect(exerciseMcpProbeFormRoundTrip(roundTripContext(''), { callId: 'probe-call', reloadBeforeSubmit: true })).rejects.toThrow('needs the account')
    expect(trip.events).toEqual([])
  })

  it('fails when the model does not read the accepted answers', async () => {
    trip.body = 'FORM_ROUND_TRIP_FAILED'
    await expect(exerciseMcpProbeFormRoundTrip(roundTripContext(), { callId: 'probe-call', reloadBeforeSubmit: false })).rejects.toThrow('accepted answers')
  })

  it('fails when the accepted answers are the result of another call', async () => {
    trip.resultCallId = 'another-call'
    await expect(exerciseMcpProbeFormRoundTrip(roundTripContext(), { callId: 'probe-call', reloadBeforeSubmit: false })).rejects.toThrow('0 results for probe-call')
  })

  it('reads the result through the reader of the provider', async () => {
    trip.resultCallId = 'native-probe-call'
    const context = {
      ...roundTripContext(),
      readToolResult: (request: Parameters<typeof nativeToolResult>[0]) => ({
        text: nativeToolResult(request, 'native-probe-call'),
      }),
    }
    const request = await exerciseMcpProbeFormRoundTrip(context, { callId: 'probe-call', reloadBeforeSubmit: false })
    expect(request.stepIndex).toBe(4)
  })

  it('refuses a reload before the submit of a form that restores no answers, before it queues a step', async () => {
    const form = {
      fill: async () => assertingLocator('secret form'),
    }
    await expect(exerciseMcpProbeFormRoundTrip(roundTripContext(), { callId: 'probe-call', reloadBeforeSubmit: true, form })).rejects.toThrow('restores no answers')
    expect(trip.events).toEqual([])
  })

  it('fills the masked secret field, approves the form, and proves the redaction after the call', async () => {
    const approveTool = async () => {
      trip.events.push('approve tool')
    }
    const request = await exerciseMcpSecretFormRoundTrip(roundTripContext(), {
      callId: 'probe-call',
      secret: 'sk-e2e-unit',
      receiptLog: '/run/receipt.json',
      approveTool,
    })
    expect(request.stepIndex).toBe(4)
    expect(trip.events).toEqual([
      'queue',
      'send Call the form_probe ask tool exactly once.',
      'steps 4',
      'approve tool',
      'form to.be.visible',
      'form > elicitation-secret-key to.have.attribute.value',
      'form > elicitation-secret-key to.have.accessible.name',
      'form > elicitation-secret-key fill sk-e2e-unit',
      'control-actions > Approve click',
      'steps 5',
      'idle',
      'result bubble to.be.visible',
      'form to.have.count',
      'receipt /run/receipt.json',
      'secret proof sk-e2e-unit',
    ])
  })

  it.each([
    {
      label: 'another value',
      replies: [
        {
          id: 'probe-form',
          kind: 'result',
          result: {
            action: 'accept',
            content: { key: 'sk-e2e-other' },
          },
        },
      ],
    },
    {
      label: 'the placeholder of the secret',
      replies: [
        {
          id: 'probe-form',
          kind: 'result',
          result: {
            action: 'accept',
            content: { key: '[secret not stored]' },
          },
        },
      ],
    },
    {
      label: 'two answers',
      replies: [
        {
          id: 'probe-form',
          kind: 'result',
          result: {
            action: 'accept',
            content: { key: 'sk-e2e-unit' },
          },
        },
        {
          id: 'probe-form-2',
          kind: 'result',
          result: {
            action: 'accept',
            content: { key: 'sk-e2e-unit' },
          },
        },
      ],
    },
    { label: 'no answer', replies: [] },
  ])('fails when the server receives $label', async ({ replies }) => {
    trip.secretReplies = replies
    await expect(exerciseMcpSecretFormRoundTrip(roundTripContext(), { callId: 'probe-call', secret: 'sk-e2e-unit', receiptLog: '/run/receipt.json' })).rejects.toThrow('receives the secret once')
    expect(trip.events).not.toContain('secret proof sk-e2e-unit')
  })

  it('fails when the model reads the secret', async () => {
    trip.body = 'FORM_ROUND_TRIP_OK sk-e2e-unit'
    await expect(exerciseMcpSecretFormRoundTrip(roundTripContext(), { callId: 'probe-call', secret: 'sk-e2e-unit', receiptLog: '/run/receipt.json' })).rejects.toThrow('never reads the secret')
    expect(trip.events).not.toContain('secret proof sk-e2e-unit')
  })

  it('fails when the secret field is not masked', async () => {
    const form = assertingLocator('form', {
      'elicitation-secret-key': fakeLocator(check => check.expression !== 'to.have.attribute.value', {
        fill: async () => { trip.events.push('plain field fill') },
      }),
    })
    const context = roundTripContext()
    const page = Object.assign(context.page, {
      getByTestId: (testId: string) => testId === 'elicitation-form'
        ? form
        : assertingLocator(testId),
    })
    await expect(exerciseMcpSecretFormRoundTrip({ ...context, page }, { callId: 'probe-call', secret: 'sk-e2e-unit', receiptLog: '/run/receipt.json' })).rejects.toThrow('masks the secret field')
    expect(trip.events).not.toContain('plain field fill')
  })
})
