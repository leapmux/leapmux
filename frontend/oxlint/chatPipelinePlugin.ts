import type { ESTree } from '@oxlint/plugins'
import { dirname, extname, resolve } from 'node:path'
import { definePlugin, defineRule } from '@oxlint/plugins'
import ts from 'typescript'
import { PROVIDER_WIRE_TOKENS, wireTokenSources } from './providerWireTokens.ts'
import { typedFile } from './typeProgram.ts'

const frontendRoot = resolve(import.meta.dirname, '..')

function moduleText(node: ESTree.Node | null | undefined): string | null {
  return node?.type === 'Literal' && typeof node.value === 'string'
    ? node.value
    : null
}

function canonicalModule(filename: string, specifier: string): string {
  const path = specifier.startsWith('~/')
    ? resolve(frontendRoot, 'src', specifier.slice(2))
    : specifier.startsWith('.')
      ? resolve(dirname(filename), specifier)
      : specifier
  const extension = extname(path)
  return extension === '.ts' || extension === '.tsx' || extension === '.js' || extension === '.jsx'
    ? path.slice(0, -extension.length)
    : path
}

/**
 * The diff modules that the model may import: pure TypeScript that draws nothing and
 * holds no state. `canonicalModule` strips the `.ts` extension, so the `$` anchor also
 * matches a specifier that spells it.
 */
const MODEL_DIFF_MODULES = /\/components\/chat\/diff\/(?:diffBuilder|diffTypes|unifiedDiffParser)$/

function pipelineImportIsForbidden(filename: string, specifier: string): boolean {
  const normalizedFilename = filename.replaceAll('\\', '/')
  if (specifier === 'lucide-solid' || specifier.startsWith('lucide-solid/'))
    return normalizedFilename.includes('/components/chat/model/')
  if (/\.(?:css|css\.ts|tsx)$/.test(specifier))
    return normalizedFilename.includes('/components/chat/model/')
  const canonical = canonicalModule(filename, specifier).replaceAll('\\', '/')
  if (normalizedFilename.includes('/components/chat/providers/'))
    return canonical.includes('/components/chat/results/')
  if (normalizedFilename.includes('/components/chat/results/'))
    return canonical.includes('/components/chat/providers/')
  if (!normalizedFilename.includes('/components/chat/model/'))
    return false
  if (canonical.includes('/stores/'))
    return true
  if (/\/components\/chat\/(?:providers|results|controls)(?:\/|$)/.test(canonical))
    return true
  return canonical.includes('/components/')
    && !canonical.includes('/components/chat/model/')
    && !MODEL_DIFF_MODULES.test(canonical)
}

const layerImports = defineRule({
  meta: {
    type: 'problem',
    docs: { description: 'Keep the chat model independent from upper layers.' },
    schema: [],
    messages: { forbiddenImport: 'This import crosses the chat pipeline layer boundary: {{specifier}}.' },
  },
  create(context) {
    const filename = context.filename.replaceAll('\\', '/')
    const pipelineLayer = /\/components\/chat\/(?:model|providers|results)\//.test(filename)
    if (!pipelineLayer)
      return {}
    const check = (node: ESTree.Node, source: ESTree.Node | null | undefined) => {
      const specifier = moduleText(source)
      if (specifier !== null && pipelineImportIsForbidden(filename, specifier)) {
        context.report({
          node,
          messageId: 'forbiddenImport',
          data: { specifier },
        })
      }
    }
    return {
      ImportDeclaration: node => check(node, node.source),
      ExportNamedDeclaration: node => check(node, node.source),
      ExportAllDeclaration: node => check(node, node.source),
      ImportExpression(node) {
        if (moduleText(node.source) === null) {
          context.report({
            node,
            messageId: 'forbiddenImport',
            data: { specifier: '<computed>' },
          })
        }
        else {
          check(node, node.source)
        }
      },
      TSImportType: node => check(node, node.source),
      TSImportEqualsDeclaration(node) {
        if (node.moduleReference.type === 'TSExternalModuleReference')
          check(node, node.moduleReference.expression)
      },
      CallExpression(node) {
        if (node.callee.type !== 'Identifier' || node.callee.name !== 'require')
          return
        const source = node.arguments[0]?.type === 'SpreadElement'
          ? null
          : node.arguments[0]
        if (moduleText(source) === null) {
          context.report({
            node,
            messageId: 'forbiddenImport',
            data: { specifier: '<computed>' },
          })
        }
        else {
          check(node, source)
        }
      },
    }
  },
})

