import { describe, expect, it } from 'vitest'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { mockScenarioPrompt } from '../helpers/mockModelScenario'
import { runningChildOptions } from './scenarios'

describe('runningChildOptions', () => {
  function options(id: string, choice: { background?: boolean } = {}) {
    return runningChildOptions({
      provider: AgentProvider.QODER,
      prompt: text => mockScenarioPrompt(id, text),
      textStep: text => ({ text }),
    }, choice)
  }

  it('states a foreground child when the caller states no choice, so the parent answers once after the child', () => {
    const child = options('qoder-foreground-child')
    expect(child.spawn.arguments).toMatchObject({ run_in_background: false })
    expect(child.parentSteps).toEqual([
      {
        toolCalls: [child.spawn],
      },
      { text: 'The native parent completed.' },
    ])
  })

  it('answers the parent once more, in the turn of the task notification, for a child in the background', () => {
    const child = options('qoder-background-child', { background: true })
    expect(child.spawn.arguments).toMatchObject({ run_in_background: true })
    expect(child.parentSteps).toEqual([
      {
        toolCalls: [child.spawn],
      },
      { text: 'The native parent continued while its child ran.' },
      { text: 'The native parent read the notice of its completed child.' },
    ])
  })

  it('keeps the held child script and the selection text of the defaults for both choices', () => {
    for (const background of [false, true]) {
      const child = options(`qoder-child-${background}`, { background })
      expect(child.child?.finalStep).toEqual({ text: 'NATIVECHILDCOMPLETE' })
      expect(child.rowText).toBe(child.spawn.arguments?.description)
      expect(child.allowExistingRows).toBe(false)
    }
  })
})
