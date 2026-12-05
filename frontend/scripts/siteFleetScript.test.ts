import type { MockModelRule } from '../tests/e2e/helpers/mockModelScript'
import { describe, expect, it } from 'vitest'
import { lastUserText, matchesRequest, resolveStepCaptures } from '../tests/e2e/helpers/mockModelScript'
import { SAVE_BUTTON_SOURCE } from './siteBrowserPage'
import { BROWSER_APPROVAL_TURN, BROWSER_PICK_TURN, BROWSER_TAB_TURN, BROWSER_WORKFLOW_TURN, browserTabRules } from './siteFleetScript'

const PAGE_URL = 'http://localhost:43123/settings'

/** A Claude Code request whose last user message is `text`. */
function claudeRequest(text: string): unknown {
  return {
    model: 'claude-test',
    messages: [
      {
        role: 'user',
        content: [
          { type: 'text', text },
        ],
      },
    ],
  }
}

function openRule(): MockModelRule {
  const rule = browserTabRules().find(candidate => candidate.name === 'browser-tab-open')
  if (!rule)
    throw new Error('browserTabRules has no browser-tab-open rule.')
  return rule
}

/** The command of the Bash call that `rule` answers `body` with, after its captures resolve. */
function resolvedCommand(rule: MockModelRule, body: unknown): string {
  const resolved = resolveStepCaptures(rule.respond, body)
  if (!('step' in resolved))
    throw new Error(`The capture ${resolved.unmatchedCapture} matched nothing.`)
  return JSON.stringify(resolved.step.toolCalls)
}

