import type { Locator, Page } from '@playwright/test'
import type { ControlPrompt } from '../../../src/components/chat/model/controlPrompt'
import type { McpServerReceipt } from './mcpServerReceipt'
import type { MockModelRequestRecord } from './mockModelScript'
import type { ModelScript } from './modelScriptFixture'
import type { NativeControlFrame } from './nativeControlWatch'
import type { ManagedNativeScenarioContext } from './nativeScenario'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { fakeLocator } from '~/test-support/fakeLocator'
import { MCP_SECRET_FORM_MESSAGE, mcpSecretFieldSchema } from './mcpFormServer'
import { expectHeldMcpInput, expectMcpSecretFormAsked, expectMcpSecretMarkDropped, expectMcpSecretSchemaFailed, expectMcpSecretSchemaRefused, expectNoMcpSecretForm } from './unsupportedMcpInput'

/** The receipt of the server, the frames that the agent sends, and the steps of one test, in order. */
const probe = vi.hoisted(() => ({
  receipt: null as unknown,
  frames: [] as unknown[],
  toolResult: '',
  /** The type of the field that the browser draws for the secret form. */
  fieldType: 'text',
  maskedFields: 0,
  /** The next ordered step of the model script. */
  nextStep: 4,
  events: [] as string[],
}))

vi.mock('./mcpServerReceipt', async importOriginal => ({
  ...await importOriginal<typeof import('./mcpServerReceipt')>(),
  readMcpServerReceipt: () => probe.receipt,
}))
vi.mock('./nativeControlObservation', () => ({
  expectNoNativeControl: async (_context: unknown, options: { testId: string, relatedProof: () => Promise<unknown> }) => {
    probe.events.push(`observe ${options.testId}`)
    await options.relatedProof()
  },
}))
vi.mock('./nativeControlWatch', () => ({
  watchNativeControls: async () => ({
    controls: () => probe.frames,
    cancel: () => { probe.events.push('cancel watch') },
  }),
}))
vi.mock('./nativeScenario', async importOriginal => ({
  ...await importOriginal<typeof import('./nativeScenario')>(),
  currentNativeAgent: async () => ({ id: 'agent-1' }),
  nativeToolOutcome: async () => ({ text: probe.toolResult }),
}))
vi.mock('./providerToolCalls', () => ({
  mcpToolCall: (_provider: unknown, id: string, request: { server: string, tool: string }) => ({ id, name: `${request.server}.${request.tool}`, arguments: {} }),
}))
vi.mock('./ui', () => ({
  sendMessage: async (_page: unknown, text: string) => { probe.events.push(`send ${text}`) },
  waitForAgentIdle: async () => { probe.events.push('idle') },
  controlActions: () => ({
    getByRole: (_role: string, options: { name: string }) => ({
      click: async () => { probe.events.push(`click ${options.name}`) },
    }),
  }),
  interruptButton: () => ({
    click: async () => { probe.events.push('interrupt') },
  }),
}))

/** The receipt of a server that asked for `params` and received `reply`, with the tool result `text`. */
function receipt(params: Record<string, unknown>, reply: McpServerReceipt['elicitationReplies'][number] | null, text: string, capabilities: Record<string, unknown> | null = {
  elicitation: { form: {} },
}): McpServerReceipt {
  return {
    initializeCapabilities: capabilities,
    toolCatalogs: [],
    elicitationRequests: [
      { id: 'probe-form', toolRequestId: 2, params },
    ],
    elicitationReplies: reply === null
      ? []
      : [reply],
    toolResults: [
      {
        id: 2,
        tool: 'ask',
        text,
        isError: reply?.kind === 'error',
      },
    ],
    exchange: [],
  }
}

/** The request of the secret form, as the server sends it. */
const SECRET_FORM = {
  mode: 'form',
  message: MCP_SECRET_FORM_MESSAGE,
  requestedSchema: {
    type: 'object',
    required: ['key'],
    properties: {
      key: mcpSecretFieldSchema('password'),
    },
  },
}

/** The request of the probe settings, which marks no field as a secret. */
const SETTINGS_FORM = {
  mode: 'form',
  message: 'Choose the probe settings.',
  requestedSchema: {
    type: 'object',
    properties: {
      count: { type: 'integer' },
    },
  },
}

