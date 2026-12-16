/// <reference types="vitest/globals" />
import type { ManagedSshHost } from '~/api/sshHosts'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import { create } from '@bufbuild/protobuf'
import { render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SshHostConfigSchema, SshHostSchema } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import * as systemInfo from '~/lib/systemInfo'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { WorkerVersionMismatchDialog } from './WorkerVersionDialogs'

const workerInfoSpy = vi.spyOn(workerInfoStore, 'workerInfo')
const workerNameSpy = vi.spyOn(workerInfoStore, 'getName')
const backendBuildSpy = vi.spyOn(systemInfo, 'getBackendBuildInfo')

function makeInfo(overrides: Partial<WorkerInfo> = {}): WorkerInfo {
  return {
    name: 'box',
    os: 'linux',
    arch: 'amd64',
    homeDir: '/home/dev',
    version: '0.0.1-dev',
    commitHash: '1111111',
    buildTime: '2026-12-16T00:00:00Z',
    updatedAt: 1,
    ...overrides,
  }
}

function makeManagedHost(target: string, displayName = ''): ManagedSshHost {
  return {
    gatewayWorkerId: 'gw-1',
    host: create(SshHostSchema, {
      id: 'h-1',
      workerId: 'w-ssh',
      config: create(SshHostConfigSchema, { target, displayName }),
    }),
  }
}

const HUB_BUILD = {
  version: '0.0.1-dev',
  commitHash: '2222222',
  commitTime: '',
  buildTime: '',
  branch: '',
}

afterEach(() => {
  workerInfoSpy.mockReset()
  workerNameSpy.mockReset()
  backendBuildSpy.mockReset()
})

describe('WorkerVersionMismatchDialog', () => {
  it('shows standalone daemon restart instructions for non-SSH Workers', () => {
    workerInfoSpy.mockReturnValue(makeInfo({ name: 'build-node', sshManaged: false }))
    backendBuildSpy.mockReturnValue(HUB_BUILD)

    render(() => <WorkerVersionMismatchDialog workerId="w-standalone" onClose={vi.fn()} />)

    const dialog = screen.getByTestId('worker-version-mismatch-dialog')
    expect(dialog).toHaveTextContent('build-node is running a different LeapMux build than this Hub')
    expect(dialog).toHaveTextContent('Update the LeapMux binary on that host, then restart the Worker daemon:')
    expect(screen.getByTestId('version-mismatch-restart-cmd')).toHaveTextContent('leapmux daemon worker restart')
  })

  it('explains gateway remediation and leapmux ssh update for a linked SSH Worker whose gateway is unavailable', () => {
    workerInfoSpy.mockReturnValue(makeInfo({ name: 'devbox', sshManaged: true }))
    backendBuildSpy.mockReturnValue(HUB_BUILD)

    render(() => (
      <WorkerVersionMismatchDialog
        workerId="w-ssh"
        sshHost={makeManagedHost('devbox', 'Dev Box')}
        gatewayName="MacBook"
        onClose={vi.fn()}
      />
    ))

    const dialog = screen.getByTestId('worker-version-mismatch-dialog')
    expect(dialog).toHaveTextContent('This Worker is managed over SSH via MacBook, which is currently unavailable.')
    expect(dialog).toHaveTextContent('Bring MacBook back online and click Update on this Worker, or run:')
    expect(dialog).not.toHaveTextContent('leapmux daemon worker restart')
    expect(screen.getByTestId('version-mismatch-restart-cmd')).toHaveTextContent('leapmux ssh update devbox')
  })

  it('quotes SSH targets with spaces or shell metacharacters in the update command', () => {
    workerInfoSpy.mockReturnValue(makeInfo({ name: 'devbox', sshManaged: true }))
    backendBuildSpy.mockReturnValue(HUB_BUILD)

    render(() => (
      <WorkerVersionMismatchDialog
        workerId="w-ssh"
        sshHost={makeManagedHost('', 'GPU Box \'A\'')}
        gatewayName="MacBook"
        onClose={vi.fn()}
      />
    ))

    expect(screen.getByTestId('version-mismatch-restart-cmd')).toHaveTextContent(
      'leapmux ssh update \'GPU Box \'\\\'\'A\'\\\'\'\'',
    )
  })

  it('shows SSH-specific remediation when sshManaged is true even without a loaded SSH host or gateway name', () => {
    workerInfoSpy.mockReturnValue(makeInfo({ name: 'remote-gpu', sshManaged: true }))
    backendBuildSpy.mockReturnValue(HUB_BUILD)

    render(() => <WorkerVersionMismatchDialog workerId="w-ssh-unlinked" onClose={vi.fn()} />)

    const dialog = screen.getByTestId('worker-version-mismatch-dialog')
    expect(dialog).toHaveTextContent('This Worker is managed over SSH. Bring its gateway Worker back online and click Update on this Worker, or run:')
    expect(dialog).not.toHaveTextContent('leapmux daemon worker restart')
    expect(screen.getByTestId('version-mismatch-restart-cmd')).toHaveTextContent('leapmux ssh update <host>')
  })

  it('names the lost gateway when only gatewayName is known after a gateway disconnects', () => {
    workerInfoSpy.mockReturnValue(makeInfo({ name: 'remote-gpu' }))
    backendBuildSpy.mockReturnValue(HUB_BUILD)

    render(() => (
      <WorkerVersionMismatchDialog
        workerId="w-ssh-lost-gw"
        gatewayName="Office Desktop"
        onClose={vi.fn()}
      />
    ))

    const dialog = screen.getByTestId('worker-version-mismatch-dialog')
    expect(dialog).toHaveTextContent('This Worker is managed over SSH via Office Desktop, which is currently unavailable.')
    expect(screen.getByTestId('version-mismatch-restart-cmd')).toHaveTextContent('leapmux ssh update <host>')
  })
})
