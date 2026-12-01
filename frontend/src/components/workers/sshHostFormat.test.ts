import { describe, expect, it } from 'vitest'
import { formatKeygenRemoveCommand, formatSshEndpoint } from './sshHostFormat'

describe('formatSshEndpoint', () => {
  it('appends separate user and port onto aliases, ssh:// URLs, and IPv6 addresses', () => {
    expect(formatSshEndpoint({ target: 'gpu-box', user: 'alice', port: 2222 })).toBe('alice@gpu-box:2222')
    expect(formatSshEndpoint({ target: 'ssh://gpu-box', user: 'alice', port: 2222 })).toBe('alice@gpu-box:2222')
    expect(formatSshEndpoint({ target: 'SSH://bob@[::1]', port: 2200 })).toBe('bob@[::1]:2200')
    expect(formatSshEndpoint({ target: '::1', port: 2222 })).toBe('[::1]:2222')
    expect(formatSshEndpoint({ target: '[::1]:2222', user: 'root' })).toBe('root@[::1]:2222')
    expect(formatSshEndpoint({ target: 'alice@10.0.0.42:2222', user: 'bob', port: 22 })).toBe('alice@10.0.0.42:2222')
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