function context(): ManagedNativeScenarioContext {
  const fieldLocator = (): Locator => fakeLocator((check) => {
    probe.events.push(`field ${check.expression}`)
    return { matches: probe.fieldType === 'text', received: probe.fieldType }
  })
  const form = fakeLocator((check) => {
    probe.events.push(`form ${check.expression}`)
    return true
  }, {
    filter: () => form,
    getByLabel: fieldLocator,
  })
  const page = {
    getByTestId: () => form,
    locator: () => fakeLocator((check) => {
      probe.events.push(`masked fields ${check.expression}`)
      return { matches: probe.maskedFields === check.expectedNumber, received: probe.maskedFields }
    }),
  } as unknown as Page
  const modelScript = {
    prompt: (text: string) => text,
    queue: async () => {
      probe.events.push('queue')
      return 3
    },
    waitForSteps: async (count: number) => { probe.events.push(`steps ${count}`) },
    status: async () => ({ nextStep: probe.nextStep }),
    allowUnconsumed: (reason: string) => { probe.events.push(`allow unconsumed: ${reason}`) },
    requestAt: async (index: number) => ({
      protocol: 'openai-chat-completions',
      path: '/v1/chat/completions',
      stepIndex: index,
      body: {},
    }),
  } as unknown as ModelScript
  return {
    page,
    modelScript,
    provider: AgentProvider.CLAUDE_CODE,
    providerAgent: { provider: AgentProvider.CLAUDE_CODE, prefix: 'unit' },
    workspaceId: 'workspace',
    leapmuxServer: { hubUrl: 'http://unit.invalid', adminToken: 'unit-token', workerId: 'worker' },
  }
}

/** A frame of the form that an agent passes on, with `payload` as its native request. */
function formFrame(payload: Record<string, unknown>): NativeControlFrame {
  return {
    requestId: 'form',
    payload,
    prompt: { kind: 'elicitation' } as ControlPrompt,
    responseState: 0,
  }
}

async function invoke(): Promise<MockModelRequestRecord> {
  return {
    protocol: 'openai-chat-completions',
    path: '/v1/chat/completions',
    stepIndex: 4,
    body: {},
  }
}

beforeEach(() => {
  probe.receipt = null
  probe.frames = []
  probe.toolResult = ''
  probe.fieldType = 'text'
  probe.maskedFields = 0
  probe.nextStep = 4
  probe.events = []
})

describe('expectMcpSecretFormAsked', () => {
  it('accepts the secret form of the probe server', () => {
    expect(() => expectMcpSecretFormAsked(receipt(SECRET_FORM, null, ''))).not.toThrow()
  })

  it('refuses the probe settings, which mark no secret', () => {
    expect(() => expectMcpSecretFormAsked(receipt(SETTINGS_FORM, null, ''))).toThrow('asks for the secret form')
  })

  it('refuses the secret form without its marker', () => {
    const unmarked = {
      ...SECRET_FORM,
      requestedSchema: {
        type: 'object',
        properties: {
          key: { type: 'string' },
        },
      },
    }
    expect(() => expectMcpSecretFormAsked(receipt(unmarked, null, ''))).toThrow('marks its field as a secret')
  })

  it('refuses a receipt without an input request', () => {
    expect(() => expectMcpSecretFormAsked({ elicitationRequests: [] })).toThrow('asks for the secret form')
  })
})

describe('expectNoMcpSecretForm', () => {
  it('proves the refusal of the secret form', async () => {
    probe.receipt = receipt(SECRET_FORM, {
      id: 'probe-form',
      kind: 'error',
      error: { code: -32601, message: 'Method not found' },
    }, 'FORM_ROUND_TRIP_REFUSED: -32601 Method not found')
    probe.toolResult = 'FORM_ROUND_TRIP_REFUSED: -32601 Method not found'
    await expectNoMcpSecretForm(context(), {
      ending: 'refused',
      receiptLog: '/run/receipt.json',
      callId: 'call',
      invoke,
    })
    expect(probe.events).toEqual(['observe elicitation-form'])
  })

  it('fails when the server asked for a form that marks no secret', async () => {
    probe.receipt = receipt(SETTINGS_FORM, {
      id: 'probe-form',
      kind: 'error',
      error: { code: -32601, message: 'Method not found' },
    }, 'FORM_ROUND_TRIP_REFUSED: -32601 Method not found')
    probe.toolResult = 'FORM_ROUND_TRIP_REFUSED: -32601 Method not found'
    await expect(expectNoMcpSecretForm(context(), {
      ending: 'refused',
      receiptLog: '/run/receipt.json',
      callId: 'call',
      invoke,
    })).rejects.toThrow('asks for the secret form')
  })
})

