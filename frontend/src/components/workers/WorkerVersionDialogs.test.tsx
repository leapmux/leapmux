/// <reference types="vitest/globals" />
import type { ManagedSshHost } from '~/api/sshHosts'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import { create } from '@bufbuild/protobuf'
import { render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SshHostConfigSchema, SshHostSchema } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { GetWorkerSystemInfoResponseSchema, WorkerLaunchKind, WorkerLifecycleAction } from '~/generated/proto/leapmux/v1/worker_system_pb'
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

function inspectSshLaunch(...reviewableLifecycleActions: WorkerLifecycleAction[]) {
  return () => Promise.resolve(create(GetWorkerSystemInfoResponseSchema, {
    launchKind: WorkerLaunchKind.SSH,
    reviewableLifecycleActions,
  }))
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
  it.each([WorkerLaunchKind.DESKTOP, WorkerLaunchKind.CONTAINER, WorkerLaunchKind.COMBINED])('omits daemon commands for embedded launch kind %s', async (kind) => {
    workerInfoSpy.mockReturnValue(makeInfo())
    backendBuildSpy.mockReturnValue(HUB_BUILD)
    render(() => <WorkerVersionMismatchDialog workerId="embedded" inspectLaunch={() => Promise.resolve(create(GetWorkerSystemInfoResponseSchema, { launchKind: kind }))} onClose={vi.fn()} />)
    await screen.findByText(/Desktop|container manager|combined instance/)
    expect(screen.queryByTestId('version-mismatch-restart-cmd')).toBeNull()
  })

  it('shows standalone daemon restart instructions for non-SSH Workers', () => {
    workerInfoSpy.mockReturnValue(makeInfo({ name: 'build-node', sshManaged: false }))
    backendBuildSpy.mockReturnValue(HUB_BUILD)

    render(() => <WorkerVersionMismatchDialog workerId="w-standalone" onClose={vi.fn()} />)

    const dialog = screen.getByTestId('worker-version-mismatch-dialog')
    expect(dialog).toHaveTextContent('build-node is running a different LeapMux build than this Hub')
    expect(dialog).toHaveTextContent('Install the matching LeapMux build on that host, then restart the Worker daemon.')
    expect(screen.getByTestId('version-mismatch-restart-cmd')).toHaveTextContent('leapmux daemon worker restart')
  })

  it('identifies a Worker ahead of the Hub and offers a manual refresh through the available gateway', async () => {
    workerInfoSpy.mockReturnValue(makeInfo({ version: '0.2.0-dev' }))
    backendBuildSpy.mockReturnValue(HUB_BUILD)
    const onRefresh = vi.fn()
    render(() => (
      <WorkerVersionMismatchDialog
        workerId="w-ssh"
        sshHost={makeManagedHost('devbox')}
        gatewayName="Local"
        inspectLaunch={inspectSshLaunch(WorkerLifecycleAction.REFRESH_AND_RESTART)}
        onRefresh={onRefresh}
        onClose={vi.fn()}
      />
    ))
    const dialog = screen.getByTestId('worker-version-mismatch-dialog')
    expect(await screen.findByRole('button', { name: 'Refresh & Restart…' })).toBeVisible()
    expect(screen.getByRole('heading', { name: 'Newer than Hub' })).toBeVisible()
    expect(dialog).not.toHaveTextContent('Bring the gateway online')
    expect(screen.queryByTestId('version-mismatch-restart-cmd')).not.toBeInTheDocument()
    screen.getByTestId('review-ssh-refresh').click()
    expect(onRefresh).toHaveBeenCalledOnce()
  })

  it('keeps CLI recovery when the Worker does not advertise refresh', async () => {
    workerInfoSpy.mockReturnValue(makeInfo({ sshManaged: true }))
    backendBuildSpy.mockReturnValue(HUB_BUILD)
    render(() => (
      <WorkerVersionMismatchDialog
        workerId="w-ssh"
        sshHost={makeManagedHost('devbox')}
        inspectLaunch={inspectSshLaunch(WorkerLifecycleAction.RESTART)}
        onRefresh={vi.fn()}
        onClose={vi.fn()}
      />
    ))
    await screen.findByText(/cannot update this Worker from here/)
    expect(screen.queryByTestId('review-ssh-refresh')).toBeNull()
    expect(screen.getByTestId('version-mismatch-restart-cmd')).toHaveTextContent('leapmux ssh update devbox')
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
    expect(dialog).toHaveTextContent('This Worker is managed over SSH via MacBook.')
    expect(dialog).toHaveTextContent('Bring the gateway online to review the refresh options, or use the CLI.')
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
    expect(dialog).toHaveTextContent('This Worker is managed over SSH. Bring the gateway online to review the refresh options, or use the CLI.')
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
    expect(dialog).toHaveTextContent('This Worker is managed over SSH via Office Desktop.')
    expect(screen.getByTestId('version-mismatch-restart-cmd')).toHaveTextContent('leapmux ssh update <host>')
  })
})
