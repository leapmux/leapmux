import type { AgentInfoCardProps } from './AgentInfoCard'
import type { AgentInfo } from '~/generated/proto/leapmux/v1/agent_pb'
import type { TabStatusView } from '~/lib/tabStatus'
import type { AgentSessionInfo } from '~/stores/agentSession.store'
import type { RepoGitView } from '~/stores/repoGit'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createStore } from 'solid-js/store'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentProvider, AvailableOptionGroupSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { tabDetails } from '~/stores/tab.helpers'
import { formatAgentSessionIdForDisplay, useAgentInfoCard } from './AgentInfoCard'

// Side-effect imports: register the Claude and Pi plugins so the session-id
// display/copy logic can resolve `sessionIdIsFilePath` through the registry.
import './providers/claude/plugin'
import './providers/pi/plugin'

function InfoCardContent(props: AgentInfoCardProps) {
  const { infoHoverCardContent } = useAgentInfoCard(props)
  return <div>{infoHoverCardContent()}</div>
}

function agent(provider: AgentProvider, sessionId: string): AgentInfo {
  return {
    agentProvider: provider,
    agentSessionId: sessionId,
  } as AgentInfo
}

describe('agent info card tab status', () => {
  it('shows the full status with optional progress and removes it on clear', () => {
    const [state, setState] = createStore<{ tabStatus?: TabStatusView | undefined }>({})
    const details = () => tabDetails({ id: 'a', workspaceId: 'ws', type: TabType.AGENT, tabStatus: state.tabStatus }, 0)
    render(() => <InfoCardContent tabDetails={details()} gitView={{ modified: true } as RepoGitView} />)
    expect(screen.queryByTestId('info-row-tab-status')).toBeNull()
    setState('tabStatus', { text: 'Checking files', tone: 'neutral', progressPercent: undefined })
    const row = screen.getByTestId('info-row-tab-status')
    expect(within(row).getByText('Status')).toBeVisible()
    expect(screen.getByTestId('info-row-status')).toHaveTextContent('Git status')
    const badge = within(row).getByTestId('tab-status')
    expect(badge).toHaveTextContent('Checking files')
    expect(badge).toHaveAttribute('data-variant', 'secondary')
    expect(within(badge).queryByRole('progressbar')).toBeNull()
    for (const [progressPercent, tone, variant] of [[0, 'warning', 'warning'], [42, 'error', 'danger'], [100, 'success', 'success']] as const) {
      setState('tabStatus', { text: 'Checking files', tone, progressPercent })
      expect(badge).toHaveAttribute('data-variant', variant)
      expect(within(badge).getByRole('progressbar')).toHaveAttribute('aria-valuenow', String(progressPercent))
      expect(within(badge).getByTestId('tab-status-value')).toHaveTextContent(`${progressPercent}%`)
    }
    setState('tabStatus', undefined)
    expect(screen.queryByTestId('info-row-tab-status')).toBeNull()
  })
})

describe('agent info card worker row', () => {
  // AgentInfo carries no worker name. The panel reads it from the worker store
  // and passes it down, as it does the home directory.
  it('shows the worker name that the panel passes down', () => {
    render(() => <InfoCardContent agent={agent(AgentProvider.CLAUDE_CODE, '')} workerName="build-box-1" />)

    const row = screen.getByTestId('info-row-worker')
    expect(row).toHaveTextContent('Worker')
    expect(row).toHaveTextContent('build-box-1')
  })

  it.each([undefined, ''])('hides the row while the store holds no name for the worker: %j', (workerName) => {
    render(() => (
      <InfoCardContent
        agent={agent(AgentProvider.CLAUDE_CODE, '')}
        {...(workerName !== undefined
          ? { workerName }
          : {})}
      />
    ))

    expect(screen.queryByTestId('info-row-worker')).toBeNull()
  })
})

describe('formatAgentSessionIdForDisplay', () => {
  it('shortens Pi session file paths to the basename without .jsonl', () => {
    expect(formatAgentSessionIdForDisplay(
      AgentProvider.PI,
      '/Users/me/.pi/agent/sessions/--project--/2026-04-29T10-20-30-000Z_1234.jsonl',
    )).toBe('2026-04-29T10-20-30-000Z_1234')
  })

  it('handles Windows-style Pi session paths', () => {
    expect(formatAgentSessionIdForDisplay(
      AgentProvider.PI,
      'C:\\Users\\me\\.pi\\agent\\sessions\\project\\session-file.jsonl',
    )).toBe('session-file')
  })

  it('keeps non-Pi session IDs unchanged', () => {
    const sessionPath = '/Users/me/.pi/agent/sessions/project/session-file.jsonl'
    expect(formatAgentSessionIdForDisplay(AgentProvider.CLAUDE_CODE, sessionPath)).toBe(sessionPath)
  })
})

