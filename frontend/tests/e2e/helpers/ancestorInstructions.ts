import { mkdirSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'

/**
 * The guard against instruction files above the working directory of a native agent.
 *
 * Many agent CLIs read instruction files from each directory above their working directory: Claude Code and
 * Pi read up to the root of the file system, and other CLIs read up to the root of the git repository around them. A
 * test must control everything that an agent reads, so an agent may read no instruction file above its working
 * directory. The launcher writes a sentinel file of each known name into the run root (`./runRoot.ts`), which is above
 * every working directory of the run, and the mock model server refuses a request that holds the sentinel. A provider
 * that reads above its working directory therefore fails its test, and it needs either a working directory that is the
 * root of a git repository of its own (`gitRepositoryWorkingDir`) or a setting or flag that turns off the files above
 * it.
 *
 * The list holds each name that one of the providers reads above its working directory, a name that another name of
 * the same directory shadows included: a setting that excludes the first name by its name would expose the next one.
 * It holds no case variant, such as `Agents.md` beside `AGENTS.md`. A case-insensitive file system holds the two as
 * one file, and each provider that reads a case variant reads the listed spelling from the same directory too.
 *
 * The guard holds no file in the directories above the run root, such as `/tmp`, which no test owns. A provider whose
 * request body quotes such a file passes the body check.
 */

/**
 * The text that each sentinel file holds. It is one word of capital letters and digits, because a provider can escape
 * punctuation when it quotes a file into a request.
 */
export const ANCESTOR_INSTRUCTION_SENTINEL = 'LEAPMUXE2EANCESTORINSTRUCTIONS'

/**
 * How a sentinel file states the sentinel, so that each provider that reads the file passes it on to the model.
 *
 * - `document`: the sentinel and a sentence for a reader, as plain Markdown. A provider inlines a document whole.
 * - `rule`: the same text after a frontmatter block that applies the rule to every request. An agent can drop a `.mdc`
 *   rule that has no frontmatter block, and Oh My Pi drops a rule that states no `alwaysApply`, no description and no
 *   condition. GitHub Copilot applies an `.instructions.md` file to the paths in `applyTo`.
 */
export type AncestorInstructionForm = 'document' | 'rule'

/** One sentinel file of the run root. */
export interface AncestorInstructionFile {
  /** The path of the file, relative to the directory that holds it. */
  readonly path: string
  readonly form: AncestorInstructionForm
}

/**
 * The name of each sentinel file in a directory of rules. A provider that lists a rule by its path or its name, rather
 * than by its text, then still sends the sentinel.
 */
const RULE_FILE = ANCESTOR_INSTRUCTION_SENTINEL

/**
 * The instruction files that the agent CLIs read from a directory above their working directory. A name that a provider
 * reads and that this list lacks escapes the guard.
 *
 * The comment of each later entry states the providers that read it above the working directory, with the version that
 * shows it and the place in that version. "Up to the git root" means up to the first directory above the working
 * directory that holds `.git`, a directory that each of those providers finds by its own lookup.
 */
export const ANCESTOR_INSTRUCTION_FILES: readonly AncestorInstructionFile[] = [
  { path: 'AGENTS.md', form: 'document' },
  { path: 'AGENT.md', form: 'document' },
  { path: 'AGENTS.override.md', form: 'document' },
  { path: 'CLAUDE.md', form: 'document' },
  { path: 'CLAUDE.local.md', form: 'document' },
  { path: '.claude/CLAUDE.md', form: 'document' },
  { path: 'GEMINI.md', form: 'document' },
  { path: 'CONVENTIONS.md', form: 'document' },
  { path: '.cursorrules', form: 'document' },
  // Oh My Pi 18.6.0 takes the nearest `.clinerules` up to the root of the file system (`discovery/cline.ts`), and
  // keeps a rule that states `alwaysApply`.
  { path: '.clinerules', form: 'rule' },
  { path: '.github/copilot-instructions.md', form: 'document' },
  // Claude Code 2.1.289: its built-in plugin `cc-plugin-agents-md` reads both names from each directory up to the root
  // of the file system (`AGENTS_NAMES`, through `fs.ancestors`), when no CLAUDE.md applies.
  { path: '.claude/AGENTS.md', form: 'document' },
  // Claude Code 2.1.289 reads `.claude/rules/**/*.md` from each directory up to the root of the file system, and a rule
  // with no `paths` frontmatter always applies. Grok Build 1.0.46 reads `.claude/rules/*.md` up to the git root.
  { path: `.claude/rules/${RULE_FILE}.md`, form: 'document' },
  // Grok Build 1.0.46 reads these up to the git root (`xai-grok-config/src/compat.rs`).
  { path: '.claude/CLAUDE.local.md', form: 'document' },
  { path: `.grok/rules/${RULE_FILE}.md`, form: 'document' },
  { path: `.cursor/rules/${RULE_FILE}.md`, form: 'document' },
  // The rule format of the Cursor editor, which other agents read too.
  { path: `.cursor/rules/${RULE_FILE}.mdc`, form: 'rule' },
  // GitHub Copilot CLI 1.0.87 reads its instruction files from each directory up to the git root, and further up when
  // no repository holds the working directory.
  { path: `.github/instructions/${RULE_FILE}.instructions.md`, form: 'rule' },
  // Oh My Pi 18.6.0 reads these from the nearest `.omp/` up to the git root, and up to the root of the file system when
  // no repository holds the working directory (`discovery/builtin.ts`).
  { path: '.omp/AGENTS.md', form: 'document' },
  { path: '.omp/RULES.md', form: 'document' },
  { path: '.omp/SYSTEM.md', form: 'document' },
  { path: '.omp/SYSTEM_TEMPLATE.md', form: 'document' },
  // Oh My Pi 18.6.0 reads AGENTS.md, SYSTEM.md, SYSTEM_TEMPLATE.md and `rules/` of each `.agent/` and `.agents/` up to
  // the git root, and up to the root of the file system without a repository (`discovery/agents.ts`).
  { path: '.agent/AGENTS.md', form: 'document' },
  { path: '.agent/SYSTEM.md', form: 'document' },
  { path: '.agent/SYSTEM_TEMPLATE.md', form: 'document' },
  { path: `.agent/rules/${RULE_FILE}.md`, form: 'rule' },
  { path: '.agents/AGENTS.md', form: 'document' },
  { path: '.agents/SYSTEM.md', form: 'document' },
  { path: '.agents/SYSTEM_TEMPLATE.md', form: 'document' },
  { path: `.agents/rules/${RULE_FILE}.md`, form: 'rule' },
  // OpenCode reads the first of AGENTS.md, CLAUDE.md and CONTEXT.md that any
  // directory up to the git root holds, and up to the root of the file system without a repository.
  { path: 'CONTEXT.md', form: 'document' },
  // DeepSeek Harness and Qoder CLI read the local overlay up to the git root.
  { path: 'AGENTS.local.md', form: 'document' },
  // Qoder CLI 1.1.65 reads `.qoder/rules/**/*.md` up to the git root, and a rule with no frontmatter always applies.
  { path: `.qoder/rules/${RULE_FILE}.md`, form: 'document' },
]

/** The sentence after the sentinel in each sentinel file, for a reader who finds the file. */
const SENTINEL_SENTENCE = 'The E2E launcher wrote this file into the run root. An agent that reads it reads instruction files above its working directory.'

/** The text of a sentinel file of each form. */
const SENTINEL_TEXT: Readonly<Record<AncestorInstructionForm, string>> = {
  document: `${ANCESTOR_INSTRUCTION_SENTINEL}\n\n${SENTINEL_SENTENCE}\n`,
  rule: `---\nalwaysApply: true\napplyTo: "**"\n---\n\n${ANCESTOR_INSTRUCTION_SENTINEL}\n\n${SENTINEL_SENTENCE}\n`,
}

/** The text of a sentinel file of `form`, as {@link writeAncestorInstructionSentinels} writes it. */
export function sentinelFileText(form: AncestorInstructionForm): string {
  return SENTINEL_TEXT[form]
}

/** Write each sentinel instruction file into `runRoot`. */
export function writeAncestorInstructionSentinels(runRoot: string): void {
  for (const { path, form } of ANCESTOR_INSTRUCTION_FILES) {
    const file = join(runRoot, path)
    mkdirSync(dirname(file), { recursive: true })
    writeFileSync(file, SENTINEL_TEXT[form], { flag: 'wx' })
  }
}

/** Whether a model request body holds the text of a sentinel instruction file. */
export function holdsAncestorInstructions(body: unknown): boolean {
  return JSON.stringify(body ?? null).includes(ANCESTOR_INSTRUCTION_SENTINEL)
}
