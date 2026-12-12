import type { GitBranchEntry } from '~/generated/proto/leapmux/v1/git_pb'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

interface CheckoutCase {
  why: string
  local: string[]
  remote: Array<{ name: string, checkoutBranch?: string }>
  deleting?: string
  expected: string[]
}

const path = resolve(import.meta.dirname, '../../../testdata/git_checkout_choices_conformance.json')
const fixture = JSON.parse(readFileSync(path, 'utf8')) as { cases: CheckoutCase[] }
export const checkoutCases = fixture.cases.map(({ local, remote, ...test }) => {
  const branches: GitBranchEntry[] = [
    ...local.map((name): GitBranchEntry => ({
      $typeName: 'leapmux.v1.GitBranchEntry',
      name,
      isRemote: false,
    })),
    ...remote.map((branch): GitBranchEntry => ({
      $typeName: 'leapmux.v1.GitBranchEntry',
      ...branch,
      isRemote: true,
    })),
  ]
  return { ...test, branches }
})