describe('agent info card session ID row', () => {
  beforeEach(() => {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: vi.fn().mockResolvedValue(undefined),
      },
    })
  })

  it('shows the shortened Pi session file while copying the full path', async () => {
    const fullPath = '/Users/me/.pi/agent/sessions/--project--/2026-04-29T10-20-30-000Z_1234.jsonl'
    render(() => <InfoCardContent agent={agent(AgentProvider.PI, fullPath)} />)

    expect(screen.getByTestId('session-id-value')).toHaveTextContent('2026-04-29T10-20-30-000Z_1234')

    fireEvent.click(screen.getByTestId('session-id-copy'))
    expect(navigator.clipboard.writeText).toHaveBeenCalledWith(fullPath)
  })

  it('prefers resumeHandle over agentSessionId for display and copy', () => {
    const fullPath = '/Users/me/.pi/agent/sessions/--project--/2026-04-29T10-20-30-000Z_1234.jsonl'
    render(() => (
      <InfoCardContent
        agent={{
          agentProvider: AgentProvider.PI,
          agentSessionId: 'pi-uuid-1234',
          resumeHandle: fullPath,
        } as AgentInfo}
      />
    ))

    expect(screen.getByTestId('session-id-value')).toHaveTextContent('2026-04-29T10-20-30-000Z_1234')

    fireEvent.click(screen.getByTestId('session-id-copy'))
    expect(navigator.clipboard.writeText).toHaveBeenCalledWith(fullPath)
  })

  it('falls back to agentSessionId when resumeHandle is empty', () => {
    render(() => (
      <InfoCardContent
        agent={{
          agentProvider: AgentProvider.PI,
          agentSessionId: 'pi-uuid-1234',
          resumeHandle: '',
        } as AgentInfo}
      />
    ))

    expect(screen.getByTestId('session-id-value')).toHaveTextContent('pi-uuid-1234')

    fireEvent.click(screen.getByTestId('session-id-copy'))
    expect(navigator.clipboard.writeText).toHaveBeenCalledWith('pi-uuid-1234')
  })

  it('shows non-Pi session IDs unchanged', () => {
    render(() => <InfoCardContent agent={agent(AgentProvider.CLAUDE_CODE, 'claude-session-123')} />)

    expect(screen.getByTestId('session-id-value')).toHaveTextContent('claude-session-123')
  })
})