describe('browserTabRules', () => {
  it('opens the URL of a prompt that states it as plain text', () => {
    expect(resolvedCommand(openRule(), claudeRequest(BROWSER_TAB_TURN.prompt(PAGE_URL)))).toContain(`leapmux browser open ${PAGE_URL} && leapmux browser snapshot -i`)
  })

  it('opens the URL of a prompt that the composer sent as Markdown', () => {
    for (const sent of [
      // A typed URL stays text, and the GFM autolink rule escapes its colon.
      PAGE_URL.replace('://', String.raw`\://`),
      // A parsed URL becomes a link.
      `<${PAGE_URL}>`,
      `[${PAGE_URL}](${PAGE_URL})`,
    ]) {
      const body = claudeRequest(BROWSER_TAB_TURN.prompt(sent))
      expect(resolvedCommand(openRule(), body), sent).toContain(`leapmux browser open ${PAGE_URL} &&`)
    }
  })

  it('finds no URL in a request that holds no URL of the settings page', () => {
    const resolved = resolveStepCaptures(openRule().respond, claudeRequest(BROWSER_TAB_TURN.prompt('http://localhost:43123/other')))
    expect(resolved).toEqual({ unmatchedCapture: 'port' })
  })

  it('splits the tile before opening the requested URL directly in it', () => {
    const rule = browserTabRules().find(candidate => candidate.name === 'browser-workflow-open')
    expect(rule).toBeDefined()
    const command = resolvedCommand(rule!, claudeRequest(BROWSER_WORKFLOW_TURN.prompt(PAGE_URL)))
    const split = command.indexOf('leapmux tile split self -q')
    const open = command.indexOf('leapmux browser open --tile')
    expect(split).toBeGreaterThanOrEqual(0)
    expect(open).toBeGreaterThan(split)
    expect(command).toContain(PAGE_URL)
    expect(command).not.toContain('leapmux browser fill')
    expect(command).not.toContain('leapmux browser snapshot')
  })

  it('lists the rule of each tool result before the rule of its prompt, which the result request matches also', () => {
    expect(browserTabRules().map(rule => rule.name)).toEqual([
      'browser-pick-reply',
      'browser-pick-read-source',
      'browser-approval-result',
      'browser-approval-read',
      'browser-workflow-result',
      'browser-workflow-snapshot',
      'browser-workflow-fill',
      'browser-workflow-open',
      'browser-tab-open-result',
      'browser-tab-open',
    ])
  })

  it('chooses the rule for each request by its most recent turn', () => {
    const sent = (messages: unknown[]) => {
      const body = { model: 'claude-test', messages }
      const rule = browserTabRules().find(candidate => matchesRequest(candidate.when, {
        protocol: 'anthropic-messages',
        systemText: '',
        userText: lastUserText('anthropic-messages', body),
        body,
      }))
      return rule?.name
    }
    const user = (text: string) => ({
      role: 'user',
      content: [
        { type: 'text', text },
      ],
    })
    const call = (id: string) => ({
      role: 'assistant',
      content: [
        {
          type: 'tool_use',
          id,
          name: 'Bash',
          input: { command: 'leapmux browser snapshot -i' },
        },
      ],
    })
    const result = (id: string, content = 'ok') => ({
      role: 'user',
      content: [
        { type: 'tool_result', tool_use_id: id, content },
      ],
    })
    const answer = (text: string) => ({
      role: 'assistant',
      content: [
        { type: 'text', text },
      ],
    })
    const openTurn = [
      user(BROWSER_TAB_TURN.prompt(PAGE_URL)),
      call(BROWSER_TAB_TURN.callId),
      result(BROWSER_TAB_TURN.callId),
    ]

    expect(sent(openTurn.slice(0, 1))).toBe('browser-tab-open')
    expect(sent(openTurn)).toBe('browser-tab-open-result')
    const workflowTurn = [
      user(BROWSER_WORKFLOW_TURN.prompt(PAGE_URL)),
    ]
    expect(sent(workflowTurn)).toBe('browser-workflow-open')
    const workflowOpened = [
      ...workflowTurn,
      call(BROWSER_WORKFLOW_TURN.openCallId),
      result(BROWSER_WORKFLOW_TURN.openCallId, 'opened a new browser tab'),
    ]
    expect(sent(workflowOpened)).toBe('browser-workflow-fill')
    const workflowFilled = [
      ...workflowOpened,
      call(BROWSER_WORKFLOW_TURN.fillCallId),
      result(BROWSER_WORKFLOW_TURN.fillCallId),
    ]
    expect(sent(workflowFilled)).toBe('browser-workflow-snapshot')
    const workflowRead = [
      ...workflowFilled,
      call(BROWSER_WORKFLOW_TURN.snapshotCallId),
    ]
    expect(sent([
      ...workflowRead,
      result(BROWSER_WORKFLOW_TURN.snapshotCallId, 'textbox "Billing email" value="accounts@acme.dev"'),
    ])).toBe('browser-workflow-result')
    expect(sent([
      ...workflowRead,
      result(BROWSER_WORKFLOW_TURN.snapshotCallId, 'textbox "Billing email" value="billing@acme.dev"'),
    ])).toBeUndefined()
    const source = `${SAVE_BUTTON_SOURCE.file}:${SAVE_BUTTON_SOURCE.line}:${SAVE_BUTTON_SOURCE.column}`
    const pickBlock = ['```leapmux-browser-pick', `source: ${source}`, '```'].join('\n')
    const pickTurn = [
      ...openTurn,
      answer(BROWSER_TAB_TURN.answer),
      user(`${BROWSER_PICK_TURN.note}\n\n${pickBlock}`),
    ]
    expect(sent(pickTurn)).toBe('browser-pick-read-source')
    expect(sent([
      ...pickTurn,
      call(BROWSER_PICK_TURN.readCallId),
      result(BROWSER_PICK_TURN.readCallId, [
        '<form id="billing" novalidate>',
        '<input id="email" type="email" value="billing@acme.dev">',
      ].join('\n')),
    ])).toBe('browser-pick-reply')
    expect(sent([
      ...pickTurn,
      call(BROWSER_PICK_TURN.readCallId),
      result(BROWSER_PICK_TURN.readCallId, [
        '<form id="billing" novalidate>',
        '<input id="email" type="email" name="email" value="billing@acme.dev">',
      ].join('\n')),
    ])).toBeUndefined()
    expect(sent([
      user(BROWSER_PICK_TURN.note),
    ])).toBeUndefined()
    const approvalTurn = [
      ...openTurn,
      answer(BROWSER_TAB_TURN.answer),
      user(BROWSER_APPROVAL_TURN.prompt),
    ]
    expect(sent(approvalTurn)).toBe('browser-approval-read')
    expect(sent([
      ...approvalTurn,
      call(BROWSER_APPROVAL_TURN.callId),
      result(BROWSER_APPROVAL_TURN.callId),
    ])).toBe('browser-approval-result')
  })

  it('reads the page again in the approval turn, so its snapshot waits for the user\'s approval', () => {
    const rule = browserTabRules().find(candidate => candidate.name === 'browser-approval-read')
    expect(rule && resolvedCommand(rule, claudeRequest(BROWSER_APPROVAL_TURN.prompt))).toContain('leapmux browser snapshot -i')
  })
})