describe('expectMcpSecretSchemaRefused', () => {
  it.each([
    {
      label: 'an error',
      reply: {
        id: 'probe-form',
        kind: 'error' as const,
        error: { code: -32602, message: 'Invalid elicitation request' },
      },
      text: 'FORM_ROUND_TRIP_REFUSED: -32602 Invalid elicitation request',
    },
    {
      label: 'a cancel',
      reply: {
        id: 'probe-form',
        kind: 'result' as const,
        result: { action: 'cancel' },
      },
      text: 'FORM_ROUND_TRIP_CANCELLED',
    },
  ])('returns $label that the client sends without content', async ({ reply, text }) => {
    probe.receipt = receipt(SECRET_FORM, reply, text)
    probe.toolResult = text
    expect(await expectMcpSecretSchemaRefused(context(), { receiptLog: '/run/receipt.json', callId: 'call', invoke })).toEqual(reply)
  })

  it('matches the first line of a refusal that the model reads as an escaped JSON string', async () => {
    const text = 'FORM_ROUND_TRIP_REFUSED: -32603 [\n  {\n    "path": ["format"]\n  }\n]'
    probe.receipt = receipt(SECRET_FORM, {
      id: 'probe-form',
      kind: 'error',
      error: {
        code: -32603,
        message: text.slice('FORM_ROUND_TRIP_REFUSED: -32603 '.length),
      },
    }, text)
    probe.toolResult = JSON.stringify(text)
    expect(await expectMcpSecretSchemaRefused(context(), { receiptLog: '/run/receipt.json', callId: 'call', invoke })).toMatchObject({ kind: 'error' })
  })

  it('fails when the client answers the form with content', async () => {
    probe.receipt = receipt(SECRET_FORM, {
      id: 'probe-form',
      kind: 'result',
      result: {
        action: 'accept',
        content: { key: 'sk-e2e-unit' },
      },
    }, 'FORM_ROUND_TRIP_OK')
    probe.toolResult = 'FORM_ROUND_TRIP_OK'
    await expect(expectMcpSecretSchemaRefused(context(), { receiptLog: '/run/receipt.json', callId: 'call', invoke })).rejects.toThrow('the answer holds no content')
  })

  it('fails when the client declares no form input', async () => {
    probe.receipt = receipt(SECRET_FORM, {
      id: 'probe-form',
      kind: 'error',
      error: { code: -32601, message: 'Method not found' },
    }, 'FORM_ROUND_TRIP_REFUSED: -32601 Method not found', {})
    probe.toolResult = 'FORM_ROUND_TRIP_REFUSED: -32601 Method not found'
    await expect(expectMcpSecretSchemaRefused(context(), { receiptLog: '/run/receipt.json', callId: 'call', invoke })).rejects.toThrow('declares form input')
  })

  it('fails when the client never answers the form', async () => {
    probe.receipt = receipt(SECRET_FORM, null, '')
    await expect(expectMcpSecretSchemaRefused(context(), { receiptLog: '/run/receipt.json', callId: 'call', invoke })).rejects.toThrow('gave no answer')
  })

  it('fails when the model reads another result', async () => {
    probe.receipt = receipt(SECRET_FORM, {
      id: 'probe-form',
      kind: 'result',
      result: { action: 'decline' },
    }, 'FORM_ROUND_TRIP_DECLINED')
    probe.toolResult = 'FORM_ROUND_TRIP_FAILED'
    await expect(expectMcpSecretSchemaRefused(context(), { receiptLog: '/run/receipt.json', callId: 'call', invoke })).rejects.toThrow('FORM_ROUND_TRIP_DECLINED')
  })
})

describe('expectMcpSecretSchemaFailed', () => {
  const failure = 'Failed to connect to MCP server \'form_probe\'.'

  it('requires the error of the client and no answer to the server', async () => {
    probe.receipt = receipt(SECRET_FORM, null, '')
    probe.toolResult = `${failure} Please try again.`
    await expectMcpSecretSchemaFailed(context(), {
      receiptLog: '/run/receipt.json',
      callId: 'call',
      invoke,
      nativeFailureText: failure,
    })
    expect(probe.events).toEqual(['observe elicitation-form'])
  })

  it('fails when the client answers the server', async () => {
    probe.receipt = receipt(SECRET_FORM, {
      id: 'probe-form',
      kind: 'result',
      result: { action: 'cancel' },
    }, 'FORM_ROUND_TRIP_CANCELLED')
    probe.toolResult = failure
    await expect(expectMcpSecretSchemaFailed(context(), {
      receiptLog: '/run/receipt.json',
      callId: 'call',
      invoke,
      nativeFailureText: failure,
    })).rejects.toThrow('no answer')
  })

  it('fails when the model reads another result', async () => {
    probe.receipt = receipt(SECRET_FORM, null, '')
    probe.toolResult = 'The tool ran.'
    await expect(expectMcpSecretSchemaFailed(context(), {
      receiptLog: '/run/receipt.json',
      callId: 'call',
      invoke,
      nativeFailureText: failure,
    })).rejects.toThrow(failure)
  })

  it('refuses an empty failure text before the call', async () => {
    await expect(expectMcpSecretSchemaFailed(context(), {
      receiptLog: '/run/receipt.json',
      callId: 'call',
      invoke,
      nativeFailureText: '',
    })).rejects.toThrow('exact native failure text')
    expect(probe.events).toEqual([])
  })
})

