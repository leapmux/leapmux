import { describe, expect, it } from 'vitest'
import { classifyMessage } from '~/components/chat/messageClassifier'
import { input } from '~/components/chat/providers/testUtils'
import { NOTIFICATION_FIELD, NOTIFICATION_TYPE } from '~/generated/contracts/worker-vocab'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { providerRow } from '~/test-support/toolCallFixture'
import { classifyMuseMessage } from './classification'
import '~/components/chat/providers'

describe('classifyMuseMessage', () => {
  it.each([
    {
      method: 'item/completed',
      params: {
        sessionId: 'child',
        item: {
          itemId: 'text',
          revision: 1,
          kind: 'agentMessage',
          status: 'completed',
          text: 'Unadmitted text',
        },
      },
    },
    {
      method: 'item/completed',
      params: {
        sessionId: 'child',
        item: {
          itemId: 'tool',
          revision: 1,
          kind: 'toolCall',
          status: 'completed',
          tool: 'bash',
          args: '{}',
        },
      },
    },
    {
      method: 'turn/completed',
      params: { sessionId: 'child', turnId: 'turn', terminal: 'completed' },
    },
    {
      method: 'future/event',
      params: { sessionId: 'child', viewCursor: 'cursor' },
    },
  ])('retains refused projection evidence without rendering its native $method frame', (payload) => {
    const original = structuredClone(payload)
    expect(providerRow(AgentProvider.MUSE_CODE, payload, {
      supplementalContent: {
        nativeViewProjectionUnavailable: { sessionId: 'child', reason: 'The Muse view could not be projected.' },
      },
    })).toEqual({ kind: 'hidden' })
    expect(payload).toEqual(original)
  })

  it.each([
    undefined,
    null,
    {},
    { sessionId: '', reason: 'Unavailable' },
    { sessionId: 'child' },
    { sessionId: 'foreign', reason: 'Unavailable' },
  ])('rejects an invalid projection-failure marker %j', (marker) => {
    const payload = {
      method: 'item/completed',
      params: {
        sessionId: 'child',
        item: {
          itemId: 'text',
          revision: 1,
          kind: 'agentMessage',
          status: 'completed',
          text: 'Native text',
        },
      },
    }
    expect(providerRow(AgentProvider.MUSE_CODE, payload, {
      supplementalContent: { nativeViewProjectionUnavailable: marker },
    }))
      .toEqual({ kind: 'assistant-text', text: 'Native text' })
  })

  it.each([
    'pending',
    'inProgress',
    'completed',
    'cancelled',
  ])('hides the recognized native %s list update from chat', (status) => {
    const frame = {
      method: 'session/todoListChanged',
      params: {
        sessionId: 'native-session',
        items: [
          { text: 'Native task', status },
        ],
      },
    }
    const original = structuredClone(frame)
    expect(providerRow(AgentProvider.MUSE_CODE, frame)).toEqual({ kind: 'hidden' })
    expect(frame).toEqual(original)
  })

  it('hides an actual native clear while the sidebar owns the list', () => {
    expect(providerRow(AgentProvider.MUSE_CODE, {
      method: 'session/todoListChanged',
      params: { items: [] },
    })).toEqual({ kind: 'hidden' })
  })

  it('shows an unknown native list status through the neutral notification model', () => {
    const frame = {
      method: 'session/todoListChanged',
      params: {
        items: [
          { text: 'Native task', status: 'futureStatus' },
        ],
      },
    }
    expect(providerRow(AgentProvider.MUSE_CODE, frame)).toEqual({
      kind: 'notification',
      thread: {
        entries: [
          { kind: 'text', text: 'Unknown Muse to-do status: futureStatus' },
        ],
      },
    })
  })

  it('keeps consolidated recognized native list updates hidden', () => {
    const frame = {
      type: 'notification_thread',
      messages: [
        {
          method: 'session/todoListChanged',
          params: {
            items: [
              { text: 'Native task', status: 'completed' },
            ],
          },
        },
        {
          method: 'session/todoListChanged',
          params: { items: [] },
        },
      ],
    }
    const original = structuredClone(frame)
    expect(classifyMuseMessage(input(undefined, { old_seqs: [], messages: frame.messages }, AgentProvider.MUSE_CODE))).toEqual({ kind: 'hidden' })
    expect(frame).toEqual(original)
  })
})

