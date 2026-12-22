import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerFile } from '~/api/workerRpc'
import { StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { ChannelError } from '~/lib/channelError'
import { isLaunchFolderGone, LaunchFolderGoneError, suggestedFolderHandlers } from './launchFolder'

const statFile = vi.spyOn(workerFile, 'statFile')

function answer(isDir: boolean) {
  return create(StatFileResponseSchema, {
    info: { isDir },
  })
}

afterEach(() => {
  statFile.mockReset()
})

describe('isLaunchFolderGone', () => {
  it('asks the Worker about the folder', async () => {
    statFile.mockResolvedValue(answer(true))
    const { signal } = new AbortController()
    await expect(isLaunchFolderGone('w', '/repo', signal)).resolves.toBe(false)
    expect(statFile).toHaveBeenCalledExactlyOnceWith('w', { path: '/repo' }, { signal })
  })

  it('reports a path that a file took over', async () => {
    statFile.mockResolvedValue(answer(false))
    await expect(isLaunchFolderGone('w', '/repo')).resolves.toBe(true)
  })

  it('reports a path that the Worker cannot find', async () => {
    statFile.mockRejectedValue(new ChannelError('rpc', 'file not found', { code: Code.NotFound }))
    await expect(isLaunchFolderGone('w', '/repo')).resolves.toBe(true)
  })

  it.each([
    [
      'a refused read',
      new ChannelError('rpc', 'permission denied', { code: Code.PermissionDenied }),
    ],
    [
      'a lost connection',
      new ChannelError('transport', 'offline', { code: Code.NotFound }),
    ],
    [
      'another failure',
      new Error('boom'),
    ],
  ])('keeps the folder after %s', async (_name, error) => {
    statFile.mockRejectedValue(error)
    await expect(isLaunchFolderGone('w', '/repo')).resolves.toBe(false)
  })
})

describe('suggestedFolderHandlers', () => {
  it('runs the fallback, and reports no error, for a folder that is gone', async () => {
    statFile.mockRejectedValue(new ChannelError('rpc', 'file not found', { code: Code.NotFound }))
    const fallback = vi.fn()
    const report = vi.fn()
    const { beforeSend, onError } = suggestedFolderHandlers({ workerId: 'w', workingDir: '/gone' }, fallback, report)
    const error = await beforeSend!().catch((e: unknown) => e)
    expect(error).toBeInstanceOf(LaunchFolderGoneError)
    onError(error)
    expect(fallback).toHaveBeenCalledOnce()
    expect(report).not.toHaveBeenCalled()
  })

  it('reports every other error', async () => {
    statFile.mockResolvedValue(answer(true))
    const fallback = vi.fn()
    const report = vi.fn()
    const { beforeSend, onError } = suggestedFolderHandlers({ workerId: 'w', workingDir: '/repo' }, fallback, report)
    await expect(beforeSend!()).resolves.toBeUndefined()
    const error = new Error('no provider')
    onError(error)
    expect(report).toHaveBeenCalledExactlyOnceWith(error)
    expect(fallback).not.toHaveBeenCalled()
  })
})
