import { expect } from '@playwright/test'
import { HERMES_PERMISSION_MODE } from '../../../src/generated/contracts/hermes-protocol'
import { SCENARIO_MARKER } from '../helpers/mockModelScript'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { expectNoNativeControl } from '../helpers/nativeControlObservation'
import { exerciseNativePermissionDecision } from '../helpers/nativePermission'
import { runNativeToolTurn } from '../helpers/nativeToolExecution'
import { expectMissingPermissionShortcut } from '../helpers/unsupportedConfiguration'
import { hermesTest } from '../hermes-fixtures'
import { createRemoval } from './permissionScenarios'
import { withPrivateHermesProfile } from './privateProfile'
import { nativeContext } from './scenarios'

// The smart approval of Hermes is the setting `approvals.mode` of the whole profile, and no session has a form of it.
// A shortcut in one tab would change every chat of the user, so LeapMux offers none.
hermesTest('offers no shortcut for the smart approval after a real native decision', async ({ askingHermesWorkspace, page, modelScript, leapmuxServer }) => {
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: askingHermesWorkspace.workspaceId,
  })
  await expectMissingPermissionShortcut(context, {
    preset: 'smart',
    relatedProof: async () => {
      const removal = await createRemoval(context, 'without-smart')
      await exerciseNativePermissionDecision(context, {
        toolCall: removal.toolCall,
        decision: 'allow',
        beforeDecision: removal.expectKept,
        nativeProof: removal.nativeProof,
      })
    },
  })
})

/** The question that Hermes asks the model about one risky command. */
const VERDICT_QUESTION = 'Respond with exactly one word: APPROVE, DENY, or ESCALATE'

// A user can choose the smart approval in Hermes itself. A model then judges each risky command, and Hermes still asks
// about every command that the model does not approve.
hermesTest('shows the requests of a profile whose approval mode is smart', async ({ authenticatedEmptyWorkspace, page, modelScript: script, leapmuxServer }) => {
  const native = await nativeContext({
    page,
    modelScript: script,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await withPrivateHermesProfile(native, {
    name: 'smart',
    configure: configuration => ({
      ...configuration,
      approvals: { mode: 'smart' },
    }),
  }, async (context) => {
    const { modelScript } = context
    const marker = `${SCENARIO_MARKER}${modelScript.id}`
    await openNativeAgent(context, {
      overrides: {
        optionValues: { permissionMode: HERMES_PERMISSION_MODE.Ask },
      },
    })
    const approved = await createRemoval(context, 'smart-approved', marker)
    const escalated = await createRemoval(context, 'smart-escalated', marker)
    const verdict = (name: string, callId: string, text: string) => ({
      name,
      priority: 'high' as const,
      when: { user: `removal-${callId}[\\s\\S]*${VERDICT_QUESTION}` },
      respond: { text },
    })
    await modelScript.rule(
      verdict('the model approves the command', 'smart-approved', 'APPROVE'),
      verdict('the model escalates the command', 'smart-escalated', 'ESCALATE'),
    )
    await expectNoNativeControl(context, {
      testId: 'control-banner',
      relatedProof: async () => {
        const { resultRequest } = await runNativeToolTurn(context, {
          toolCalls: [approved.toolCall],
          prompt: 'Remove the directory that the model judges as safe.',
          answer: 'The approved removal ended.',
          permissions: 'none',
        })
        await approved.nativeProof(resultRequest)
      },
    })
    await exerciseNativePermissionDecision(context, {
      toolCall: escalated.toolCall,
      decision: 'allow',
      beforeDecision: escalated.expectKept,
      nativeProof: escalated.nativeProof,
    })
    expect((await modelScript.status()).ruleMatches).toMatchObject({
      'the model approves the command': 1,
      'the model escalates the command': 1,
    })
  })
})
