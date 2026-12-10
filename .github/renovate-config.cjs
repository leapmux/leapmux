const fs = require('node:fs')
const path = require('node:path')
const process = require('node:process')
const { GO_TOOL_MODULES } = require('../scripts/go-tools.mjs')
const { configureDetailsCapture } = require('../scripts/renovate-pr-details.mjs')

// Renovate's loader and config-validator.js both call an exported function and await its result.
module.exports = async () => {
  const trusted = process.env.RENOVATE_TRUSTED_ROOT
  if (!trusted || !path.isAbsolute(trusted))
    throw new Error('RENOVATE_TRUSTED_ROOT must identify the trusted main checkout.')
  // Self-hosted `extends` resolves after global package rules and can replace their groups.
  const { extends: globalExtends, ...config } = JSON.parse(fs.readFileSync(path.join(trusted, 'renovate.json'), 'utf8'))
  const prepared = JSON.parse(fs.readFileSync(path.join(trusted, '.tmp/renovate-prepared.json'), 'utf8'))
  const command = `bun ${JSON.stringify(path.join(trusted, 'scripts/renovate-post-upgrade.mjs'))}`
  const { prHeader, prBodyTemplate } = configureDetailsCapture(trusted, config.prBodyTemplate)
  // run-renovate.mjs writes the bun and cargo shims, which hold resolution to the release
  // age, and gives their directory in LEAPMUX_TOOL_SHIMS. A run that it did not start, such
  // as the configuration validator, runs no tool through them. The dependency-age
  // job checks the lockfiles of every pull request either way.
  const shims = process.env.LEAPMUX_TOOL_SHIMS
  if (shims !== undefined && (!path.isAbsolute(shims) || ['bun', 'cargo'].some(tool => !fs.existsSync(path.join(shims, tool)))))
    throw new Error(`LEAPMUX_TOOL_SHIMS must give a directory that holds the bun and cargo shims: ${shims}`)
  const { configureSkippedDependencies } = await import('../scripts/renovate-dashboard.mjs')
  const { chromeForTestingRegistryUrl } = await import('../scripts/renovate-chrome-for-testing.mjs')
  const chromePort = process.env.LEAPMUX_RENOVATE_CHROME_PORT
  // The trusted runner serves the prepared release outside Renovate's worktree.
  // Renovate only permits a file:// registry inside that worktree.
  const chromeRegistry = prepared.chromeForTesting && chromePort !== undefined
    ? chromeForTestingRegistryUrl(chromePort)
    : null
  const { footer } = await configureSkippedDependencies({ policy: config, alerts: prepared.alerts ?? [] })
  return {
    platform: 'github',
    repositories: process.env.RENOVATE_PLATFORM === 'local'
      ? []
      : ['leapmux/leapmux'],
    autodiscover: false,
    onboarding: false,
    requireConfig: 'ignored',
    binarySource: 'global',
    allowScripts: false,
    allowPlugins: false,
    allowShellExecutorForPostUpgradeCommands: false,
    allowedCommands: [`^${RegExp.escape(command)}$`],
    executionTimeout: 50,
    // Renovate otherwise exits with 0 after a repository run ends in an error, such
    // as a network reset (external-host-error), so the workflow job would pass.
    exitCodeForErrors: true,
    customEnvVariables: {
      RENOVATE_TRUSTED_ROOT: trusted,
      GOTOOLCHAIN: 'local',
      ...(shims === undefined
        ? {}
        : { PATH: `${shims}${path.delimiter}${process.env.PATH}` }),
    },
    exposeAllEnv: false,
    baseDir: path.join(trusted, '.tmp/renovate-run'),
    globalExtends,
    ...config,
    ...(chromeRegistry === null
      ? {}
      : {
          customDatasources: {
            ...config.customDatasources,
            'chrome-for-testing': {
              ...config.customDatasources['chrome-for-testing'],
              defaultRegistryUrlTemplate: chromeRegistry,
            },
          },
          hostRules: [
            ...(config.hostRules ?? []),
            { hostType: 'custom', matchHost: chromeRegistry, allowInternal: true },
          ],
        }),
    // Renovate re-extracts a package file after an update to check its lockfile result,
    // which the bun manager cannot do. The tool shims and check-dependency-age enforce
    // the release age of lockfile versions instead. A remap of the repository applies too.
    logLevelRemap: [
      { matchMessage: 'Could not re-extract the packageFile after updating it', newLogLevel: 'debug' },
      ...(config.logLevelRemap ?? []),
    ],
    prHeader,
    prBodyTemplate,
    dependencyDashboard: { ...config.dependencyDashboard, footer },
    // Filter additive manager defaults before security overrides can enable an update.
    ...(prepared.ignorePaths
      ? { ignorePaths: prepared.ignorePaths }
      : {}),
    packageRules: [
      ...config.packageRules,
      ...prepared.packageRules,
    ],
    postUpgradeTasks: {
      commands: [command],
      executionMode: 'branch',
      dataFileTemplate: '[{{#each upgrades}}{"manager":{{{toJSON manager}}}{{#if branchName}},"branchName":{{{toJSON branchName}}}{{/if}}{{#if packageFile}},"packageFile":{{{toJSON packageFile}}}{{/if}}{{#if packageName}},"packageName":{{{toJSON packageName}}}{{/if}}{{#if depName}},"depName":{{{toJSON depName}}}{{/if}}{{#if newValue}},"newValue":{{{toJSON newValue}}}{{/if}}{{#if newVersion}},"newVersion":{{{toJSON newVersion}}}{{/if}}{{#if updateType}},"updateType":{{{toJSON updateType}}}{{/if}}{{#if depType}},"depType":{{{toJSON depType}}}{{/if}}{{#if isVulnerabilityAlert}},"isVulnerabilityAlert":{{{toJSON isVulnerabilityAlert}}}{{/if}} } {{#unless @last}},{{/unless}}{{/each}}]',
      fileFilters: [
        'versions.env',
        'scripts/cli-tools.sha256',
        'backend/internal/worker/browser/chrome-for-testing.sha256',
        'CONTRIBUTING.md',
        'site/content/docs/getting-started/installation.md',
        'go.work',
        'backend/go.mod',
        'backend/go.sum',
        'desktop/go/go.mod',
        'desktop/go/go.sum',
        'site/go.mod',
        'site/go.sum',
        ...GO_TOOL_MODULES.flatMap(file => [
          file,
          file.replace('go.mod', 'go.sum'),
        ]),
        'site/hugo.yaml',
        ...prepared.importFiles,
        'buf.gen.yaml',
        'frontend/package.json',
        'frontend/bun.lock',
        'desktop/rust/Cargo.toml',
        'desktop/rust/Cargo.lock',
        'NOTICE.md',
        'NOTICE.html',
      ],
    },
  }
}