describe('classifyMuseMessage native outcomes', () => {
  it.each([
    ['answered', 'Muse question answered.'],
    ['cancelled', 'Muse question cancelled.'],
    ['interrupted', 'Muse question interrupted.'],
    ['clarified', 'Muse question clarified.'],
    ['timedOut', 'Muse question timed out.'],
    ['aborted', 'Muse question aborted.'],
    ['futureOutcome', 'Muse question settled: futureOutcome'],
  ])('classifies native question outcome %s through the neutral notification model', (outcome, text) => {
    const frame = {
      method: 'userInput/settled',
      params: { sessionId: 'native-session', userInputId: 'native-input', outcome },
    }
    const original = structuredClone(frame)
    expect(providerRow(AgentProvider.MUSE_CODE, frame)).toEqual({
      kind: 'notification',
      thread: {
        entries: [
          { kind: 'text', text },
        ],
      },
    })
    expect(frame).toEqual(original)
  })

  it.each([
    ['noop', 'skipped'],
    ['failed', 'failed'],
    ['cancelled', 'aborted'],
  ])('classifies native compaction outcome %s through the neutral notification model', (outcome, text) => {
    const frame = {
      method: 'item/completed',
      params: {
        sessionId: 'native-session',
        item: { itemId: 'compaction', kind: 'compaction', outcome },
      },
    }
    const original = structuredClone(frame)
    expect(providerRow(AgentProvider.MUSE_CODE, frame)).toEqual({
      kind: 'notification',
      thread: {
        entries: [
          { kind: 'compaction', phase: 'end', outcome: text },
        ],
      },
    })
    expect(frame).toEqual(original)
  })
})

describe('classifyMuseMessage hooks', () => {
  it('renders a failed hook through the neutral model', () => {
    const frame = {
      method: 'item/completed',
      params: {
        sessionId: 'native-session',
        item: {
          itemId: 'hook',
          kind: 'hookRun',
          status: 'failed',
          event: 'Stop',
          reason: 'The hook failed.',
        },
      },
    }
    expect(providerRow(AgentProvider.MUSE_CODE, frame)).toEqual({
      kind: 'notification',
      thread: {
        entries: [
          {
            kind: 'hook',
            outcome: 'failed',
            event: 'Stop',
            detail: 'The hook failed.',
          },
        ],
      },
    })
  })

  it('keeps an unknown hook outcome visible', () => {
    const frame = {
      method: 'item/completed',
      params: {
        sessionId: 'native-session',
        item: { itemId: 'hook', kind: 'hookRun', status: 'futureStatus' },
      },
    }
    expect(classifyMuseMessage(input(frame, undefined, AgentProvider.MUSE_CODE))).toMatchObject({ kind: 'notification' })
  })
})

describe('classifyMuseMessage obsolete hidden rows', () => {
  it.each(['subagent', 'reminderChild'])('classifies a stored %s item as unknown', (kind) => {
    const frame = {
      method: 'item/completed',
      params: {
        sessionId: 'native-session',
        item: { itemId: 'item', kind, status: 'completed' },
      },
    }
    expect(classifyMuseMessage(input(frame, undefined, AgentProvider.MUSE_CODE))).toEqual({ kind: 'unknown' })
  })

  it('classifies a non-final workflow row as unknown', () => {
    const frame = {
      method: 'item/started',
      params: {
        sessionId: 'native-session',
        item: { itemId: 'item', kind: 'workflow', status: 'inProgress' },
      },
    }
    expect(classifyMuseMessage(input(frame, undefined, AgentProvider.MUSE_CODE))).toEqual({ kind: 'unknown' })
  })

  it('keeps the finished workflow result', () => {
    const frame = {
      method: 'item/completed',
      params: {
        sessionId: 'native-session',
        item: { itemId: 'item', kind: 'workflow', status: 'completed' },
      },
    }
    expect(classifyMuseMessage(input(frame, undefined, AgentProvider.MUSE_CODE))).toEqual({ kind: 'tool_result' })
  })
})

