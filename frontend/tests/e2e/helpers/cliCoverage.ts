/**
 * Mechanical audit proving every runnable CLI command exposed by
 * `leapmux commands --json` is exercised by at least one Playwright E2E spec
 * under `frontend/tests/e2e/`.
 */

import { execFileSync } from 'node:child_process'
import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import process from 'node:process'
import ts from 'typescript'

/** One command node emitted by `leapmux commands --json`. */
export interface CLICommandNode {
  path: string
  group?: boolean
  runs_without_subcommand?: boolean
}

/** How a command runner function receives the CLI command of a call. */
interface RunnerCall {
  /** The position of the argument-array literal that specifies the command among the arguments of the call. */
  argIndex: number
  /** The command path that the runner puts before that array, such as `browser` for `browserCLI`. */
  commandPrefix: readonly string[]
}

/**
 * The command runner functions, by name, whose argument-array literal specifies a CLI subcommand. A map, so a call
 * named like a property of every object, such as `toString`, finds no runner.
 */
const RUNNER_CALLS: ReadonlyMap<string, RunnerCall> = new Map(Object.entries({
  runCLI: { argIndex: 1, commandPrefix: [] },
  runCLIBinary: { argIndex: 1, commandPrefix: [] },
  runDevtoolsCLI: { argIndex: 1, commandPrefix: [] },
  runCLIText: { argIndex: 1, commandPrefix: [] },
  runCLILocal: { argIndex: 0, commandPrefix: [] },
  runCLILocalText: { argIndex: 0, commandPrefix: [] },
  spawnCLILive: { argIndex: 1, commandPrefix: [] },
  spawnTestProcess: { argIndex: 1, commandPrefix: [] },
  spawn: { argIndex: 1, commandPrefix: [] },
  browserCLI: {
    argIndex: 1,
    commandPrefix: ['browser'],
  },
  computerCLI: { argIndex: 1, commandPrefix: ['computer'] },
} satisfies Record<string, RunnerCall>))

/**
 * The tool-call builders, by name, whose argument at this position is a shell command line that a scripted agent runs.
 * Each `leapmux <command>` in that line runs inside the agent's tab, so it exercises the command as a runner call does.
 */
const SHELL_COMMAND_CALLS: ReadonlyMap<string, number> = new Map([
  ['bashToolCall', 2],
])

/** The stand-in for each substitution of a template literal. It holds no shell word, so it ends a command. */
const SUBSTITUTION = '\u0000'

/** The words of a shell command line that end the arguments of a command: operators, and redirections. */
const SHELL_COMMAND_END = /^(?:&&|\|\||[;|&<>()]|\d?>.*|<.*)$/

/** Root boolean flags that may precede a command path without consuming the following word. */
const LEADING_BOOLEAN_FLAGS = new Set(['--json', '-q', '--quiet'])

interface ShellWord {
  text: string
  operator: boolean
  quoted: boolean
}

/** Tokenize a shell command line with single/double quote and backslash awareness, splitting unquoted operators. */
function tokenizeShellLine(line: string): ShellWord[] {
  const words: ShellWord[] = []
  let current = ''
  let hasToken = false
  let quoted = false
  let quote: '\'' | '"' | null = null

  const flush = () => {
    if (hasToken) {
      words.push({ text: current, operator: false, quoted })
      current = ''
      hasToken = false
      quoted = false
    }
  }

  for (let i = 0; i < line.length; i++) {
    const ch = line[i]!
    if (quote !== null) {
      if (quote === '"' && ch === '\\' && i + 1 < line.length) {
        const next = line[i + 1]!
        if (next === '"' || next === '\\' || next === '$' || next === '`') {
          current += next
          i++
          continue
        }
      }
      if (ch === quote)
        quote = null
      else
        current += ch
      continue
    }

    if (ch === '\'' || ch === '"') {
      quote = ch
      hasToken = true
      quoted = true
      continue
    }
    if (ch === '\\' && i + 1 < line.length) {
      current += line[++i]!
      hasToken = true
      continue
    }
    if (/\s/.test(ch)) {
      flush()
      continue
    }
    if (ch === '$' && line[i + 1] === '(') {
      flush()
      words.push({ text: '$(', operator: true, quoted: false })
      i++
      continue
    }
    if ((ch === '&' && line[i + 1] === '&') || (ch === '|' && line[i + 1] === '|')) {
      flush()
      words.push({ text: ch + ch, operator: true, quoted: false })
      i++
      continue
    }
    if (ch === ';' || ch === '|' || ch === '&' || ch === '(' || ch === ')') {
      flush()
      words.push({ text: ch, operator: true, quoted: false })
      continue
    }
    current += ch
    hasToken = true
  }
  flush()
  return words
}

