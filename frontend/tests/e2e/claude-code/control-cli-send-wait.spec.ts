/**
 * End-to-end coverage for agent replies and safe retries of an initial
 * message over the Hub.
 *
 * The Go tests drive both commands over the local IPC socket against a fake
 * Worker. This spec runs them against a real Hub, a real Worker and a real
 * Claude Code process: the watch rides the end-to-end encrypted channel, and
 * the Worker reads the reply through Claude's own ReplyText. The CLI must
 * print the text that the transcript shows.
 */

import { join } from 'node:path'
import { expect } from '@playwright/test'
import { claudeTest } from '../claude-fixtures'
import { withCleanup } from '../helpers/cleanup'
import { mintCLITokenForAdmin, runCLI, runCLIText } from '../helpers/cli'
import { bashToolCall } from '../helpers/providerToolCalls'
import { createTestDirectory } from '../helpers/runDirectory'
import { quotePosixShellArgument } from '../helpers/shellArguments'
import { expectSteerAccepted, queuedInputRow, steerButton } from '../helpers/steer'
import { assistantBubbles, chooseSettingsOption, tabById, userBubbles, waitForAgentIdle, waitForControlBanner, waitForSettingsIdle } from '../helpers/ui'

const ANSWER = 'The release checklist has three open items.'

/** The arguments of the `leapmux` command at the end of a hint, such as "To continue: leapmux agent queue resume 518aad82". */
function commandOfHint(output: string, label: string): string[] {
  const line = output.split('\n').find(text => text.includes(label))
  if (!line)
    throw new Error(`The output has no hint with ${JSON.stringify(label)}: ${output}`)
  return line.slice(line.indexOf(label) + label.length).trim().split(' ').slice(1)
}

claudeTest('returns the exact reply when a queued steer starts the next native turn', async ({ native, authenticatedWorkspace, leapmuxServer }) => {
  const { agentId } = authenticatedWorkspace
  const { page, modelScript } = native
  await chooseSettingsOption(page, 'permissionMode-default')
  await waitForSettingsIdle(page)
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const leadReply = 'The original checklist is ready.'
  const steerPrompt = 'Check the second release checklist.'
  const steerReply = 'The second release checklist is ready.'
  const gate = 'claude-cli-steer-lead'
  const lead = [
    'agent',
    'send',
    agentId,
    modelScript.prompt('Check the original release checklist.'),
    '--request-id',
    'claude-cli-steer-lead',
  ]
  const steer = [
    'agent',
    'send',
    agentId,
    modelScript.prompt(steerPrompt),
    '--queue',
    '--request-id',
    'claude-cli-steer',
  ]
  const probe = join(createTestDirectory('claude-cli-steer-permission-'), 'approved.txt')
  const start = await modelScript.queue(
    { text: leadReply, gate },
    {
      toolCalls: [
        bashToolCall(native.provider, 'claude-cli-steer-permission', `printf approved > ${quotePosixShellArgument(probe)}`),
      ],
    },
    { text: steerReply },
  )
  const steerWait = [
    ...steer,
    '--wait',
    '--all',
    '--timeout',
    '20s',
  ]
  await withCleanup(async () => {
    const initial = await runCLI(cli, lead) as { input_id: string }
    await modelScript.waitForGate(gate)
    const queued = await runCLI(cli, steer) as { input_id: string }
    const row = queuedInputRow(page, steerPrompt)
    await steerButton(row).click()
    await expectSteerAccepted(page, row)
    await modelScript.releaseGate(gate)
    await modelScript.waitForSteps(start + 2)
    await waitForControlBanner(page)
    expect(await runCLI(cli, steerWait)).toMatchObject({
      input_id: queued.input_id,
      state: 'waiting_for_user',
    })
    expect(await runCLI(cli, [...lead, '--wait', '--all'])).toMatchObject({
      input_id: initial.input_id,
      turn_outcome: 'completed',
      replies: [leadReply],
    })

    const { requests } = await runCLI(cli, ['agent', 'requests', agentId]) as { requests: Array<{ id: string }> }
    expect(requests).toHaveLength(1)
    await runCLI(cli, [
      'agent',
      'approve',
      agentId,
      requests[0]!.id,
    ])
    await modelScript.waitForSteps(start + 3)
    expect(await runCLI(cli, steerWait)).toMatchObject({
      input_id: queued.input_id,
      turn_outcome: 'completed',
      replies: [steerReply],
    })
    await expect(assistantBubbles(page).filter({ hasText: leadReply })).toHaveCount(1)
    await expect(assistantBubbles(page).filter({ hasText: steerReply })).toHaveCount(1)
    await expect(userBubbles(page).filter({ hasText: steerPrompt })).toHaveCount(1)
  }, async () => { await modelScript.releaseGateIfHeld(gate) })
})