// The Directory and Plan File rows abbreviate the worker's home directory to
// `~` for reading, and copy the absolute path for pasting. Both halves need
// pinning, and the display half especially: tildify returns its input unchanged
// when homeDir is absent, so losing the home directory degrades to a full path
// that still looks perfectly plausible on screen.
describe('agent info card path rows', () => {
  const HOME = '/Users/me'

  function withPaths(fields: Partial<AgentInfo>): AgentInfo {
    return { agentProvider: AgentProvider.CLAUDE_CODE, agentSessionId: 'sid', ...fields } as AgentInfo
  }

  beforeEach(() => {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: vi.fn().mockResolvedValue(undefined),
      },
    })
  })

  // The home directory arrives as a PROP, because AgentInfo carries none: the
  // panel reads it from the worker store.
  it('abbreviates the working directory but copies the absolute path', () => {
    const workingDir = `${HOME}/projects/app`
    render(() => <InfoCardContent agent={withPaths({ workingDir })} homeDir={HOME} />)

    expect(screen.getByTestId('info-row-directory')).toHaveTextContent('~/projects/app')
    expect(screen.getByTestId('info-row-directory')).not.toHaveTextContent(HOME)

    fireEvent.click(screen.getByRole('button', { name: 'Copy Directory Path' }))
    expect(navigator.clipboard.writeText).toHaveBeenCalledWith(workingDir)
  })

  // The label states WHOSE directory it is. `WorkingTreeRows` prints a
  // `Directory` row for the working-tree ROOT, and the `[+]` menu puts the two
  // one click apart -- an agent opened in a subdirectory makes them differ.
  it('names the row after the agent working directory, not the checkout root', () => {
    render(() => <InfoCardContent agent={withPaths({ workingDir: `${HOME}/projects/app` })} homeDir={HOME} />)

    expect(screen.getByTestId('info-row-directory')).toHaveTextContent('Working dir')
    expect(screen.queryByText('Directory')).toBeNull()
  })

  it('abbreviates the plan file path but copies the absolute path', () => {
    const planFilePath = `${HOME}/projects/app/PLAN.md`
    render(() => (
      <InfoCardContent
        agent={withPaths({ workingDir: `${HOME}/projects/app` })}
        homeDir={HOME}
        agentSessionInfo={{ planFilePath }}
      />
    ))

    expect(screen.getByTestId('info-row-plan-file')).toHaveTextContent('~/projects/app/PLAN.md')
    expect(screen.getByTestId('info-row-plan-file')).not.toHaveTextContent(HOME)

    fireEvent.click(screen.getByRole('button', { name: 'Copy Plan File Path' }))
    expect(navigator.clipboard.writeText).toHaveBeenCalledWith(planFilePath)
  })

  it('shows no plan file when LeapMux holds no copy of the current plan', () => {
    render(() => <InfoCardContent agent={withPaths({ workingDir: `${HOME}/projects/app` })} homeDir={HOME} agentSessionInfo={{ planFilePath: '' }} />)
    expect(screen.queryByTestId('info-row-plan-file')).toBeNull()
  })

  // Not a repeat of tildify's own cases (paths.test.ts covers the abbreviation
  // itself). This is the wiring: the card must hand the worker's home directory
  // to tildify rather than call it with nothing, and a worker that reported no
  // home directory must still show a usable path. Omitting the prop is exactly
  // the "worker system info not fetched yet" case.
  it('shows the absolute path when the worker reported no home directory', () => {
    const workingDir = `${HOME}/projects/app`
    render(() => <InfoCardContent agent={withPaths({ workingDir })} />)

    expect(screen.getByTestId('info-row-directory')).toHaveTextContent(workingDir)

    fireEvent.click(screen.getByRole('button', { name: 'Copy Directory Path' }))
    expect(navigator.clipboard.writeText).toHaveBeenCalledWith(workingDir)
  })
})

