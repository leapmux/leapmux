import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { exerciseNativePermissionDecision, exerciseNativePermissionReason, exerciseRememberedAllow } from '../helpers/nativePermission'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { needsAttentionRows, savedControlAnswer } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'
import { createModeChange, createRemoval } from './permissionScenarios'
import { nativeContext } from './scenarios'

hermesTest('allows or denies a real native command before it removes a directory', async ({ askingHermesWorkspace, page, modelScript, leapmuxServer }) => {
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: askingHermesWorkspace.workspaceId,
  })
  const saved: string[] = []
  for (const decision of ['deny', 'allow'] as const) {
    const removal = await createRemoval(context, `decision-${decision}`)
    saved.push(decision === 'allow'
      ? 'Allow once'
      : 'Deny')
    const expectedSaved = [...saved]
    await exerciseNativePermissionDecision(context, {
      toolCall: removal.toolCall,
      decision,
      beforeDecision: async (banner) => {
        removal.expectKept()
        await expect(banner).toContainText('rm -rf')
        // Hermes gives a reason with each command, and it is the same one while the approvals are manual. The list leaves
        // it out, so this fails when a new version of Hermes changes the text (backend/.../hermes/standard_reason.go).
        const box = needsAttentionRows(page).getByTestId('needs-attention-subject')
        await expect(box).toHaveText(/^rm -rf [^\n]*$/)
      },
      nativeProof: async (request) => {
        if (decision === 'allow') {
          await removal.nativeProof(request)
          return
        }
        removal.expectKept()
        expect(nativeToolResult(request, 'decision-deny')).toContain('BLOCKED: Command denied by user.')
      },
      viewProof: () => expect(savedControlAnswer(page)).toHaveText(expectedSaved),
    })
  }
})

// The native answer carries no reason, so the reason follows as the next message of the reader.
hermesTest('sends the typed refusal reason as the next message', async ({ askingHermesWorkspace, page, modelScript, leapmuxServer }) => {
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: askingHermesWorkspace.workspaceId,
  })
  const removal = await createRemoval(context, 'reason')
  await exerciseNativePermissionReason(context, {
    toolCall: removal.toolCall,
    route: 'next-message',
    expectNotRun: removal.expectKept,
    viewProof: () => expect(savedControlAnswer(page)).toHaveText('Deny'),
  })
})

hermesTest('keeps the allowance for the session', async ({ askingHermesWorkspace, page, modelScript, leapmuxServer }) => {
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: askingHermesWorkspace.workspaceId,
  })
  const first = await createRemoval(context, 'session-first')
  const second = await createRemoval(context, 'session-second')
  await exerciseRememberedAllow(context, {
    scope: 'Session',
    firstCall: first.toolCall,
    secondCall: second.toolCall,
    beforeDecision: first.expectKept,
    firstProof: first.nativeProof,
    secondProof: second.nativeProof,
  })
})

// Hermes writes this rule into the configuration of the profile, so the pill must say how far it reaches.
hermesTest('states that an allowance for always holds in every Hermes chat', async ({ askingHermesWorkspace, page, modelScript, leapmuxServer }) => {
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: askingHermesWorkspace.workspaceId,
  })
  const configuration = join(leapmuxServer.agentEnv.HERMES_HOME!, 'config.yaml')
  const first = await createModeChange(context, 'always-first')
  const second = await createModeChange(context, 'always-second')
  await exerciseRememberedAllow(context, {
    scope: 'every Hermes chat',
    firstCall: first.toolCall,
    secondCall: second.toolCall,
    beforeDecision: () => {
      first.expectKept()
      expect(readFileSync(configuration, 'utf8')).not.toContain('command_allowlist')
    },
    firstProof: async (request) => {
      await first.nativeProof(request)
      expect(readFileSync(configuration, 'utf8')).toContain('command_allowlist')
    },
    secondProof: second.nativeProof,
    ruleFiles: [configuration],
  })
})
