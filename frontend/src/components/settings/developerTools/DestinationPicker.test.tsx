import type { SetupDestination } from '~/api/developerTools'
import { create } from '@bufbuild/protobuf'
import { render, within } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { InspectSetupResponseSchema } from '~/generated/proto/leapmux/v1/setup_pb'
import { DestinationPicker } from './DestinationPicker'

function makeHost(route: string, label: string, overrides: Partial<SetupDestination> = {}): SetupDestination {
  return {
    route,
    label,
    online: true,
    inventory: create(InspectSetupResponseSchema, {
      destinationId: `dest-${route}`,
      recoveryScopeId: `scope-${route}`,
      os: 'darwin',
      hostname: label,
      account: 'alice',
    }),
    ...overrides,
  }
}

describe('DestinationPicker', () => {
  it('shows Error instead of cached OS when a route has both inventory and error in dropdown and multi-select', () => {
    const errored = makeHost('w-err', 'Broken worker', {
      workerId: 'w-err',
      error: 'Destination identity changed.',
    })
    const healthy = makeHost('desktop', 'This computer')

    const { getByRole } = render(() => (
      <DestinationPicker
        choices={[healthy, errored]}
        selected={['desktop']}
        onChange={vi.fn()}
      />
    ))

    // Open dropdown menu and check the errored worker's detail text
    getByRole('button', { name: /This computer/ }).click()
    const brokenItem = getByRole('menuitemradio', { name: /Broken worker/ })
    expect(within(brokenItem).getByText('Error')).toBeTruthy()
    expect(within(brokenItem).queryByText('macOS')).toBeNull()

    // Switch to multi-select and check the errored worker's detail text
    getByRole('menuitem', { name: 'Select multiple machines…' }).click()
    const checkbox = getByRole('checkbox', { name: /Broken worker/ })
    const label = checkbox.closest('label')!
    expect(within(label).getByText('Error')).toBeTruthy()
    expect(within(label).queryByText('macOS')).toBeNull()
  })

  it('shows Inspecting… instead of Unknown for online routes awaiting inventory in multi-select', () => {
    const pending = makeHost('w-pending', 'Pending worker', {
      workerId: 'w-pending',
      inventory: undefined,
    })
    const healthy = makeHost('desktop', 'This computer')

    const { getByRole } = render(() => (
      <DestinationPicker
        choices={[healthy, pending]}
        selected={['desktop', 'w-pending']}
        onChange={vi.fn()}
      />
    ))

    const checkbox = getByRole('checkbox', { name: /Pending worker/ })
    const label = checkbox.closest('label')!
    expect(within(label).getByText('Inspecting…')).toBeTruthy()
    expect(within(label).queryByText('Unknown')).toBeNull()
  })
})
