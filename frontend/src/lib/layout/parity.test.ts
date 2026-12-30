import type { JsonValue } from '@bufbuild/protobuf'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { fromJson } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { LayoutCommandSchema, LayoutEffectsSchema, LayoutStateSnapshotSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { projectLayoutCommand } from './reducer'
import { layoutStateFromSnapshot } from './state'

interface LayoutParityCase {
  name: string
  initial: JsonValue
  commands: JsonValue[]
  expectRejectedIndices?: number[]
  expectedEffects?: JsonValue[]
  expected: JsonValue
}

interface LayoutParityFile {
  cases: LayoutParityCase[]
}

const fixturePath = resolve(__dirname, '../../../../testdata/layout_command_parity.json')
const fixture = JSON.parse(readFileSync(fixturePath, 'utf8')) as LayoutParityFile

describe('layout command Go/TS parity', () => {
  for (const tc of fixture.cases) {
    it(`matches shared fixture: ${tc.name}`, () => {
      const initialSnap = fromJson(LayoutStateSnapshotSchema, tc.initial)
      let state = layoutStateFromSnapshot(initialSnap)
      const rejectedSet = new Set(tc.expectRejectedIndices ?? [])

      for (let i = 0; i < tc.commands.length; i++) {
        const cmd = fromJson(LayoutCommandSchema, tc.commands[i]!)
        const before = structuredClone(state)
        const { state: next, accepted, effects } = projectLayoutCommand(state, cmd)
        expect(accepted).toBe(!rejectedSet.has(i))
        expect(state, `command ${i} must preserve its input graph`).toEqual(before)
        const expected = tc.expectedEffects?.[i]
        if (tc.expectedEffects) {
          expect(tc.expectedEffects).toHaveLength(tc.commands.length)
          expect(effects).toEqual(expected == null ? undefined : fromJson(LayoutEffectsSchema, expected))
        }
        if (rejectedSet.has(i)) {
          expect(next, `command ${i} must be rejected (no-op)`).toBe(state)
        }
        else if (expected && Object.keys(expected).length === 0) {
          expect(next, `command ${i} must preserve the whole state`).toEqual(state)
        }
        else {
          expect(next, `command ${i} must apply`).not.toBe(state)
          if (expected)
            expect(next, `command ${i} must change the graph`).not.toEqual(state)
        }
        state = next
      }

      const expectedState = layoutStateFromSnapshot(fromJson(LayoutStateSnapshotSchema, tc.expected))
      expect({
        workspaces: state.workspaces,
        nodes: state.nodes,
        floatingWindows: state.floatingWindows,
        tabs: state.tabs,
      }).toEqual({
        workspaces: expectedState.workspaces,
        nodes: expectedState.nodes,
        floatingWindows: expectedState.floatingWindows,
        tabs: expectedState.tabs,
      })
    })
  }
})
