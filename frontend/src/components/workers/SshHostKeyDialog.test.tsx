/// <reference types="vitest/globals" />
import type { ManagedSshHost } from '~/api/sshHosts'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeAll, describe, expect, it, vi } from 'vitest'
import {
  SshErrorCode,
  SshHostConfigSchema,
  SshHostKeyInfoSchema,
  SshHostSchema,
  SshHostState,
  SshHostStatusSchema,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { formatKeygenRemoveCommand } from './sshHostFormat'
import { SshConnectKeyDialog, SshHostKeyDialog } from './SshHostKeyDialog'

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

    expect(screen.getByText('Verify SSH Host Key')).toBeInTheDocument()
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
    expect(screen.getByTestId('ssh-host-key-reset-command-copy')).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Run in Terminal' })).toBeNull()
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

  it('supports a custom actionLabel for test-only verification and shows gateway guidance on changed keys', () => {
    const first = render(() => (
      <SshHostKeyDialog
        mode="unknown"
        hostLabel="gpu-box"
        hostEndpoint="10.0.0.42:22"
        keyType="ssh-ed25519"
        fingerprint="SHA256:test-fp"
        actionLabel="Trust & Test"
        onTrust={vi.fn()}
        onClose={vi.fn()}
      />
    ))
    expect(screen.getByTestId('ssh-host-key-trust')).toHaveTextContent('Trust & Test')
    first.unmount()

    render(() => (
      <SshHostKeyDialog
        mode="changed"
        hostLabel="gpu-box"
        hostEndpoint="10.0.0.42:22"
        gatewayName="Workstation"
        keyType="ssh-ed25519"
        fingerprint="SHA256:rotated-fp"
        onClose={vi.fn()}
      />
    ))
    expect(screen.getByTestId('ssh-host-key-reset-hint')).toHaveTextContent(/gateway "Workstation"/i)
    expect(screen.getByTestId('ssh-host-key-reset-hint')).toHaveTextContent(/-f/)
  })
})

describe('SshConnectKeyDialog', () => {
  it('binds controller hostKey fields and delegates trust and close actions', () => {
    const entry: ManagedSshHost = {
      gatewayWorkerId: 'gw-1',
      host: create(SshHostSchema, {
        id: 'ssh-1',
        config: create(SshHostConfigSchema, { target: '10.0.0.42', port: 2222, displayName: 'Dev Box' }),
        status: create(SshHostStatusSchema, {
          state: SshHostState.ERROR,
          errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
          hostKey: create(SshHostKeyInfoSchema, {
            keyType: 'ssh-ed25519',
            fingerprint: 'SHA256:ctrl-fp',
            knownHostsEntry: '[10.0.0.42]:2222',
          }),
        }),
      }),
    }
    const [host] = createSignal<ManagedSshHost | null>(entry)
    const trustHostKey = vi.fn(async () => {})
    const closeKeyDialog = vi.fn()

    render(() => (
      <SshConnectKeyDialog
        controller={{
          keyDialogHost: host,
          keyDialogBusy: () => false,
          keyDialogError: () => null,
          trustHostKey,
          closeKeyDialog,
        }}
      />
    ))

    expect(screen.getByTestId('ssh-host-key-type')).toHaveTextContent('ssh-ed25519')
    expect(screen.getByTestId('ssh-host-key-fingerprint')).toHaveTextContent('SHA256:ctrl-fp')
    fireEvent.click(screen.getByTestId('ssh-host-key-trust'))
    expect(trustHostKey).toHaveBeenCalledExactlyOnceWith(entry, 'SHA256:ctrl-fp')

    fireEvent.click(screen.getByTestId('ssh-host-key-cancel'))
    expect(closeKeyDialog).toHaveBeenCalledOnce()
  })

  it('portals out of the host container when portal is true and renders changed-key warnings', () => {
    const entry: ManagedSshHost = {
      gatewayWorkerId: 'gw-1',
      host: create(SshHostSchema, {
        id: 'ssh-2',
        config: create(SshHostConfigSchema, { target: 'prod-box' }),
        status: create(SshHostStatusSchema, {
          state: SshHostState.ERROR,
          errorCode: SshErrorCode.HOST_KEY_CHANGED,
          hostKey: create(SshHostKeyInfoSchema, {
            keyType: 'ssh-ed25519',
            fingerprint: 'SHA256:rotated-fp',
            knownHostsEntry: 'prod-box',
          }),
        }),
      }),
    }
    const [host] = createSignal<ManagedSshHost | null>(entry)

    const { container } = render(() => (
      <SshConnectKeyDialog
        portal
        controller={{
          keyDialogHost: host,
          keyDialogBusy: () => false,
          keyDialogError: () => null,
          trustHostKey: vi.fn(async () => {}),
          closeKeyDialog: vi.fn(),
        }}
      />
    ))

    expect(container.querySelector('[data-testid="ssh-host-key-dialog"]')).toBeNull()
    expect(screen.getByTestId('ssh-host-key-dialog')).toBeInTheDocument()
    expect(screen.getByTestId('ssh-host-key-changed-warning')).toBeInTheDocument()
    expect(screen.getByTestId('ssh-host-key-reset-command')).toHaveTextContent('ssh-keygen -R prod-box')
  })
})
