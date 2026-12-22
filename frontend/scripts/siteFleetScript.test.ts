import type { MockModelRule } from '../tests/e2e/helpers/mockModelScript'
import { join, normalize } from 'node:path'
import { describe, expect, it } from 'vitest'
import { AgentProvider } from '../src/generated/proto/leapmux/v1/agent_pb'
import { lastUserText, matchesRequest, resolveStepCaptures } from '../tests/e2e/helpers/mockModelScript'
import { SAVE_BUTTON_SOURCE } from './siteBrowserPage'
import { BACKOFF_OLD_SNIPPET, TOKEN_INITIAL, WEBHOOK_INITIAL } from './siteFixtures'
import { BROWSER_PICK_TURN, BROWSER_TAB_TURN, BROWSER_WORKFLOW_TURN, browserTabRules, PHONE_CLIP, phoneRules, phoneWorktreePath, QUEUE_CLIP, QUEUE_HOLD_PROMPT, queueClipRules, REVIEW_CLIP, reviewRules, reviewWorktreePath, TEAM_LEAD, TEAM_WORKERS, teamEditPath, teamRules, teamStartScript, teamWaitCommand, teamWorktreePath } from './siteFleetScript'
import { DEFAULT_CAPTURE_SLOWDOWN } from './siteVideoRecorder'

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

  it('gives each Bash call of the clip a description, which Claude Code shows as the title of its card', () => {
    const description = (name: string) => {
      const rule = browserTabRules().find(candidate => candidate.name === name)
      return (rule?.respond.toolCalls?.[0]?.arguments as { description?: string } | undefined)?.description
    }
    expect(description('browser-workflow-open')).toBe('Split the tile and open the billing page')
    expect(description('browser-workflow-fill')).toBe('Change the billing email')
    expect(description('browser-workflow-snapshot')).toBe('Read the page to check the billing email')
    expect(description('browser-pick-read-source')).toBe('Find the form, the email field, and Save in the page source')
  })

  it('opens the http URL of an address that the clip types without its scheme', () => {
    const rule = browserTabRules().find(candidate => candidate.name === 'browser-workflow-open')
    expect(rule).toBeDefined()
    const command = resolvedCommand(rule!, claudeRequest(BROWSER_WORKFLOW_TURN.prompt('localhost:43123/settings')))
    expect(command).toContain(String.raw`leapmux browser open --tile \"$right_tile\" http://localhost:43123/settings`)
  })

  it('lists the rule of each tool result before the rule of its prompt, which the result request matches also', () => {
    expect(browserTabRules().map(rule => rule.name)).toEqual([
      'browser-pick-reply',
      'browser-pick-read-source',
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
  })
})

