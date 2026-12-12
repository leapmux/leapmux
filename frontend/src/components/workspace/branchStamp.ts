// A local target is already qualified. A remote selection carries the
// expected local ref after the colon so a later refresh cannot change it.
export function resolveStampedBranch(selection: string): string {
  const destination = selection.slice(selection.indexOf(':') + 1)
  if (!destination.startsWith('refs/heads/'))
    throw new Error('The checkout selection has no local destination.')
  return destination.slice('refs/heads/'.length)
}
