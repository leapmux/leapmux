import type { PermissionOption, PermissionPrompt } from '../model/controlPrompt'
import type { PermissionPresetController } from '../providerSettings'
import type { ControlDecision } from '~/generated/proto/leapmux/v1/agent_control_pb'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { compactControl } from '~/components/common/CompactControl.css'
import { ControlRequestActions } from '~/test-support/controlRequestBanner'
import { allowChoicePillGroup, permissionPillGroup, testControlRequest } from '~/test-support/controlRequests'
import { createControlAnswerState } from './types'

/**
 * The shared decision row, read through each runtime's own option list.
 *
 * Every agent that states its own answers sends a different vocabulary of option
 * IDs, and this row lays them out by their KINDS instead. The cases below are the
 * shapes the Worker's readers send, each rendered through the real banner, so a
 * layout that stopped reading an option list would fail here rather than draw an
 * Allow that answers nothing.
 */
function decidedOptionId(onDecide: ReturnType<typeof vi.fn>, call: number): string | undefined {
  const decision = onDecide.mock.calls[call]?.[0] as ControlDecision | undefined
  return decision?.kind.case === 'permission'
    ? decision.kind.value.optionId
    : undefined
}

function renderPermission(
  requestId: string,
  permission: PermissionPrompt,
  presets?: PermissionPresetController,
  answerState = createControlAnswerState(),
) {
  const onDecide = vi.fn().mockResolvedValue('answered')
  render(() => (
    <ControlRequestActions
      request={testControlRequest({
        agentId: 'agent1',
        requestId,
        prompt: { kind: 'permission', permission },
      })}
      answerState={answerState}
      onDecide={onDecide}
      hasEditorContent={false}
      onTriggerSend={vi.fn()}
      {...(presets === undefined
        ? {}
        : { presets })}
    />
  ))
  return { onDecide }
}

function renderDecisions(
  requestId: string,
  options: PermissionOption[],
  presets?: PermissionPresetController,
) {
  return renderPermission(requestId, { options }, presets)
}

