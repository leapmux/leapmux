import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ControlPrompt } from '../../../src/components/chat/model/controlPrompt'
import type { ControlPromptSchema } from '../../../src/generated/proto/leapmux/v1/agent_control_pb'
import type { AgentControlRequest } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import type { NativeControlFrame } from './nativeControlWatch'
import { create } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { fakeStreamChannel } from '~/test-support/channelStreamFake'
import { PermissionOptionKind } from '../../../src/generated/proto/leapmux/v1/agent_control_pb'
import { AgentControlRequestSchema, ControlResponseState } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { SemanticAgentRequestEndedSchema, WatchSemanticEventsResponseSchema, WorkerWatchService } from '../../../src/generated/proto/leapmux/v1/watch_pb'
import { WorkerPrivateEventSchema, WorkerPrivateService } from '../../../src/generated/proto/leapmux/v1/worker_private_pb'
import {
  NativeControlCollector,
  nativeControlEndedFrame,
  nativeControlRequestFrame,
  readsProviderPermission,
  watchNativeControls,
} from './nativeControlWatch'

const { getTestChannel } = vi.hoisted(() => ({
  getTestChannel: vi.fn(),
}))
vi.mock('./api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./api')>()
  return { ...actual, getTestChannel }
})

afterEach(() => {
  getTestChannel.mockReset()
})

/** The prompt that the Worker reads from a native permission for a shell command. */
const WIRE_PROMPT: MessageInitShape<typeof ControlPromptSchema> = {
  kind: {
    case: 'permission',
    value: {
      title: 'Bash',
      options: [
        { optionId: 'allow', kind: PermissionOptionKind.ALLOW_ONCE, name: 'Allow' },
      ],
    },
  },
}

/** The same prompt in the model that the banner draws. */
const MODEL_PROMPT: ControlPrompt = {
  kind: 'permission',
  permission: {
    title: 'Bash',
    options: [
      { optionId: 'allow', kind: 'allow_once', name: 'Allow' },
    ],
  },
}

function controlRequest(
  payload: string,
  options: { requestId?: string, responseState?: ControlResponseState, claimToken?: string } = {},
): AgentControlRequest {
  return create(AgentControlRequestSchema, {
    requestId: options.requestId ?? 'native-control-1',
    payload: new TextEncoder().encode(payload),
    responseState: options.responseState ?? ControlResponseState.READY,
    prompt: WIRE_PROMPT,
    claimToken: options.claimToken ?? '',
  })
}

function controlsUpdate(agentId: string, requests: AgentControlRequest[]) {
  return create(WorkerPrivateEventSchema, {
    payload: {
      case: 'stateUpdate',
      value: {
        update: {
          case: 'agentControls',
          value: { agentId, requests },
        },
      },
    },
  })
}

function bootstrapComplete() {
  return create(WorkerPrivateEventSchema, {
    payload: {
      case: 'stateUpdate',
      value: {
        update: {
          case: 'bootstrapComplete',
          value: { workerBootId: 'boot-1' },
        },
      },
    },
  })
}

function semanticReady() {
  return create(WatchSemanticEventsResponseSchema, {
    event: { case: 'ready', value: {} },
  })
}

function semanticEnded(requestId: string, state = ControlResponseState.COMPLETED) {
  return create(WatchSemanticEventsResponseSchema, {
    event: {
      case: 'record',
      value: {
        fact: {
          event: {
            case: 'agentRequestEnded',
            value: { requestId, state },
          },
        },
      },
    },
  })
}

/** The error that the decoder throws for one request, so a test can read its cause. */
function decodeFailure(request: AgentControlRequest): Error {
  try {
    nativeControlRequestFrame(request)
  }
  catch (error) {
    return error as Error
  }
  throw new Error('The decoder accepted the request.')
}

describe('nativeControlRequestFrame', () => {
  it('decodes a real control request, its prompt, and its response state', () => {
    expect(nativeControlRequestFrame(controlRequest('{"type":"native-permission","enabled":false,"count":0,"input":""}'))).toEqual({
      requestId: 'native-control-1',
      payload: {
        type: 'native-permission',
        enabled: false,
        count: 0,
        input: '',
      },
      prompt: MODEL_PROMPT,
      responseState: ControlResponseState.READY,
    })
    expect(nativeControlRequestFrame(controlRequest('{"type":"native-permission"}', {
      responseState: ControlResponseState.DELIVERED,
      claimToken: 'claim-1',
    }))).toEqual({
      requestId: 'native-control-1',
      payload: { type: 'native-permission' },
      prompt: MODEL_PROMPT,
      responseState: ControlResponseState.DELIVERED,
      claimToken: 'claim-1',
    })
  })

  it('refuses a control with no request ID', () => {
    expect(decodeFailure(controlRequest('{}', { requestId: '' })).cause).toMatchObject({ message: 'The native control frame has no request ID.' })
  })

  it.each([
    '',
    '{invalid',
    'null',
    '[]',
    '"text"',
    '0',
  ])('refuses malformed or non-object native control content: %j', (payload) => {
    const failure = decodeFailure(controlRequest(payload))
    expect(failure.message).toBe('The Worker sent an invalid native control frame.')
    expect(failure.cause).toBeInstanceOf(Error)
  })
})

