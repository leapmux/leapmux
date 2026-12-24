import type { ESTree } from '@oxlint/plugins'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { typedFile } from './typeProgram'

const SOURCE = 'export const count = 1\nexport const text = String(count)\n'

let root: string
let file: string

beforeEach(() => {
  root = mkdtempSync(join(tmpdir(), 'lint-types-'))
  mkdirSync(join(root, 'src/components/chat'), { recursive: true })
  writeFileSync(join(root, 'tsconfig.json'), JSON.stringify({ compilerOptions: { strict: true, types: [], noEmit: true }, include: ['src'] }))
  file = join(root, 'src/components/chat/probe.ts')
  writeFileSync(file, SOURCE)
})

afterEach(() => rmSync(root, { recursive: true, force: true }))

/** The part of an ESTree node that the lookup reads, for the last occurrence of `fragment`. */
function nodeAt(text: string, fragment: string, type = 'Identifier'): ESTree.Node {
  const start = text.lastIndexOf(fragment)
  return { type, range: [start, start + fragment.length] } as unknown as ESTree.Node
}

function typeTextAt(text: string, fragment: string, type?: string): string {
  const { checker, nodeOf } = typedFile(file, text)
  return checker.typeToString(checker.getTypeAtLocation(nodeOf(nodeAt(text, fragment, type))))
}

describe('typedFile', () => {
  it('gives the type of the expression at the range of a node', () => {
    expect(typeTextAt(SOURCE, 'String(count)', 'CallExpression')).toBe('string')
  })

  it('gives the call and not the statement, which can share one range', () => {
    const text = 'declare function make(): number\nmake()\n'
    expect(typeTextAt(text, 'make()', 'CallExpression')).toBe('number')
  })

  it('reads the text of the linter when an editor has not saved the file', () => {
    expect(typeTextAt(SOURCE, 'count')).toBe('1')
    const edited = SOURCE.replace('= 1', '= true')
    expect(typeTextAt(edited, 'count')).toBe('true')
    // The next lint can see the saved text again.
    expect(typeTextAt(SOURCE, 'count')).toBe('1')
  })

  it('gives the outermost type node of a range', () => {
    const text = 'interface Row { id: string }\nexport const row = {} as Row\n'
    const { checker, typeNodeOf } = typedFile(file, text)
    const type = checker.getTypeFromTypeNode(typeNodeOf(nodeAt(text, 'Row', 'TSTypeReference')))
    expect(checker.typeToString(type)).toBe('Row')
  })

  // Silence in one of these cases would pass a file that no rule checked.
  it('throws for a file outside the project', () => {
    const outside = join(root, 'other.ts')
    writeFileSync(outside, SOURCE)
    expect(() => typedFile(outside, SOURCE)).toThrow('is not part of the TypeScript project')
  })

  it('throws for a range that no TypeScript node has', () => {
    const { nodeOf } = typedFile(file, SOURCE)
    expect(() => nodeOf({ type: 'Identifier', range: [1, 3] } as unknown as ESTree.Node)).toThrow('TypeScript has no node for the Identifier')
  })
})
