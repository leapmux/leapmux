import { describe, expect, it } from 'vitest'
import { MUSE_SUPPLEMENT_FIELD } from '~/generated/contracts/muse-protocol'
import { museReviewAction, museReviewVerdictEntry } from './review'

// The fields of the frames that Muse Code 1.5.0 sent to a live probe, where the review
// model of :auto-review approved, refused, and escalated a shell command.
const SUBJECT = {
  command: 'echo hi > inside.txt && echo DONE-echo',
  kind: 'shell',
  stages: [
    {
      argv: ['echo', 'hi'],
      argvComplete: false,
      position: 1,
      requirementId: { approvalId: 'approved-id', sourceIndex: 0 },
      resolution: { kind: 'unresolved' },
      totalStages: 2,
    },
  ],
  workspaceRoot: '/probe/repo',
}

function resolved(decision: string) {
  return {
    jsonrpc: '2.0',
    method: 'approval/resolved',
    params: {
      approvalId: 'approved-id',
      decidedAt: '2026-12-17T09:40:23.510029Z',
      decision,
      itemId: 'approved-id',
      policyResult: decision === 'approved'
        ? 'allow'
        : 'deny',
      resolvedBy: 'llmJudge',
      sessionId: 'session',
      stageEvidence: [
        {
          argv: ['echo', 'hi'],
          position: 1,
          requirementId: { approvalId: 'approved-id', sourceIndex: 0 },
          resolution: { kind: 'allowOnce' },
          totalStages: 2,
        },
      ],
      turnId: 'turn',
      viewCursor: 'v14:session:13',
    },
  }
}

function escalated(method: 'approval/request' | 'approval/requested', judgeEscalated: unknown = true) {
  return {
    ...(method === 'approval/request'
      ? { id: 1 }
      : {}),
    jsonrpc: '2.0',
    method,
    params: {
      approvalId: 'escalated-id',
      judgeEscalated,
      reviewerReason: 'The probe asks for a escalate verdict.',
      sessionId: 'session',
      subject: { ...SUBJECT, command: 'echo hi > escalate.txt && echo DONE-escalate' },
      toolName: 'bash',
      turnId: 'turn',
    },
  }
}

const marked = (review: Record<string, unknown> = { subject: SUBJECT }) => ({ [MUSE_SUPPLEMENT_FIELD.Review]: review })

describe('museReviewVerdictEntry', () => {
  it.each([
    ['approved', 'approved'],
    ['approvedForSession', 'approved'],
    ['approvedPolicyAmendment', 'approved'],
    ['abort', 'denied'],
    ['denied', 'denied'],
    ['deniedPolicyAmendment', 'denied'],
    ['timedOut', 'timed-out'],
    ['futureDecision', 'unknown'],
  ] as const)('reads the %s decision of the model as the %s outcome, with the command of the review', (decision, outcome) => {
    expect(museReviewVerdictEntry(resolved(decision), marked())).toEqual({
      kind: 'auto-review',
      reviewId: 'approved-id',
      outcome,
      action: 'echo hi > inside.txt && echo DONE-echo',
      approvable: false,
    })
  })

  it('states the outcome alone for a verdict whose review the Worker missed', () => {
    expect(museReviewVerdictEntry(resolved('approved'), marked({}))).toEqual({
      kind: 'auto-review',
      reviewId: 'approved-id',
      outcome: 'approved',
      action: '',
      approvable: false,
    })
  })

  it.each(['approval/request', 'approval/requested'] as const)('reads an escalation in %s with the reason of the model and its own subject', (method) => {
    expect(museReviewVerdictEntry(escalated(method), marked())).toEqual({
      kind: 'auto-review',
      reviewId: 'escalated-id',
      outcome: 'escalated',
      rationale: 'The probe asks for a escalate verdict.',
      action: 'echo hi > escalate.txt && echo DONE-escalate',
      approvable: false,
    })
  })

  it('reads the subject of the review when the escalation frame states none', () => {
    const frame = escalated('approval/requested')
    const { subject: _omitted, ...params } = frame.params
    expect(museReviewVerdictEntry({
      ...frame,
      params: { ...params, reviewerReason: '  ' },
    }, marked())).toEqual({
      kind: 'auto-review',
      reviewId: 'escalated-id',
      outcome: 'escalated',
      action: 'echo hi > inside.txt && echo DONE-echo',
      approvable: false,
    })
  })

  it.each([
    [
      'a frame without the mark of the Worker',
      resolved('approved'),
      undefined,
    ],
    [
      'a frame whose mark is no object',
      resolved('approved'),
      { [MUSE_SUPPLEMENT_FIELD.Review]: 'review' },
    ],
    [
      'a supplement that is no object',
      resolved('approved'),
      'review',
    ],
    [
      'a request that states no escalation',
      escalated('approval/requested', false),
      marked(),
    ],
    [
      'a request whose escalation is no boolean',
      escalated('approval/requested', 'true'),
      marked(),
    ],
    [
      'an update of the approval',
      {
        ...resolved('approved'),
        method: 'approval/updated',
      },
      marked(),
    ],
    [
      'a verdict without an approval ID',
      {
        ...resolved('approved'),
        params: {
          ...resolved('approved').params,
          approvalId: ' ',
        },
      },
      marked(),
    ],
    [
      'a frame without params',
      { method: 'approval/resolved' },
      marked(),
    ],
  ])('reads no verdict from %s', (_label, frame, supplemental) => {
    expect(museReviewVerdictEntry(frame, supplemental)).toBeNull()
  })
})

describe('museReviewAction', () => {
  it.each([
    [
      'the command of a shell subject',
      { kind: 'shell', command: '  make clean  ' },
      'make clean',
    ],
    [
      'the tool and the path of a file access',
      {
        kind: 'fileAccess',
        toolName: 'write_file',
        access: 'write',
        path: '../outside.txt',
      },
      'write_file ../outside.txt',
    ],
    [
      'the tool and the host of a network access',
      {
        kind: 'network',
        toolName: 'web_fetch',
        host: 'example.com',
        port: 443,
      },
      'web_fetch example.com',
    ],
    [
      'the tool and the process of a process control',
      {
        kind: 'process',
        toolName: 'kill',
        access: 'control',
        target: 'node (pid 42)',
      },
      'kill node (pid 42)',
    ],
    [
      'the tool of another subject',
      { kind: 'tool', toolName: 'mcp__docs__search' },
      'mcp__docs__search',
    ],
    ['nothing for an empty subject', {}, ''],
    ['nothing for no subject', undefined, ''],
  ])('states %s', (_label, subject, action) => {
    expect(museReviewAction(subject)).toBe(action)
  })
})