describe('nativeControlEndedFrame', () => {
  it('captures a completed ending after the native request resolves', () => {
    expect(nativeControlEndedFrame(create(SemanticAgentRequestEndedSchema, {
      requestId: 'native-control-1',
      state: ControlResponseState.COMPLETED,
    }), 'claim-1')).toEqual({
      requestId: 'native-control-1',
      claimToken: 'claim-1',
      payload: {},
      canceled: true,
      responseState: ControlResponseState.COMPLETED,
    })
  })

  it('refuses an ended fact with no request ID', () => {
    expect(() => nativeControlEndedFrame(create(SemanticAgentRequestEndedSchema, {
      requestId: '',
      state: ControlResponseState.CANCELED,
    }))).toThrow('The native control frame has no request ID.')
  })
})

describe('NativeControlCollector', () => {
  it('requires both private bootstrap and semantic readiness', () => {
    const collector = new NativeControlCollector('agent-1')
    expect(collector.ready).toBe(false)
    collector.acceptPrivate(bootstrapComplete())
    expect(collector.ready).toBe(false)
    collector.acceptSemantic(semanticReady())
    expect(collector.ready).toBe(true)
  })

  it('tracks active control transitions, deduplicates repeated snapshots, and records semantic endings', () => {
    const collector = new NativeControlCollector('agent-1')
    const reqReady = controlRequest('{"type":"native-permission"}', { claimToken: 'claim-1', responseState: ControlResponseState.READY })
    const reqDelivered = controlRequest('{"type":"native-permission"}', { claimToken: 'claim-1', responseState: ControlResponseState.DELIVERED })

    collector.acceptPrivate(controlsUpdate('agent-2', [reqReady]))
    expect(collector.items).toEqual([])

    collector.acceptPrivate(controlsUpdate('agent-1', [reqReady]))
    collector.acceptPrivate(controlsUpdate('agent-1', [reqReady]))
    collector.acceptPrivate(controlsUpdate('agent-1', [reqDelivered]))
    collector.acceptSemantic(semanticEnded('native-control-1', ControlResponseState.COMPLETED))
    // Stale private snapshot for the already-ended instance is ignored.
    collector.acceptPrivate(controlsUpdate('agent-1', [reqDelivered]))

    collector.assertHealthy()
    expect(collector.items).toEqual([
      {
        requestId: 'native-control-1',
        claimToken: 'claim-1',
        payload: { type: 'native-permission' },
        prompt: MODEL_PROMPT,
        responseState: ControlResponseState.READY,
      },
      {
        requestId: 'native-control-1',
        claimToken: 'claim-1',
        payload: { type: 'native-permission' },
        prompt: MODEL_PROMPT,
        responseState: ControlResponseState.DELIVERED,
      },
      {
        requestId: 'native-control-1',
        claimToken: 'claim-1',
        payload: {},
        canceled: true,
        responseState: ControlResponseState.COMPLETED,
      },
    ])
  })

  it('accepts a replacement instance with a new claim token after the previous instance ended', () => {
    const collector = new NativeControlCollector('agent-1')
    collector.acceptPrivate(controlsUpdate('agent-1', [
      controlRequest('{"v":1}', { claimToken: 'claim-1' }),
    ]))
    collector.acceptSemantic(semanticEnded('native-control-1', ControlResponseState.CANCELED))
    collector.acceptPrivate(controlsUpdate('agent-1', [
      controlRequest('{"v":2}', { claimToken: 'claim-2' }),
    ]))
    collector.assertHealthy()
    expect(collector.items.map(item => [item.claimToken, item.responseState, item.canceled ?? false])).toEqual([
      ['claim-1', ControlResponseState.READY, false],
      ['claim-1', ControlResponseState.CANCELED, true],
      ['claim-2', ControlResponseState.READY, false],
    ])
  })

  it('records malformed control payload failure without throwing inside acceptPrivate', () => {
    const collector = new NativeControlCollector('agent-1')
    expect(() => collector.acceptPrivate(controlsUpdate('agent-1', [
      controlRequest('{bad-json'),
    ]))).not.toThrow()
    expect(() => collector.assertHealthy()).toThrow('The Worker sent an invalid native control frame.')
  })

  it('refuses an empty agent ID', () => {
    expect(() => new NativeControlCollector(' ')).toThrow('requires an agent ID')
  })
})

