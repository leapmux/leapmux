import type { ToolFailureFixture, ToolVocabularyCheck } from '~/test-support/toolVocabulary'
import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { providerToolCall } from '~/test-support/toolCallFixture'
import { describeToolFailureLadder, describeToolResultCorpus } from '~/test-support/toolResultCases'
import { fixturesOnTheUncategorizedKind, openingFrameOf } from '~/test-support/toolVocabulary'
import { DEVIN_TOOL_KINDS } from './toolKinds'
import { DEVIN_BRANCH_TOOLS, DEVIN_TOOL_RESULTS } from './toolResults.fixtures'
import '~/components/chat/providers'

const EXPECTED: Readonly<Record<string, string>> = {
  ...DEVIN_TOOL_KINDS,
  ...DEVIN_BRANCH_TOOLS,
}

const KINDS: ToolVocabularyCheck = {
  names: Object.keys(EXPECTED),
  kindOf: () => 'other',
  generic: {},
  fallback: 'other',
}

// Each name comes from the keys of the fixture table, so the lookup misses for the type alone.
function callOf(name: string) {
  const fixture = DEVIN_TOOL_RESULTS.fixtures[name]
  return fixture === undefined
    ? null
    : providerToolCall(AgentProvider.DEVIN, fixture.payload, fixture.options)
}
const failureCallOf = (fixture: ToolFailureFixture) => providerToolCall(AgentProvider.DEVIN, fixture.payload, fixture.options)

/** The `tool_call` that opened each fixture, read alone as a call that still runs. */
function requestCallOf(name: string) {
  const fixture = DEVIN_TOOL_RESULTS.fixtures[name]
  const frame = fixture === undefined
    ? null
    : openingFrameOf(fixture)
  return frame === null
    ? null
    : providerToolCall(AgentProvider.DEVIN, frame)
}

describe('devin tool results', () => {
  it('keeps every fixture off the uncategorized kind', () => {
    expect(fixturesOnTheUncategorizedKind(DEVIN_TOOL_RESULTS, callOf), 'A fixture reached the uncategorized kind.').toStrictEqual([])
  })

  it('answers each fixture with the kind that its name states', () => {
    for (const [name, kind] of Object.entries(EXPECTED)) {
      const call = callOf(name)
      expect(call, name).not.toBeNull()
      expect(call!.kind, name).toBe(kind)
      expect(call!.name, name).toBe(name)
    }
  })

  describeToolResultCorpus(KINDS, DEVIN_TOOL_RESULTS, callOf)
  describeToolFailureLadder(DEVIN_TOOL_RESULTS, { callOf, failureCallOf, requestCallOf })
})
