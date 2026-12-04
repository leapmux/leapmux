/**
 * What the specs of a Claude Code agent that uses a Browser tab share: the agent that runs its Bash tool without a
 * prompt, the output of each command that it runs, and the Browser tab that it owns.
 */

import type { AgentServer } from '../helpers/api'
import type { CLIConfigDir } from '../helpers/cli'
import type { ModelScript } from '../helpers/modelScriptFixture'
import type { ProviderWorkingDir } from '../helpers/providerWorkingDir'
import { expect } from '@playwright/test'
import { PROVIDER_DISPLAY_NAME } from '../../../src/generated/contracts/providers'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions } from '../agentSettings'
import { openAgentViaAPI } from '../helpers/api'
import { browserCLI } from '../helpers/browserTabs'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { newProviderWorkingDir } from '../helpers/providerWorkingDir'
import { CLAUDE_AGENT } from './scenarios'

export const CLAUDE = AgentProvider.CLAUDE_CODE

/**
 * The command that ends each scripted command line that can fail: it prints the exit code of the browser command
 * before it, which the tool result then holds as `exitLine(code)`.
 */
export const PRINT_EXIT = 'echo "EXIT=$?"'

/** The line that `PRINT_EXIT` prints for the exit code `code`. */
export function exitLine(code: number): string {
  return `EXIT=${code}`
}

/** How the Browser tab names the Claude Code agent `title`, such as "Claude Code · Form filler". */
export function agentLabel(title: string): string {
  return `${PROVIDER_DISPLAY_NAME[CLAUDE]} · ${title}`
}

/** The text that the Browser tab's banner states while the agent `title` controls it. */
export function agentBanner(title: string): string {
  return `${agentLabel(title)} is using this browser`
}

/**
 * Open a Claude Code agent that runs its Bash tool without a prompt, in `workingDir`, or else in a working directory
 * of its own.
 */
export async function openBypassAgent(
  server: AgentServer,
  workspaceId: string,
  title: string,
  workingDir: ProviderWorkingDir = newProviderWorkingDir(CLAUDE_AGENT),
): Promise<{ agentId: string, workingDir: ProviderWorkingDir }> {
  const agentId = await openAgentViaAPI(server, workspaceId, workingDir, {
    ...agentOpenOptions(CLAUDE, {
      optionValues: { permissionMode: 'bypassPermissions' },
    }),
    title,
  })
  return { agentId, workingDir }
}

/** The output of the Bash call `callId`, from the request that answers the step after it. */
export async function toolOutput(modelScript: ModelScript, resultStep: number, callId: string): Promise<string> {
  return nativeToolResult(await modelScript.requestAt(resultStep), callId)
}

/** The Browser tab that the agent `agentId` owns, from `leapmux browser list`. */
export async function ownedBrowserTab(cli: CLIConfigDir, agentId: string): Promise<string> {
  const { tabs } = await browserCLI(cli, ['list']) as { tabs: Array<{ tab_id: string, owner_tab_id?: string }> }
  const owned = tabs.filter(tab => tab.owner_tab_id === agentId)
  expect(owned, `the agent ${agentId} owns one Browser tab`).toHaveLength(1)
  return owned[0]!.tab_id
}
