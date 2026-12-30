import type { MessageInitShape } from '@bufbuild/protobuf'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { AgentProvider, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { AutomationSpecSchema } from '~/generated/proto/leapmux/v1/automation_pb'
import { contentOf } from './automationContent'

const roleName = (id: string) => ({ 'role-1': 'Reviewer' })[id]

function content(init: MessageInitShape<typeof AutomationSpecSchema>) {
  const spec = create(AutomationSpecSchema, { name: 'Disk space', instruction: 'Find out what fills the disk.', runLimitMs: 7200000n, ...init })
  const { main, rest } = contentOf(spec, { agentProvider: AgentProvider.CODEX }, roleName)
  const lines = (parts: typeof main) => parts.map(({ label, text, isCode, isWarning }) => `${label} = ${text}${isCode ? ' (code)' : ''}${isWarning ? ' (warning)' : ''}`)
  return { main: lines(main), rest: lines(rest) }
}

describe('contentOf', () => {
  it('has the commands, the permissions, the agent, the instruction, and the times, in this order', () => {
    expect(content({
      launch: { agentProvider: AgentProvider.CLAUDE_CODE, scratch: true, permissionPreset: PermissionPresetKind.BYPASS },
      events: [
        { title: '', kind: { case: 'time', value: { expression: 'weekdays 09:00', timeZone: 'Asia/Seoul', randomDelaySeconds: 900, runAfterAbsence: true } } },
        { title: 'The disk is full', kind: { case: 'check', value: { command: 'df -Pk /', intervalSeconds: 300, shell: '/bin/bash' } } },
      ],
      onlyIf: { command: 'test -f x', shell: '' },
    }).main).toEqual([
      'Check, every 5 minutes, in /bin/bash: The disk is full = df -Pk / (code)',
      'Only if = test -f x (code)',
      'Permissions = Bypass (warning)',
      'Agent = Claude Code',
      'Instruction = Find out what fills the disk.',
      'Time = Weekdays at 09:00, Asia/Seoul, up to 15 minutes later, and once after the machine was off',
    ])
  })

  it('says each other value, also each option that has no name here', () => {
    expect(content({
      launch: { roleId: 'role-1', workingDir: '/src/api', additionalDirs: ['/src/lib'], options: { sandbox: 'danger-full-access', model: 'gpt-6', effort: 'high', approvalPolicy: 'never' }, withoutWorkspaceMemory: true, gitSetup: { mode: { case: 'createWorktree', value: { branch: 'automation/watch', baseBranch: 'refs/remotes/origin/main' } } } },
      notifyWhenDone: true,
    }).rest).toEqual([
      'Role = Reviewer',
      'Model = gpt-6',
      'Effort = high',
      'Option approvalPolicy = never (code)',
      'Option sandbox = danger-full-access (code)',
      'Memory of the workspace = not used',
      'Folder = /src/api (code)',
      'Additional folder = /src/lib (code)',
      'Git mode = Create New Worktree (automation/watch, from origin/main) (code)',
      'Stop a run after = 2 hours',
      'When a run ends = tells you',
    ])
  })

  it('gives the program that the role selects now', () => {
    const { main, rest } = content({ launch: { roleId: 'gone', scratch: true }, events: [{ title: 'Morning', kind: { case: 'time', value: { expression: 'daily 09:00', timeZone: 'UTC' } } }] })
    expect(main).toContain('Agent = Codex')
    expect(main).toContain('Time: Morning = Daily at 09:00, UTC, and not after the machine was off')
    expect(rest).toEqual(['Role = A deleted role', 'Folder = Scratch', 'Stop a run after = 2 hours', 'When a run ends = quiet'])
  })

  it.each([
    [{ case: 'createBranch', value: { name: 'automation/x', baseBranch: '' } }, 'Create New Branch (automation/x, from the current branch)'],
    [{ case: 'checkoutBranch', value: 'refs/remotes/origin/x:refs/heads/x' }, 'Switch to Branch (x from origin/x)'],
    [{ case: 'useWorktree', value: { selector: { case: 'branch', value: 'fix' } } }, 'Use Existing Worktree (branch fix)'],
    [{ case: 'useWorktree', value: { selector: { case: 'path', value: '/src/fix' } } }, 'Use Existing Worktree (/src/fix)'],
    [{ case: undefined }, 'Use Current State'],
  ] as const)('says the Git mode %j', (mode, text) => {
    expect(content({ launch: { workingDir: '/src/api', gitSetup: { mode } as never } }).rest).toContain(`Git mode = ${text} (code)`)
  })
})