function typeContainsName(checker: ts.TypeChecker, type: ts.Type, pattern: RegExp, seen = new Set<ts.Type>()): boolean {
  if (seen.has(type))
    return false
  seen.add(type)
  if (pattern.test(checker.typeToString(type)) || pattern.test(type.aliasSymbol?.getName() ?? '') || pattern.test(type.getSymbol()?.getName() ?? ''))
    return true
  if (type.isUnionOrIntersection() && type.types.some(member => typeContainsName(checker, member, pattern, seen)))
    return true
  const references = type as ts.TypeReference
  return [
    ...(type.aliasTypeArguments ?? []),
    ...(references.typeArguments ?? []),
  ]
    .some(member => typeContainsName(checker, member, pattern, seen))
}

const noProviderDecision = defineRule({
  meta: {
    type: 'problem',
    docs: { description: 'Route provider decisions through provider plugins.' },
    schema: [],
    messages: {
      providerDecision: 'Shared code must not decide by AgentProvider. Move this decision into a provider module.',
      wireToken: '"{{token}}" identifies a frame of {{sources}}. Shared code must not decide by it. Move this decision into the provider module that owns it.',
    },
  },
  create(context) {
    const filename = context.filename.replaceAll('\\', '/')
    if (!filename.includes('/components/chat/') || filename.includes('/components/chat/providers/'))
      return {}
    const { checker, nodeOf } = typedFile(context.filename, context.sourceCode.text)
    const isProvider = (node: ESTree.Node): boolean => {
      const tsNode = nodeOf(node)
      return typeContainsName(checker, checker.getTypeAtLocation(tsNode), /(?:^|\.)AgentProvider(?:$|\.)/)
        || /\bAgentProvider\b/.test(context.sourceCode.getText(node))
    }
    const isProviderMember = (node: ESTree.Node): boolean => {
      if (/\bAgentProvider\s*\./.test(context.sourceCode.getText(node)))
        return true
      const type = checker.getTypeAtLocation(nodeOf(node))
      return /^(?:\w+\.)*AgentProvider\.[A-Z0-9_]+$/.test(checker.typeToString(type))
    }
    const report = (node: ESTree.Node) => context.report({ node, messageId: 'providerDecision' })
    const isWireToken = (text: string): boolean => wireTokenSources(PROVIDER_WIRE_TOKENS, text).length > 0
    const reportWireToken = (node: ESTree.Node, token: string): void => {
      const sources = wireTokenSources(PROVIDER_WIRE_TOKENS, token)
      if (sources.length > 0) {
        context.report({
          node,
          messageId: 'wireToken',
          data: {
            token,
            sources: sources.join(', '),
          },
        })
      }
    }
    const tsIsProvider = (node: ts.Node): boolean =>
      typeContainsName(checker, checker.getTypeAtLocation(node), /(?:^|\.)AgentProvider(?:$|\.)/)
      || /\bAgentProvider\b/.test(node.getText())
    const tsIsProviderMember = (node: ts.Node): boolean => {
      if (/\bAgentProvider\s*\./.test(node.getText()))
        return true
      return /^(?:\w+\.)*AgentProvider\.[A-Z0-9_]+$/.test(checker.typeToString(checker.getTypeAtLocation(node)))
    }
    const declarationMakesProviderDecision = (declaration: ts.Declaration): boolean => {
      let decision = false
      const visit = (node: ts.Node): void => {
        if (decision)
          return
        if (ts.isBinaryExpression(node)
          && [
            ts.SyntaxKind.EqualsEqualsToken,
            ts.SyntaxKind.EqualsEqualsEqualsToken,
            ts.SyntaxKind.ExclamationEqualsToken,
            ts.SyntaxKind.ExclamationEqualsEqualsToken,
          ].includes(node.operatorToken.kind)
          && (tsIsProvider(node.left) || tsIsProvider(node.right))
          && (tsIsProviderMember(node.left) || tsIsProviderMember(node.right))) {
          decision = true
          return
        }
        if (ts.isSwitchStatement(node) && tsIsProvider(node.expression)) {
          decision = true
          return
        }
        if (ts.isElementAccessExpression(node) && node.argumentExpression !== undefined && tsIsProvider(node.argumentExpression)) {
          decision = true
          return
        }
        if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
          const method = node.expression.name.text
          if ((method === 'get' || method === 'has' || method === 'includes')
            && (tsIsProvider(node.expression.expression) || node.arguments.some(tsIsProvider))) {
            decision = true
            return
          }
        }
        if ((ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) && isWireToken(node.text)) {
          decision = true
          return
        }
        ts.forEachChild(node, visit)
      }
      visit(declaration)
      return decision
    }
    // A node, not only an expression: the map gives a keyword token for some callees,
    // and a keyword has no symbol.
    const symbolAtExpression = (node: ts.Node): ts.Symbol | undefined => {
      let current: ts.Node = node
      while (ts.isParenthesizedExpression(current) || ts.isAsExpression(current) || ts.isTypeAssertionExpression(current) || ts.isNonNullExpression(current) || ts.isSatisfiesExpression(current))
        current = current.expression
      const symbolNode = ts.isPropertyAccessExpression(current)
        ? current.name
        : current
      return checker.getSymbolAtLocation(symbolNode)
    }
    const symbolMakesProviderDecision = (initial: ts.Symbol | undefined, seen = new Set<ts.Symbol>()): boolean => {
      if (initial === undefined)
        return false
      const symbol = (initial.flags & ts.SymbolFlags.Alias) !== 0
        ? checker.getAliasedSymbol(initial)
        : initial
      if (seen.has(symbol))
        return false
      seen.add(symbol)
      if (symbol.declarations?.some(declarationMakesProviderDecision))
        return true
      for (const declaration of symbol.declarations ?? []) {
        if (ts.isVariableDeclaration(declaration) && declaration.initializer !== undefined
          && symbolMakesProviderDecision(symbolAtExpression(declaration.initializer), seen)) {
          return true
        }
      }
      return false
    }
    const helperMakesProviderDecision = (node: ESTree.CallExpression): boolean => {
      const tsCall = nodeOf(node)
      if ((checker.getTypeAtLocation(tsCall).flags & ts.TypeFlags.BooleanLike) === 0)
        return false
      const tsCallee = nodeOf(node.callee)
      return symbolMakesProviderDecision(symbolAtExpression(tsCallee))
    }
    return {
      BinaryExpression(node) {
        if (['==', '===', '!=', '!=='].includes(node.operator)
          && (isProvider(node.left) || isProvider(node.right))
          && (isProviderMember(node.left) || isProviderMember(node.right))) {
          report(node)
        }
      },
      SwitchStatement(node) {
        if (isProvider(node.discriminant))
          report(node)
      },
      CallExpression(node) {
        if (helperMakesProviderDecision(node)) {
          report(node)
          return
        }
        if (node.callee.type !== 'MemberExpression' || node.callee.computed)
          return
        const method = node.callee.property.type === 'Identifier'
          ? node.callee.property.name
          : ''
        if ((method === 'get' || method === 'has' || method === 'includes')
          && (isProvider(node.callee.object) || node.arguments.some(argument => argument.type !== 'SpreadElement' && isProvider(argument)))) {
          report(node)
        }
      },
      MemberExpression(node) {
        if (node.computed && isProvider(node.property))
          report(node)
      },
      Property(node) {
        if (node.computed && isProvider(node.key))
          report(node)
      },
      Literal(node) {
        if (typeof node.value === 'string')
          reportWireToken(node, node.value)
      },
      TemplateElement(node) {
        // `cooked` is null for a tagged template with an invalid escape.
        if (node.value.cooked !== null)
          reportWireToken(node, node.value.cooked)
      },
    }
  },
})

