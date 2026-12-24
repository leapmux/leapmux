import type { ESTree } from '@oxlint/plugins'
import { dirname } from 'node:path'
import ts from 'typescript'

/**
 * The type information that the `chat-pipeline` rules read.
 *
 * oxlint gives a JavaScript plugin the syntax tree and no types, so this module builds
 * the TypeScript program itself. It builds one program for a whole run, at the first
 * file that asks for types. A run that lints no such file never pays for it.
 */

/** The tree whose files the typed rules read. Only these files are roots of the program. */
const TYPED_TREE = /\/src\/components\/chat\//
const TEST_FILE = /\.test\.tsx?$/

/** One linted file, with the types of its nodes. */
export interface TypedFile {
  readonly checker: ts.TypeChecker
  /** The TypeScript node of an expression or a property. */
  readonly nodeOf: (node: ESTree.Node) => ts.Node
  /** The TypeScript node of a type annotation. */
  readonly typeNodeOf: (node: ESTree.Node) => ts.TypeNode
}

/** The nodes of one source file, by their position. */
interface NodeIndex {
  /** The innermost node of each range. */
  readonly nodes: ReadonlyMap<number, ts.Node>
  /** The outermost type node of each range. */
  readonly typeNodes: ReadonlyMap<number, ts.TypeNode>
}

/** No source file reaches 2 ** 26 characters, so one number holds both ends of a range. */
const RANGE_BASE = 2 ** 26

function rangeKey(start: number, end: number): number {
  return start * RANGE_BASE + end
}

function indexNodes(sourceFile: ts.SourceFile): NodeIndex {
  const nodes = new Map<number, ts.Node>()
  const typeNodes = new Map<number, ts.TypeNode>()
  const visit = (node: ts.Node): void => {
    const key = rangeKey(node.getStart(sourceFile), node.end)
    // A child overwrites its parent. `foo()` without a semicolon is an expression
    // statement and a call with one range, and only the call has a type.
    nodes.set(key, node)
    // The parent wins here. `ToolCall` is a type reference and an identifier with one
    // range, and only the reference is a type node.
    if (ts.isTypeNode(node) && !typeNodes.has(key))
      typeNodes.set(key, node)
    ts.forEachChild(node, visit)
  }
  ts.forEachChild(sourceFile, visit)
  return { nodes, typeNodes }
}

/**
 * The node whose range TypeScript also uses. The value of `{ hook() {} }` is a function
 * that starts at its parenthesis in ESTree, and TypeScript has only the whole method.
 */
function rangedNode(node: ESTree.Node): ESTree.Node {
  return node.type === 'FunctionExpression' && node.parent.type === 'Property' && (node.parent.method || node.parent.kind !== 'init')
    ? node.parent
    : node
}

/** The TypeScript program of one `tsconfig.json`. */
class TypeProgram {
  private readonly configPath: string
  private readonly parsed: ts.ParsedCommandLine
  private readonly host: ts.CompilerHost
  /** Each parsed file, so that a new program parses only the files that changed. */
  private readonly sourceFiles = new Map<string, ts.SourceFile>()
  /** Linted text that differs from the disk, as an editor sends it before a save. */
  private readonly unsaved = new Map<string, string>()
  private readonly indexes = new WeakMap<ts.SourceFile, NodeIndex>()
  private program: ts.Program

  constructor(configPath: string) {
    this.configPath = configPath
    const parsed = ts.getParsedCommandLineOfConfigFile(configPath, { incremental: false }, {
      ...ts.sys,
      onUnRecoverableConfigFileDiagnostic: (diagnostic) => {
        throw new Error(ts.flattenDiagnosticMessageText(diagnostic.messageText, '\n'))
      },
    })
    if (parsed === undefined)
      throw new Error(`Cannot read the TypeScript project ${configPath}.`)
    this.parsed = parsed
    this.host = ts.createCompilerHost(parsed.options)
    this.host.getSourceFile = (fileName, languageVersionOrOptions) => {
      const text = this.unsaved.get(fileName) ?? ts.sys.readFile(fileName)
      if (text === undefined)
        return undefined
      const known = this.sourceFiles.get(fileName)
      if (known?.text === text)
        return known
      const sourceFile = ts.createSourceFile(fileName, text, languageVersionOrOptions)
      this.sourceFiles.set(fileName, sourceFile)
      return sourceFile
    }
    this.program = this.build()
  }

  private build(): ts.Program {
    return ts.createProgram({
      rootNames: this.parsed.fileNames.filter(file =>
        file.endsWith('.d.ts') || (TYPED_TREE.test(file) && !TEST_FILE.test(file))),
      options: this.parsed.options,
      host: this.host,
      oldProgram: this.program,
    })
  }

  file(filename: string, text: string): TypedFile {
    let sourceFile = this.program.getSourceFile(filename)
    if (sourceFile !== undefined && sourceFile.text !== text) {
      this.unsaved.set(sourceFile.fileName, text)
      this.program = this.build()
      sourceFile = this.program.getSourceFile(filename)
    }
    // Silence here would pass a file that the rules never checked.
    if (sourceFile === undefined)
      throw new Error(`${filename} is not part of the TypeScript project ${this.configPath}, so its types are unknown.`)
    let index = this.indexes.get(sourceFile)
    if (index === undefined) {
      index = indexNodes(sourceFile)
      this.indexes.set(sourceFile, index)
    }
    const { nodes, typeNodes } = index
    const found = <T extends ts.Node>(map: ReadonlyMap<number, T>, node: ESTree.Node): T => {
      const { range: [start, end], type } = rangedNode(node)
      const match = map.get(rangeKey(start, end))
      if (match === undefined)
        throw new Error(`TypeScript has no node for the ${type} at ${filename}:${start}-${end}.`)
      return match
    }
    return {
      checker: this.program.getTypeChecker(),
      nodeOf: node => found(nodes, node),
      typeNodeOf: node => found(typeNodes, node),
    }
  }
}

const programs = new Map<string, TypeProgram>()

/** The types of one linted file. `text` is the text that the linter read. */
export function typedFile(filename: string, text: string): TypedFile {
  const path = filename.replaceAll('\\', '/')
  const configPath = ts.findConfigFile(dirname(path), ts.sys.fileExists)
  if (configPath === undefined)
    throw new Error(`No tsconfig.json covers ${filename}.`)
  let program = programs.get(configPath)
  if (program === undefined) {
    program = new TypeProgram(configPath)
    programs.set(configPath, program)
  }
  return program.file(path, text)
}
