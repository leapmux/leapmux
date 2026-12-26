import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { AgentActivityState, AgentStartupPromptSchema, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { TabAttentionKind as ProtoTabAttentionKind } from '~/generated/proto/leapmux/v1/worker_private_pb'
import {
  allowsAttentionKind,
  classifyDelegatedParentHealth,
  DELEGATED_FAIL_OPEN_GRACE_MS,
  effectiveTabAttentionMode,
  isTabAttentionSuppressed,
  resolveTabAttentionPolicy,
  resolveTabAttentionPolicyForTab,
} from './attentionPolicy'

describe('attentionPolicy', () => {
  it('normalizes absent, UNSPECIFIED, and unknown modes to NORMAL', () => {
    expect(DELEGATED_FAIL_OPEN_GRACE_MS).toBe(5_000)
    expect(effectiveTabAttentionMode({})).toBe(TabAttentionMode.NORMAL)
    expect(effectiveTabAttentionMode({ attentionMode: TabAttentionMode.UNSPECIFIED })).toBe(TabAttentionMode.NORMAL)
    expect(effectiveTabAttentionMode({ attentionMode: 99 as TabAttentionMode })).toBe(TabAttentionMode.NORMAL)
    expect(effectiveTabAttentionMode({ attentionMode: TabAttentionMode.NORMAL })).toBe(TabAttentionMode.NORMAL)
    expect(effectiveTabAttentionMode({ attentionMode: TabAttentionMode.DELEGATED })).toBe(TabAttentionMode.DELEGATED)
    expect(effectiveTabAttentionMode({ attentionMode: TabAttentionMode.MUTED })).toBe(TabAttentionMode.MUTED)
  })

  describe('classifyDelegatedParentHealth', () => {
    const onlineOpts = (activity?: AgentActivityState) => ({
      isWorkerOnline: () => true,
      isWorkerStreamReady: () => true,
      getPublishedActivityStateIfKnown: () => activity,
    })

    it('returns immediate_fail_open when parent is missing or non-agent/non-terminal', () => {
      expect(classifyDelegatedParentHealth(undefined, onlineOpts())).toBe('immediate_fail_open')
      expect(classifyDelegatedParentHealth({
        tabId: 'file-1',
        tabType: TabType.FILE,
        workerId: 'w-1',
      }, onlineOpts())).toBe('immediate_fail_open')
    })

    it('checks offline or unready Worker before AgentStatus.INACTIVE so reconnect never flashes fail-open', () => {
      expect(classifyDelegatedParentHealth({
        tabId: 'parent-1',
        tabType: TabType.AGENT,
        workerId: 'w-1',
        agentStatus: AgentStatus.INACTIVE,
      }, {
        isWorkerOnline: () => false,
        isWorkerStreamReady: () => true,
        getPublishedActivityStateIfKnown: () => AgentActivityState.IDLE,
      })).toBe('grace')

      expect(classifyDelegatedParentHealth({
        tabId: 'parent-1',
        tabType: TabType.AGENT,
        workerId: 'w-1',
        agentStatus: AgentStatus.INACTIVE,
      }, {
        isWorkerOnline: () => true,
        isWorkerStreamReady: () => false,
        getPublishedActivityStateIfKnown: () => AgentActivityState.IDLE,
      })).toBe('grace')
    })

    it('classifies agent parent statuses and activity states accurately', () => {
      expect(classifyDelegatedParentHealth({
        tabId: 'p1',
        tabType: TabType.AGENT,
        workerId: 'w-1',
      }, onlineOpts())).toBe('supervising')

      expect(classifyDelegatedParentHealth({
        tabId: 'p1',
        tabType: TabType.AGENT,
        workerId: 'w-1',
        agentStatus: AgentStatus.UNSPECIFIED,
      }, onlineOpts())).toBe('supervising')

      expect(classifyDelegatedParentHealth({
        tabId: 'p1',
        tabType: TabType.AGENT,
        workerId: 'w-1',
        agentStatus: AgentStatus.INACTIVE,
      }, onlineOpts())).toBe('immediate_fail_open')

      expect(classifyDelegatedParentHealth({
        tabId: 'p1',
        tabType: TabType.AGENT,
        workerId: 'w-1',
        agentStatus: AgentStatus.STARTUP_FAILED,
      }, onlineOpts())).toBe('immediate_fail_open')

      expect(classifyDelegatedParentHealth({
        tabId: 'p1',
        tabType: TabType.AGENT,
        workerId: 'w-1',
        agentStatus: AgentStatus.STARTING,
        startupPrompt: null,
      }, onlineOpts(AgentActivityState.IDLE))).toBe('supervising')

      expect(classifyDelegatedParentHealth({
        tabId: 'p1',
        tabType: TabType.AGENT,
        workerId: 'w-1',
        agentStatus: AgentStatus.STARTING,
        startupPrompt: create(AgentStartupPromptSchema, { title: 'Trust workspace?' }),
      }, onlineOpts())).toBe('immediate_fail_open')

      expect(classifyDelegatedParentHealth({
        tabId: 'p1',
        tabType: TabType.AGENT,
        workerId: 'w-1',
        agentStatus: AgentStatus.ACTIVE,
      }, onlineOpts(undefined))).toBe('supervising')

      expect(classifyDelegatedParentHealth({
        tabId: 'p1',
        tabType: TabType.AGENT,
        workerId: 'w-1',
        agentStatus: AgentStatus.ACTIVE,
      }, onlineOpts(AgentActivityState.WORKING))).toBe('supervising')

      expect(classifyDelegatedParentHealth({
        tabId: 'p1',
        tabType: TabType.AGENT,
        workerId: 'w-1',
        agentStatus: AgentStatus.ACTIVE,
      }, onlineOpts(AgentActivityState.WAITING_FOR_USER))).toBe('supervising')

      expect(classifyDelegatedParentHealth({
        tabId: 'p1',
        tabType: TabType.AGENT,
        workerId: 'w-1',
        agentStatus: AgentStatus.ACTIVE,
      }, onlineOpts(AgentActivityState.IDLE))).toBe('grace')
    })

    it('classifies terminal parent statuses accurately', () => {
      expect(classifyDelegatedParentHealth({
        tabId: 't1',
        tabType: TabType.TERMINAL,
        workerId: 'w-1',
      }, onlineOpts())).toBe('supervising')

      expect(classifyDelegatedParentHealth({
        tabId: 't1',
        tabType: TabType.TERMINAL,
        workerId: 'w-1',
        terminalStatus: TerminalStatus.UNSPECIFIED,
      }, onlineOpts())).toBe('supervising')

      expect(classifyDelegatedParentHealth({
        tabId: 't1',
        tabType: TabType.TERMINAL,
        workerId: 'w-1',
        terminalStatus: TerminalStatus.STARTING,
      }, onlineOpts())).toBe('supervising')

      expect(classifyDelegatedParentHealth({
        tabId: 't1',
        tabType: TabType.TERMINAL,
        workerId: 'w-1',
        terminalStatus: TerminalStatus.READY,
      }, onlineOpts())).toBe('supervising')

      expect(classifyDelegatedParentHealth({
        tabId: 't1',
        tabType: TabType.TERMINAL,
        workerId: 'w-1',
        terminalStatus: TerminalStatus.EXITED,
      }, onlineOpts())).toBe('immediate_fail_open')

      expect(classifyDelegatedParentHealth({
        tabId: 't1',
        tabType: TabType.TERMINAL,
        workerId: 'w-1',
        terminalStatus: TerminalStatus.STARTUP_FAILED,
      }, onlineOpts())).toBe('immediate_fail_open')
    })
  })

  describe('resolveTabAttentionPolicy', () => {
    it('enables all surfaces for NORMAL ordinary tabs including children', () => {
      const top = resolveTabAttentionPolicy({ attentionMode: TabAttentionMode.NORMAL })
      const child = resolveTabAttentionPolicyForTab({ attentionMode: TabAttentionMode.NORMAL })
      for (const policy of [top, child]) {
        expect(policy).toEqual({
          mode: TabAttentionMode.NORMAL,
          isNativeSubagent: false,
          isFailOpenActive: false,
          showTier1Action: true,
          showTier2Error: true,
          showTier3Ready: true,
          allowTurnEndSound: true,
          allowTerminalOsNotification: true,
          allowUserNotification: true,
        })
        expect(isTabAttentionSuppressed(policy)).toBe(false)
        expect(allowsAttentionKind(policy, 'input')).toBe(true)
        expect(allowsAttentionKind(policy, 'completed')).toBe(true)
        expect(allowsAttentionKind(policy, ProtoTabAttentionKind.ERROR)).toBe(true)
      }
    })

    it('suppresses all surfaces unconditionally for MUTED tabs including native subagents and live requests', () => {
      const policy = resolveTabAttentionPolicy({
        nativeRootAgentId: 'root-1',
        parentAgentId: 'root-1',
        attentionMode: TabAttentionMode.MUTED,
        hasLiveControlRequest: true,
        parentFailOpen: true,
      })
      expect(policy).toEqual({
        mode: TabAttentionMode.MUTED,
        isNativeSubagent: true,
        isFailOpenActive: false,
        showTier1Action: false,
        showTier2Error: false,
        showTier3Ready: false,
        allowTurnEndSound: false,
        allowTerminalOsNotification: false,
        allowUserNotification: false,
      })
      expect(isTabAttentionSuppressed(policy)).toBe(true)
      expect(allowsAttentionKind(policy, 'input')).toBe(false)
      expect(allowsAttentionKind(policy, ProtoTabAttentionKind.INPUT)).toBe(false)
    })

    it('preserves the split rule for non-muted native subagents via either nativeRootAgentId or parentAgentId', () => {
      for (const input of [
        { nativeRootAgentId: 'root-1' },
        { parentAgentId: 'root-1' },
      ]) {
        const policy = resolveTabAttentionPolicy(input)
        expect(policy).toEqual({
          mode: TabAttentionMode.NORMAL,
          isNativeSubagent: true,
          isFailOpenActive: false,
          showTier1Action: true,
          showTier2Error: true,
          showTier3Ready: false,
          allowTurnEndSound: false,
          allowTerminalOsNotification: false,
          allowUserNotification: true,
        })
        expect(isTabAttentionSuppressed(policy)).toBe(false)
        expect(allowsAttentionKind(policy, 'error')).toBe(true)
        expect(allowsAttentionKind(policy, 'completed')).toBe(false)
      }
    })

    it('suppresses DELEGATED tabs until live Tier-1 fail-open activates', () => {
      const suppressed = resolveTabAttentionPolicy({
        attentionMode: TabAttentionMode.DELEGATED,
        hasLiveControlRequest: true,
        parentFailOpen: false,
      })
      expect(suppressed).toEqual({
        mode: TabAttentionMode.DELEGATED,
        isNativeSubagent: false,
        isFailOpenActive: false,
        showTier1Action: false,
        showTier2Error: false,
        showTier3Ready: false,
        allowTurnEndSound: false,
        allowTerminalOsNotification: false,
        allowUserNotification: true,
      })
      expect(isTabAttentionSuppressed(suppressed)).toBe(true)

      const noReq = resolveTabAttentionPolicy({
        attentionMode: TabAttentionMode.DELEGATED,
        hasLiveControlRequest: false,
        parentFailOpen: true,
      })
      expect(noReq.isFailOpenActive).toBe(false)
      expect(noReq.showTier1Action).toBe(false)
      expect(isTabAttentionSuppressed(noReq)).toBe(true)

      const failedOpen = resolveTabAttentionPolicy({
        attentionMode: TabAttentionMode.DELEGATED,
        hasLiveControlRequest: true,
        parentFailOpen: true,
      })
      expect(failedOpen).toEqual({
        mode: TabAttentionMode.DELEGATED,
        isNativeSubagent: false,
        isFailOpenActive: true,
        showTier1Action: true,
        showTier2Error: false,
        showTier3Ready: false,
        allowTurnEndSound: false,
        allowTerminalOsNotification: false,
        allowUserNotification: true,
      })
      expect(isTabAttentionSuppressed(failedOpen)).toBe(false)
      expect(allowsAttentionKind(failedOpen, ProtoTabAttentionKind.INPUT)).toBe(true)
      expect(allowsAttentionKind(failedOpen, ProtoTabAttentionKind.ERROR)).toBe(false)
    })
  })
})
