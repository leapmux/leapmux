import { create } from '@bufbuild/protobuf'
import { sha256 } from '@noble/hashes/sha2.js'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import {
  ArtifactAddressSchema,
  ArtifactKind,
  ArtifactRevisionSchema,
  GetArtifactResponseSchema,
  ListArtifactRevisionsResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { ArtifactTabView } from './ArtifactTabView'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('ArtifactTabView', () => {
  it('recovers from a refused read and keeps the exact saved revision across focus changes', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'archive', revisionId: 'original' },
      source: {
        reference: { case: 'tabId', value: 'saved-tab' },
      },
    })
    const bytes = Uint8Array.of(0, 0xFF)
    const digest = sha256(bytes)
    const revision = create(ArtifactRevisionSchema, {
      address,
      title: 'Build archive',
      kind: ArtifactKind.BINARY,
      mediaType: 'application/octet-stream',
      ordinal: 2n,
      sourceSize: BigInt(bytes.length),
      sha256: digest,
    })
    const request = vi.spyOn(workerArtifact, 'getArtifact')
      .mockRejectedValueOnce(new Error('Access denied'))
      .mockResolvedValue(create(GetArtifactResponseSchema, {
        revision,
        chunk: bytes,
        totalSize: BigInt(bytes.length),
        representationSha256: digest,
      }))
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [revision],
    }))
    const [visible, setVisible] = createSignal(false)
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={address}
        visible={visible()}
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
      />
    ))

    expect(request).not.toHaveBeenCalled()
    setVisible(true)
    expect(await screen.findByText('The saved revision is unavailable.')).toHaveAttribute('role', 'status')
    expect(screen.getByRole('button', { name: 'Download original' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    const reader = await screen.findByRole('region', { name: 'Build archive' })
    expect(reader).toHaveAttribute('data-artifact-revision', 'original')
    expect(reader).toHaveAttribute('data-artifact-ordinal', '2')
    expect(screen.getByRole('button', { name: 'Download original' })).toBeEnabled()
    expect(screen.queryByRole('radio', { name: 'Source' })).not.toBeInTheDocument()

    setVisible(false)
    expect(request).toHaveBeenCalledTimes(2)
    setVisible(true)
    expect(await screen.findByRole('heading', { name: 'Build archive' })).toBeVisible()
    expect(request.mock.calls.map(([, input]) => input?.address)).toEqual([address, address, address])
  })
})
