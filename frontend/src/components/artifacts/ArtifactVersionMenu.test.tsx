import { render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { deferred, flush } from '~/test-support/async'
import { invalidateArtifactHistory } from './artifactHistory'
import { artifactLinkAddress } from './artifactLinks'
import { ArtifactVersionMenu } from './ArtifactVersionMenu'

const { listArtifactRevisions } = vi.hoisted(() => ({
  listArtifactRevisions: vi.fn(),
}))
vi.mock('~/api/workerRpc', () => ({
  workerArtifact: { listArtifactRevisions },
}))

const address = artifactLinkAddress({
  workspaceId: 'workspace',
  workerId: 'worker',
  artifactId: 'family',
  revisionId: 'revision',
  sourceKind: 'tab',
  sourceId: 'viewer',
})
const empty = { revisions: [], nextBeforeOrdinal: 0n }

beforeEach(() => listArtifactRevisions.mockReset())

describe('ArtifactVersionMenu', () => {
  it('coalesces a readiness signal and the same family changes during a request', async () => {
    const first = deferred<typeof empty>()
    listArtifactRevisions.mockResolvedValue(empty).mockReturnValueOnce(first.promise)
    render(() => <ArtifactVersionMenu workerId="worker" address={address} current={1n} visible open={vi.fn()} />)
    const signal = listArtifactRevisions.mock.calls[0]![2].signal as AbortSignal

    invalidateArtifactHistory('worker')
    invalidateArtifactHistory('worker', 'family')
    invalidateArtifactHistory('worker', 'family')
    invalidateArtifactHistory('other-worker', 'family')
    await flush()
    expect(listArtifactRevisions).toHaveBeenCalledTimes(1)
    expect(signal.aborted).toBe(false)

    first.resolve(empty)
    await flush()
    expect(listArtifactRevisions).toHaveBeenCalledTimes(2)

    invalidateArtifactHistory('worker', 'unrelated-family')
    await flush()
    expect(listArtifactRevisions).toHaveBeenCalledTimes(2)
    expect(screen.getByText('Version 1')).toBeInTheDocument()
  })

  it('drops queued refreshes when the viewer is hidden', async () => {
    const first = deferred<typeof empty>()
    listArtifactRevisions.mockResolvedValue(empty).mockReturnValueOnce(first.promise)
    const [visible, setVisible] = createSignal(true)
    render(() => <ArtifactVersionMenu workerId="worker" address={address} current={1n} visible={visible()} open={vi.fn()} />)
    const signal = listArtifactRevisions.mock.calls[0]![2].signal as AbortSignal

    invalidateArtifactHistory('worker', 'family')
    setVisible(false)
    first.resolve(empty)
    await flush()
    expect(signal.aborted).toBe(true)
    expect(listArtifactRevisions).toHaveBeenCalledTimes(1)

    setVisible(true)
    await flush()
    expect(listArtifactRevisions).toHaveBeenCalledTimes(2)
  })
})
