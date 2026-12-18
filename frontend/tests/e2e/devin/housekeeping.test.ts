import { describe, expect, it } from 'vitest'
import { DEVIN_ALT_MODEL_ID, DEVIN_COMPACTION_MODEL, DEVIN_MODEL_ID } from '../helpers/devinSurface'
import { DEVIN_JUDGE_MODEL } from '../helpers/devinWire'
import { matchesRequest } from '../helpers/mockModelScript'
import { DEVIN_HOUSEKEEPING_RULES, requestsOfModel } from './housekeeping'

/** One request of Devin, as the mock projects it into a Chat Completions body. */
function request(model: string, userText = 'Reply once.') {
  return {
    protocol: 'openai-chat-completions' as const,
    path: '/exa.api_server_pb.ApiServerService/GetChatMessage',
    body: {
      model,
      messages: [
        { role: 'user', content: userText },
      ],
    },
    systemText: 'You are Devin.',
    userText,
  }
}

/** The names of the rules that match one request, in registration order. */
function matchingNames(model: string, userText?: string): string[] {
  return DEVIN_HOUSEKEEPING_RULES.filter(rule => matchesRequest(rule.when, request(model, userText))).map(rule => rule.name)
}

describe('DEVIN_HOUSEKEEPING_RULES', () => {
  // The model script accepts each rule name once, so a spec rule for another answer needs another name.
  it('gives each rule its own name and high priority', () => {
    const names = DEVIN_HOUSEKEEPING_RULES.map(rule => rule.name)
    expect(new Set(names).size).toBe(names.length)
    expect(DEVIN_HOUSEKEEPING_RULES.every(rule => rule.priority === 'high')).toBe(true)
  })

  it('answers the summary and the judgment through exactly their own rule', () => {
    expect(matchingNames(DEVIN_COMPACTION_MODEL)).toEqual(['devin-compaction-summary'])
    expect(matchingNames(DEVIN_JUDGE_MODEL)).toEqual(['devin-tool-judgment'])
  })

  it.each([DEVIN_MODEL_ID, DEVIN_ALT_MODEL_ID])('matches no rule on a turn of %s', (model) => {
    expect(matchingNames(model)).toEqual([])
    // A message that quotes a model name is no request of that model.
    expect(matchingNames(model, `Use "${DEVIN_COMPACTION_MODEL}".`)).toEqual([])
  })
})

describe('requestsOfModel', () => {
  it('separates a model from one whose name starts with the same text', () => {
    expect(matchesRequest(requestsOfModel('devin-e2e-alt'), request(DEVIN_ALT_MODEL_ID))).toBe(false)
    expect(matchesRequest(requestsOfModel(DEVIN_ALT_MODEL_ID), request(DEVIN_ALT_MODEL_ID))).toBe(true)
  })
})
