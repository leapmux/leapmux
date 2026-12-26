import { describe, expect, it, vi } from 'vitest'
import { invalidateArtifactHistory, onArtifactHistoryChange } from './artifactHistory'

describe('artifactHistory', () => {
  async function notified(target: Parameters<typeof invalidateArtifactHistory>[1]): Promise<string[]> {
    const refreshed: string[] = []
    const subscribe = (name: string, listener: Parameters<typeof onArtifactHistoryChange>[1], worker = 'w1') =>
      onArtifactHistoryChange(worker, listener, () => refreshed.push(name))
    const stops = [
      subscribe('everything', undefined),
      subscribe('group', { groupId: 'g1' }),
      subscribe('a1', 'a1'),
      subscribe('a2', 'a2'),
      subscribe('g1 or a2', { groupId: 'g1', artifactIds: ['a2'] }),
      subscribe('another Worker', undefined, 'w2'),
    ]
    invalidateArtifactHistory('w1', target)
    await Promise.resolve()
    for (const stop of stops)
      stop()
    return refreshed
  }

  it.each([
    ['a batch', { groupId: 'g1', artifactIds: ['a1'] }, ['everything', 'group', 'a1', 'g1 or a2']],
    ['only a group', { groupId: 'g1' }, ['everything', 'group', 'g1 or a2']],
    ['another group', { groupId: 'g2', artifactIds: [] }, ['everything']],
    ['one artifact', 'a2', ['everything', 'a2', 'g1 or a2']],
    ['an artifact without a group', { groupId: '', artifactIds: ['a1'] }, ['everything', 'a1']],
    ['an empty ID', '', ['everything']],
    ['an empty target', {}, ['everything']],
    ['any change', undefined, ['everything', 'group', 'a1', 'a2', 'g1 or a2']],
  ])('refreshes the listeners of %s', async (_, target, expected) => {
    await expect(notified(target)).resolves.toEqual(expected)
  })

  it('joins several changes, and refreshes no listener that left', async () => {
    const stays = vi.fn()
    const leaves = vi.fn()
    const stop = onArtifactHistoryChange('w1', 'a1', stays)
    const leave = onArtifactHistoryChange('w1', 'a1', leaves)
    invalidateArtifactHistory('w1', 'a1')
    invalidateArtifactHistory('w1', 'a1')
    leave()
    await Promise.resolve()
    expect(stays).toHaveBeenCalledOnce()
    expect(leaves).not.toHaveBeenCalled()
    stop()
  })
})
