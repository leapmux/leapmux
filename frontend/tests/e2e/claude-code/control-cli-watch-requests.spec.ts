import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { claudeTest } from '../claude-fixtures'
import { mintCLITokenForAdmin, runCLI } from '../helpers/cli'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { runNativeToolTurn } from '../helpers/nativeToolExecution'
import { askUserQuestionToolCall, bashToolCall } from '../helpers/providerToolCalls'
import { quotePosixShellArgument } from '../helpers/shellArguments'
import { chooseSettingsOption, sendMessage, tabById, waitForAgentIdle, waitForAgentStarted, waitForControlBanner, waitForSettingsIdle } from '../helpers/ui'

claudeTest('keeps one request watcher running across child questions', async ({ native, authenticatedClaudeWorkspace, leapmuxServer }) => {
  const { workspaceId, workingDir } = authenticatedClaudeWorkspace
  const { page, modelScript } = native
  const coordinatorId = (await currentNativeAgent(native)).id
  const cli = await mintCLITokenForAdmin(leapmuxServer)

  await expect(runCLI(cli, [
    'agent',
    'watch-requests',
    '--notify',
    'self',
  ])).rejects.toMatchObject({ code: 'usage' })

  await chooseSettingsOption(page, 'permissionMode-bypassPermissions')
  await waitForSettingsIdle(page)
  const log = join(workingDir, 'watch-requests.ndjson')
  const startWatcher = `leapmux agent watch-requests --notify self --json </dev/null >${quotePosixShellArgument(log)} 2>&1 &`
  const openChild = 'leapmux agent open --provider claude --permission-mode default --title watched-child --no-focus -q'
  await runNativeToolTurn(native, {
    prompt: 'Start the request watcher and open a child agent.',
    toolCalls: [
      bashToolCall(native.provider, 'open-watched-child', `${startWatcher}\n${openChild}`),
    ],
    answer: 'The watcher and child are ready.',
  })
  await expect.poll(() => existsSync(log)
    ? readFileSync(log, 'utf8')
    : '').toContain('"kind":"stream.ready"')

  const children = await runCLI(cli, [
    'agent',
    'list',
    '--workspace',
    workspaceId,
    '--parent',
    coordinatorId,
  ]) as { agents: Array<{ id: string }> }
  expect(children.agents).toHaveLength(1)
  const child = children.agents[0]
  if (!child)
    throw new Error('The coordinator opened no child tab.')
  // Hold the alerts where the test can inspect them without starting a model turn.
  await runCLI(cli, [
    'agent',
    'queue',
    'pause',
    coordinatorId,
  ])
  await tabById(page, child.id).click()
  await waitForAgentStarted(page)

  const handles: string[] = []
  for (const topic of ['color', 'shape']) {
    const step = await modelScript.queue({
      toolCalls: [
        askUserQuestionToolCall(native.provider, `watched-${topic}`, [
          {
            question: `Choose a ${topic} for the delegation test`,
            header: 'Choice',
            options: [
              { label: 'First', description: 'Choose the first option' },
              { label: 'Second', description: 'Choose the second option' },
            ],
          },
        ]),
      ],
    }, { text: `The ${topic} question is answered.` })
    await sendMessage(page, modelScript.prompt(`Ask the ${topic} question.`))
    await waitForControlBanner(page)
    const { requests } = await runCLI(cli, ['agent', 'requests', child.id]) as { requests: Array<{ id: string }> }
    expect(requests).toHaveLength(1)
    const request = requests[0]
    if (!request)
      throw new Error('The child has no pending question.')
    handles.push(request.id)
    await expect.poll(async () => {
      const queue = await runCLI(cli, [
        'agent',
        'queue',
        'list',
        coordinatorId,
      ]) as { items: Array<{ text: string }> }
      return queue.items.map(item => item.text)
    }).toEqual(handles.map(handle => expect.stringContaining(`Child agent ${child.id} needs input for request ${handle}.`)))

    await runCLI(cli, [
      'agent',
      'answer',
      child.id,
      request.id,
      '--option',
      '2',
    ])
    await modelScript.waitForSteps(step + 2)
    await waitForAgentIdle(page)
  }
  expect(new Set(handles).size).toBe(2)
})