claudeTest('returns the shared reply when a steer reaches the same native tool turn', async ({ native, authenticatedWorkspace, leapmuxServer }) => {
  const { agentId } = authenticatedWorkspace
  const { page, modelScript } = native
  await chooseSettingsOption(page, 'permissionMode-bypassPermissions')
  await waitForSettingsIdle(page)
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const lead = [
    'agent',
    'send',
    agentId,
    modelScript.prompt('Run the marker tool and summarize the checklist.'),
    '--request-id',
    'claude-cli-in-turn-lead',
  ]
  const prompt = 'Include the changes from the follow-up checklist.'
  const steer = [
    'agent',
    'send',
    agentId,
    modelScript.prompt(prompt),
    '--request-id',
    'claude-cli-in-turn-steer',
  ]
  const gate = 'claude-cli-steer-tool'
  const answer = 'The follow-up checklist passed.'
  const start = await modelScript.queue({
    gate,
    toolCalls: [
      bashToolCall(native.provider, 'claude-cli-steer-tool', 'printf claude-cli-steer-ready'),
    ],
  }, { text: answer })
  await withCleanup(async () => {
    await runCLI(cli, lead)
    await modelScript.waitForGate(gate)
    // Without a delivery option, the message goes into the running turn by itself.
    const queued = await runCLI(cli, steer) as { input_id: string, delivery: string }
    expect(queued.delivery).toBe('delivered')
    await expectSteerAccepted(page, queuedInputRow(page, prompt))
    await modelScript.releaseGate(gate)
    await modelScript.waitForSteps(start + 2)
    await expect(assistantBubbles(page).filter({ hasText: answer })).toHaveCount(1)
    await expect(page.locator('[data-testid="result-divider"]:visible')).toHaveCount(1)
    expect(await runCLI(cli, [...steer, '--wait', '--all'])).toMatchObject({
      input_id: queued.input_id,
      turn_outcome: 'completed',
      replies: [answer],
    })
    expect(await runCLI(cli, [...lead, '--wait', '--all'])).toMatchObject({
      turn_outcome: 'completed',
      replies: [answer],
    })
  }, async () => { await modelScript.releaseGateIfHeld(gate) })
})

claudeTest('says that a message waits for the turn, and gives the steer that brings it earlier', async ({ native, authenticatedWorkspace, leapmuxServer }) => {
  const { agentId } = authenticatedWorkspace
  const { page, modelScript } = native
  await chooseSettingsOption(page, 'permissionMode-bypassPermissions')
  await waitForSettingsIdle(page)
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const gate = 'claude-cli-delivery-tool'
  const answer = 'The third checklist is part of the summary.'
  const start = await modelScript.queue({
    gate,
    toolCalls: [
      bashToolCall(native.provider, 'claude-cli-delivery-tool', 'printf claude-cli-delivery-ready'),
    ],
  }, { text: answer })
  await withCleanup(async () => {
    expect(await runCLI(cli, ['agent', 'send', agentId, modelScript.prompt('Summarize both checklists.')])).toMatchObject({ delivery: 'delivered' })
    await modelScript.waitForGate(gate)

    const prompt = 'Include the third checklist.'
    const sent = await runCLIText(cli, [
      'agent',
      'send',
      agentId,
      modelScript.prompt(prompt),
      '--queue',
      '--request-id',
      'claude-cli-delivery',
    ])
    expect(sent.stdout).toContain('waits_for_turn')
    expect(sent.stderr).toContain('Queued. The agent is working and reads this after its turn.')
    expect(await runCLI(cli, ['agent', 'request-status', agentId, 'claude-cli-delivery'])).toMatchObject({
      status: 'queued',
      delivery: 'waits_for_turn',
    })

    const row = queuedInputRow(page, prompt)
    await expect(row).toBeVisible()
    await runCLIText(cli, commandOfHint(sent.stderr, 'To put it into the running turn:'))
    await expectSteerAccepted(page, row)
    await modelScript.releaseGate(gate)
    await modelScript.waitForSteps(start + 2)
    await expect(assistantBubbles(page).filter({ hasText: answer })).toHaveCount(1)
    await expect.poll(async () => runCLI(cli, ['agent', 'request-status', agentId, 'claude-cli-delivery'])).toMatchObject({ delivery: 'delivered' })
  }, async () => { await modelScript.releaseGateIfHeld(gate) })
})

