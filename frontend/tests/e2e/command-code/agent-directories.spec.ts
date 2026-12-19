import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { commandCodeTest } from '../command-code-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { nativeStartupShellEnvironment } from '../helpers/nativeStartupWorker'
import { resolveProviderStartupLaunch } from '../helpers/nativeStartupWrapper'
import { withNativeWorker } from '../helpers/nativeWorker'
import { writeNodeLauncher } from '../helpers/nodeLauncher'
import { createTestDirectory } from '../helpers/runDirectory'
import { hubSpawnEnv } from '../helpers/server'
import { COMMAND_CODE_AGENT, nativeContext } from './scenarios'

for (const restart of [false, true]) {
  const title = restart
    ? 'retains its directory grant after restarting the same native agent'
    : 'applies only the verified directory grants through the native provider'
  commandCodeTest(title, async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    // Reads outside the workspace can succeed in Default. Observe the roots
    // on each actual RPC launch, even when the process changes its title.
    const directory = createTestDirectory('command-code-roots-')
    const shell = createTestDirectory('command-code-shell-')
    const evidence = join(directory, 'roots.jsonl')
    const launch = resolveProviderStartupLaunch(leapmuxServer.agentEnv, COMMAND_CODE_AGENT.provider)
    const script = join(directory, 'launch.cjs')
    writeFileSync(script, `
const argv = process.argv.slice(2)
if (argv.includes('--rpc')) {
  const roots = argv.filter((_, i) => argv[i - 1] === '--add-dir')
  require('node:fs').appendFileSync(${JSON.stringify(evidence)}, JSON.stringify(roots) + '\\n')
}
const child = require('node:child_process').spawn(${JSON.stringify(launch.executable)}, argv, { stdio: 'inherit' })
for (const signal of ['SIGINT', 'SIGTERM', 'SIGHUP'])
  process.on(signal, () => child.kill(signal))
child.on('exit', code => process.exitCode = code ?? 1)
`)
    writeNodeLauncher(directory, launch.binaryName, { node: process.execPath, script })
    let consumed = 0
    function verifyLaunch(roots: string[]) {
      const entries = readFileSync(evidence, 'utf8').trim().split('\n')
      expect(entries.length).toBeGreaterThan(consumed)
      consumed = entries.length
      expect(JSON.parse(entries.at(-1)!)).toEqual(roots)
    }
    await withNativeWorker(leapmuxServer, {
      dataDirPrefix: 'command-code-roots',
      workerName: 'command-code directory grants',
      env: nativeStartupShellEnvironment(shell, directory, hubSpawnEnv(leapmuxServer.agentEnv)),
      privateDirectories: [directory, shell],
    }, async ({ server }) => {
      const context = await nativeContext({
        page,
        modelScript,
        leapmuxServer: server,
        workspaceId: authenticatedEmptyWorkspace.workspaceId,
      })
      await openNativeAgent(context)
      await exerciseAgentDirectories(context, { restart, verifyLaunch })
    })
  })
}
