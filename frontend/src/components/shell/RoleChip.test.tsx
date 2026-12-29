import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { AgentProvider, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { RoleFileSchema } from '~/generated/proto/leapmux/v1/memory_pb'
import { catalogWith, roleView } from '~/test-support/roles'
import { RoleChip } from './RoleChip'

const { CLAUDE_CODE, CODEX, ANTIGRAVITY_CLI } = AgentProvider
const CLAUDE_CATALOG = catalogWith(CLAUDE_CODE, { model: ['opus', 'haiku'], effort: ['high', 'low'], permissionMode: ['default', 'auto'] })
const CODEX_CATALOG = catalogWith(CODEX, { model: ['gpt-6'], effort: ['xhigh'] })

const REVIEWER = roleView('reviewer', {
  name: 'Reviewer',
  agents: [
    { provider: CODEX, model: 'gpt-6', effort: 'xhigh' },
    { provider: CLAUDE_CODE, model: 'opus', effort: 'high', permissions: { case: 'permissionPreset', value: PermissionPresetKind.SMART } },
    { provider: ANTIGRAVITY_CLI, effort: 'high' },
  ],
}, { allowedHere: [false, true, true] })

const RELEASE_NOTES = roleView('repository:Release notes', {
  name: 'Release notes',
  agents: [{ provider: CLAUDE_CODE, model: 'haiku', effort: 'low' }],
}, { allowedHere: [true] })

const REPO_FILE = create(RoleFileSchema, {
  path: '/repo/payments-api/.leapmux/conf/roles.yaml',
  repository: 'github.com/acme/payments-api',
})

afterEach(() => cleanup())

describe('RoleChip', () => {
  it('shows multi-agent count, repository group, and Agents of Reviewer with disabled reasons', () => {
    const onSelect = vi.fn()
    const onSelectAgent = vi.fn()
    const onOpen = vi.fn()
    render(() => (
      <RoleChip
        roles={[REVIEWER]}
        repositoryRoles={[RELEASE_NOTES]}
        repositoryFile={REPO_FILE}
        value="reviewer"
        selectedAgentNumber={2}
        installedProviders={[CODEX, CLAUDE_CODE]}
        workerName="mac-mini"
        catalogOf={p => (p === CLAUDE_CODE ? CLAUDE_CATALOG : p === CODEX ? CODEX_CATALOG : undefined)}
        onSelect={onSelect}
        onSelectAgent={onSelectAgent}
        onOpen={onOpen}
      />
    ))

    const trigger = screen.getByTestId('launcher-role-trigger')
    expect(trigger).toHaveTextContent('Reviewer')
    fireEvent.click(trigger)
    expect(onOpen).toHaveBeenCalledOnce()

    expect(screen.getByTestId('loading-menu-option-reviewer')).toHaveTextContent('Reviewer3 agents')
    expect(screen.getByText('Roles in payments-api')).toBeVisible()
    expect(screen.getByTestId('loading-menu-option-repository:Release notes')).toHaveTextContent('Release notesHaiku, Low')

    expect(screen.getByText('Agents of Reviewer')).toBeVisible()
    const first = screen.getByTestId('launcher-role-agent-1')
    expect(first).toBeDisabled()
    expect(first).toHaveTextContent('Not for mac-mini')

    const second = screen.getByTestId('launcher-role-agent-2')
    expect(second).toBeEnabled()
    expect(second).toHaveAttribute('aria-checked', 'true')
    expect(second).toHaveTextContent('Claude Code · OpusHigh, Smart')

    const third = screen.getByTestId('launcher-role-agent-3')
    expect(third).toBeDisabled()
    expect(third).toHaveTextContent('Not installed on mac-mini')

    fireEvent.click(second)
    expect(onSelectAgent).toHaveBeenCalledWith(2)
    expect(screen.getByTestId('launcher-role')).not.toHaveAttribute('data-open')
  })

  it('hides Agents of … when showAgents is false and shows repository role name even when file lacks it', () => {
    render(() => (
      <RoleChip
        roles={[REVIEWER]}
        repositoryFile={create(RoleFileSchema, {
          path: '/repo/payments-api/.leapmux/conf/roles.yaml',
          repository: 'github.com/acme/payments-api',
          fault: 'line 7: unknown key "modle"',
        })}
        value="repository:Release notes"
        showAgents={false}
        catalogOf={() => undefined}
        onSelect={() => {}}
      />
    ))
    expect(screen.getByTestId('launcher-role-trigger')).toHaveTextContent('Release notes')
    fireEvent.click(screen.getByTestId('launcher-role-trigger'))
    expect(screen.queryByText(/^Agents of/)).toBeNull()
    expect(screen.getByTestId('launcher-role-file-fault')).toHaveTextContent('roles.yaml has a fault in line 7: unknown key "modle".')
  })

  it('does not check any disabled agent in Agents of … when no agent can start', () => {
    const blocked = roleView('blocked', {
      name: 'Blocked',
      agents: [
        { provider: CODEX, model: 'gpt-6' },
        { provider: CLAUDE_CODE, model: 'opus' },
      ],
    }, { allowedHere: [false, false] })
    render(() => (
      <RoleChip
        roles={[blocked]}
        value="blocked"
        selectedAgentNumber={1}
        installedProviders={[CODEX, CLAUDE_CODE]}
        workerName="mac-mini"
        catalogOf={p => (p === CLAUDE_CODE ? CLAUDE_CATALOG : p === CODEX ? CODEX_CATALOG : undefined)}
        onSelect={() => {}}
      />
    ))
    fireEvent.click(screen.getByTestId('launcher-role-trigger'))
    const first = screen.getByTestId('launcher-role-agent-1')
    const second = screen.getByTestId('launcher-role-agent-2')
    expect(first).toBeDisabled()
    expect(first).toHaveAttribute('aria-checked', 'false')
    expect(second).toBeDisabled()
    expect(second).toHaveAttribute('aria-checked', 'false')
  })
})
