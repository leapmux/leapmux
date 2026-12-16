import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { compareWorkerBuild, formatBuildLabel, isDevVersion, normalizeVersion } from './buildComparison'

interface ConformanceBuild {
  version: string
  commitHash: string
}

interface ConformanceCorpus {
  cases: Array<{
    name: string
    a: ConformanceBuild | null
    b: ConformanceBuild | null
    relation: 'unknown' | 'match' | 'mismatch'
  }>
}

const corpusPath = resolve(import.meta.dirname, '../../../testdata/build_comparison_conformance.json')
const corpus = JSON.parse(readFileSync(corpusPath, 'utf8')) as ConformanceCorpus

describe('buildComparison', () => {
  it('normalizes leading v and surrounding whitespace', () => {
    expect(normalizeVersion(' v1.2.3 ')).toBe('1.2.3')
    expect(normalizeVersion('0.0.1-dev')).toBe('0.0.1-dev')
    expect(normalizeVersion('')).toBe('')
  })

  it('classifies dev versions consistently with Go version.IsDevVersion', () => {
    expect(isDevVersion('dev')).toBe(true)
    expect(isDevVersion('v0.0.1-dev')).toBe(true)
    expect(isDevVersion('0.0.1-dev')).toBe(true)
    expect(isDevVersion('1.2.3')).toBe(false)
    expect(isDevVersion('v1.2.3-rc.1')).toBe(false)
    expect(isDevVersion('')).toBe(false)
  })

  describe('conformance corpus', () => {
    for (const tc of corpus.cases) {
      it(`matches Go version.CompareBuilds: ${tc.name}`, () => {
        const res = compareWorkerBuild(tc.a, tc.b)
        expect(res.status).toBe(tc.relation)
      })
    }
  })

  it('formats labels cleanly for release and dev builds', () => {
    expect(formatBuildLabel({ version: 'v1.4.0', commitHash: 'abcdef1234' })).toBe('1.4.0')
    expect(formatBuildLabel({ version: 'v1.4.0', commitHash: 'abcdef1234-dirty' })).toBe('1.4.0')
    expect(formatBuildLabel({ version: '0.0.1-dev', commitHash: 'abcdef1234' })).toBe('0.0.1-dev (abcdef1)')
    expect(formatBuildLabel({ version: '0.0.1-dev', commitHash: 'abcdef1234-dirty' })).toBe('0.0.1-dev (abcdef1-dirty)')
    expect(formatBuildLabel({ version: '0.0.1-dev', commitHash: '' })).toBe('0.0.1-dev')
    expect(formatBuildLabel(null)).toBe('')
  })

  it('returns labels alongside status from compareWorkerBuild', () => {
    expect(compareWorkerBuild(
      { version: '0.0.1-dev', commitHash: 'f9a8603' },
      { version: '0.0.1-dev', commitHash: 'fad9377' },
    )).toEqual({
      status: 'mismatch',
      workerLabel: '0.0.1-dev (f9a8603)',
      hubLabel: '0.0.1-dev (fad9377)',
    })
    expect(compareWorkerBuild(
      { version: '0.0.1-dev', commitHash: '98b623b4c-dirty' },
      { version: '0.0.1-dev', commitHash: '98b623b4c' },
    )).toEqual({
      status: 'mismatch',
      workerLabel: '0.0.1-dev (98b623b-dirty)',
      hubLabel: '0.0.1-dev (98b623b)',
    })
  })
})