describe('PermissionDecisionActions', () => {
  it.each([
    ['Switch this turn', 'once'],
    ['Always switch', 'session'],
    ['Decline', 'reject'],
  ])('sends the independent %s decision without permission presets', async (label, optionId) => {
    const apply = vi.fn()
    const answerState = createControlAnswerState()
    answerState.setChoices({ 'control-permissions-pill': 'bypass' })
    // Copilot's automatic model switch, as the Worker reads it.
    const { onDecide } = renderPermission('switch', {
      title: 'Copilot asks to switch to Auto',
      options: [
        { optionId: 'once', kind: 'allow_once', name: 'Switch this turn' },
        { optionId: 'session', kind: 'allow_always', name: 'Always switch' },
        { optionId: 'reject', kind: 'reject_once', name: 'Decline' },
      ],
      independentOptions: true,
    }, {
      bypass: {
        sets: { permissionMode: 'allow_all' },
      },
      apply,
    }, answerState)
    expect(screen.getAllByRole('button').map(button => button.textContent)).toEqual(['Switch this turn', 'Always switch', 'Decline'])
    expect(screen.queryByRole('radiogroup')).toBeNull()
    await fireEvent.click(screen.getByRole('button', { name: label }))
    expect(onDecide).toHaveBeenCalledTimes(1)
    expect(decidedOptionId(onDecide, 0)).toBe(optionId)
    expect(apply).not.toHaveBeenCalled()
  })

  /** Devin's wire shape: four kind-named options, emitted allow-first. */
  function renderDevinActions() {
    const apply = vi.fn()
    const { onDecide } = renderDecisions('7', [
      { optionId: 'allow_always', kind: 'allow_always', name: 'allow_always' },
      { optionId: 'allow_once', kind: 'allow_once', name: 'allow_once' },
      { optionId: 'reject_once', kind: 'reject_once', name: 'reject_once' },
      { optionId: 'reject_always', kind: 'reject_always', name: 'reject_always' },
    ], {
      smart: {
        sets: { permissionMode: 'smart_approve' },
      },
      bypass: {
        sets: { permissionMode: 'auto' },
      },
      apply,
    })
    return { onDecide, apply }
  }

  /** Grok's wire shape: an allow_always with no reject_always. */
  function renderGrokShapeActions() {
    return renderDecisions('8', [
      { optionId: 'once', kind: 'allow_once', name: 'Allow once' },
      { optionId: 'always', kind: 'allow_always', name: 'Always allow' },
      { optionId: 'reject', kind: 'reject_once', name: 'Reject' },
    ])
  }

  it('renders Deny before Allow with Once / Always scope pills and the permission pills, never the raw always buttons', () => {
    renderDevinActions()

    // Negative before positive; the polarity labels are ours, and the duration
    // lives in the scope pills rather than the button text.
    const deny = screen.getByTestId('control-deny-btn')
    const allow = screen.getByTestId('control-allow-btn')
    expect(deny.textContent).toBe('Deny')
    expect(allow.textContent).toBe('Allow')
    expect(deny.compareDocumentPosition(allow) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    const scope = allowChoicePillGroup()
    expect(scope.getByRole('radio', { name: 'Once' })).toBeChecked()
    expect(scope.getByRole('radio', { name: 'Always' })).not.toBeChecked()
    const pill = permissionPillGroup()
    // An ordinary request opens on the preset the session has on. This one
    // reports none, so the group opens on the pill that changes nothing.
    expect(pill.getByRole('radio', { name: 'Unchanged' })).toBeChecked()
    expect(pill.getByRole('radio', { name: 'Smart' })).not.toBeChecked()
    // The always options live in the scope group, not as their own buttons.
    expect(screen.queryByTestId('control-decision-allow_always')).not.toBeInTheDocument()
    expect(screen.queryByTestId('control-decision-reject_always')).not.toBeInTheDocument()
  })

  it('sizes the decisions with the shared compact style', () => {
    // This row builds its own decisions rather than going through
    // `ControlDecisionFooter`, so it carries the class on its own. The footer
    // slot states no size, so each action uses the shared compact style.
    renderDevinActions()

    expect(screen.getByTestId('control-deny-btn')).toHaveClass('outline', compactControl)
    expect(screen.getByTestId('control-allow-btn')).toHaveClass(compactControl)
    expect(screen.getByTestId('control-allow-btn')).not.toHaveClass('outline')
  })

  it('sends the once options while Once is selected', async () => {
    const { onDecide } = renderDevinActions()

    await fireEvent.click(screen.getByTestId('control-allow-btn'))
    expect(decidedOptionId(onDecide, 0)).toBe('allow_once')

    await fireEvent.click(screen.getByTestId('control-deny-btn'))
    expect(decidedOptionId(onDecide, 1)).toBe('reject_once')
  })

  it('sends the always options once a scope beyond Once is selected', async () => {
    const { onDecide } = renderDevinActions()

    fireEvent.click(allowChoicePillGroup().getByRole('radio', { name: 'Always' }))
    await fireEvent.click(screen.getByTestId('control-allow-btn'))
    expect(decidedOptionId(onDecide, 0)).toBe('allow_always')

    // A remembering scope also upgrades Deny for the one agent offering reject_always.
    await fireEvent.click(screen.getByTestId('control-deny-btn'))
    expect(decidedOptionId(onDecide, 1)).toBe('reject_always')
  })

  it('keeps the reject-once option under a remembering scope when the agent offers no reject_always', async () => {
    const { onDecide } = renderGrokShapeActions()

    fireEvent.click(allowChoicePillGroup().getByRole('radio', { name: 'Always' }))
    await fireEvent.click(screen.getByTestId('control-deny-btn'))
    expect(decidedOptionId(onDecide, 0)).toBe('reject')

    await fireEvent.click(screen.getByTestId('control-allow-btn'))
    expect(decidedOptionId(onDecide, 1)).toBe('always')
  })

  it('draws no scope group when the agent offers no always option', () => {
    renderDecisions('9', [
      { optionId: 'once', kind: 'allow_once', name: 'Allow' },
      { optionId: 'reject', kind: 'reject_once', name: 'Reject' },
    ])

    expect(screen.queryByRole('radiogroup', { name: 'Allow scope' })).not.toBeInTheDocument()
  })

  it('draws no permission pills when no allow option can apply them', () => {
    // A reject-only payload has no positive action, so no selection the group
    // offers could ever act; drawing it would be a control that silently does
    // nothing.
    renderDecisions(
      '10',
      [
        { optionId: 'reject', kind: 'reject_once', name: 'Reject' },
      ],
      {
        smart: {
          sets: { permissionMode: 'smart_approve' },
        },
        bypass: {
          sets: { permissionMode: 'auto' },
        },
        apply: vi.fn(),
      },
    )

    expect(screen.queryByTestId('control-permissions-pill-group')).not.toBeInTheDocument()
    expect(screen.getByTestId('control-deny-btn')).toBeInTheDocument()
    expect(screen.queryByTestId('control-allow-btn')).not.toBeInTheDocument()
  })

  it('states the duration on the Allow button when the agent offers no once option', async () => {
    const { onDecide } = renderDecisions('11', [
      { optionId: 'always', kind: 'allow_always', name: 'Always allow' },
      { optionId: 'reject', kind: 'reject_once', name: 'Reject' },
    ])

    expect(screen.getByTestId('control-allow-btn').textContent).toBe('Always allow')
    expect(screen.queryByRole('radiogroup', { name: 'Allow scope' })).not.toBeInTheDocument()

    await fireEvent.click(screen.getByTestId('control-allow-btn'))
    expect(decidedOptionId(onDecide, 0)).toBe('always')
  })

  it('applies the chosen permission preset after an allow and never after a reject', async () => {
    const { onDecide, apply } = renderDevinActions()

    fireEvent.click(permissionPillGroup().getByRole('radio', { name: 'Bypass' }))
    await fireEvent.click(screen.getByTestId('control-allow-btn'))
    expect(onDecide).toHaveBeenCalledTimes(1)
    expect(apply).toHaveBeenCalledWith({
      sets: { permissionMode: 'auto' },
      permissionPreset: 'bypass',
    })

    await fireEvent.click(screen.getByTestId('control-deny-btn'))
    expect(onDecide).toHaveBeenCalledTimes(2)
    expect(apply).toHaveBeenCalledTimes(1)
  })

  it('keeps the permissions when somebody else answered', async () => {
    const { onDecide, apply } = renderDevinActions()
    onDecide.mockResolvedValueOnce('answered-before')

    fireEvent.click(permissionPillGroup().getByRole('radio', { name: 'Bypass' }))
    await fireEvent.click(screen.getByTestId('control-allow-btn'))
    // The preset would follow the answer in a later microtask.
    await new Promise(resolve => setTimeout(resolve))
    expect(onDecide).toHaveBeenCalledOnce()
    expect(decidedOptionId(onDecide, 0)).toBe('allow_once')
    expect(apply).not.toHaveBeenCalled()
  })

  it('applies no preset when an extra option outside the allow family is clicked', async () => {
    // The pill's contract is "applies when the request's positive action is
    // taken": an extra button carrying an invented kind (a future agent's
    // answer variant) is not that action, so it must not switch the mode.
    const apply = vi.fn()
    const { onDecide } = renderDecisions('15', [
      { optionId: 'once', kind: 'allow_once', name: 'Allow' },
      { optionId: 'reject', kind: 'reject_once', name: 'Reject' },
      { optionId: 'ask', kind: 'ask_user', name: 'Ask the user' },
    ], {
      bypass: {
        sets: { permissionMode: 'yolo' },
      },
      apply,
    })

    fireEvent.click(permissionPillGroup().getByRole('radio', { name: 'Bypass' }))
    await fireEvent.click(screen.getByTestId('control-decision-ask'))

    expect(onDecide).toHaveBeenCalledOnce()
    expect(decidedOptionId(onDecide, 0)).toBe('ask')
    expect(apply).not.toHaveBeenCalled()
  })

  /**
   * Codex's network approval, as the Worker reads it: a session grant, a host rule,
   * the block of that host, and Codex's cancel. Both amendments state the user scope
   * and the Host rule label.
   */
  function renderCodexHostActions() {
    return renderDecisions('16', [
      { optionId: 'accept', kind: 'allow_once', name: 'Allow' },
      {
        optionId: 'acceptForSession',
        kind: 'allow_always',
        name: 'Allow for Session',
        scope: 'session',
      },
      {
        optionId: 'applyNetworkPolicyAmendment:2',
        kind: 'allow_always',
        name: 'Allow Host & Remember: example.com',
        scope: 'user',
        scopeLabel: 'Host rule',
      },
      {
        optionId: 'applyNetworkPolicyAmendment:3',
        kind: 'reject_always',
        name: 'Block Host & Remember: example.com',
        scope: 'user',
        scopeLabel: 'Host rule',
      },
      {
        optionId: 'cancel',
        kind: 'reject_once',
        name: 'Cancel',
        endsTurn: true,
      },
    ])
  }

  it('draws Codex\'s Once / Session / Host rule pills in Codex\'s order', () => {
    renderCodexHostActions()

    const scope = allowChoicePillGroup()
    expect(scope.getAllByRole('radio').map(radio => radio.textContent)).toEqual(['Once', 'Session', 'Host rule'])
    expect(scope.getByRole('radio', { name: 'Once' })).toBeChecked()
    // The Host rule pill reaches the block, so the block is no button of its own.
    expect(screen.queryByTestId('control-decision-applyNetworkPolicyAmendment:3')).not.toBeInTheDocument()
  })

  it('sends Codex\'s cancel under the Session pill, never the permanent host block', async () => {
    const { onDecide } = renderCodexHostActions()

    fireEvent.click(allowChoicePillGroup().getByRole('radio', { name: 'Session' }))
    expect(screen.getByTestId('control-deny-btn').textContent).toBe('Cancel')
    await fireEvent.click(screen.getByTestId('control-deny-btn'))
    expect(decidedOptionId(onDecide, 0)).toBe('cancel')

    await fireEvent.click(screen.getByTestId('control-allow-btn'))
    expect(decidedOptionId(onDecide, 1)).toBe('acceptForSession')
  })

  it('sends Codex\'s host block under the Host rule pill, named Deny', async () => {
    const { onDecide } = renderCodexHostActions()

    expect(screen.getByTestId('control-deny-btn').textContent).toBe('Cancel')
    fireEvent.click(allowChoicePillGroup().getByRole('radio', { name: 'Host rule' }))
    // The block refuses the call and keeps the rule, and the turn goes on. So the
    // button must not read Cancel.
    expect(screen.getByTestId('control-deny-btn').textContent).toBe('Deny')
    await fireEvent.click(screen.getByTestId('control-deny-btn'))
    expect(decidedOptionId(onDecide, 0)).toBe('applyNetworkPolicyAmendment:3')

    await fireEvent.click(screen.getByTestId('control-allow-btn'))
    expect(decidedOptionId(onDecide, 1)).toBe('applyNetworkPolicyAmendment:2')
  })

  it('draws a Once / Session / Project pill group for two always scopes', async () => {
    const { onDecide } = renderDecisions('13', [
      { optionId: 'write_once', kind: 'allow_once', name: 'Allow once' },
      { optionId: 'write_session', kind: 'allow_always', name: 'Allow these directories for this session' },
      { optionId: 'write_project', kind: 'allow_always', name: 'Add to project allow_write' },
      { optionId: 'write_deny', kind: 'reject_once', name: 'Reject' },
    ])

    // The scope group replaces the extra button the project option used to be.
    const scope = allowChoicePillGroup()
    expect(scope.getByRole('radio', { name: 'Once' })).toBeChecked()
    expect(scope.getByRole('radio', { name: 'Session' })).toBeInTheDocument()
    expect(scope.getByRole('radio', { name: 'Project' })).toBeInTheDocument()
    expect(screen.queryByTestId('control-decision-write_project')).not.toBeInTheDocument()
    expect(screen.getByTestId('control-allow-btn').textContent).toBe('Allow')

    // Allow sends the selected scope's option, Once first, Project after a pick.
    await fireEvent.click(screen.getByTestId('control-allow-btn'))
    expect(decidedOptionId(onDecide, 0)).toBe('write_once')

    fireEvent.click(scope.getByRole('radio', { name: 'Project' }))
    await fireEvent.click(screen.getByTestId('control-allow-btn'))
    expect(decidedOptionId(onDecide, 1)).toBe('write_project')

    await fireEvent.click(screen.getByTestId('control-deny-btn'))
    expect(decidedOptionId(onDecide, 2)).toBe('write_deny')
  })
})