describe('agent info card rate-limit rows', () => {
  // Unix seconds in the future, for a deterministically-positive reset countdown.
  const future = (secs: number): number => Math.floor(Date.now() / 1000) + secs

  function InfoCardWithInfo(props: { agent: AgentInfo, agentSessionInfo: AgentSessionInfo }) {
    const { infoHoverCardContent } = useAgentInfoCard(props)
    return <div>{infoHoverCardContent()}</div>
  }

  it('shows Antigravity quota windows by pool as percentages of the quota', () => {
    const { container } = render(() => (
      <InfoCardWithInfo
        agent={agent(AgentProvider.ANTIGRAVITY_CLI, 's')}
        agentSessionInfo={{
          rateLimits: {
            'gemini-weekly': {
              label: 'Gemini Models · Weekly',
              utilization: 0.1281,
              status: 'allowed',
              resetsAt: future(3600),
            },
            'gemini-5h': { label: 'Gemini Models · 5-hour', utilization: 0.25, status: 'allowed' },
            '3p-weekly': { label: 'Claude and GPT models · Weekly', utilization: 0, status: 'allowed' },
            '3p-5h': { label: 'Claude and GPT models · 5-hour', utilization: 1, status: 'exceeded' },
          },
        }}
      />
    ))

    const rowText = (label: string) => within(container).getByText(label, { exact: true }).parentElement
    expect(rowText('Gemini Models · Weekly')).toHaveTextContent(/Allowed, 13% used, resets in/)
    expect(rowText('Gemini Models · 5-hour')).toHaveTextContent('Allowed, 25% used')
    expect(rowText('Claude and GPT models · Weekly')).toHaveTextContent('Allowed, 0% used')
    expect(rowText('Claude and GPT models · 5-hour')).toHaveTextContent('Exceeded')
  })

  it('refreshes an open rate-limit countdown and removes it after the reset', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-10-27T00:00:00Z'))
    let unmount = () => {}
    try {
      const resetsAt = Math.floor(Date.now() / 1000) + 120
      const info: AgentSessionInfo = {
        rateLimits: {
          five_hour: {
            rateLimitType: 'five_hour',
            status: 'allowed',
            resetsAt,
          },
        },
      }
      const rendered = render(() => (
        <InfoCardWithInfo
          agent={agent(AgentProvider.CODEX, 's')}
          agentSessionInfo={info}
        />
      ))
      unmount = rendered.unmount

      expect(rendered.container).toHaveTextContent('Allowed, resets in 0:02')

      vi.advanceTimersByTime(60_000)
      expect(rendered.container).toHaveTextContent('Allowed, resets in 0:01')
      expect(rendered.container).not.toHaveTextContent('resets in 0:02')

      vi.advanceTimersByTime(60_000)
      expect(rendered.container).toHaveTextContent('Allowed')
      expect(rendered.container).not.toHaveTextContent('resets in')
    }
    finally {
      unmount()
      vi.useRealTimers()
    }
  })

  it('shows a native plan label and calendar reset without an invented countdown', () => {
    const rateLimits = {
      credit: {
        label: 'Native Probe Plan — Credits',
        resetsOn: '2026-11-25',
        utilization: 0.255,
        status: 'allowed',
      },
    }
    const { container } = render(() => <InfoCardWithInfo agent={agent(AgentProvider.DEVIN, 's')} agentSessionInfo={{ rateLimits }} />)
    expect(container).toHaveTextContent('Native Probe Plan — Credits')
    expect(container).toHaveTextContent('Allowed, 26% used, resets on 2026-11-25')
    expect(container).not.toHaveTextContent('resets in')
  })

  it('shows a spend window as spent of limit beside its countdown', () => {
    const { container } = render(() => (
      <InfoCardWithInfo
        agent={agent(AgentProvider.OPENCODE, 's')}
        agentSessionInfo={{
          rateLimits: {
            'opencode-budget/rule_all': {
              rateLimitType: 'monthly_budget',
              label: 'Monthly Budget',
              status: 'allowed_warning',
              utilization: 0.9,
              resetsAt: future(86_400 * 3),
              amountUsed: 45,
              amountLimit: 50,
              amountCurrency: 'USD',
            },
          },
        }}
      />
    ))
    expect(container).toHaveTextContent('Monthly Budget')
    expect(container).toHaveTextContent('Warning, $45.00 of $50.00 spent, resets in')
    expect(container).not.toHaveTextContent('90% used')
  })

  it('renders a warning tier with label, utilization, and countdown', () => {
    const { container } = render(() => (
      <InfoCardWithInfo
        agent={agent(AgentProvider.CODEX, 's')}
        agentSessionInfo={{
          rateLimits: {
            five_hour: {
              rateLimitType: 'five_hour',
              status: 'allowed_warning',
              utilization: 0.85,
              resetsAt: future(3600),
            },
          },
        }}
      />
    ))
    const text = container.textContent ?? ''
    expect(text).toContain('5-hour rate limit')
    expect(text).toContain('Warning')
    expect(text).toContain('85% used')
    expect(text).toContain('resets in')
  })

  it('renders a Claude "rejected" tier as Exceeded without a redundant utilization', () => {
    const { container } = render(() => (
      <InfoCardWithInfo
        agent={agent(AgentProvider.CLAUDE_CODE, 's')}
        agentSessionInfo={{
          rateLimits: {
            seven_day: {
              rateLimitType: 'seven_day',
              status: 'rejected',
              utilization: 1,
              resetsAt: future(7200),
            },
          },
        }}
      />
    ))
    const text = container.textContent ?? ''
    expect(text).toContain('7-day rate limit')
    expect(text).toContain('Exceeded')
    expect(text).toContain('resets in')
    expect(text).not.toContain('% used')
  })

  it('renders a non-window Codex account block without a reset timer', () => {
    const { container } = render(() => (
      <InfoCardWithInfo
        agent={agent(AgentProvider.CODEX, 's')}
        agentSessionInfo={{
          rateLimits: {
            account_block: {
              rateLimitType: 'workspace_owner_credits_depleted',
              status: 'exceeded',
            },
          },
        }}
      />
    ))

    expect(container).toHaveTextContent('Rate limit (workspace_owner_credits_depleted)')
    expect(container).toHaveTextContent('Exceeded')
    expect(container).not.toHaveTextContent('resets in')
  })
})

