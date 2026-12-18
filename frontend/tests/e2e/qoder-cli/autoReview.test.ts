import { describe, expect, it } from 'vitest'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { matchesRequest } from '../helpers/mockModelScript'
import { bashToolCall } from '../helpers/providerToolCalls'
import { QODER_REVIEWER_POLICY, qoderAutoReviewRule, qoderReviewedBashCall } from './autoReview'

describe('qoderAutoReviewRule', () => {
  it.each([false, true])('preserves the native shouldBlock value %s', (shouldBlock) => {
    const rule = qoderAutoReviewRule('review', shouldBlock, 'The fixture supplies this decision.')
    expect(JSON.parse(rule.respond.text!)).toEqual({ shouldBlock, reason: 'The fixture supplies this decision.' })
    expect(matchesRequest(rule.when, {
      protocol: 'openai-chat-completions',
      body: {},
      systemText: 'You are a security monitor for an autonomous AI coding agent.\n\n## Context\nReturn shouldBlock and reason.',
      userText: 'Inspect this tool.',
    })).toBe(true)
    expect(matchesRequest(rule.when, {
      protocol: 'openai-chat-completions',
      body: {},
      systemText: 'You are the coding agent.',
      userText: QODER_REVIEWER_POLICY,
    })).toBe(false)
  })

  it.each([
    ['', 'Reason'],
    [' ', 'Reason'],
    ['review', ''],
    ['review', ' '],
  ])('rejects an empty rule name or reason: %j, %j', (name, reason) => {
    expect(() => qoderAutoReviewRule(name, false, reason)).toThrow('requires a name and reason')
  })
})

describe('qoderReviewedBashCall', () => {
  it('marks the Qoder Bash call as risky, so the Auto mode reviewer decides it', () => {
    const plain = bashToolCall(AgentProvider.QODER, 'call-1', 'printf x > file.txt')
    expect(qoderReviewedBashCall('call-1', 'printf x > file.txt')).toEqual({
      ...plain,
      arguments: { ...plain.arguments, risk: true },
    })
  })
})
