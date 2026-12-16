import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { expect, it, vi } from 'vitest'
import { workerFile } from '~/api/workerRpc'
import { ListDirectoryResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { createDirectoryTreeState } from '~/hooks/createDirectoryTreeState'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { deferred, settle } from '~/test-support/async'
import { testLaunch } from '~/test-support/launch'
import { withPreferences } from '~/test-support/preferencesProvider'
import { findTreeRowByName } from '~/test-support/treeTestHelpers'
import { LaunchDirectories } from './LaunchDirectories'

vi.mock('~/api/clients', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/clients')>()
  return {
    ...actual,
    userClient: {
      ...actual.userClient,
      listUserSettings: vi.fn().mockResolvedValue({ descriptors: [], values: [] }),
      updateUserSetting: vi.fn(async ({ key, partialJson }: { key: string, partialJson: string }) => ({
        value: {
          key,
          effectiveJson: partialJson,
          valueJson: partialJson,
          customized: true,
          secretSet: {},
        },
      })),
      resetUserSetting: vi.fn().mockResolvedValue({}),
    },
  }
})

vi.mock('~/stores/workerInfo.store', () => ({
  workerInfoStore: {
    getOs: () => 'linux',
    getHomeDir: () => undefined,
  },
}))

function listing(path: string, name: string, hidden = false) {
  return create(ListDirectoryResponseSchema, {
    listings: [
      {
        path,
        entries: [
          {
            name,
            path: `/${name}`,
            isDir: true,
            hidden,
          },
        ],
      },
    ],
  })
}

it.each(['before', 'after'] as const)('keeps the exact current selection when an earlier Worker reply arrives %s confirmation', async (order) => {
  const old = deferred<ReturnType<typeof listing>>()
  const current = create(ListDirectoryResponseSchema, {
    listings: [
      {
        path: '/',
        entries: [
          { name: 'current ', path: '/current ', isDir: true },
          {
            name: '.exact ',
            path: '/.exact ',
            isDir: true,
            hidden: true,
          },
        ],
      },
    ],
  })
  using list = vi.spyOn(workerFile, 'listDirectory').mockImplementation(async (id, request) => {
    if (id === 'old')
      return old.promise
    const path = request.path ?? '/'
    return path === '/' || request.fromRoot
      ? current
      : create(ListDirectoryResponseSchema, {
          listings: [
            { path },
          ],
        })
  })
  const [workerId, setWorkerId] = createSignal('old')
  const binding = testLaunch('terminal', 'old')
  render(withPreferences(() => (
    <LaunchDirectories
      binding={binding}
      location={{
        workerId,
        setLocation: (workingDir, patch) => binding.edit({ workingDir, ...patch }),
      }}
      tree={createDirectoryTreeState()}
      repoGitStore={createRepoGitStore()}
    />
  )))
  await waitFor(() => expect(list).toHaveBeenCalledWith('old', expect.anything()))
  setWorkerId('current')
  await waitFor(() => expect(findTreeRowByName('current ')).toBeTruthy())
  const input = screen.getByPlaceholderText('Enter path...')
  fireEvent.input(input, {
    target: { value: '/current ' },
  })
  fireEvent.keyDown(input, { key: 'Enter' })
  expect(input).toHaveValue('/current ')

  await waitFor(() => expect(findTreeRowByName('.exact ')).toBeTruthy())
  const hidden = screen.getByTestId('directory-selector-show-hidden-toggle')
  fireEvent.click(hidden)
  expect(findTreeRowByName('.exact ')).toBeUndefined()
  fireEvent.click(hidden)
  const row = findTreeRowByName('.exact ')
  expect(row).toBeTruthy()
  fireEvent.click(row!)
  await waitFor(() => expect(screen.getByPlaceholderText('Enter path...')).toHaveValue('/.exact '))
  const confirm = () => fireEvent.click(screen.getByRole('button', { name: 'Use folder' }))
  if (order === 'after') {
    confirm()
    expect(binding.form.workingDir).toBe('/.exact ')
    fireEvent.click(screen.getByTestId('choose-primary'))
  }
  old.resolve(listing('/', 'old-only'))
  await settle()
  expect(findTreeRowByName('old-only')).toBeUndefined()
  expect(findTreeRowByName('.exact ')).toBeTruthy()
  expect(screen.getByPlaceholderText('Enter path...')).toHaveValue('/.exact ')
  if (order === 'before')
    confirm()
  expect(binding.form.workingDir).toBe('/.exact ')
})
