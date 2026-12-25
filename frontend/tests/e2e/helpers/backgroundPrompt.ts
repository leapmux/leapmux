import type { Locator, Page } from '@playwright/test'
import type { AgentServer } from './api'
import type { CLIConfigDir } from './cli'
import type { ModelScript } from './modelScriptFixture'
import { join } from 'node:path'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { createWorkspaceViaAPI, openPinnedModeAgentViaAPI } from './api'
import { runCLI } from './cli'
import { bashToolCall } from './providerToolCalls'
import { createTestDirectory } from './runDirectory'
import { quotePosixShellArgument } from './shellArguments'
import { tabIdSelector } from './tabSelectors'
import { needsAttentionRows } from './ui'
import { waitForAgentStartupViaAPI } from './workerTabs'

/** An agent whose tab no page has open, and which waits for the approval of one command. */
export interface BackgroundPrompt {
  agentId: string
  workspaceId: string
  /** The command that waits for the approval. */
  command: string
  /** The file that the command writes. It exists only after the command ran. */
  marker: string
}

/**
 * Open an agent in a workspace of its own, and let it ask for a permission. The prompt goes through the CLI, so no
 * page opens the tab of the agent. The caller queues the answer that follows the approval, and deletes the workspace.
 */
export async function askInBackground(
  server: AgentServer,
  cli: CLIConfigDir,
  modelScript: ModelScript,
  title: string,
): Promise<BackgroundPrompt> {
  const { hubUrl, adminToken, workerId } = server
  const dir = createTestDirectory('background-prompt-')
  const marker = join(dir, 'approved.txt')
  const command = `printf approved > ${quotePosixShellArgument(marker)}`
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, title)
  const agentId = await openPinnedModeAgentViaAPI(server, workspaceId, dir)
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  await modelScript.queue({
    toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, `approve_${agentId.slice(0, 8)}`, command)],
  })
  await runCLI(cli, ['agent', 'send', agentId, modelScript.prompt('Write the marker file.')])
  return { agentId, workspaceId, command, marker }
}

/** The entry of a tab in the list of tabs that need attention. */
export function attentionEntry(page: Page, tabId: string): Locator {
  return needsAttentionRows(page).and(page.locator(tabIdSelector(tabId)))
}