describe('expectMcpSecretMarkDropped', () => {
  const call = { server: 'form_probe', callId: 'call', receiptLog: '/run/receipt.json' }

  beforeEach(() => {
    probe.receipt = receipt(SECRET_FORM, null, '')
    probe.toolResult = 'FORM_ROUND_TRIP_DECLINED'
    probe.frames = [
      formFrame({
        request: {
          requested_schema: {
            properties: {
              key: { type: 'string', title: 'API key' },
            },
          },
        },
      }),
    ]
  })

  it('requires a plain field and an unmarked form, then rejects the form', async () => {
    await expectMcpSecretMarkDropped(context(), call)
    expect(probe.events).toEqual([
      'queue',
      'send Call the form_probe ask tool exactly once.',
      'steps 4',
      'form to.be.visible',
      'field to.have.attribute.value',
      'masked fields to.have.count',
      'click Reject',
      'steps 5',
      'idle',
      'cancel watch',
    ])
  })

  it('fails when the form that the agent sends keeps the marker', async () => {
    probe.frames = [
      formFrame({
        request: {
          requested_schema: {
            properties: {
              key: { type: 'string', writeOnly: true },
            },
          },
        },
      }),
    ]
    await expect(expectMcpSecretMarkDropped(context(), call)).rejects.toThrow('states no secret marker')
    expect(probe.events).not.toContain('click Reject')
    expect(probe.events).toContain('cancel watch')
  })

  it('fails when LeapMux masks the field', async () => {
    probe.fieldType = 'password'
    probe.maskedFields = 1
    await expect(expectMcpSecretMarkDropped(context(), call)).rejects.toThrow('plain text')
  })

  it('fails when the server asked for a form that marks no secret', async () => {
    probe.receipt = receipt(SETTINGS_FORM, null, '')
    await expect(expectMcpSecretMarkDropped(context(), call)).rejects.toThrow('asks for the secret form')
  })

  it('fails when the model reads no declined result', async () => {
    probe.toolResult = 'FORM_ROUND_TRIP_OK'
    await expect(expectMcpSecretMarkDropped(context(), call)).rejects.toThrow('FORM_ROUND_TRIP_DECLINED')
  })

  it('requires the cancel when the provider rejects a form with a cancel', async () => {
    probe.toolResult = 'FORM_ROUND_TRIP_CANCELLED'
    await expectMcpSecretMarkDropped(context(), { ...call, rejectedResult: 'FORM_ROUND_TRIP_CANCELLED' })
    await expect(expectMcpSecretMarkDropped(context(), call)).rejects.toThrow('FORM_ROUND_TRIP_DECLINED')
  })
})

describe('expectHeldMcpInput', () => {
  const scratch = resolve(import.meta.dirname, '../../../..', '.tmp')

  /** A receipt file that exists, so the wait for the request of the server reads the receipt of the probe. */
  function heldCall(): { server: string, callId: string, receiptLog: string } {
    mkdirSync(scratch, { recursive: true })
    const receiptLog = join(mkdtempSync(join(scratch, 'held-mcp-input-')), 'receipt.json')
    writeFileSync(receiptLog, '{}')
    return { server: 'form_probe', callId: 'call', receiptLog }
  }

  it('interrupts the turn that the held request holds, and returns the receipt', async () => {
    probe.receipt = receipt(SECRET_FORM, null, '')
    const call = heldCall()
    try {
      expect(await expectHeldMcpInput(context(), {
        ...call,
        approveTool: async () => { probe.events.push('approve tool') },
      })).toBe(probe.receipt)
      expect(probe.events).toEqual([
        'allow unconsumed: the native client holds the input request until the interrupt',
        'observe elicitation-form',
        'queue',
        'send Call the form_probe ask tool exactly once.',
        'steps 4',
        'approve tool',
        'interrupt',
        'idle',
      ])
    }
    finally {
      rmSync(dirname(call.receiptLog), { recursive: true, force: true })
    }
  })

  it('fails when the client answers the request', async () => {
    probe.receipt = receipt(SECRET_FORM, {
      id: 'probe-form',
      kind: 'result',
      result: { action: 'cancel' },
    }, 'FORM_ROUND_TRIP_CANCELLED')
    const call = heldCall()
    try {
      await expect(expectHeldMcpInput(context(), call)).rejects.toThrow('sends the server no answer')
    }
    finally {
      rmSync(dirname(call.receiptLog), { recursive: true, force: true })
    }
  })

  it('fails when the result of the call reaches the model before the interrupt ends the turn', async () => {
    probe.receipt = receipt(SECRET_FORM, null, '')
    probe.nextStep = 5
    const call = heldCall()
    try {
      await expect(expectHeldMcpInput(context(), call)).rejects.toThrow('ends before the result of the call')
    }
    finally {
      rmSync(dirname(call.receiptLog), { recursive: true, force: true })
    }
  })
})
