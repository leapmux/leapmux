import type { MockModelRule } from '../../tests/e2e/helpers/mockModelScript'
import { readFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { lastUserText, matchesRequest } from '../../tests/e2e/helpers/mockModelScript'
import { README_CONTENT } from '../siteFixtures'
import { QUICK_START_AGENTS, quickStartRules } from './quick-start'

const REPO = '/home/dev/code/payments-api'
const { explore, readmeFix } = QUICK_START_AGENTS

/** The first rule that answers a Claude Code request with one user prompt and the IDs of its finished calls. */
function answeringRule(prompt: string, ...finishedCallIds: string[]): MockModelRule | undefined {
  const body = {
    messages: [
      {
        role: 'user',
        content: [
          { type: 'text', text: prompt },
        ],
      },
      ...finishedCallIds.flatMap(id => [
        {
          role: 'assistant',
          content: [
            {
              type: 'tool_use',
              id,
              name: 'Read',
              input: {},
            },
          ],
        },
        {
          role: 'user',
          content: [
            { type: 'tool_result', tool_use_id: id, content: 'ok' },
          ],
        },
      ]),
    ],
  }
  return quickStartRules(REPO).find(rule => matchesRequest(rule.when, {
    protocol: 'anthropic-messages',
    systemText: '',
    userText: lastUserText('anthropic-messages', body),
    body,
  }))
}

/** Each agent calls its tools one after another, until a rule answers with no further call. */
function playTurn(prompt: string): string[] {
  const finished: string[] = []
  for (let step = 0; step < 5; step++) {
    const rule = answeringRule(prompt, ...finished)
    const calls = rule?.respond.toolCalls ?? []
    if (calls.length === 0) {
      return [
        ...finished,
        rule?.respond.text ?? '',
      ]
    }
    finished.push(...calls.map(call => call.id))
  }
  throw new Error('The turn does not end.')
}

describe('the Quick Start scene', () => {
  it('uses the branches and the prompts that the page tells the reader to type', () => {
    const page = readFileSync(resolve(import.meta.dirname, '../../../site/content/docs/getting-started/quick-start.md'), 'utf8')
    for (const agent of [explore, readmeFix]) {
      expect(page).toContain(agent.prompt)
      expect(page).toContain(`\`${agent.branch}\``)
    }
  })

  it('answers the first prompt with the five sentences that it asks for', () => {
    expect(explore.answer.split(/(?<=\.)\s/)).toHaveLength(5)
    expect(explore.answer).toContain(explore.marker)
  })

  it('changes one sentence that the README of the repository holds once', () => {
    expect(README_CONTENT.split(readmeFix.before)).toHaveLength(2)
    expect(README_CONTENT).not.toContain(readmeFix.after)
    expect(readmeFix.answer).toContain(readmeFix.marker)
  })

  it('ends each turn with the answer of its agent', () => {
    expect(playTurn(explore.prompt).at(-1)).toBe(explore.answer)
    expect(playTurn(readmeFix.prompt).at(-1)).toBe(readmeFix.answer)
  })

  it('reads and edits only files in the worktree of each agent', () => {
    const paths = quickStartRules(REPO).flatMap(rule => (rule.respond.toolCalls ?? []).map(call => (call.arguments as { file_path?: string }).file_path))
    expect(paths).toEqual([
      join(`${REPO}-worktrees`, 'explore', 'README.md'),
      join(`${REPO}-worktrees`, 'readme-fix', 'README.md'),
      join(`${REPO}-worktrees`, 'readme-fix', 'README.md'),
    ])
  })
})