/**
 * The types that only a checked builder may make.
 *
 * `ToolCallBase` stands for an alias of `ToolCall`. That type is conditional, so an alias of
 * it keeps no trace of its name, and each member of the union still states its base.
 */
const FORBIDDEN_ASSERTION = /\b(?:ResolvedMessageContent|ToolCall(?:Base|Variant|Spec(?:Variant)?|ResultBase)?|ToolRequestByKind|ToolResultByKind|ToolResult|ParsedCall|ResolvedCall)\b/

const noForbiddenAssertion = defineRule({
  meta: {
    type: 'problem',
    docs: { description: 'Prevent assertions from manufacturing resolved or correlated chat types.' },
    schema: [],
    messages: { forbiddenAssertion: 'This assertion manufactures a resolved-message or correlated tool-call type.' },
  },
  create(context) {
    const filename = context.filename.replaceAll('\\', '/')
    if (filename.endsWith('/components/chat/model/createToolCall.ts') || filename.endsWith('/components/chat/providers/registry.ts'))
      return {}
    // Only the chat tree pays for types. Elsewhere the text of the assertion decides.
    const types = filename.includes('/src/components/chat/')
      ? typedFile(context.filename, context.sourceCode.text)
      : undefined
    const check = (node: ESTree.TSAsExpression | ESTree.TSTypeAssertion) => {
      // A const assertion preserves literal types and cannot assert a correlated model type.
      // Its inferred object text can contain a native property called ToolResult.
      const annotation = node.typeAnnotation
      if (annotation.type === 'TSTypeReference'
        && annotation.typeName.type === 'Identifier'
        && annotation.typeName.name === 'const') {
        return
      }
      if (FORBIDDEN_ASSERTION.test(context.sourceCode.getText(node.typeAnnotation))) {
        context.report({ node, messageId: 'forbiddenAssertion' })
        return
      }
      if (types !== undefined) {
        const type = types.checker.getTypeFromTypeNode(types.typeNodeOf(node.typeAnnotation))
        if (typeContainsName(types.checker, type, FORBIDDEN_ASSERTION))
          context.report({ node, messageId: 'forbiddenAssertion' })
      }
    }
    return { TSAsExpression: check, TSTypeAssertion: check }
  },
})