/**
 * Split a command line into the token sequences after each unquoted `leapmux` word, stopping at the first flag after
 * the command path starts so flag value arguments cannot be mistaken for subcommands. A sequence also ends at an
 * unquoted shell operator, at a redirection, or at `SUBSTITUTION`, the stand-in for a template substitution, whose
 * value the audit cannot know.
 */
export function leapmuxCommandsInShellLine(line: string): string[][] {
  const words = tokenizeShellLine(line)
  const commands: string[][] = []
  for (let index = 0; index < words.length; index++) {
    const word = words[index]!
    if (word.operator || word.quoted || word.text !== 'leapmux')
      continue
    const tokens: string[] = []
    for (let next = index + 1; next < words.length; next++) {
      const arg = words[next]!
      if (arg.operator || arg.text.includes(SUBSTITUTION))
        break
      if (!arg.quoted && SHELL_COMMAND_END.test(arg.text))
        break
      if (!arg.quoted && arg.text.startsWith('-')) {
        if (tokens.length === 0 && (LEADING_BOOLEAN_FLAGS.has(arg.text) || arg.text.includes('=')))
          continue
        break
      }
      tokens.push(arg.text)
    }
    commands.push(tokens)
  }
  return commands
}

/** The text of a string or template literal, with `SUBSTITUTION` in place of each substitution. */
function literalShellText(expr: ts.Expression): string | undefined {
  const inner = unwrapExpression(expr)
  if (ts.isStringLiteral(inner) || ts.isNoSubstitutionTemplateLiteral(inner))
    return inner.text
  if (ts.isTemplateExpression(inner)) {
    return [
      inner.head.text,
      ...inner.templateSpans.map(span => span.literal.text),
    ].join(` ${SUBSTITUTION} `)
  }
  return undefined
}

/** Test helpers that execute fixed CLI commands. */
const WRAPPER_COMMANDS = new Map<string, readonly string[]>([
  [
    'startControlEventStream',
    ['events'],
  ],
  [
    'cliAgentOpen',
    ['agent open'],
  ],
  [
    'setHubSetting',
    ['admin settings set'],
  ],
  [
    'mintInteractiveOAuthCLI',
    ['auth login'],
  ],
  // The installed agent calls these commands inside its scoped tool process.
  [
    'exerciseArtifactPublication',
    ['artifact publish', 'artifact revise', 'artifact get'],
  ],
  [
    'browserEval',
    ['browser eval'],
  ],
])

/**
 * Load all runnable command paths from `leapmux commands --json`.
 * The frontend test targets build the lightweight `.tmp/leapmux-commands` binary
 * (which skips embedding the frontend bundle) before the audit runs, falling back
 * to the root `leapmux` binary if present.
 */
export function loadRunnableCommands(repoRoot: string): string[] {
  const ext = process.platform === 'win32'
    ? '.exe'
    : ''
  const commandsBinary = join(repoRoot, '.tmp', `leapmux-commands${ext}`)
  const binary = existsSync(commandsBinary)
    ? commandsBinary
    : join(repoRoot, `leapmux${ext}`)
  const raw = execFileSync(binary, ['commands', '--json'], {
    encoding: 'utf8',
    maxBuffer: 10 * 1024 * 1024,
  })

  const parsed = JSON.parse(raw) as { data?: { commands?: CLICommandNode[] }, commands?: CLICommandNode[] }
  const nodes = parsed.data?.commands ?? parsed.commands ?? []
  return nodes
    .filter(n => !n.group || n.runs_without_subcommand)
    .map(n => n.path)
    .sort()
}

/** Recursively collect every `.spec.ts` file under `e2eDir`. */
export function listE2ESpecFiles(e2eDir: string): string[] {
  const out: string[] = []
  const walk = (dir: string) => {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      const full = join(dir, entry.name)
      if (entry.isDirectory())
        walk(full)
      else if (entry.isFile() && entry.name.endsWith('.spec.ts'))
        out.push(full)
    }
  }
  walk(e2eDir)
  return out.sort()
}

/** Unwrap `as const`, parentheses, and non-null assertions to reach the inner expression. */
function unwrapExpression(expr: ts.Expression): ts.Expression {
  let cur = expr
  while (true) {
    if (ts.isAsExpression(cur) || ts.isSatisfiesExpression(cur) || ts.isParenthesizedExpression(cur) || ts.isNonNullExpression(cur))
      cur = cur.expression
    else
      return cur
  }
}

/** Extract static string literal values from an expression (literal, array element, or bound symbol). */
function resolveStringValues(expr: ts.Expression, bindings: ReadonlyMap<string, readonly string[]>): string[] {
  const inner = unwrapExpression(expr)
  if (ts.isStringLiteral(inner) || ts.isNoSubstitutionTemplateLiteral(inner))
    return [inner.text]
  if (ts.isIdentifier(inner)) {
    const bound = bindings.get(inner.text)
    return bound
      ? [...bound]
      : []
  }
  return []
}

