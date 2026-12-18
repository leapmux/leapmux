import type { McpProbeServer } from './mcpProbeServer'
import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { writePrivateJSON } from './privateConfigFile'

export interface DevinEnvironmentOptions {
  /** The directories of the isolated HOME that the CLI reads, as the environment of the run states them. */
  configHome: string
  dataHome: string
  /** The origin of the mock, which serves the API of the account (./devinSurface.ts). */
  origin: string
  modelKey: string
  /** The Model Context Protocol server whose echo tool the specs call. */
  mcpEchoServer: McpProbeServer
}

/**
 * The switches of `read_config_from`. Each one lets Devin read the instructions and the settings of another agent.
 *
 * Every one is off, because the run directory of a suite holds the files of other agents. `AGENTS.md` belongs to
 * `agents_standard`. A spec that needs an instruction file writes a rule under `.devin/rules/`, which Devin always reads.
 */
const DEVIN_FOREIGN_CONFIGURATION = [
  'agents_standard',
  'claude',
  'cursor',
  'windsurf',
  'copilot',
  'codex',
  'kiro',
  'opencode',
  'zed',
  'cloud',
] as const

/**
 * Configure the Devin CLI for the mock account.
 *
 * The CLI reads its credentials from `$XDG_DATA_HOME/devin/credentials.toml`. The file also states the server of the
 * account, so each request goes to the mock. The CLI turns off its crash reports and its feature flags by itself for a server
 * that is not one of Cognition's.
 *
 * No variable is necessary: the run already isolates HOME and the XDG directories.
 */
export function createDevinEnvironment(options: DevinEnvironmentOptions): void {
  const dataDirectory = join(options.dataHome, 'devin')
  const configDirectory = join(options.configHome, 'devin')
  for (const directory of [dataDirectory, configDirectory])
    mkdirSync(directory, { recursive: true, mode: 0o700 })
  writeFileSync(join(dataDirectory, 'credentials.toml'), [
    `windsurf_api_key = ${JSON.stringify(options.modelKey)}`,
    `api_server_url = ${JSON.stringify(options.origin)}`,
    `devin_webapp_host = ${JSON.stringify(new URL(options.origin).host)}`,
    `devin_api_url = ${JSON.stringify(options.origin)}`,
    '',
  ].join('\n'), { mode: 0o600 })
  writePrivateJSON(join(configDirectory, 'config.json'), {
    version: 1,
    read_config_from: Object.fromEntries(DEVIN_FOREIGN_CONFIGURATION.map(key => [key, false])),
  })
  writePrivateJSON(join(configDirectory, 'mcp_config.json'), {
    mcpServers: {
      [options.mcpEchoServer.name]: {
        command: options.mcpEchoServer.command,
        args: [...options.mcpEchoServer.args],
      },
    },
  })
}
