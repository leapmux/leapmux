import type { Locator, Page } from '@playwright/test'
import type { AgentServer } from './api'
import type { CLIConfigDir } from './cli'
import type { MockModelToolCall } from './mockModelScript'
import type { ModelScript } from './modelScriptFixture'
import { randomUUID } from 'node:crypto'
import { realpathSync } from 'node:fs'
import { join } from 'node:path'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { createWorkspaceViaAPI, openPinnedModeAgentViaAPI } from './api'
import { runCLI } from './cli'
import { bashToolCall } from './providerToolCalls'
import { createTestDirectory } from './runDirectory'
import { tabIdSelector } from './tabSelectors'
import { needsAttentionRows } from './ui'
import { waitForAgentStartupViaAPI } from './workerTabs'

/** An agent whose tab no page has open, and which waits for the approval of one call. */
export interface BackgroundPrompt {
  agentId: string
  workspaceId: string
  /** The folder of the agent. */
  dir: string
  /** The file that the default command writes, `approved.txt` in the folder. It exists only after the command ran. */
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
  /**
   * The command that waits, or the calls that the model makes one after the other. The function can also write the files
   * of the folder, because it runs before the agent starts. The default command fits into the entry of the sidebar.
   */
  ask: string | ((dir: string) => MockModelToolCall[]) = 'printf approved > approved.txt',
): Promise<BackgroundPrompt> {
  const { hubUrl, adminToken, workerId } = server
  // The programs give the real path of a file back.
  const dir = realpathSync(createTestDirectory('background-prompt-'))
  const marker = join(dir, 'approved.txt')
  const calls = typeof ask === 'string'
    ? [bashToolCall(AgentProvider.CLAUDE_CODE, `approve_${randomUUID().slice(0, 8)}`, ask)]
    : ask(dir)
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, title)
  const agentId = await openPinnedModeAgentViaAPI(server, workspaceId, dir)
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  await modelScript.queue(...calls.map(call => ({ toolCalls: [call] })))
  await runCLI(cli, ['agent', 'send', agentId, modelScript.prompt('Write the marker file.')])
  return { agentId, workspaceId, dir, marker }
}

/** The entry of a tab in the list of tabs that need attention. */
export function attentionEntry(page: Page, tabId: string): Locator {
  return needsAttentionRows(page).and(page.locator(tabIdSelector(tabId)))
}