/**
 * Expand an array literal of CLI args into all possible concrete leading token sequences, each after `commandPrefix`,
 * the command path that the runner puts before the array.
 */
function expandArgTokenSequences(
  arrayExpr: ts.ArrayLiteralExpression,
  bindings: ReadonlyMap<string, readonly string[]>,
  commandPrefix: readonly string[],
): string[][] {
  let branches: Array<{ tokens: string[], stopped: boolean }> = [
    {
      tokens: [...commandPrefix],
      stopped: false,
    },
  ]
  for (const elem of arrayExpr.elements) {
    if (ts.isSpreadElement(elem))
      break
    const values = resolveStringValues(elem, bindings)
    if (values.length === 0)
      break
    const next: Array<{ tokens: string[], stopped: boolean }> = []
    for (const branch of branches) {
      if (branch.stopped) {
        next.push(branch)
        continue
      }
      for (const value of values) {
        // Stop collecting command path tokens once we hit a flag (`--foo`) after the command starts;
        // leading root boolean or inline-value flags (e.g. `--json`) before any command token are skipped.
        if (value.startsWith('-')) {
          if (branch.tokens.length === 0 && (LEADING_BOOLEAN_FLAGS.has(value) || value.includes('=')))
            next.push(branch)
          else
            next.push({ tokens: branch.tokens, stopped: true })
        }
        else {
          next.push({
            tokens: [...branch.tokens, value],
            stopped: false,
          })
        }
      }
    }
    branches = next
    // Command paths are at most 5 tokens deep (`daemon worker cross-worker-pins list`).
    if (branches.every(b => b.stopped || b.tokens.length >= 5))
      break
  }
  return branches.map(b => b.tokens)
}

/** Collect literal string values passed to each parameter of local functions in a source file. */
function collectLocalFunctionParamValues(sf: ts.SourceFile): Map<string, Map<string, Set<string>>> {
  const paramNamesByFn = new Map<string, string[]>()
  const valuesByFn = new Map<string, Map<string, Set<string>>>()

  const recordFn = (name: string, params: ts.NodeArray<ts.ParameterDeclaration>) => {
    const names = params.map(p => (ts.isIdentifier(p.name)
      ? p.name.text
      : ''))
    paramNamesByFn.set(name, names)
    valuesByFn.set(name, new Map())
  }

  const visitDecls = (node: ts.Node) => {
    if (ts.isFunctionDeclaration(node) && node.name) {
      recordFn(node.name.text, node.parameters)
    }
    else if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name) && node.initializer) {
      const init = unwrapExpression(node.initializer)
      if (ts.isArrowFunction(init) || ts.isFunctionExpression(init))
        recordFn(node.name.text, init.parameters)
    }
    ts.forEachChild(node, visitDecls)
  }
  visitDecls(sf)

  const visitCalls = (node: ts.Node) => {
    if (ts.isCallExpression(node) && ts.isIdentifier(node.expression)) {
      const fnName = node.expression.text
      const paramNames = paramNamesByFn.get(fnName)
      const paramMap = valuesByFn.get(fnName)
      if (paramNames && paramMap) {
        node.arguments.forEach((arg, idx) => {
          const pName = paramNames[idx]
          if (!pName)
            return
          const inner = unwrapExpression(arg)
          if (ts.isStringLiteral(inner) || ts.isNoSubstitutionTemplateLiteral(inner)) {
            let set = paramMap.get(pName)
            if (!set) {
              set = new Set()
              paramMap.set(pName, set)
            }
            set.add(inner.text)
          }
        })
      }
    }
    ts.forEachChild(node, visitCalls)
  }
  visitCalls(sf)

  return valuesByFn
}

/**
 * Extract all runnable command paths invoked inside one TypeScript E2E spec file.
 */