claudeTest('says that a paused queue holds a message, and gives the command that resumes it', async ({ native, authenticatedWorkspace, leapmuxServer }) => {
  const { agentId } = authenticatedWorkspace
  const { page, modelScript } = native
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const step = await modelScript.queue({ text: ANSWER })
  const prompt = 'How many items are open after the pause?'
  await runCLI(cli, ['agent', 'queue', 'pause', agentId])
  const sent = await runCLIText(cli, ['agent', 'send', agentId, modelScript.prompt(prompt)])
  expect(sent.stdout).toContain('waits_for_resume')
  expect(sent.stderr).toContain('Queued, but the queue of this agent is paused (somebody paused it).')
  await expect(queuedInputRow(page, prompt)).toBeVisible()
  await runCLIText(cli, commandOfHint(sent.stderr, 'To continue:'))
  await modelScript.waitForSteps(step + 1)
  await expect(userBubbles(page).filter({ hasText: prompt })).toHaveCount(1)
  await expect(assistantBubbles(page).filter({ hasText: ANSWER })).toHaveCount(1)
})

claudeTest.describe('control CLI waits for an agent', () => {
  claudeTest('send --wait and an exact retry print the same transcript reply', async ({ authenticatedWorkspace, page, modelScript, leapmuxServer }) => {
    const { agentId } = authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)

    const step = await modelScript.queue({ text: ANSWER })
    const question = 'How many items of the release checklist are open?'
    const send = [
      'agent',
      'send',
      agentId,
      modelScript.prompt(question),
      '--wait',
      '--request-id',
      'release-checklist-reply',
    ]
    const sent = await runCLI(cli, send) as Record<string, unknown>
    await modelScript.waitForSteps(step + 1)

    expect(sent).toMatchObject({
      id: agentId,
      message: 'delivered',
      state: 'idle',
      turn_outcome: 'completed',
      replies: [ANSWER],
    })
    expect(typeof sent.input_id).toBe('string')
    // The browser draws the same text from the same row.
    await expect(assistantBubbles(page).filter({ hasText: ANSWER })).toHaveCount(1)
    await waitForAgentIdle(page)
    expect(await runCLI(cli, send)).toEqual(sent)
    await expect(userBubbles(page).filter({ hasText: question })).toHaveCount(1)
    await expect(assistantBubbles(page).filter({ hasText: ANSWER })).toHaveCount(1)

    const waited = await runCLI(cli, ['agent', 'wait', agentId]) as Record<string, unknown>
    expect(waited).toEqual({
      agents: [
        {
          id: agentId,
          state: 'idle',
          reached: true,
          reason: 'idle',
          requests: [],
        },
      ],
    })
  })
})

