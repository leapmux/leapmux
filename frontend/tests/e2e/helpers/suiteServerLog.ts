import { readFileSync, statSync } from 'node:fs'

/** Return the current byte offset in the shared server log. */
export function markSuiteServerLog(path: string): number {
  return statSync(path).size
}

/** Read the shared server log from a prior byte offset. */
export function readSuiteServerLog(path: string, from: number): string {
  if (!Number.isSafeInteger(from) || from < 0)
    throw new RangeError('The server log mark must be a non-negative safe integer')
  const bytes = readFileSync(path)
  return bytes.subarray(Math.min(from, bytes.byteLength)).toString('utf8')
}

/** One JSON record of the server log, such as `{"level":"WARN","msg":"...","agent_id":"..."}`. */
export type SuiteServerLogRecord = Record<string, unknown>

/**
 * Parse every JSON line of a log segment, which the hub and the worker of the suite server write. A line that is not
 * a JSON object is skipped.
 */
export function suiteServerLogRecords(segment: string): SuiteServerLogRecord[] {
  return segment.split('\n').flatMap((line) => {
    if (!line.startsWith('{'))
      return []
    try {
      const record: unknown = JSON.parse(line)
      return typeof record === 'object' && record !== null && !Array.isArray(record)
        ? [record as SuiteServerLogRecord]
        : []
    }
    catch {
      return []
    }
  })
}
