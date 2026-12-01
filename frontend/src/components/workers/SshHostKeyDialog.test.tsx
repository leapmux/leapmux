/// <reference types="vitest/globals" />
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { beforeAll, describe, expect, it, vi } from 'vitest'
import { formatKeygenRemoveCommand } from './sshHostFormat'
import { SshHostKeyDialog } from './SshHostKeyDialog'

beforeAll(() => {
  HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  })
  HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
    this.removeAttribute('open')
  })
})

describe('SshHostKeyDialog', () => {
  it('shows host, key type, fingerprint, and trust action on first contact', () => {
    const onTrust = vi.fn()
    const onClose = vi.fn()
    render(() => (
      <SshHostKeyDialog
        mode="unknown"
        hostLabel="gpu-box"
        hostEndpoint="10.0.0.42:22"
        keyType="ssh-ed25519"
        fingerprint="SHA256:4kL9xQmN2pR"
        onTrust={onTrust}
        onClose={onClose}
      />
    ))

    expect(screen.getByText('Verify SSH host key')).toBeInTheDocument()
    expect(screen.getByTestId('ssh-host-key-host')).toHaveTextContent('10.0.0.42:22')
    expect(screen.getByTestId('ssh-host-key-type')).toHaveTextContent('ssh-ed25519')
    expect(screen.getByTestId('ssh-host-key-fingerprint')).toHaveTextContent('SHA256:4kL9xQmN2pR')

    fireEvent.click(screen.getByTestId('ssh-host-key-trust'))
    expect(onTrust).toHaveBeenCalledExactlyOnceWith('SHA256:4kL9xQmN2pR')
    expect(screen.queryByTestId('ssh-host-key-reset-command')).not.toBeInTheDocument()
  })

  it('refuses blind trust on changed host key and displays ssh-keygen reset command', () => {
    const onTrust = vi.fn()
    const onClose = vi.fn()
    render(() => (
      <SshHostKeyDialog
        mode="changed"
        hostLabel="gpu-box"
        hostEndpoint="alice@10.0.0.42:22"
        keyType="ssh-ed25519"
        fingerprint="SHA256:9zW1vBkT8qM"
        onTrust={onTrust}
        onClose={onClose}
      />
    ))

    expect(screen.getByText('SSH host key changed')).toBeInTheDocument()
    expect(screen.getByTestId('ssh-host-key-changed-warning')).toHaveTextContent(/WARNING: The host key for "gpu-box" has changed/)
    expect(screen.getByTestId('ssh-host-key-presented')).toHaveTextContent('ssh-ed25519 SHA256:9zW1vBkT8qM')
    expect(screen.getByTestId('ssh-host-key-reset-command')).toHaveTextContent('ssh-keygen -R 10.0.0.42')
    expect(screen.queryByTestId('ssh-host-key-trust')).not.toBeInTheDocument()

    fireEvent.click(screen.getByTestId('ssh-host-key-close'))
    expect(onClose).toHaveBeenCalledOnce()
    expect(onTrust).not.toHaveBeenCalled()
  })

  it('formats ssh-keygen -R for default port, custom port, ipv6, and ssh url', () => {
    expect(formatKeygenRemoveCommand('10.0.0.42:22')).toBe('ssh-keygen -R 10.0.0.42')
    expect(formatKeygenRemoveCommand('alice@10.0.0.42:2222')).toBe('ssh-keygen -R \'[10.0.0.42]:2222\'')
    expect(formatKeygenRemoveCommand('ssh://bob@[::1]:2200')).toBe('ssh-keygen -R \'[::1]:2200\'')
    expect(formatKeygenRemoveCommand('gpu-box')).toBe('ssh-keygen -R gpu-box')
  })

  it('prefers backend-resolved knownHostsEntry over config alias in reset command', () => {
    render(() => (
      <SshHostKeyDialog
        mode="changed"
        hostLabel="devbox"
        hostEndpoint="devbox"
        knownHostsEntry="[10.0.0.42]:2222"
        keyType="ssh-ed25519"
        fingerprint="SHA256:9zW1vBkT8qM"
        onClose={() => {}}
      />
    ))

    expect(screen.getByTestId('ssh-host-key-reset-command')).toHaveTextContent('ssh-keygen -R \'[10.0.0.42]:2222\'')
  })
})
