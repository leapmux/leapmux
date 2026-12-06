import type { ArtifactReportTable } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { create } from '@bufbuild/protobuf'
import {
  MAX_ARTIFACT_DELIMITED_CELLS,
  MAX_ARTIFACT_DELIMITED_COLUMNS,
  MAX_ARTIFACT_MARKUP_BYTES,
  MAX_ARTIFACT_ROWS,
} from '~/generated/contracts/artifacts'
import { ArtifactReportTableSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'

const encoder = new TextEncoder()

/**
 * Parse RFC 4180 CSV or TSV source locally into an `ArtifactReportTable` so
 * fenced delimited blocks render immediately inline without requiring a Worker
 * save round-trip. Matches `backend/internal/worker/artifact/delimited.go`
 * record, quoting, and contract capacity rules.
 */
export function parseDelimitedTable(kind: 'csv' | 'tsv', raw: string): ArtifactReportTable | undefined {
  if (raw.length === 0 || encoder.encode(raw).byteLength > MAX_ARTIFACT_MARKUP_BYTES)
    return undefined
  const text = raw.startsWith('\uFEFF')
    ? raw.slice(1)
    : raw
  const delimiter = kind === 'tsv'
    ? '\t'
    : ','

  const records: string[][] = []
  let index = 0
  const length = text.length

  while (index < length) {
    // Skip empty lines (matching Go's encoding/csv reader behavior).
    if (text[index] === '\n') {
      index += 1
      continue
    }
    if (text[index] === '\r' && text[index + 1] === '\n') {
      index += 2
      continue
    }

    const fields: string[] = []
    for (;;) {
      let value = ''
      if (index < length && text[index] === '"') {
        index += 1
        let closed = false
        while (index < length) {
          const ch = text[index]!
          if (ch === '"') {
            if (text[index + 1] === '"') {
              value += '"'
              index += 2
            }
            else {
              index += 1
              closed = true
              break
            }
          }
          else if (ch === '\r' && text[index + 1] === '\n') {
            value += '\n'
            index += 2
          }
          else {
            value += ch
            index += 1
          }
        }
        if (!closed)
          return undefined
        if (index < length && text[index] !== delimiter && text[index] !== '\n' && !(text[index] === '\r' && text[index + 1] === '\n'))
          return undefined
      }
      else {
        const start = index
        while (index < length) {
          const ch = text[index]!
          if (ch === '"')
            return undefined
          if (ch === delimiter || ch === '\n' || (ch === '\r' && text[index + 1] === '\n'))
            break
          index += 1
        }
        value = text.slice(start, index)
      }

      fields.push(value)
      if (records.length === 0 && fields.length > MAX_ARTIFACT_DELIMITED_COLUMNS)
        return undefined

      if (index < length && text[index] === delimiter) {
        index += 1
        continue
      }
      if (index < length && text[index] === '\r' && text[index + 1] === '\n')
        index += 2
      else if (index < length && text[index] === '\n')
        index += 1
      break
    }

    if (records.length > 0) {
      if (fields.length !== records[0]!.length)
        return undefined
      if (records.length > MAX_ARTIFACT_ROWS)
        return undefined
      if (records.length * fields.length > MAX_ARTIFACT_DELIMITED_CELLS)
        return undefined
    }
    records.push(fields)
  }

  const header = records[0]
  if (header === undefined || header.length === 0)
    return undefined

  return create(ArtifactReportTableSchema, {
    id: 'data',
    title: 'Data',
    columns: header.map((label, colIndex) => ({
      id: `col-${colIndex + 1}`,
      label,
    })),
    rows: records.slice(1).map((cells, rowIndex) => ({
      id: `row-${rowIndex + 1}`,
      cells: cells.map(cell => ({
        value: { case: 'text' as const, value: cell },
      })),
    })),
  })
}
