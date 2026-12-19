import { expect } from '@playwright/test'
import { invokeNativeMcpTool } from '../helpers/mcpExecution'
import { nativeToolOutcome } from '../helpers/nativeScenario'
import { toolCallRow } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'

hermesTest('runs the configured native MCP tool and keeps its card after reload', async ({ native }) => {
  const callId = 'native-mcp-echo'
  const request = await invokeNativeMcpTool(native, {
    server: 'echo_probe',
    tool: 'echo',
    callId,
    input: { value: 'HERMESMCP' },
  })
  expect((await nativeToolOutcome(native, request, callId)).text).toContain('MCP_ECHO:HERMESMCP')
  for (const reload of [false, true]) {
    if (reload)
      await native.page.reload()
    const row = toolCallRow(native.page, callId)
    await expect(row).toContainText('MCP_ECHO:HERMESMCP')
    await expect(row).toHaveAttribute('data-tool-status', 'completed')
  }
})
