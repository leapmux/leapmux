import type { ControlRequest } from '~/stores/control.store'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { ControlResponseState } from '~/generated/proto/leapmux/v1/agent_pb'
import { localStorageSet, resetBrowserStorageForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { testControlRequest, testFaultedControlRequest } from '~/test-support/controlRequests'
import { controlAcceptsComposerText, controlEditorPurpose, controlPromptSurface, controlStateStorageKey, savedControlCurrentPage } from './controlResponseState'

function req(overrides: Partial<ControlRequest>): ControlRequest {
  return testControlRequest({ agentId: 'a1', requestId: 'r1', ...overrides })
}

describe('controlAcceptsComposerText', () => {
  it('returns true when no control request is shown', () => {
    expect(controlAcceptsComposerText(null)).toBe(true)
  })

  it.each([
    {
      label: 'permission prompt with feedback editor',
      request: req({
        editorRole: 'feedback',
        prompt: { kind: 'permission', permission: { options: [] } },
      }),
    },
    {
      label: 'plan review with feedback editor',
      request: req({
        editorRole: 'feedback',
        prompt: { kind: 'plan', text: 'Plan details' },
      }),
    },
    {
      label: 'question prompt allowing custom text',
      request: req({
        editorRole: 'answer',
        prompt: {
          kind: 'question',
          questions: [{ question: 'Choice?', options: [{ label: 'A' }] }],
        },
      }),
    },
    {
      label: 'multi-page question where at least one page allows custom text',
      request: req({
        editorRole: 'answer',
        prompt: {
          kind: 'question',
          questions: [
            { question: 'Page 1?', options: [{ label: 'A' }], allowCustomText: false },
            { question: 'Page 2?', options: [{ label: 'B' }] },
          ],
        },
      }),
    },
    {
      label: 'question prompt with an empty question list',
      request: req({
        editorRole: 'answer',
        prompt: { kind: 'question', questions: [] },
      }),
    },
  ])('returns true for $label', ({ request }) => {
    expect(controlAcceptsComposerText(request)).toBe(true)
  })

  it.each([
    {
      label: 'dialog prompt with editorRole none',
      request: req({
        editorRole: 'none',
        prompt: { kind: 'dialog', dialog: { title: 'Confirm', variant: 'confirm' } },
      }),
    },
    {
      label: 'elicitation form with editorRole none',
      request: req({
        editorRole: 'none',
        prompt: { kind: 'elicitation', elicitation: { mode: 'form', message: 'Fill fields' } },
      }),
    },
    {
      label: 'choices-only question forbidding custom text on every page',
      request: req({
        editorRole: 'answer',
        prompt: {
          kind: 'question',
          questions: [
            { question: 'Page 1?', options: [{ label: 'A' }], allowCustomText: false },
            { question: 'Page 2?', options: [{ label: 'B' }], allowCustomText: false },
          ],
        },
      }),
    },
    {
      label: 'faulted payload',
      request: testFaultedControlRequest('malformed', { agentId: 'a1', requestId: 'r1' }),
    },
    {
      label: 'PENDING response state',
      request: req({
        editorRole: 'feedback',
        responseState: ControlResponseState.PENDING,
        prompt: { kind: 'plan', text: 'Plan' },
      }),
    },
    {
      label: 'DELIVERED response state',
      request: req({
        editorRole: 'feedback',
        responseState: ControlResponseState.DELIVERED,
        prompt: { kind: 'plan', text: 'Plan' },
      }),
    },
    {
      label: 'UNCERTAIN response state',
      request: req({
        editorRole: 'feedback',
        responseState: ControlResponseState.UNCERTAIN,
        prompt: { kind: 'plan', text: 'Plan' },
      }),
    },
    {
      label: 'UNSPECIFIED response state',
      request: req({
        editorRole: 'feedback',
        responseState: ControlResponseState.UNSPECIFIED,
        prompt: { kind: 'plan', text: 'Plan' },
      }),
    },
  ])('returns false for $label', ({ request }) => {
    expect(controlAcceptsComposerText(request)).toBe(false)
  })

  it('evaluates grouped non-blocking questions across every page in the group', () => {
    const restricted = req({
      requestId: 'q1',
      nonBlocking: true,
      editorRole: 'answer',
      prompt: {
        kind: 'question',
        questions: [{ question: 'Pick A', options: [{ label: 'A' }], allowCustomText: false }],
      },
    })
    const alsoRestricted = req({
      requestId: 'q2',
      nonBlocking: true,
      editorRole: 'answer',
      prompt: {
        kind: 'question',
        questions: [{ question: 'Pick B', options: [{ label: 'B' }], allowCustomText: false }],
      },
    })
    const allowsText = req({
      requestId: 'q3',
      nonBlocking: true,
      editorRole: 'answer',
      prompt: {
        kind: 'question',
        questions: [{ question: 'Explain', options: [{ label: 'C' }] }],
      },
    })

    expect(controlAcceptsComposerText(restricted, [restricted, alsoRestricted])).toBe(false)
    expect(controlAcceptsComposerText(restricted, [restricted, allowsText])).toBe(true)
  })
})

describe('controlEditorPurpose and controlPromptSurface', () => {
  it('evaluates per-page allowCustomText when currentPage is supplied and flattens grouped questions', () => {
    const q1 = req({
      requestId: 'q1',
      nonBlocking: true,
      editorRole: 'answer',
      prompt: {
        kind: 'question',
        questions: [{ question: 'Pick only', options: [{ label: 'A' }], allowCustomText: false }],
      },
    })
    const q2 = req({
      requestId: 'q2',
      nonBlocking: true,
      editorRole: 'answer',
      prompt: {
        kind: 'question',
        questions: [{ question: 'Explain', options: [{ label: 'B' }] }],
      },
    })

    const surface = controlPromptSurface(q1, [q1, q2])
    expect(surface?.kind).toBe('question')
    if (surface?.kind === 'question')
      expect(surface.questions.map(q => q.question)).toEqual(['Pick only', 'Explain'])

    expect(controlEditorPurpose(null)).toBeUndefined()
    expect(controlEditorPurpose(q1, [q1, q2], 0)).toBe('none')
    expect(controlEditorPurpose(q1, [q1, q2], 1)).toBe('answer')
    expect(controlEditorPurpose(q1, [q1, q2])).toBe('answer')
  })
})

describe('savedControlCurrentPage', () => {
  beforeEach(() => {
    resetBrowserStorageForTests()
    setStorageAccountForTests('u-1')
  })

  afterEach(() => {
    resetBrowserStorageForTests()
  })

  it('reads a valid persisted currentPage synchronously and rejects out-of-range or grouped entries', () => {
    const request = req({
      requestId: 'q-multi',
      claimToken: 'tok-1',
      editorRole: 'answer',
      prompt: {
        kind: 'question',
        questions: [
          { question: 'Page 1?', options: [{ label: 'A' }] },
          { question: 'Page 2?', options: [{ label: 'B' }], allowCustomText: false },
        ],
      },
    })
    const sibling = req({
      requestId: 'q-sibling',
      claimToken: 'tok-2',
      nonBlocking: true,
      editorRole: 'answer',
      prompt: {
        kind: 'question',
        questions: [{ question: 'Sibling?', options: [{ label: 'C' }] }],
      },
    })

    expect(savedControlCurrentPage(request)).toBeUndefined()
    expect(controlAcceptsComposerText(request, [], savedControlCurrentPage(request))).toBe(true)

    localStorageSet(controlStateStorageKey(request), { currentPage: 1 })
    expect(savedControlCurrentPage(request)).toBe(1)
    expect(controlAcceptsComposerText(request, [], savedControlCurrentPage(request))).toBe(false)

    // Multi-request non-blocking groups do not persist a cross-request page index.
    expect(savedControlCurrentPage(request, [request, sibling])).toBeUndefined()

    // Out-of-range persisted pages are ignored.
    localStorageSet(controlStateStorageKey(request), { currentPage: 5 })
    expect(savedControlCurrentPage(request)).toBeUndefined()
  })
})