describe('classifyMuseMessage child status', () => {
  it.each([
    ['subagentInput', 'Queued input'],
    ['subagentInput', 'Delivered input'],
    ['subagentResult', 'Subagent result · subagent-1 · completed'],
  ])('shows the native %s status without copying a child message into the parent', (kind, fallbackText) => {
    const frame = {
      method: 'item/completed',
      params: {
        sessionId: 'parent',
        item: {
          itemId: 'item',
          kind,
          subagentId: 'subagent-1',
          fallbackText,
          text: 'Private child message',
        },
      },
    }
    expect(providerRow(AgentProvider.MUSE_CODE, frame)).toEqual({
      kind: 'notification',
      thread: {
        entries: [
          { kind: 'text', text: fallbackText },
        ],
      },
    })
  })

  it.each(['subagentInput', 'subagentResult', 'unknownItem'])('keeps an unrecognized %s record visible', (kind) => {
    const frame = {
      method: 'item/completed',
      params: {
        sessionId: 'parent',
        item: {
          itemId: 'item',
          kind,
          fallbackText: kind === 'unknownItem'
            ? 'Future event'
            : ' ',
        },
      },
    }
    expect(classifyMuseMessage(input(frame, undefined, AgentProvider.MUSE_CODE))).toEqual({ kind: 'unknown' })
  })
})

describe('classifyMuseMessage background delivery', () => {
  it('reports the native delivery of a background result to the parent', () => {
    const frame = {
      method: 'backgroundTerminal/inboxItemDrained',
      params: {
        sessionId: 'parent',
        itemId: 'inbox',
        drainTargetRunStream: { kind: 'run', id: 'run' },
        deliveryVisible: true,
      },
    }
    expect(providerRow(AgentProvider.MUSE_CODE, frame)).toEqual({
      kind: 'notification',
      thread: {
        entries: [
          { kind: 'text', text: 'Muse delivered a background result.' },
        ],
      },
    })
    for (const invalid of [
      { deliveryVisible: false },
      { sessionId: ' ' },
      { itemId: '' },
      { drainTargetRunStream: null },
      {
        drainTargetRunStream: { kind: 'run', id: '' },
      },
      {
        drainTargetRunStream: { kind: 'other', id: 'run' },
      },
    ]) {
      const malformed = {
        ...frame,
        params: {
          ...frame.params,
          ...invalid,
        },
      }
      expect(classifyMuseMessage(input(malformed, undefined, AgentProvider.MUSE_CODE))).toEqual({ kind: 'unknown' })
    }
    expect(classifyMuseMessage(input({ ...frame, params: {} }, undefined, AgentProvider.MUSE_CODE))).toEqual({ kind: 'unknown' })
  })
})

describe('classifyMuseMessage tool batches', () => {
  it('reports a submitted batch without repeating the arguments of its individual tool rows', () => {
    const batch = (calls: unknown) => ({
      method: 'turn/toolBatchSubmitted',
      params: { sessionId: 'session', turnId: 'turn', calls },
    })
    const call = { callId: 'first', tool: 'bash', args: 'private' }
    expect(providerRow(AgentProvider.MUSE_CODE, batch([call]))).toEqual({
      kind: 'notification',
      thread: {
        entries: [
          { kind: 'text', text: 'Muse submitted one tool call.' },
        ],
      },
    })
    expect(providerRow(AgentProvider.MUSE_CODE, batch([
      call,
      { ...call, callId: 'second' },
    ]))).toEqual({
      kind: 'notification',
      thread: {
        entries: [
          { kind: 'text', text: 'Muse submitted 2 tool calls.' },
        ],
      },
    })
    for (const invalid of [
      undefined,
      [],
      [null],
      [{}],
      [
        call,
        { ...call, tool: ' ' },
      ],
    ])
      expect(classifyMuseMessage(input(batch(invalid), undefined, AgentProvider.MUSE_CODE))).toEqual({ kind: 'unknown' })
  })
})

