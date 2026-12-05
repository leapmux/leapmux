export async function mapWithConcurrency<T, R>(items: readonly T[], maximum: number, visit: (item: T) => Promise<R>): Promise<R[]> {
  if (!Number.isSafeInteger(maximum) || maximum < 1)
    throw new RangeError('Request concurrency must be a positive integer.')
  const results: R[] = []
  const entries = items.entries()
  await Promise.all(Array.from({
    length: Math.min(maximum, items.length),
  }, async () => {
    // Each worker claims a result slot before awaiting its request.
    for (const [index, item] of entries)
      results[index] = await visit(item)
  }))
  return results
}
