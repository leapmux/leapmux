import type { Page } from '@playwright/test'
import type { AgentChatMessage } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import type { ManagedNativeScenarioContext } from './nativeScenario'
import { create } from '@bufbuild/protobuf'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fakeLocator } from '~/test-support/fakeLocator'
import { AgentChatMessageSchema, ContentCompression } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { expectSecretKeptNowhere, expectSecretSentAndRedacted, SECRET_PLACEHOLDER, SECRET_SENT, testSecret } from './secretRequest'

/** The page steps, the stored messages, and the answers of one test. */
const state = vi.hoisted(() => ({
  events: [] as string[],
  messages: [] as AgentChatMessage[],
  /** The texts of the saved answers on the page. */
  savedAnswers: [] as string[],
  /** The text of the page, which the negative text check reads. */
  bodyText: '',
}))

vi.mock('./nativeMessages', async importOriginal => ({
  ...await importOriginal<typeof import('./nativeMessages')>(),
  readAllAgentMessages: async (_context: unknown, agentId: string) => {
    state.events.push(`read messages of ${agentId}`)
    return state.messages
  },
}))
vi.mock('./nativeScenario', () => ({
  selectedAgentTabId: async () => 'agent-1',
}))
vi.mock('./ui', () => ({
  savedControlAnswer: () => fakeLocator((check) => {
    state.events.push(`saved answers ${check.expression}`)
    const count = state.savedAnswers.length
    return { matches: count === check.expectedNumber, received: count }
  }, {
    filter: ({ hasText }: { hasText: string }) => fakeLocator((check) => {
      state.events.push(`saved answer ${hasText} ${check.expression}`)
      const count = state.savedAnswers.filter(answer => answer.includes(hasText)).length
      return { matches: count === check.expectedNumber, received: count }
    }),
  }),
}))

const text = new TextEncoder()

/** A stored message whose content is the JSON of `body`. */
function message(id: string, body: unknown): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id,
    seq: 1n,
    content: text.encode(JSON.stringify(body)),
    contentCompression: ContentCompression.NONE,
  })
}

const SECRET = 'sk-e2e-unit-secret'

function context(): Pick<ManagedNativeScenarioContext, 'page' | 'leapmuxServer'> {
  const page = {
    reload: async () => {
      state.events.push('reload')
      return null
    },
    locator: (selector: string) => fakeLocator((check) => {
      state.events.push(`${selector} ${check.expression}`)
      const contains = (check.expectedText ?? []).some(expected => expected.string !== undefined && state.bodyText.includes(expected.string))
      return { matches: contains, received: state.bodyText }
    }),
  } as unknown as Page
  return {
    page,
    leapmuxServer: { hubUrl: 'http://unit.invalid', adminToken: 'unit-token', workerId: 'worker' },
  }
}

beforeEach(() => {
  state.events = []
  state.messages = [
    message('answer', {
      decision: { value: SECRET_PLACEHOLDER },
    }),
    message('result', { text: 'FORM_ROUND_TRIP_OK' }),
  ]
  state.savedAnswers = [SECRET_SENT]
  state.bodyText = `The tool ran. ${SECRET_SENT}`
})

describe('testSecret', () => {
  it('returns a new marker in the shape of an API key for each call', () => {
    const first = testSecret()
    expect(first).toMatch(/^sk-e2e-[0-9a-f]{32}$/)
    expect(testSecret()).not.toBe(first)
  })
})

describe('expectSecretSentAndRedacted', () => {
  it('checks the saved answer and the page before and after a reload, then the stored messages', async () => {
    await expectSecretSentAndRedacted(context(), SECRET)
    expect(state.events).toEqual([
      `saved answer ${SECRET_SENT} to.have.count`,
      'body to.have.text',
      'reload',
      `saved answer ${SECRET_SENT} to.have.count`,
      'body to.have.text',
      'read messages of agent-1',
    ])
  })

  it('fails when a stored message holds the secret', async () => {
    state.messages.push(message('echo', {
      content: [
        { text: `The key is ${SECRET}.` },
      ],
    }))
    await expect(expectSecretSentAndRedacted(context(), SECRET)).rejects.toThrow('no stored message holds the secret')
  })

  it('fails when no stored message holds the placeholder', async () => {
    state.messages = [
      message('result', { text: 'FORM_ROUND_TRIP_OK' }),
    ]
    await expect(expectSecretSentAndRedacted(context(), SECRET)).rejects.toThrow('placeholder of the secret')
  })

  it('fails when the page shows the secret', async () => {
    state.bodyText = `The key is ${SECRET}.`
    await expect(expectSecretSentAndRedacted(context(), SECRET)).rejects.toThrow('the page never shows the secret')
    expect(state.events).not.toContain('reload')
  })

  it('fails when the transcript holds no saved answer that sent a secret', async () => {
    state.savedAnswers = ['Approved']
    await expect(expectSecretSentAndRedacted(context(), SECRET)).rejects.toThrow(`the saved answer reads ${SECRET_SENT}`)
  })

  it('refuses an empty secret before it reads the page', async () => {
    await expect(expectSecretSentAndRedacted(context(), ' ')).rejects.toThrow('needs the secret')
    expect(state.events).toEqual([])
  })
})

describe('expectSecretKeptNowhere', () => {
  it('requires the saved answer that the caller states, and no placeholder', async () => {
    state.savedAnswers = ['Cancelled']
    state.messages = [
      message('answer', { action: 'cancel' }),
    ]
    const messages = await expectSecretKeptNowhere(context(), SECRET, 'Cancelled')
    expect(messages.map(stored => stored.id)).toEqual(['answer'])
    expect(state.events).toContain('saved answer Cancelled to.have.count')
  })

  it('requires no saved answer for an answer that never reached the agent', async () => {
    state.savedAnswers = []
    state.messages = [
      message('result', { text: 'OpenCode refused to store PROBE_KEY (HTTP 400)' }),
    ]
    await expectSecretKeptNowhere(context(), SECRET, null)
    expect(state.events).toEqual([
      'saved answers to.have.count',
      'body to.have.text',
      'reload',
      'saved answers to.have.count',
      'body to.have.text',
      'read messages of agent-1',
    ])
  })

  it('fails when the transcript saved an answer that should never have reached the agent', async () => {
    state.savedAnswers = [SECRET_SENT]
    await expect(expectSecretKeptNowhere(context(), SECRET, null)).rejects.toThrow('the transcript holds no saved answer')
  })

  it('fails when a stored message holds the secret that the user withdrew', async () => {
    state.savedAnswers = ['Cancelled']
    state.messages = [
      message('draft', { value: SECRET }),
    ]
    await expect(expectSecretKeptNowhere(context(), SECRET, 'Cancelled')).rejects.toThrow('no stored message holds the secret')
  })
})