describe('watchNativeControls', () => {
  const server = { hubUrl: 'http://mock.invalid', adminToken: 'mock-admin', workerId: 'worker-1' }

  it('subscribes to both private and semantic streams, resolves once both are ready, and cancels both', async () => {
    const privateFake = fakeStreamChannel(WorkerPrivateService.method.watchWorkerPrivateEvents)
    const semanticFake = fakeStreamChannel(WorkerWatchService.method.watchSemanticEvents)
    const channel = {
      getOrOpenChannel: vi.fn(async () => 'native-channel'),
      stream: vi.fn((channelId: string, method: unknown, request: unknown) => {
        if (method === WorkerPrivateService.method.watchWorkerPrivateEvents)
          return privateFake.channel.stream(channelId, WorkerPrivateService.method.watchWorkerPrivateEvents, request as never)
        return semanticFake.channel.stream(channelId, WorkerWatchService.method.watchSemanticEvents, request as never)
      }),
    }
    getTestChannel.mockResolvedValue(channel)

    const watching = watchNativeControls(server, 'agent-1')
    const [privateStream, semanticStream] = await Promise.all([
      privateFake.opened(),
      semanticFake.opened(),
    ])
    privateStream.message(controlsUpdate('agent-1', [
      controlRequest('{"ok":true}', { claimToken: 'c1' }),
    ]))
    privateStream.message(bootstrapComplete())
    semanticStream.message(semanticReady())

    const watch = await watching
    semanticStream.message(semanticEnded('native-control-1', ControlResponseState.COMPLETED))
    expect(watch.controls()).toHaveLength(2)
    expect(watch.controls().at(-1)).toMatchObject({
      requestId: 'native-control-1',
      canceled: true,
      responseState: ControlResponseState.COMPLETED,
    })
    watch.cancel()
    expect(privateStream.cancel).toHaveBeenCalledOnce()
    expect(semanticStream.cancel).toHaveBeenCalledOnce()
  })

  it('cancels both streams when one fails before readiness', async () => {
    const privateFake = fakeStreamChannel(WorkerPrivateService.method.watchWorkerPrivateEvents)
    const semanticFake = fakeStreamChannel(WorkerWatchService.method.watchSemanticEvents)
    const channel = {
      getOrOpenChannel: vi.fn(async () => 'native-channel'),
      stream: vi.fn((channelId: string, method: unknown, request: unknown) => {
        if (method === WorkerPrivateService.method.watchWorkerPrivateEvents)
          return privateFake.channel.stream(channelId, WorkerPrivateService.method.watchWorkerPrivateEvents, request as never)
        return semanticFake.channel.stream(channelId, WorkerWatchService.method.watchSemanticEvents, request as never)
      }),
    }
    getTestChannel.mockResolvedValue(channel)

    const watching = watchNativeControls(server, 'agent-1')
    const [privateStream, semanticStream] = await Promise.all([
      privateFake.opened(),
      semanticFake.opened(),
    ])
    semanticStream.end()

    await expect(watching).rejects.toThrow('native control semantic stream ended')
    expect(privateStream.cancel).toHaveBeenCalledOnce()
    expect(semanticStream.cancel).toHaveBeenCalledOnce()
  })
})

describe('readsProviderPermission', () => {
  /** A frame whose Worker prompt is `prompt`. */
  function frame(prompt?: ControlPrompt): NativeControlFrame {
    return {
      requestId: 'native-control-1',
      payload: {},
      responseState: ControlResponseState.READY,
      ...(prompt
        ? { prompt }
        : {}),
    }
  }

  it.each<ControlPrompt>([
    MODEL_PROMPT,
    {
      kind: 'permission',
      permission: { reason: 'The agent asks to write', options: [] },
    },
    {
      kind: 'permission',
      permission: { text: 'Write the file', options: [] },
    },
    {
      kind: 'permission',
      permission: { command: 'ls', options: [] },
    },
    {
      kind: 'permission',
      permission: { input: {}, options: [] },
    },
    {
      kind: 'permission',
      permission: { input: null, options: [] },
    },
  ])('counts a permission that states what it asks about: %j', (prompt) => {
    expect(readsProviderPermission(frame(prompt))).toBe(true)
  })

  it('does not count the generic prompt of a payload that the provider does not recognize', () => {
    expect(readsProviderPermission(frame({
      kind: 'permission',
      permission: {
        options: [
          { optionId: 'leapmux:allow', kind: 'allow_once' },
          { optionId: 'leapmux:deny', kind: 'reject_once' },
        ],
      },
    }))).toBe(false)
  })

  it.each<[string, ControlPrompt | undefined]>([
    [
      'a question',
      {
        kind: 'question',
        questions: [
          { question: 'Which?', options: [] },
        ],
      },
    ],
    [
      'a plan',
      { kind: 'plan', text: '1. Do it' },
    ],
    ['a cancellation', undefined],
  ])('does not count %s', (_label, prompt) => {
    expect(readsProviderPermission(frame(prompt))).toBe(false)
  })
})