describe('agent info card branch row', () => {
  function withGit(fields: Partial<AgentInfo>): AgentInfo {
    return { agentProvider: AgentProvider.CLAUDE_CODE, agentSessionId: 'sid', ...fields } as AgentInfo
  }

  it('prefers the flat branch name over a stale nested gitStatus branch', () => {
    render(() => (
      <InfoCardContent
        agent={withGit({})}
        branchName="renamed"
        gitView={{
          diffStats: { added: 12, deleted: 3, untracked: 1 },
        } as RepoGitView}
      />
    ))

    expect(screen.getByText('renamed')).toBeInTheDocument()
    expect(screen.queryByText(/^main$/)).toBeNull()
    expect(screen.getByTestId('info-row-status')).toHaveTextContent('+12')
    expect(screen.getByTestId('info-row-status')).toHaveTextContent('-3')
    expect(screen.getByTestId('info-row-status')).toHaveTextContent('*1')
  })

  it('hides the branch row when the flat branch is explicitly empty', () => {
    render(() => (
      <InfoCardContent
        agent={withGit({})}
        branchName=""
        gitView={{
          diffStats: { added: 4, deleted: 0, untracked: 0 },
          conflicted: true,
        } as RepoGitView}
      />
    ))

    expect(screen.queryByText(/^main$/)).toBeNull()
    expect(screen.getByTestId('info-row-status')).toHaveTextContent('+4')
    expect(screen.getByTestId('info-row-status')).toHaveTextContent('Conflicted')
  })

  it('shows branchName from repoGitView when provided', () => {
    render(() => (
      <InfoCardContent
        agent={withGit({})}
        branchName="main"
      />
    ))

    expect(screen.getByText('main')).toBeInTheDocument()
  })

  it('shows dirty boolean status labels when diffStats are absent or all zero', () => {
    const { unmount } = render(() => (
      <InfoCardContent
        agent={withGit({})}
        branchName="main"
        gitView={{ modified: true, untracked: true } as RepoGitView}
      />
    ))
    expect(screen.getByTestId('info-row-status')).toHaveTextContent('Modified, Untracked')
    unmount()

    render(() => (
      <InfoCardContent
        agent={withGit({})}
        branchName="main"
        gitView={{
          renamed: true,
          diffStats: { added: 0, deleted: 0, untracked: 0 },
        } as RepoGitView}
      />
    ))
    expect(screen.getByTestId('info-row-status')).toHaveTextContent('Renamed')
  })

  // The card is where a user checks which checkout the agent runs in, and a
  // worktree deletes as a whole directory while a main-repo branch does not.
  //
  // "Worktree branch", not "Worktree". The value is a branch name, and this
  // card carries no Directory row for the checkout to settle the question --
  // its `Working dir` row is the agent's own directory, under the root.
  it('labels the row Worktree branch and marks it with the worktree glyph', () => {
    const { container } = render(() => (
      <InfoCardContent
        agent={withGit({})}
        branchName="feature"
        gitView={{ isWorktree: true } as RepoGitView}
      />
    ))

    const row = screen.getByTestId('info-row-working-tree')
    expect(within(row).getByText('Worktree branch')).toBeInTheDocument()
    expect(within(row).queryByText('Worktree')).toBeNull()
    expect(container.querySelector('[data-testid="worktree-icon"]')).not.toBeNull()
  })

  it('labels the row Branch and marks it with the branch glyph', () => {
    const { container } = render(() => (
      <InfoCardContent
        agent={withGit({})}
        branchName="main"
        gitView={{ isWorktree: false } as RepoGitView}
      />
    ))

    const row = screen.getByTestId('info-row-working-tree')
    expect(within(row).getByText('Branch')).toBeInTheDocument()
    expect(container.querySelector('[data-testid="branch-icon"]')).not.toBeNull()
  })

  // A branch stamped onto a tab before its first status push has no git view.
  // "Branch" is the safe reading: it claims nothing about a directory.
  it('falls back to Branch when the checkout kind is not known yet', () => {
    render(() => <InfoCardContent agent={withGit({})} branchName="main" />)

    expect(within(screen.getByTestId('info-row-working-tree')).getByText('Branch')).toBeInTheDocument()
  })

  it('still copies the branch name from the renamed row', () => {
    render(() => (
      <InfoCardContent
        agent={withGit({})}
        branchName="feature"
        gitView={{ isWorktree: true } as RepoGitView}
      />
    ))

    expect(screen.getByRole('button', { name: 'Copy Branch Name' })).toBeInTheDocument()
  })
})

