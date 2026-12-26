import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { YAML } from 'bun'
import { describe, expect, it } from 'bun:test'

const ROOT = resolve(import.meta.dirname, '..')
const read = file => readFileSync(resolve(ROOT, file), 'utf8')
const contract = name => JSON.parse(read(`contracts/${name}.json`))

const { scopes, categories, impliedBy } = contract('scopes')
const memory = contract('memory')
const { providers } = contract('providers')

/** The scopes that a scope includes directly. The contract lists the ones that they include also. */
function includes(scope) {
  const all = impliedBy[scope] ?? []
  return all.filter(one => !all.some(other => impliedBy[other]?.includes(one)))
}

/** The rows of a Markdown table below a header, as lists of cells. */
function rowsBelow(page, header) {
  const lines = page.split('\n')
  const start = lines.indexOf(header)
  if (start < 0)
    throw new Error(`No table has the header ${header}`)
  const length = lines.slice(start).findIndex(line => !line.startsWith('|'))
  return lines.slice(start + 2, start + length).map(line => line.split('|').slice(1, -1).map(cell => cell.trim()))
}

describe('the pages repeat the contracts', () => {
  it('app-authorization.md lists each permission with the text of the consent page', () => {
    const page = read('site/content/docs/self-hosting/app-authorization.md')
    const token = scope => `\`${scopes[scope].token}\``
    expect(rowsBelow(page, '| Permission | Text on the consent page | Includes |'))
      .toEqual(categories.flatMap(category => category.scopes).map(scope => [
        token(scope),
        scopes[scope].consentSentence,
        includes(scope).map(token).join(', '),
      ]))
  })

  describe('shared-memory.md', () => {
    const page = read('site/content/docs/workspace/shared-memory.md')
    const label = provider => providers[provider].displayName

    it('has the text at the switch', () => {
      const programs = new Intl.ListFormat('en').format(memory.ownMemoryPrograms.map(label))
      expect(page).toContain(`> ${memory.switchText.replace('{programs}', programs)}\n`)
    })

    it('says where each program of the import keeps its notes', () => {
      expect(rowsBelow(page, '| Program | Where it keeps its notes |').map(([program]) => program).toSorted())
        .toEqual(memory.importPrograms.map(label).toSorted())
    })

    it('has the limits of an entry and of a level', () => {
      const number = value => value.toLocaleString('en')
      expect(page).toContain(`at most ${number(memory.limits.entriesPerLevel)} entries`)
      expect(page).toContain(`at most ${number(memory.limits.entryTextMaxBytes)} bytes`)
    })
  })

  it('hugo.yaml has the time for which deleted entries stay', () => {
    const { params } = YAML.parse(read('site/hugo.yaml'))
    const days = `${memory.limits.recoverDays} days`
    expect(params.durations['account-store-retention']).toEqual({ words: days, digits: days })
  })
})
