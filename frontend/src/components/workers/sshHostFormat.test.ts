import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { SshErrorCode, SshHostSchema, SshHostStage, SshHostState, SshHostStatusSchema } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import {
  formatKeygenRemoveCommand,
  formatSshEndpoint,
  formatSshProgress,
  isSshAuthRequired,
  parseSshTarget,
  sshHostStageLabel,
} from './sshHostFormat'

describe('parseSshTarget', () => {
  it('parses bare IPv6 literals, bracketed IPv6, and portless ssh:// URLs with trailing slashes', () => {
    expect(parseSshTarget('2001:db8::1')).toEqual({
      user: '',
      host: '2001:db8::1',
      port: '',
      bracketed: false,
      isIPv6: true,
    })
    expect(parseSshTarget('::1')).toEqual({
      user: '',
      host: '::1',
      port: '',
      bracketed: false,
      isIPv6: true,
    })
    expect(parseSshTarget('ssh://alice@prod.example/')).toEqual({
      user: 'alice',
      host: 'prod.example',
      port: '',
      bracketed: false,
      isIPv6: false,
    })
    expect(parseSshTarget('SSH://bob@[::1]:2222/path')).toEqual({
      user: 'bob',
      host: '::1',
      port: '2222',
      bracketed: true,
      isIPv6: true,
    })
  })
})

describe('formatSshEndpoint', () => {
  it('appends separate user and port onto aliases, ssh:// URLs, and IPv6 addresses and lets explicit overrides win', () => {
    expect(formatSshEndpoint({ target: 'gpu-box', user: 'alice', port: 2222 })).toBe('alice@gpu-box:2222')
    expect(formatSshEndpoint({ target: 'ssh://gpu-box', user: 'alice', port: 2222 })).toBe('alice@gpu-box:2222')
    expect(formatSshEndpoint({ target: 'SSH://bob@[::1]', port: 2200 })).toBe('bob@[::1]:2200')
    expect(formatSshEndpoint({ target: '::1', port: 2222 })).toBe('[::1]:2222')
    expect(formatSshEndpoint({ target: '[::1]:2222', user: 'root' })).toBe('root@[::1]:2222')
    expect(formatSshEndpoint({ target: 'alice@10.0.0.42:2222', user: 'bob', port: 22 })).toBe('bob@10.0.0.42:22')
    expect(formatSshEndpoint({ target: 'alice@10.0.0.42:2222', user: '  bob  ' })).toBe('bob@10.0.0.42:2222')
    expect(formatSshEndpoint({ target: 'alice@10.0.0.42:2222', user: '   ', port: 0 })).toBe('alice@10.0.0.42:2222')
    expect(formatSshEndpoint({ target: 'alice@10.0.0.42:2222', port: 2200 })).toBe('alice@10.0.0.42:2200')
    expect(formatSshEndpoint({ target: 'gpu-box' })).toBe('gpu-box')
    expect(formatSshEndpoint(undefined, 'fallback-id')).toBe('fallback-id')
  })
})

describe('formatKeygenRemoveCommand', () => {
  it('handles default ports, custom ports, uppercase SSH://, and portless bracketed IPv6', () => {
    expect(formatKeygenRemoveCommand('10.0.0.42:22')).toBe('ssh-keygen -R 10.0.0.42')
    expect(formatKeygenRemoveCommand('alice@10.0.0.42:2222')).toBe('ssh-keygen -R \'[10.0.0.42]:2222\'')
    expect(formatKeygenRemoveCommand('ssh://bob@[::1]:2200')).toBe('ssh-keygen -R \'[::1]:2200\'')
    expect(formatKeygenRemoveCommand('SSH://bob@[::1]')).toBe('ssh-keygen -R ::1')
    expect(formatKeygenRemoveCommand('SSH://bob@[::1]:22')).toBe('ssh-keygen -R ::1')
    expect(formatKeygenRemoveCommand('gpu-box')).toBe('ssh-keygen -R gpu-box')
  })
})

describe('sshHostStageLabel', () => {
  it('returns an empty string for unspecified and human-readable labels for every defined stage', () => {
    expect(sshHostStageLabel(undefined)).toBe('')
    expect(sshHostStageLabel(SshHostStage.UNSPECIFIED)).toBe('')
    const definedStages = [
      SshHostStage.PROBING,
      SshHostStage.CHECKING_BINARY,
      SshHostStage.UPLOADING_BINARY,
      SshHostStage.DOWNLOADING_BINARY,
      SshHostStage.REGISTERING,
      SshHostStage.STARTING_WORKER,
      SshHostStage.CONNECTING_CHANNEL,
      SshHostStage.READY,
      SshHostStage.RECONNECTING,
      SshHostStage.WORKER_DELETED,
      SshHostStage.AWAITING_AUTH,
      SshHostStage.RESTARTING_WORKER,
    ]
    for (const stage of definedStages)
      expect(sshHostStageLabel(stage).length).toBeGreaterThan(0)
    expect(sshHostStageLabel(SshHostStage.AWAITING_AUTH)).toBe('Sign-in required')
    expect(sshHostStageLabel(SshHostStage.RESTARTING_WORKER)).toBe('Restarting remote worker...')
  })
})

describe('isSshAuthRequired', () => {
  it('returns true for AUTH_REQUIRED or AWAITING_AUTH and false for AUTH_FAILED', () => {
    const byCode = create(SshHostSchema, {
      id: 'h1',
      status: create(SshHostStatusSchema, {
        state: SshHostState.ERROR,
        errorCode: SshErrorCode.AUTH_REQUIRED,
      }),
    })
    const byStage = create(SshHostSchema, {
      id: 'h2',
      status: create(SshHostStatusSchema, {
        state: SshHostState.ERROR,
        stage: SshHostStage.AWAITING_AUTH,
      }),
    })
    const authFailed = create(SshHostSchema, {
      id: 'h3',
      status: create(SshHostStatusSchema, {
        state: SshHostState.ERROR,
        errorCode: SshErrorCode.AUTH_FAILED,
      }),
    })
    expect(isSshAuthRequired(byCode)).toBe(true)
    expect(isSshAuthRequired(byStage)).toBe(true)
    expect(isSshAuthRequired(authFailed)).toBe(false)
  })
})

describe('formatSshProgress', () => {
  it('prefers stageDetail, falls back to the stage enum label, and appends progress percentages', () => {
    const withEnumStage = create(SshHostSchema, {
      id: 'h1',
      status: create(SshHostStatusSchema, {
        state: SshHostState.CONNECTING,
        stage: SshHostStage.UPLOADING_BINARY,
        progressPercent: 45,
      }),
    })
    expect(formatSshProgress(withEnumStage)).toBe('Uploading LeapMux... (45%)')

    const withDetail = create(SshHostSchema, {
      id: 'h1',
      status: create(SshHostStatusSchema, {
        state: SshHostState.CONNECTING,
        stage: SshHostStage.DOWNLOADING_BINARY,
        stageDetail: 'Downloading release 0.5.0',
        progressPercent: 80,
      }),
    })
    expect(formatSshProgress(withDetail)).toBe('Downloading release 0.5.0 (80%)')

    const reconnecting = create(SshHostSchema, {
      id: 'h1',
      status: create(SshHostStatusSchema, {
        state: SshHostState.RECONNECTING,
        stage: SshHostStage.UNSPECIFIED,
        progressPercent: -1,
      }),
    })
    expect(formatSshProgress(reconnecting)).toBe('Reconnecting...')
    expect(formatSshProgress(undefined, 'Starting...')).toBe('Starting...')
  })
})