const pluginRegistrationOnly = defineRule({
  meta: {
    type: 'problem',
    docs: { description: 'Keep provider registration modules registration-only.' },
    schema: [],
    messages: { inlineHook: 'Import the {{hook}} hook from a job-specific provider module.' },
  },
  create(context) {
    const filename = context.filename.replaceAll('\\', '/')
    const registrationFile = /\/components\/chat\/providers\/[^/]+\/(?:plugin|register[A-Za-z0-9]*Provider)\.ts$/.test(filename)
    if (!registrationFile)
      return {}
    const { checker, nodeOf } = typedFile(context.filename, context.sourceCode.text)
    const importedBindings = new Set<string>()
    const registrationParameters = new Set<string>()
    for (const statement of context.sourceCode.ast.body) {
      if (statement.type === 'ImportDeclaration') {
        for (const specifier of statement.specifiers)
          importedBindings.add(specifier.local.name)
      }
      const declaration = statement.type === 'ExportNamedDeclaration'
        ? statement.declaration
        : statement
      if (declaration?.type === 'FunctionDeclaration' && declaration.id?.name.startsWith('register')) {
        for (const parameter of declaration.params) {
          if (parameter.type === 'Identifier')
            registrationParameters.add(parameter.name)
        }
      }
    }
    const isCallable = (node: ESTree.Node): boolean => {
      const tsNode = nodeOf(node)
      return checker.getTypeAtLocation(tsNode).getCallSignatures().length > 0
    }
    const arrivesFromApprovedSource = (node: ESTree.Node): boolean => {
      if (node.type === 'Identifier')
        return importedBindings.has(node.name) || registrationParameters.has(node.name)
      if (node.type === 'CallExpression') {
        return arrivesFromApprovedSource(node.callee)
          && node.arguments.every(argument => argument.type !== 'SpreadElement'
            && (!isCallable(argument) || arrivesFromApprovedSource(argument)))
      }
      if (node.type === 'LogicalExpression')
        return arrivesFromApprovedSource(node.left) && arrivesFromApprovedSource(node.right)
      if (node.type === 'ConditionalExpression')
        return arrivesFromApprovedSource(node.consequent) && arrivesFromApprovedSource(node.alternate)
      if (node.type === 'TSAsExpression' || node.type === 'TSTypeAssertion' || node.type === 'TSNonNullExpression')
        return arrivesFromApprovedSource(node.expression)
      if (node.type === 'ChainExpression')
        return arrivesFromApprovedSource(node.expression)
      if (node.type === 'MemberExpression') {
        let object: ESTree.Expression = node.object
        while (object.type === 'MemberExpression')
          object = object.object
        return object.type === 'Identifier'
          && (importedBindings.has(object.name) || registrationParameters.has(object.name))
      }
      return false
    }
    const checkHook = (node: ESTree.Node, key: string, value: ESTree.Node): void => {
      if (isCallable(value) && !arrivesFromApprovedSource(value)) {
        context.report({
          node,
          messageId: 'inlineHook',
          data: { hook: key },
        })
      }
    }
    return {
      Property(node) {
        const key = node.key.type === 'Identifier'
          ? node.key.name
          : node.key.type === 'Literal' && typeof node.key.value === 'string'
            ? node.key.value
            : ''
        checkHook(node.value, key, node.value)
      },
      PropertyDefinition(node) {
        const key = node.key.type === 'Identifier'
          ? node.key.name
          : ''
        if (node.value !== null)
          checkHook(node.value, key, node.value)
      },
    }
  },
})

export default definePlugin({
  meta: { name: 'chat-pipeline' },
  rules: {
    'layer-imports': layerImports,
    'no-provider-decision': noProviderDecision,
    'no-forbidden-assertion': noForbiddenAssertion,
    'plugin-registration-only': pluginRegistrationOnly,
  },
})
