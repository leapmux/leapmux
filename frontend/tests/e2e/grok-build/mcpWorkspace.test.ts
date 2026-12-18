import { describe, expect, it } from 'vitest'
import { mcpProbeServer } from '../helpers/mcpProbeServer'
import { grokUserMcpConfiguration } from './mcpWorkspace'

describe('grokUserMcpConfiguration', () => {
  const server = mcpProbeServer('form_probe', '/run/dir with "quotes"/form.mjs')

  it('appends the table of the server and keeps the configuration before it', () => {
    const original = '[cli]\nauto_update = false\n'
    expect(grokUserMcpConfiguration(original, server)).toBe(`[cli]\nauto_update = false\n\n[mcp_servers.form_probe]\ncommand = ${JSON.stringify(server.command)}\nargs = ["/run/dir with \\"quotes\\"/form.mjs"]\n`)
  })

  it('ends a configuration without a final newline before the table', () => {
    expect(grokUserMcpConfiguration('[cli]', server)).toMatch(/^\[cli\]\n\n\[mcp_servers\.form_probe\]\n/)
  })

  it('refuses a server that the configuration registers already', () => {
    expect(() => grokUserMcpConfiguration('[mcp_servers.form_probe]\ncommand = "node"\n', server)).toThrow('already')
  })

  it('refuses a server name that a TOML key cannot hold without quotes', () => {
    expect(() => grokUserMcpConfiguration('', { ...server, name: 'form probe' })).toThrow('An MCP server name')
  })
})