claudeTest('validates a retry key while the accepted input waits for permission', async ({ native, authenticatedWorkspace, leapmuxServer }) => {
  const { agentId } = authenticatedWorkspace
  await chooseSettingsOption(native.page, 'permissionMode-default')
  await waitForSettingsIdle(native.page)
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const earlierReply = 'The earlier readiness check passed.'
  const earlierStep = await native.modelScript.queue({ text: earlierReply })
  const earlierInput = [
    'agent',
    'send',
    agentId,
    native.modelScript.prompt('Summarize readiness before the permission probe.'),
    '--request-id',
    'readiness-before-permission',
    '--wait',
    '--all',
  ]
  const earlier = await runCLI(cli, earlierInput) as { input_id: string }
  expect(earlier).toMatchObject({
    turn_outcome: 'completed',
    replies: [earlierReply],
  })
  await native.modelScript.waitForSteps(earlierStep + 1)
  await waitForAgentIdle(native.page)

  const probe = join(createTestDirectory('cli-waiting-retry-'), 'approved.txt')
  const command = `printf approved > ${quotePosixShellArgument(probe)}; cat ${quotePosixShellArgument(probe)}`
  const step = await native.modelScript.queue({
    toolCalls: [
      bashToolCall(native.provider, 'waiting-retry-permission', command),
    ],
  }, { text: ANSWER })
  const question = 'Run the scripted permission probe.'
  const prompt = native.modelScript.prompt(question)
  const keyedSend = [
    'agent',
    'send',
    agentId,
    prompt,
    '--request-id',
    'permission-probe',
  ]
  const sent = await runCLI(cli, keyedSend) as { input_id: string }
  expect(typeof sent.input_id).toBe('string')
  await waitForControlBanner(native.page)
  await runCLI(cli, [
    'agent',
    'wait',
    agentId,
    '--until',
    'waiting_for_user',
  ])

  expect(await runCLI(cli, [...keyedSend, '--wait'])).toMatchObject({
    input_id: sent.input_id,
    message: 'delivered',
    state: 'waiting_for_user',
  })
  expect(await runCLI(cli, earlierInput)).toMatchObject({
    input_id: earlier.input_id,
    turn_outcome: 'completed',
    state: 'waiting_for_user',
    replies: [earlierReply],
  })
  await waitForControlBanner(native.page)
  await expect(runCLI(cli, [
    'agent',
    'send',
    agentId,
    'Run a different probe.',
    '--request-id',
    'permission-probe',
    '--wait',
  ])).rejects.toMatchObject({ code: 'conflict' })
  await expect(runCLI(cli, [
    'agent',
    'send',
    agentId,
    'Run a different probe.',
    '--request-id',
    'fresh-probe',
    '--wait',
  ])).rejects.toMatchObject({ code: 'agent_waiting' })
  expect(await runCLI(cli, ['agent', 'queue', 'list', agentId])).toMatchObject({ items: [] })

  const { requests } = await runCLI(cli, ['agent', 'requests', agentId]) as { requests: Array<{ id: string }> }
  expect(requests).toHaveLength(1)
  const [request] = requests
  if (!request)
    throw new Error('The Worker returned no permission request.')
  await runCLI(cli, [
    'agent',
    'approve',
    agentId,
    request.id,
  ])
  await native.modelScript.waitForSteps(step + 2)
  expect(await runCLI(cli, [...keyedSend, '--wait'])).toMatchObject({
    input_id: sent.input_id,
    turn_outcome: 'completed',
    replies: [ANSWER],
  })
  await expect(userBubbles(native.page).filter({ hasText: question })).toHaveCount(1)
  await expect(assistantBubbles(native.page).filter({ hasText: ANSWER })).toHaveCount(1)
})

claudeTest('queues the initial message once across agent open retries', async ({ authenticatedWorkspace, agentWorkingDir, page, modelScript, leapmuxServer }) => {
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const step = await modelScript.queue({ text: ANSWER })
  const question = 'How many items of the release checklist are open?'
  const prompt = modelScript.prompt(question)
  const open = [
    'agent',
    'open',
    '--provider',
    'claude',
    '--workspace',
    authenticatedWorkspace.workspaceId,
    '--worker',
    leapmuxServer.workerId,
    '--request-id',
    'review-checklist',
  ]
  if (agentWorkingDir !== undefined)
    open.push('--dir', agentWorkingDir)
  const request = [...open, '--message', prompt]
  const first = await runCLI(cli, request) as { id: string }
  expect(first.id).toMatch(/^[a-z0-9]{48}$/i)
  expect(await runCLI(cli, request)).toMatchObject({ id: first.id })
  await expect(runCLI(cli, [...open, '--message', 'Review a different checklist'])).rejects.toMatchObject({ code: 'conflict' })
  await expect(runCLI(cli, open)).rejects.toMatchObject({ code: 'conflict' })
  await modelScript.waitForSteps(step + 1)
  expect(await runCLI(cli, ['agent', 'wait', first.id])).toMatchObject({
    agents: [
      { id: first.id, reached: true, state: 'idle' },
    ],
  })
  await tabById(page, first.id).click()
  await expect(userBubbles(page).filter({ hasText: question })).toHaveCount(1)
  await expect(assistantBubbles(page).filter({ hasText: ANSWER })).toHaveCount(1)
})