describe('agent info card context row', () => {
  const usage: AgentSessionInfo['contextUsage'] = {
    inputTokens: 1000,
    cacheCreationInputTokens: 0,
    cacheReadInputTokens: 0,
  }

  it('renders the context row from the reported usage', () => {
    render(() => (
      <InfoCardContent
        agent={agent(AgentProvider.CLAUDE_CODE, 'sid')}
        agentSessionInfo={{ contextUsage: usage }}
      />
    ))
    expect(screen.getByText('Context')).toBeInTheDocument()
    // 1,000 tokens of the default 200,000 window.
    expect(screen.getByText('1.0k / 200.0k (1%)')).toBeInTheDocument()
  })

  it('states the window that the reading gives', () => {
    render(() => (
      <InfoCardContent
        agent={agent(AgentProvider.DEVIN, 'sid')}
        agentSessionInfo={{
          contextUsage: { ...usage, inputTokens: 50_000, contextWindow: 200_000 },
        }}
      />
    ))
    expect(screen.getByText('50.0k / 200.0k (25%)')).toBeInTheDocument()
  })

  it('states the counts with no percentage for a reading of zero tokens', () => {
    // A compaction to an empty context leaves a reading of zero tokens and no
    // percentage. There is no share of the window to state, so the row states
    // the counts alone rather than a 0% that no reading gave.
    render(() => (
      <InfoCardContent
        agent={agent(AgentProvider.DEVIN, 'sid')}
        agentSessionInfo={{
          contextUsage: {
            inputTokens: 0,
            cacheCreationInputTokens: 0,
            cacheReadInputTokens: 0,
            contextTokens: 0,
          },
        }}
      />
    ))
    expect(screen.getByText('0 / 200.0k')).toBeInTheDocument()
  })

  it('states a stated zero percentage as an empty context', () => {
    render(() => (
      <InfoCardContent
        agent={agent(AgentProvider.DEVIN, 'sid')}
        agentSessionInfo={{
          contextUsage: {
            inputTokens: 0,
            cacheCreationInputTokens: 0,
            cacheReadInputTokens: 0,
            usagePercent: 0,
          },
        }}
      />
    ))
    expect(screen.getByText('0% of the context window')).toBeInTheDocument()
  })

  it('states the percentage alone for a reading with no token count', () => {
    render(() => (
      <InfoCardContent
        agent={agent(AgentProvider.DEVIN, 'sid')}
        agentSessionInfo={{
          contextUsage: {
            inputTokens: 0,
            cacheCreationInputTokens: 0,
            cacheReadInputTokens: 0,
            usagePercent: 40,
          },
        }}
      />
    ))
    expect(screen.getByText('40% of the context window')).toBeInTheDocument()
  })

  it.each([
    {
      title: 'the count and the stated percentage, and no default window, when the window is unknown',
      provider: AgentProvider.QODER,
      contextUsage: { usagePercent: 9.375 },
      text: '12.0k tokens (9% of the context window)',
    },
    {
      title: 'the window beside the stated percentage when the reading gives it',
      provider: AgentProvider.QODER,
      contextUsage: { usagePercent: 9.375, contextWindow: 128_000 },
      text: '12.0k / 128.0k (9%)',
    },
  ])('states $title', ({ provider, contextUsage, text }) => {
    render(() => (
      <InfoCardContent
        agent={agent(provider, 'sid')}
        agentSessionInfo={{
          contextUsage: {
            inputTokens: 12_000,
            cacheCreationInputTokens: 0,
            cacheReadInputTokens: 0,
            outputTokens: 40,
            ...contextUsage,
          },
        }}
      />
    ))
    expect(screen.getByText(text)).toBeInTheDocument()
  })

  it.each([
    {
      title: 'the window of the model catalog when the agent states no window and no percentage',
      estimated: true,
      contextUsage: {},
      text: '12.0k / 48.0k (25%)',
    },
    {
      title: 'no window of the model catalog beside a stated percentage, which it can contradict',
      estimated: true,
      contextUsage: { usagePercent: 9.375 },
      text: '12.0k tokens (9% of the context window)',
    },
    {
      title: 'the window that the agent states for the model beside a stated percentage',
      estimated: false,
      contextUsage: { usagePercent: 9.375 },
      text: '12.0k / 48.0k (9%)',
    },
    {
      title: 'the window of the session, and not the one of the model catalog',
      estimated: true,
      contextUsage: { contextWindow: 96_000 },
      text: '12.0k / 96.0k (13%)',
    },
  ])('states $title', ({ estimated, contextUsage, text }) => {
    render(() => (
      <InfoCardContent
        agent={{
          ...agent(AgentProvider.DEVIN, 'sid'),
          optionGroups: [
            create(AvailableOptionGroupSchema, {
              id: 'model',
              currentValue: 'some-model',
              options: [
                { id: 'some-model', contextWindow: 48_000n, contextWindowEstimated: estimated },
              ],
            }),
          ],
        }}
        agentSessionInfo={{
          contextUsage: {
            inputTokens: 12_000,
            cacheCreationInputTokens: 0,
            cacheReadInputTokens: 0,
            ...contextUsage,
          },
        }}
      />
    ))
    expect(screen.getByText(text)).toBeInTheDocument()
  })

  it.each([
    {
      title: 'the threshold that the percentage is a share of',
      autoCompact: { window: 400_000, threshold: 367_000 },
      text: '183.5k / 400.0k (50%, compacts at 367.0k)',
    },
    {
      title: 'no threshold when automatic compaction is off',
      autoCompact: { window: 1_000_000 },
      text: '183.5k / 1.0M (18%)',
    },
    {
      title: 'the window of the reading for withdrawn limits',
      autoCompact: {},
      text: '183.5k / 1.0M (18%)',
    },
  ])('states $title', ({ autoCompact, text }) => {
    render(() => (
      <InfoCardContent
        agent={agent(AgentProvider.CLAUDE_CODE, 'sid')}
        agentSessionInfo={{
          contextUsage: { ...usage, inputTokens: 183_500, contextWindow: 1_000_000 },
          autoCompact,
        }}
      />
    ))
    expect(screen.getByText(text)).toBeInTheDocument()
  })

  it('follows a threshold that arrives after its reading', () => {
    // Claude Code answers the request for the threshold after the turn that gave the reading.
    const [info, setInfo] = createStore<AgentSessionInfo>({
      contextUsage: { ...usage, inputTokens: 183_500, contextWindow: 1_000_000 },
    })
    render(() => <InfoCardContent agent={agent(AgentProvider.CLAUDE_CODE, 'sid')} agentSessionInfo={info} />)
    expect(screen.getByText('183.5k / 1.0M (18%)')).toBeInTheDocument()
    setInfo('autoCompact', { window: 400_000, threshold: 367_000 })
    expect(screen.getByText('183.5k / 400.0k (50%, compacts at 367.0k)')).toBeInTheDocument()
  })

  it('renders nothing for the context row when no usage is reported', () => {
    render(() => (
      <InfoCardContent agent={agent(AgentProvider.CLAUDE_CODE, 'sid')} agentSessionInfo={{}} />
    ))
    expect(screen.queryByText(/Context/)).toBeNull()
  })

  // Regression: the row's body used to deref `agentSessionInfo!.contextUsage!`
  // behind a plain <Show>, re-reading the very value the guard had already
  // resolved. `agentSessionInfo` is re-resolved per read in the shell
  // (`agentSessionStore.getInfo(focusedAgentId())`), so a focus switch can hand
  // the guard one agent's info and the body the next agent's -- and the body
  // then read `usage.contextWindow` off undefined and tripped the error
  // boundary. The body must consume the value the guard admitted, never re-read
  // it. The getter below makes that re-read observable: it answers once.
  it('does not throw when the guarded usage is gone by the time the body reads it', () => {
    let reads = 0
    const sessionInfo: AgentSessionInfo = {
      get contextUsage() {
        reads += 1
        // The value the guard admitted is GONE on any later read (the focus switch
        // described above). Answering once and throwing after keeps that
        // disappearance at least as observable as the undefined it used to return,
        // while staying assignable to `contextUsage?: ContextUsageInfo`.
        if (reads > 1)
          throw new Error('contextUsage re-read')
        return usage
      },
    }
    expect(() => render(() => (
      <InfoCardContent agent={agent(AgentProvider.CLAUDE_CODE, 'sid')} agentSessionInfo={sessionInfo} />
    ))).not.toThrow()
    // The guard consumed one read; a body that re-read would have taken more.
    expect(reads).toBe(1)
  })
})
