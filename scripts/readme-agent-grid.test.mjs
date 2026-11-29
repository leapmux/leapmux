// The README of the repository shows one icon for each supported agent. Its
// one source is the provider list of the feature matrix
// (frontend/tests/e2e/feature-matrix/checklist.json), which also gives the
// website its agents and their order. GitHub renders the README as it is, so
// nothing can generate the grid when a reader opens it: this test keeps the
// copy equal to the source.

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'bun:test'

const ROOT = resolve(import.meta.dirname, '..')
const README = readFileSync(resolve(ROOT, 'README.md'), 'utf8')
const CHECKLIST = JSON.parse(readFileSync(resolve(ROOT, 'frontend/tests/e2e/feature-matrix/checklist.json'), 'utf8'))

/** The agents of the README grid, in its order. */
function readmeAgents() {
  const start = README.indexOf('## Supported Agents')
  const section = README.slice(start, README.indexOf('</p>', start))
  return Array.from(
    section.matchAll(/<a href="([^"]+)"><img src="([^"]+)" width="64" height="64" alt="([^"]+)" title="([^"]+)"><\/a>/g),
    ([, url, icon, alt, title]) => ({ url, icon, alt, title }),
  )
}

describe('the agent grid of the README', () => {
  const providers = CHECKLIST.providerGroups.flat()

  it('has a Supported Agents section with one link for each line of the grid', () => {
    const start = README.indexOf('## Supported Agents')
    expect(start).toBeGreaterThan(-1)
    const section = README.slice(start, README.indexOf('</p>', start))
    // A line that the pattern of readmeAgents does not match would escape the comparison below.
    expect(section.match(/<a /g)).toHaveLength(readmeAgents().length)
  })

  it('shows the agents of the feature matrix, in its order, with its links, icons, and names', () => {
    expect(readmeAgents()).toEqual(providers.map(provider => ({
      url: provider.url,
      // The matrix states a path of the website, and the README a path of the repository.
      icon: provider.icon.replace(/^\//, ''),
      alt: provider.label,
      title: provider.label,
    })))
  })

  it('points each icon at a file of the repository', () => {
    for (const { icon } of readmeAgents())
      expect(() => readFileSync(resolve(ROOT, icon)), icon).not.toThrow()
  })

  it('starts with the three agents that hold the first places by decision', () => {
    expect(providers.slice(0, 3).map(provider => provider.id)).toEqual(['claude-code', 'codex', 'antigravity-cli'])
  })
})