// The Worker states each MCP startup notice of Muse as a status or an error line. Every
// notification that the Worker persists arrives in a notification thread, and the row
// keeps the native text. The texts are notices of Muse Code 1.5.0.
describe('classifyMessage MCP startup notices of Muse', () => {
  it.each([
    {
      notice: { [NOTIFICATION_FIELD.Type]: NOTIFICATION_TYPE.AgentStatus, [NOTIFICATION_FIELD.Text]: 'MCP startup withheld 1 server: workspace is untrusted.' },
      entry: { kind: 'status', text: 'MCP startup withheld 1 server: workspace is untrusted.' },
    },
    {
      notice: { [NOTIFICATION_FIELD.Type]: NOTIFICATION_TYPE.AgentError, [NOTIFICATION_FIELD.Error]: 'Required MCP server `broken_required` failed during startup: initialization failed.' },
      entry: { kind: 'text', text: 'Required MCP server `broken_required` failed during startup: initialization failed.' },
    },
  ])('draws the notice that the Worker writes: $entry.text', ({ notice, entry }) => {
    expect(classifyMessage(input(undefined, {
      old_seqs: [],
      messages: [notice],
    }, AgentProvider.MUSE_CODE))).toEqual({
      kind: 'notification',
      entries: [entry],
    })
  })
})

describe('classifyMuseMessage verdicts of the review model', () => {
  const refusal = {
    jsonrpc: '2.0',
    method: 'approval/resolved',
    params: {
      approvalId: 'approval',
      decision: 'abort',
      itemId: 'approval',
      policyResult: 'deny',
      resolvedBy: 'llmJudge',
      sessionId: 'session',
      stageEvidence: [],
      turnId: 'turn',
    },
  }
  const marked = {
    nativeReview: {
      subject: { kind: 'shell', command: 'echo hi > refuse.txt && echo DONE-refuse' },
    },
  }

  it('draws the verdict that the Worker marked as an auto-review row', () => {
    expect(providerRow(AgentProvider.MUSE_CODE, refusal, { supplementalContent: marked })).toEqual({
      kind: 'notification',
      thread: {
        entries: [
          {
            kind: 'auto-review',
            reviewId: 'approval',
            outcome: 'denied',
            action: 'echo hi > refuse.txt && echo DONE-refuse',
            approvable: false,
          },
        ],
      },
    })
  })

  it('draws the escalation that the Worker marked with the reason of the model', () => {
    const escalation = {
      jsonrpc: '2.0',
      method: 'approval/requested',
      params: {
        approvalId: 'approval',
        judgeEscalated: true,
        reviewerReason: 'A person must decide.',
        sessionId: 'session',
        subject: { kind: 'shell', command: 'echo hi > escalate.txt' },
        turnId: 'turn',
      },
    }
    expect(providerRow(AgentProvider.MUSE_CODE, escalation, {
      supplementalContent: { nativeReview: {} },
    })).toEqual({
      kind: 'notification',
      thread: {
        entries: [
          {
            kind: 'auto-review',
            reviewId: 'approval',
            outcome: 'escalated',
            rationale: 'A person must decide.',
            action: 'echo hi > escalate.txt',
            approvable: false,
          },
        ],
      },
    })
  })

  it.each([
    ['the model', 'llmJudge'],
    ['a person', 'user'],
  ])('keeps the settlement by %s that a notification thread holds hidden', (_label, resolvedBy) => {
    expect(classifyMessage(input(undefined, {
      old_seqs: [],
      messages: [
        {
          ...refusal,
          params: { ...refusal.params, resolvedBy },
        },
      ],
    }, AgentProvider.MUSE_CODE))).toEqual({ kind: 'hidden' })
  })
})
