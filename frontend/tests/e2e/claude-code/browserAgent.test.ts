import type { CLIConfigDir } from '../helpers/cli'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { browserActorLabel } from '~/components/browser/BrowserControlBanner'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { browserCLI } from '../helpers/browserTabs'
import { agentBanner, agentLabel, exitLine, ownedBrowserTab, PRINT_EXIT } from './browserAgent'

vi.mock('../helpers/browserTabs', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../helpers/browserTabs')>()
  return {
    ...actual,
    browserCLI: vi.fn(),
  }
})

afterEach(() => {
  vi.resetAllMocks()
})

const CLI: CLIConfigDir = {
  path: '/cli',
  hubURL: 'http://hub.test',
  bearer: 'bearer',
  userID: 'admin-id',
}

/** Answer `leapmux browser list` with `tabs`. */
function listAnswers(tabs: Array<{ tab_id: string, owner_tab_id?: string }>) {
  vi.mocked(browserCLI).mockResolvedValue({ tabs })
}

describe('exitLine', () => {
  it.each([0, 1, 5, 255])('spells the line that PRINT_EXIT prints for the exit code %d', (code) => {
    // The shell expands `$?` inside the double quotes, and echo prints the quoted text.
    const printed = /^echo "([^"]*)"$/.exec(PRINT_EXIT.replace('$?', String(code)))?.[1]
    expect(printed).toBe(exitLine(code))
  })
})

describe('agentLabel', () => {
  it('names the agent as the control banner of a Browser tab names it', () => {
    expect(agentLabel('Form filler')).toBe(browserActorLabel({
      type: TabType.AGENT,
      id: 'agent-1',
      workspaceId: 'ws',
      agentProvider: AgentProvider.CLAUDE_CODE,
      title: 'Form filler',
    }))
    expect(agentLabel('Form filler')).toBe('Claude Code · Form filler')
  })
})

describe('agentBanner', () => {
  it('states that the agent uses the browser', () => {
    expect(agentBanner('Form filler')).toBe('Claude Code · Form filler is using this browser')
  })
})

describe('ownedBrowserTab', () => {
  it('returns the one Browser tab that the agent owns, among the tabs of others', async () => {
    listAnswers([
      { tab_id: 'browser-user' },
      { tab_id: 'browser-other', owner_tab_id: 'agent-2' },
      { tab_id: 'browser-mine', owner_tab_id: 'agent-1' },
    ])

    await expect(ownedBrowserTab(CLI, 'agent-1')).resolves.toBe('browser-mine')
    expect(browserCLI).toHaveBeenCalledExactlyOnceWith(CLI, ['list'])
  })

  it('fails when the agent owns no Browser tab', async () => {
    listAnswers([
      { tab_id: 'browser-user' },
      { tab_id: 'browser-other', owner_tab_id: 'agent-2' },
    ])

    await expect(ownedBrowserTab(CLI, 'agent-1')).rejects.toThrow('the agent agent-1 owns one Browser tab')
  })

  it('fails when the agent owns more than one Browser tab', async () => {
    listAnswers([
      { tab_id: 'browser-a', owner_tab_id: 'agent-1' },
      { tab_id: 'browser-b', owner_tab_id: 'agent-1' },
    ])

    await expect(ownedBrowserTab(CLI, 'agent-1')).rejects.toThrow('the agent agent-1 owns one Browser tab')
  })

  it('fails for a Worker with no Browser tab', async () => {
    listAnswers([])

    await expect(ownedBrowserTab(CLI, 'agent-1')).rejects.toThrow('the agent agent-1 owns one Browser tab')
  })

  it('passes on a refusal of the CLI', async () => {
    const refusal = new Error('browser_refused')
    vi.mocked(browserCLI).mockRejectedValue(refusal)

    await expect(ownedBrowserTab(CLI, 'agent-1')).rejects.toBe(refusal)
  })
})