export function extractCoveredCommandsFromSource(
  sourceText: string,
  fileName: string,
  knownCommands: ReadonlySet<string>,
): Set<string> {
  const sf = ts.createSourceFile(fileName, sourceText, ts.ScriptTarget.Latest, true)
  const fnParamValues = collectLocalFunctionParamValues(sf)
  const covered = new Set<string>()

  const matchTokens = (tokens: readonly string[]) => {
    for (let len = tokens.length; len >= 1; len--) {
      const candidate = tokens.slice(0, len).join(' ')
      if (knownCommands.has(candidate)) {
        covered.add(candidate)
        return
      }
    }
  }

  const visit = (node: ts.Node, bindings: Map<string, readonly string[]>) => {
    // Enter a local function with all literal string values observed at its call sites.
    if ((ts.isFunctionDeclaration(node) && node.name) || (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name) && node.initializer && (ts.isArrowFunction(unwrapExpression(node.initializer)) || ts.isFunctionExpression(unwrapExpression(node.initializer))))) {
      const fnName = ts.isFunctionDeclaration(node)
        ? node.name!.text
        : (node.name as ts.Identifier).text
      const paramMap = fnParamValues.get(fnName)
      if (paramMap && paramMap.size > 0) {
        const nextBindings = new Map(bindings)
        for (const [param, vals] of paramMap)
          nextBindings.set(param, [...vals])
        ts.forEachChild(node, child => visit(child, nextBindings))
        return
      }
    }

    // Track `for (const v of ['a', 'b'] as const)` literal-array loop bindings.
    if (ts.isForOfStatement(node)) {
      const iterExpr = unwrapExpression(node.expression)
      if (ts.isArrayLiteralExpression(iterExpr) && ts.isVariableDeclarationList(node.initializer)) {
        const decl = node.initializer.declarations[0]
        if (decl && ts.isIdentifier(decl.name)) {
          const vals: string[] = []
          for (const elem of iterExpr.elements) {
            const inner = unwrapExpression(elem)
            if (ts.isStringLiteral(inner) || ts.isNoSubstitutionTemplateLiteral(inner))
              vals.push(inner.text)
          }
          if (vals.length > 0) {
            const nextBindings = new Map(bindings)
            nextBindings.set(decl.name.text, vals)
            visit(node.statement, nextBindings)
            return
          }
        }
      }
    }

    // Track local `const args = ['a', 'b', ...]` arrays so `runCLI(cli, args)` is resolved.
    if (ts.isBlock(node) || ts.isSourceFile(node)) {
      const localArrays = new Map<string, ts.ArrayLiteralExpression>()
      for (const stmt of node.statements) {
        if (ts.isVariableStatement(stmt)) {
          for (const decl of stmt.declarationList.declarations) {
            if (ts.isIdentifier(decl.name) && decl.initializer) {
              const init = unwrapExpression(decl.initializer)
              if (ts.isArrayLiteralExpression(init))
                localArrays.set(decl.name.text, init)
            }
          }
        }
      }
      if (localArrays.size > 0) {
        const scanStmt = (n: ts.Node) => {
          if (ts.isCallExpression(n) && ts.isIdentifier(n.expression)) {
            const runner = RUNNER_CALLS.get(n.expression.text)
            const argument = runner && n.arguments[runner.argIndex]
            if (runner && argument) {
              const arg = unwrapExpression(argument)
              if (ts.isIdentifier(arg)) {
                const arr = localArrays.get(arg.text)
                if (arr) {
                  for (const seq of expandArgTokenSequences(arr, bindings, runner.commandPrefix))
                    matchTokens(seq)
                }
              }
            }
          }
          ts.forEachChild(n, scanStmt)
        }
        scanStmt(node)
      }
    }

    if (ts.isCallExpression(node) && ts.isIdentifier(node.expression)) {
      const callee = node.expression.text
      for (const wrapped of WRAPPER_COMMANDS.get(callee) ?? []) {
        if (knownCommands.has(wrapped))
          covered.add(wrapped)
      }

      const shellIndex = SHELL_COMMAND_CALLS.get(callee)
      const shellArgument = shellIndex === undefined
        ? undefined
        : node.arguments[shellIndex]
      const shellLine = shellArgument && literalShellText(shellArgument)
      if (shellLine !== undefined) {
        for (const tokens of leapmuxCommandsInShellLine(shellLine))
          matchTokens(tokens)
      }

      const runner = RUNNER_CALLS.get(callee)
      const argument = runner && node.arguments[runner.argIndex]
      if (runner && argument) {
        const arg = unwrapExpression(argument)
        if (ts.isArrayLiteralExpression(arg)) {
          for (const seq of expandArgTokenSequences(arg, bindings, runner.commandPrefix))
            matchTokens(seq)
        }
      }
    }

    ts.forEachChild(node, child => visit(child, bindings))
  }

  visit(sf, new Map())
  return covered
}

/** Audit every E2E spec under `e2eDir` against all runnable commands. */
export function auditE2ECLICoverage(repoRoot: string, e2eDir: string): {
  runnableCommands: string[]
  covered: Map<string, string[]>
  uncovered: string[]
} {
  const runnableCommands = loadRunnableCommands(repoRoot)
  const knownSet = new Set(runnableCommands)
  const covered = new Map<string, string[]>()

  for (const specFile of listE2ESpecFiles(e2eDir)) {
    const source = readFileSync(specFile, 'utf8')
    const found = extractCoveredCommandsFromSource(source, specFile, knownSet)
    const rel = relative(e2eDir, specFile)
    for (const cmd of found) {
      const list = covered.get(cmd) ?? []
      list.push(rel)
      covered.set(cmd, list)
    }
  }

  const uncovered = runnableCommands.filter(cmd => !covered.has(cmd))
  return { runnableCommands, covered, uncovered }
}