describe('teamRules', () => {
  const repos = { paymentsMain: '/fixture/repos/payments-api' }
  const rules = () => teamRules(repos)
  const rule = (name: string) => {
    const found = rules().find(candidate => candidate.name === name)
    if (!found)
      throw new Error(`teamRules has no rule ${name}.`)
    return found
  }

  it('lists the rule of each tool result before the rule of the request that made the call', () => {
    expect(rules().map(candidate => candidate.name)).toEqual([
      'team-lead-earlier',
      'team-lead-summary',
      'team-lead-wait',
      'team-lead',
      ...TEAM_WORKERS.flatMap(worker => [`team-${worker.key}-report`, `team-${worker.key}-check`, `team-${worker.key}`]),
    ])
  })

  it('starts each worker as a child tab in a new tile and a new worktree with the Bypass preset, and the remote worker on its Worker', () => {
    const script = teamStartScript()
    // One grid of a cell for the lead and one for each worker.
    expect(TEAM_WORKERS).toHaveLength(3)
    expect(script.split('\n')[0]).toBe('set -- $(leapmux tile make-grid self --rows 2 --cols 2 -q)')
    expect(script).not.toContain('leapmux tile split')
    for (const [index, worker] of TEAM_WORKERS.entries()) {
      const line = script.split('\n').find(candidate => candidate.includes(`--title "${worker.title}"`)) ?? ''
      expect(line).toContain('--child')
      // `$1` is the lead's cell, so the workers take the cells after it.
      expect(line).toContain(`--tile "$${index + 2}"`)
      expect(line).toContain(`--provider ${worker.providerFlag}`)
      expect(line).toContain(`--worktree ${worker.branch}`)
      expect(line).toContain('--permissions bypass')
      expect(line.includes('--worker ')).toBe(worker.worker !== undefined)
      expect(line.includes('--dir "$PWD"')).toBe(worker.worker !== undefined)
      expect(line.endsWith(`"${worker.prompt}"`)).toBe(true)
    }
    // The lead's own child agents: a title can match an agent of another workspace.
    expect(teamWaitCommand()).toBe('leapmux agent wait children')
  })

  it('edits text that the committed fixture holds, in the worktree of each worker', () => {
    const committed = { codex: WEBHOOK_INITIAL, antigravity: TOKEN_INITIAL, claude: BACKOFF_OLD_SNIPPET }
    for (const worker of TEAM_WORKERS) {
      expect(committed[worker.key]).toContain(worker.before)
      expect(worker.after).not.toBe(worker.before)
      const call = JSON.stringify(rule(`team-${worker.key}`).respond.toolCalls)
      // The serialized call escapes each backslash of a Windows path, so the path is serialized too.
      expect(call).toContain(JSON.stringify(teamEditPath(repos, worker)).slice(1, -1))
      expect(rule(`team-${worker.key}-report`).respond.text).toContain(worker.marker)
    }
  })

  it('gives Codex a relative patch path and every other agent the absolute path in its worktree', () => {
    for (const worker of TEAM_WORKERS) {
      if (worker.provider === AgentProvider.CODEX) {
        const [call] = rule(`team-${worker.key}`).respond.toolCalls ?? []
        // The exec cell passes the patch to apply_patch as a JSON string literal.
        expect(call?.input).toContain(JSON.stringify(`*** Update File: ${worker.file}\n`).slice(1, -1))
        expect(call?.input).not.toContain(repos.paymentsMain)
        expect(teamEditPath(repos, worker)).toBe(worker.file)
      }
      else {
        expect(teamEditPath(repos, worker)).toBe(join(teamWorktreePath(repos, worker.branch), worker.file))
      }
    }
    expect(TEAM_WORKERS.some(worker => worker.provider === AgentProvider.CODEX)).toBe(true)
  })

  it('states each marker as plain prose, because a pane renders Markdown and loses its marks', () => {
    for (const marker of [
      TEAM_LEAD.earlier.marker,
      TEAM_LEAD.marker,
      ...TEAM_WORKERS.map(worker => worker.marker),
    ])
      expect(marker).not.toMatch(/[`*_[\]]/)
    expect(rule('team-lead-earlier').respond.text).toContain(TEAM_LEAD.earlier.marker)
    expect(rule('team-lead-summary').respond.text).toContain(TEAM_LEAD.marker)
    // A worktree path is a path of the host, so `normalize` gives the separators of the host, as the helper does.
    expect(teamWorktreePath(repos, 'retry-jitter')).toBe(normalize('/fixture/repos/payments-api-worktrees/retry-jitter'))
  })

  it('scales every pause and every streamed piece to playback time', () => {
    expect(rule('team-lead').respond.delayMs).toBe(1800 * DEFAULT_CAPTURE_SLOWDOWN)
    expect(rule('team-codex-report').respond.stream?.delayMs).toBe(105 * DEFAULT_CAPTURE_SLOWDOWN)
    // LeapMux shows a Claude Code message only when it is complete, so no Claude Code answer streams.
    expect(rule('team-lead-summary').respond.stream).toBeUndefined()
    expect(rule('team-claude-report').respond.stream).toBeUndefined()
    // The earlier turn ends before the recording starts, so it keeps its own duration.
    expect(rule('team-lead-earlier').respond.delayMs).toBe(TEAM_LEAD.earlier.durationMs)
  })

  it('answers each request of the lead turn with the rule of its latest tool result', () => {
    const sent = (messages: unknown[]) => {
      const body = { model: 'claude-test', messages }
      return rules().find(candidate => matchesRequest(candidate.when, {
        protocol: 'anthropic-messages',
        systemText: '',
        userText: lastUserText('anthropic-messages', body),
        body,
      }))?.name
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
          input: {},
        },
      ],
    })
    const result = (id: string) => ({
      role: 'user',
      content: [
        { type: 'tool_result', tool_use_id: id, content: 'ok' },
      ],
    })
    const startId = rule('team-lead').respond.toolCalls?.[0]?.id ?? ''
    const waitId = rule('team-lead-wait').respond.toolCalls?.[0]?.id ?? ''

    expect(sent([
      user(TEAM_LEAD.prompt),
    ])).toBe('team-lead')
    expect(sent([
      user(TEAM_LEAD.prompt),
      call(startId),
      result(startId),
    ])).toBe('team-lead-wait')
    expect(sent([
      user(TEAM_LEAD.prompt),
      call(startId),
      result(startId),
      call(waitId),
      result(waitId),
    ])).toBe('team-lead-summary')
    expect(sent([
      user(TEAM_LEAD.earlier.prompt),
    ])).toBe('team-lead-earlier')
  })

  it('gives the Bash calls of Claude Code a description of their own', () => {
    const description = (name: string) => (rule(name).respond.toolCalls?.[0]?.arguments as { description?: string } | undefined)?.description
    expect(description('team-lead')).toBe('Start one agent for each issue')
    expect(description('team-lead-wait')).toBe('Wait for the three agents')
    expect(description('team-claude-check')).toBe('Build the module and vet the retry package')
  })
})

describe('reviewRules', () => {
  const repos = { paymentsMain: '/fixture/repos/payments-api' }
  const rules = () => reviewRules(repos)
  const rule = (name: string) => {
    const found = rules().find(candidate => candidate.name === name)
    if (!found)
      throw new Error(`reviewRules has no rule ${name}.`)
    return found
  }
  const editArguments = (name: string) => rule(name).respond.toolCalls?.[0]?.arguments as { file_path: string, old_string: string, new_string: string }

  /** The name of the rule that answers a Claude Code request with these messages. */
  const answering = (messages: unknown[]) => {
    const body = { model: 'claude-test', messages }
    return rules().find(candidate => matchesRequest(candidate.when, {
      protocol: 'anthropic-messages',
      systemText: '',
      userText: lastUserText('anthropic-messages', body),
      body,
    }))?.name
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
        name: 'Edit',
        input: {},
      },
    ],
  })
  const result = (id: string) => ({
    role: 'user',
    content: [
      { type: 'tool_result', tool_use_id: id, content: 'ok' },
    ],
  })
  const callId = (name: string) => rule(name).respond.toolCalls?.[0]?.id ?? ''

  /** The message that the composer sends: the quote that the reviewer inserted, then the note. */
  const reviewMessage = [
    `From @${REVIEW_CLIP.file} (Line ${REVIEW_CLIP.quoted.firstLine}-${REVIEW_CLIP.quoted.lastLine})`,
    '',
    '> ```go',
    ...REVIEW_CLIP.quoted.lines.map(line => `> ${line}`),
    '> ```',
    '',
    REVIEW_CLIP.note,
  ].join('\n')

  it('lists the later turn first, and the rule of each tool result before the rule of the request that made the call', () => {
    expect(rules().map(candidate => candidate.name)).toEqual([
      'review-fix-final',
      'review-fix-check',
      'review-fix',
      'review-earlier-final',
      'review-earlier-check',
      'review-earlier',
    ])
  })

  it('answers each request of both turns with the rule of its latest tool result', () => {
    const earlierEdit = callId('review-earlier')
    const earlierCheck = callId('review-earlier-check')
    expect(answering([
      user(REVIEW_CLIP.earlier.prompt),
    ])).toBe('review-earlier')
    expect(answering([
      user(REVIEW_CLIP.earlier.prompt),
      call(earlierEdit),
      result(earlierEdit),
    ])).toBe('review-earlier-check')
    expect(answering([
      user(REVIEW_CLIP.earlier.prompt),
      call(earlierEdit),
      result(earlierEdit),
      call(earlierCheck),
      result(earlierCheck),
    ])).toBe('review-earlier-final')

    const earlierTurn = [
      user(REVIEW_CLIP.earlier.prompt),
      call(earlierEdit),
      result(earlierEdit),
      call(earlierCheck),
      result(earlierCheck),
    ]
    const fixEdit = callId('review-fix')
    const fixCheck = callId('review-fix-check')
    expect(answering([
      ...earlierTurn,
      user(reviewMessage),
    ])).toBe('review-fix')
    expect(answering([
      ...earlierTurn,
      user(reviewMessage),
      call(fixEdit),
      result(fixEdit),
    ])).toBe('review-fix-check')
    expect(answering([
      ...earlierTurn,
      user(reviewMessage),
      call(fixEdit),
      result(fixEdit),
      call(fixCheck),
      result(fixCheck),
    ])).toBe('review-fix-final')
  })

  it('edits the committed handler first, and then the line that the reviewer quotes', () => {
    const earlier = editArguments('review-earlier')
    const fix = editArguments('review-fix')
    expect(WEBHOOK_INITIAL).toContain(earlier.old_string)
    expect(earlier.new_string).toContain(REVIEW_CLIP.quoted.lines.join('\n'))
    expect(earlier.new_string).toContain(fix.old_string)
    expect(fix.old_string).toBe(REVIEW_CLIP.quoted.lines.at(-1))
    expect(fix.new_string).toBe(REVIEW_CLIP.fix.after)
    expect(fix.new_string).toContain('hmac.Equal(')
    expect(earlier.new_string.replace(fix.old_string, fix.new_string)).not.toContain(REVIEW_CLIP.quoted.lines.at(-1))
  })

  it('numbers the quoted lines as the handler after the earlier turn numbers them', () => {
    const handler = `package handler\n\n${REVIEW_CLIP.earlier.after}\n`.split('\n')
    const { firstLine, lastLine, lines } = REVIEW_CLIP.quoted
    expect(lastLine - firstLine + 1).toBe(lines.length)
    expect(handler.slice(firstLine - 1, lastLine)).toEqual([...lines])
    expect(handler[firstLine - 2]).toMatch(/^func VerifySignature/)
  })

  it('edits the file in the worktree of the clip', () => {
    // A worktree path is a path of the host, so `normalize` gives the separators of the host, as the helper does.
    expect(reviewWorktreePath(repos)).toBe(normalize('/fixture/repos/payments-api-worktrees/webhook-review'))
    expect(editArguments('review-earlier').file_path).toBe(join(reviewWorktreePath(repos), REVIEW_CLIP.file))
    expect(editArguments('review-fix').file_path).toBe(join(reviewWorktreePath(repos), REVIEW_CLIP.file))
  })

  it('states each marker and the note as plain prose, because a pane and the composer read Markdown', () => {
    for (const text of [REVIEW_CLIP.earlier.marker, REVIEW_CLIP.fix.marker, REVIEW_CLIP.note])
      expect(text).not.toMatch(/[`*_=[\]]/)
    expect(rule('review-earlier-final').respond.text).toContain(REVIEW_CLIP.earlier.marker)
    expect(rule('review-fix-final').respond.text).toContain(REVIEW_CLIP.fix.marker)
  })

  it('times the recorded turn in playback time, and runs the earlier turn at once', () => {
    expect(rule('review-fix').respond.delayMs).toBe(1600 * DEFAULT_CAPTURE_SLOWDOWN)
    expect(rule('review-fix-final').respond.delayMs).toBe(1100 * DEFAULT_CAPTURE_SLOWDOWN)
    expect(rule('review-earlier').respond.delayMs).toBeUndefined()
  })
})

describe('queueClipRules', () => {
  const rule = (name: string) => {
    const found = queueClipRules().find(candidate => candidate.name === name)
    if (!found)
      throw new Error(`queueClipRules has no rule ${name}.`)
    return found
  }
  const request = (text: string) => {
    const body = claudeRequest(text)
    return {
      protocol: 'anthropic-messages' as const,
      systemText: '',
      userText: lastUserText('anthropic-messages', body),
      body,
    }
  }

  it('holds the benchmark turn of every agent, and answers the steered prompt of every take, with or without the edit', () => {
    expect(matchesRequest(rule('input-queue-hold').when, request(QUEUE_HOLD_PROMPT))).toBe(true)
    // The screenshots and each take of the clip start the held turn in an agent of their own.
    expect(rule('input-queue-hold').once).toBeUndefined()
    const steer = rule('input-queue-steer-hold')
    expect(matchesRequest(steer.when, request(`${QUEUE_CLIP.prompt}${QUEUE_CLIP.edit}`))).toBe(true)
    expect(matchesRequest(steer.when, request(QUEUE_CLIP.prompt))).toBe(true)
    expect(matchesRequest(steer.when, request(QUEUE_HOLD_PROMPT))).toBe(false)
    expect(steer.once).toBeUndefined()
  })

  it('streams each held answer for at least ten minutes, and never holds it silently', () => {
    for (const name of ['input-queue-hold', 'input-queue-steer-hold']) {
      const { respond } = rule(name)
      // A silent hold makes Claude Code abandon the request and ask again.
      expect(respond.gate).toBeUndefined()
      expect(respond.delayMs).toBeUndefined()
      const pieces = Math.ceil((respond.text ?? '').length / respond.stream!.chunkChars)
      expect(pieces * respond.stream!.delayMs).toBeGreaterThanOrEqual(10 * 60_000)
      expect(respond.stream!.delayMs).toBeLessThanOrEqual(5_000)
    }
  })
})

describe('phoneRules', () => {
  const repos = { paymentsMain: '/fixture/repos/payments-api' }
  const rules = () => phoneRules(repos)
  const rule = (name: string) => {
    const found = rules().find(candidate => candidate.name === name)
    if (!found)
      throw new Error(`phoneRules has no rule ${name}.`)
    return found
  }
  const answering = (messages: unknown[]) => {
    const body = { model: 'claude-test', messages }
    return rules().find(candidate => matchesRequest(candidate.when, {
      protocol: 'anthropic-messages',
      systemText: '',
      userText: lastUserText('anthropic-messages', body),
      body,
    }))?.name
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
        name: 'Tool',
        input: {},
      },
    ],
  })
  const result = (id: string, content = 'ok') => ({
    role: 'user',
    content: [
      { type: 'tool_result', tool_use_id: id, content },
    ],
  })
  const callId = (name: string) => rule(name).respond.toolCalls?.[0]?.id ?? ''

  it('asks first, edits after the chosen answer, then builds and reports', () => {
    const ask = callId('phone-ask')
    const edit = callId('phone-edit')
    const check = callId('phone-check')
    const answered = [
      user(PHONE_CLIP.prompt),
      call(ask),
      result(ask, `User has answered your questions: "${PHONE_CLIP.question.question}"="${PHONE_CLIP.choice}".`),
    ]
    expect(answering([
      user(PHONE_CLIP.prompt),
    ])).toBe('phone-ask')
    expect(answering(answered)).toBe('phone-edit')
    expect(answering([
      ...answered,
      call(edit),
      result(edit),
    ])).toBe('phone-check')
    expect(answering([
      ...answered,
      call(edit),
      result(edit),
      call(check),
      result(check),
    ])).toBe('phone-final')
  })

  it('edits nothing for another answer, so the clip never shows an edit that the tap did not choose', () => {
    const ask = callId('phone-ask')
    expect(answering([
      user(PHONE_CLIP.prompt),
      call(ask),
      result(ask, 'User has answered your questions: "Equal jitter".'),
    ])).not.toBe('phone-edit')
  })

  it('offers the chosen option, and edits the committed backoff in the worktree of the clip', () => {
    expect(PHONE_CLIP.question.options.map(option => option.label)).toContain(PHONE_CLIP.choice)
    const edit = rule('phone-edit').respond.toolCalls?.[0]?.arguments as { file_path: string, old_string: string }
    expect(edit.file_path).toBe(join(phoneWorktreePath(repos), PHONE_CLIP.file))
    expect(edit.old_string).toBe(BACKOFF_OLD_SNIPPET)
    expect(PHONE_CLIP.question.header.length).toBeLessThanOrEqual(12)
    expect(PHONE_CLIP.marker).not.toMatch(/[`*_=[\]]/)
    expect(rule('phone-final').respond.text).toContain(PHONE_CLIP.marker)
    // A phone renders Mermaid too, and the final answer shows it.
    expect(rule('phone-final').respond.text).toMatch(/\n```mermaid\nflowchart TD\n[\s\S]+\n```$/)
  })
})
