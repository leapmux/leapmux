import { existsSync } from 'node:fs'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { grokTest } from '../grok-fixtures'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { nativeModelInstructionText, nativeModelToolNames } from '../helpers/nativeScenario'
import { mcpToolCall } from '../helpers/providerToolCalls'
import { openGrokMcpWorkspace } from './mcpWorkspace'
import { nativeContext } from './scenarios'

for (const decision of ['allow', 'deny'] as const) {
  grokTest(`keeps project configuration unloaded until the native trust decision is ${decision}`, async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const { receiptLog, serverName } = await openGrokMcpWorkspace(context, decision)
    const request = await sendNativeAnswer(context, 'Reply once with the current native project configuration.', 'The native project configuration choice reached this turn.')
    // Grok reaches every MCP server through its generic tools, such as `GetMcpTools` and `CallMcpTool`.
    // Its tool catalog therefore holds the dispatcher under both decisions and never names a server tool.
    const dispatcher = mcpToolCall(AgentProvider.GROK_BUILD, 'catalog-only-echo', {
      server: serverName,
      tool: 'echo',
      input: { value: 'unused' },
    }).name
    expect(nativeModelToolNames(request)).toContain(dispatcher)
    // The agent reopens the session after the trust. Grok Build 2.0.15 lists each server that the reopened session
    // loaded, with its tools, in the `<mcp_server_catalog>` of the next user message.
    const announcements = nativeModelInstructionText(request)
    if (decision === 'allow') {
      expect(existsSync(receiptLog)).toBe(true)
      expect(announcements).toContain(`<mcp_meta_tool_server name="${serverName}" tools="echo" />`)
    }
    else {
      expect(existsSync(receiptLog)).toBe(false)
      expect(announcements).not.toContain(serverName)
    }
  })
}
