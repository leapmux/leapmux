/**
 * Every Automation CLI command, worker --keep-runs, automation.run_ended events,
 * and memory tidy / tidy-next / check against a live Hub and Worker.
 */

import { realpathSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions } from './agentSettings'
import { test } from './fixtures'
import { createWorkspaceViaAPI, openAgentViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI, runCLIText, startControlEventStream } from './helpers/cli'
import { addMemoryEntryViaAPI, repositoryLevel, setMemoryViaAPI } from './helpers/memory'
import { bashToolCall } from './helpers/providerToolCalls'
import { deliberateWorkingDir } from './helpers/providerWorkingDir'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { commitFile, createGitRepo, git } from './helpers/worktree'

function writeYaml(dir: string, name: string, yaml: string): string {
  const path = join(dir, name)
  writeFileSync(path, yaml)
  return path
}

function indentBlock(text: string): string {
  return text.split('\n').map(line => `  ${line}`).join('\n')
}

test('runs every automation CLI command, worker set, and automation.run_ended events', async ({ leapmuxServer, modelScript }) => {
  const cli = await mintCLITokenForAdmin(leapmuxServer, {
    scopes: ['automation:write', 'worker:read', 'workspace:read', 'agent:write'],
  })
  const dir = createTestDirectory('auto-cli-')
  const repo = realpathSync(createGitRepo(dir, 'payments-api'))

  const RUN_MARKER = 'AUTO_CLI_SPEC_RUN_1'
  const SLOW_MARKER = 'AUTO_CLI_SPEC_SLOW_STOP'
  const AGENT_EDIT_MARKER = 'AUTO_CLI_AGENT_EDIT_CALL'

  await modelScript.rule(
    {
      name: 'auto-cli-run',
      priority: 'high',
      when: { body: RUN_MARKER },
      respond: { text: 'CLI automation run finished cleanly.' },
    },
    {
      name: 'auto-cli-slow',
      priority: 'high',
      when: { body: SLOW_MARKER },
      respond: {
        toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, 'call_auto_cli_slow', 'sleep 30')],
      },
    },
  )

  const runInstruction = modelScript.prompt(`Verify CLI automation flow (${RUN_MARKER}).`)
  const yamlV1 = `name: CLI Watch
agent:
  provider: claude
  working_dir: ${repo}
  worktree: automation/cli-watch
  base_branch: main
events:
  - time: weekdays 09:00
    zone: UTC
    random_delay: 10m
  - check: |
      echo "disk healthy"
      exit 0
    every: 10m
    title: Disk healthy
instruction: |
${indentBlock(runInstruction)}
stop_after: 30m
notify_when_done: true
`
  const fileV1 = writeYaml(dir, 'watch-v1.yaml', yamlV1)

  // 1. automation test (on a file)
  const tested = await runCLI(cli, ['automation', 'test', '--file', fileV1]) as { tests: Array<{ exit_code: number }> }
  expect(tested.tests[0]!.exit_code).toBe(0)

  // 2. automation create + list + get + export
  const created = await runCLI(cli, ['automation', 'create', fileV1]) as { id: string, name: string, state: string }
  expect(created.name).toBe('CLI Watch')
  expect(created.state).toBe('created')

  const listed = await runCLI(cli, ['automation', 'list']) as { automations: Array<{ id: string, name: string }> }
  expect(listed.automations.some(a => a.id === created.id)).toBe(true)

  const got = await runCLI(cli, ['automation', 'get', created.id]) as { id: string, name: string, state: string }
  expect(got.name).toBe('CLI Watch')
  expect(got.state).toBe('active')

  const exported = await runCLIText(cli, ['automation', 'export', created.id])
  expect(exported.stdout).toContain('name: CLI Watch')
  expect(exported.stdout).toContain('automation/cli-watch')

  // 3. automation apply + rename + pause + resume
  const fileV2 = writeYaml(dir, 'watch-v2.yaml', yamlV1.replace('stop_after: 30m', 'stop_after: 45m'))
  const applied = await runCLI(cli, ['automation', 'apply', fileV2]) as { id: string }
  expect(applied.id).toBe(created.id)

  const renamed = await runCLI(cli, ['automation', 'rename', created.id, 'CLI Watch Renamed']) as { name: string }
  expect(renamed.name).toBe('CLI Watch Renamed')

  await runCLI(cli, ['automation', 'pause', created.id])
  const afterPause = await runCLI(cli, ['automation', 'get', created.id]) as { state: string }
  expect(afterPause.state).toBe('paused')

  await runCLI(cli, ['automation', 'resume', created.id])
  const afterResume = await runCLI(cli, ['automation', 'get', created.id]) as { state: string }
  expect(afterResume.state).toBe('active')

  // 4. automation run + events --kind automation.run_ended + automation runs
  const stream = startControlEventStream(cli, ['--kind', 'automation.run_ended', '--json'])
  try {
    const started = await runCLI(cli, ['automation', 'run', created.id, '--text', 'Extra context line']) as { run_id: string }
    expect(started.run_id).toBeTruthy()

    await retryUntilPass(() => {
      const matched = stream.events().find(ev => ev.kind === 'automation.run_ended')
      expect(matched, stream.diagnostic()).toBeDefined()
    })
  }
  finally {
    stream.child.kill('SIGINT')
    await stream.finished
  }

  const runs = await runCLI(cli, ['automation', 'runs', created.id]) as { runs: Array<{ id: string, status: string }> }
  expect(runs.runs.length).toBeGreaterThanOrEqual(1)
  expect(runs.runs[0]!.status).toBe('finished')

  // 5. automation stop (start a slow run and stop it)
  const slowInstruction = modelScript.prompt(`Run slow step (${SLOW_MARKER}).`)
  const slowFile = writeYaml(dir, 'slow.yaml', `name: Slow Stop
agent:
  provider: claude
  scratch: true
events:
  - time: weekdays 09:00
    zone: UTC
instruction: |
${indentBlock(slowInstruction)}
`)
  const slowAuto = await runCLI(cli, ['automation', 'create', slowFile]) as { id: string }
  const slowRun = await runCLI(cli, ['automation', 'run', slowAuto.id]) as { run_id: string }
  await retryUntilPass(async () => {
    const r = await runCLI(cli, ['automation', 'runs', slowAuto.id]) as { runs: Array<{ id: string, status: string }> }
    expect(r.runs.some(row => row.id === slowRun.run_id && row.status === 'working')).toBe(true)
  })
  await runCLI(cli, ['automation', 'stop', slowRun.run_id])
  await retryUntilPass(async () => {
    const r = await runCLI(cli, ['automation', 'runs', slowAuto.id]) as { runs: Array<{ id: string, status: string }> }
    expect(r.runs.some(row => row.id === slowRun.run_id && row.status === 'stopped')).toBe(true)
  })

  // 6. Agent modifies an Automation -> snooze, restore, dismiss
  const ws = await createWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, 'CLI Agent Helper')
  await modelScript.rule(
    {
      name: 'auto-cli-agent-pause-reply',
      priority: 'high',
      when: { body: 'call_auto_cli_agent_pause' },
      respond: { text: 'Paused the automation from agent tab.' },
    },
    {
      name: 'auto-cli-agent-pause',
      priority: 'high',
      when: { body: AGENT_EDIT_MARKER },
      respond: {
        toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, 'call_auto_cli_agent_pause', `leapmux automation pause ${created.id}`)],
      },
    },
  )
  const helperId = await openAgentViaAPI(leapmuxServer, ws, deliberateWorkingDir(repo, 'CLI automation helper agent'), {
    ...agentOpenOptions(AgentProvider.CLAUDE_CODE, { optionValues: { permissionMode: 'bypassPermissions' } }),
    title: 'Helper',
  })
  await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, ws, 1, 30_000)
  await runCLI(cli, ['agent', 'send', helperId, modelScript.prompt(`Pause the automation (${AGENT_EDIT_MARKER}).`)])

  await retryUntilPass(async () => {
    const detail = await runCLI(cli, ['automation', 'get', created.id]) as { state: string, news?: { kind: string } }
    expect(detail.state).toBe('paused')
    expect(detail.news?.kind).toBe('changed')
  })

  await runCLI(cli, ['automation', 'snooze', created.id, '--duration', '1h'])
  await runCLI(cli, ['automation', 'snooze', created.id, '--off'])
  await runCLI(cli, ['automation', 'restore', created.id, '--version', '1'])
  const afterRestore = await runCLI(cli, ['automation', 'get', created.id]) as { state: string }
  expect(afterRestore.state).toBe('active')

  // Trigger another agent edit and dismiss it.
  const AGENT_EDIT2 = 'AUTO_CLI_AGENT_PAUSE_2'
  await modelScript.rule(
    {
      name: 'auto-cli-agent-pause2-reply',
      priority: 'high',
      when: { body: 'call_auto_cli_agent_pause2' },
      respond: { text: 'Paused second time.' },
    },
    {
      name: 'auto-cli-agent-pause2',
      priority: 'high',
      when: { body: AGENT_EDIT2 },
      respond: {
        toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, 'call_auto_cli_agent_pause2', `leapmux automation pause ${created.id}`)],
      },
    },
  )
  const helper2Id = await openAgentViaAPI(leapmuxServer, ws, deliberateWorkingDir(repo, 'CLI automation second helper'), {
    ...agentOpenOptions(AgentProvider.CLAUDE_CODE, { optionValues: { permissionMode: 'bypassPermissions' } }),
    title: 'Helper 2',
  })
  await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, ws, 2, 30_000)
  await runCLI(cli, ['agent', 'send', helper2Id, modelScript.prompt(`Pause again (${AGENT_EDIT2}).`)])
  await retryUntilPass(async () => {
    const detail = await runCLI(cli, ['automation', 'get', created.id]) as { news?: { kind: string } }
    expect(detail.news?.kind).toBe('changed')
  })
  await runCLI(cli, ['automation', 'dismiss', created.id])
  const afterDismiss = await runCLI(cli, ['automation', 'get', created.id]) as { news?: { kind: string } }
  expect(afterDismiss.news).toBeUndefined()

  // 7. worker set --keep-runs (dry-run + set + restore default 10)
  const dryKeep = await runCLI(cli, ['worker', 'set', leapmuxServer.workerId, '--keep-runs', '5', '--dry-run']) as { keep_runs: number }
  expect(dryKeep.keep_runs).toBe(5)
  const setKeep = await runCLI(cli, ['worker', 'set', leapmuxServer.workerId, '--keep-runs', '5']) as { keep_runs: number }
  expect(setKeep.keep_runs).toBe(5)
  await runCLI(cli, ['worker', 'set', leapmuxServer.workerId, '--keep-runs', '10'])

  // 8. automation delete
  await runCLI(cli, ['automation', 'delete', created.id])
  await runCLI(cli, ['automation', 'delete', slowAuto.id])
  const afterDelete = await runCLI(cli, ['automation', 'list']) as { automations: Array<{ id: string }> }
  expect(afterDelete.automations.some(a => a.id === created.id)).toBe(false)
})

test('exercises memory tidy --dry-run, memory tidy, memory tidy-next refusal, and memory check', async ({ leapmuxServer, modelScript }) => {
  const cli = await mintCLITokenForAdmin(leapmuxServer, {
    scopes: ['memory:write', 'automation:write', 'worker:read', 'git:read', 'file:read'],
  })
  const dir = createTestDirectory('auto-tidy-cli-')
  const repo = realpathSync(createGitRepo(dir, 'tidy-repo'))
  git(repo, ['remote', 'add', 'origin', 'git@github.com:acme/tidy-repo.git'])
  commitFile(repo, 'README.md', 'Line one of default branch\nLine two of default branch\n', 'add readme')

  await setMemoryViaAPI(leapmuxServer, true)
  const repoKey = 'github.com/acme/tidy-repo'
  const entry1Id = await addMemoryEntryViaAPI(leapmuxServer, 'Fact one', 'First repository fact.', repositoryLevel(repoKey))
  await addMemoryEntryViaAPI(leapmuxServer, 'Fact two', 'Second repository fact.', repositoryLevel(repoKey))
  await addMemoryEntryViaAPI(leapmuxServer, 'Fact three', 'Third repository fact.', repositoryLevel(repoKey))

  await modelScript.fallback({ text: 'Tidying run complete.' })

  // memory tidy --dry-run reports status without starting a run.
  const dry = await runCLI(cli, ['memory', 'tidy', '--dry-run']) as {
    dry_run?: boolean
    changed_entries?: number
    changed_levels?: number
    min_changes?: number
    file?: string
  }
  expect(dry.dry_run).toBe(true)
  expect(dry.changed_entries).toBeGreaterThanOrEqual(3)
  expect(dry.changed_levels).toBeGreaterThanOrEqual(1)
  expect(dry.min_changes).toBeGreaterThan(0)
  expect(dry.file).toContain('tidies_memory: true')

  // memory tidy creates/runs the tidying Automation.
  const ran = await runCLI(cli, ['memory', 'tidy']) as { id?: string, name?: string }
  expect(ran.id).toBeTruthy()

  // memory tidy-next called by a user fails with the expected refusal text.
  await expect(runCLI(cli, ['memory', 'tidy-next'])).rejects.toThrow(/tidying|run|only/i)

  // memory check prints a line of the default branch for a repository entry.
  // First touch the repo with an agent or use a known entry in a repo that the Worker has seen.
  const ws = await createWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, 'Tidy Check Repo')
  await openAgentViaAPI(leapmuxServer, ws, deliberateWorkingDir(repo, 'register tidy-repo folder for memory check'), {
    ...agentOpenOptions(AgentProvider.CLAUDE_CODE),
    title: 'Repo Registrar',
  })
  await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, ws, 1, 30_000)
  const checked = await runCLIText(cli, ['memory', 'check', entry1Id, '--path', 'README.md'])
  expect(checked.stdout).toContain('Line one of default branch')
})
