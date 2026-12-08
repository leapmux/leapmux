import { describe, expect, it } from 'vitest'
import { extractDomain, extractUrlHost, isReservedOfflineDocumentHost } from './url'

describe('extractDomain', () => {
  it('strips a leading www. prefix and returns the raw input on invalid URLs', () => {
    expect(extractDomain('https://www.example.com/path')).toBe('example.com')
    expect(extractDomain('http://localhost:5173/app')).toBe('localhost')
    expect(extractDomain('not-a-url')).toBe('not-a-url')
  })
})

describe('extractUrlHost', () => {
  it('returns hostname with port for valid URLs and empty string for empty or invalid input', () => {
    expect(extractUrlHost('http://localhost:5173/settings?x=1')).toBe('localhost:5173')
    expect(extractUrlHost('https://app.example.com/path')).toBe('app.example.com')
    expect(extractUrlHost('http://[::1]:8080/')).toBe('[::1]:8080')
    expect(extractUrlHost('about:blank')).toBe('')
    expect(extractUrlHost('')).toBe('')
    expect(extractUrlHost(undefined)).toBe('')
    expect(extractUrlHost('not a url')).toBe('')
  })
})

describe('isReservedOfflineDocumentHost', () => {
  it('matches reserved synthetic offline document hosts regardless of case or trailing dots', () => {
    expect(isReservedOfflineDocumentHost('doc.leapmux.invalid')).toBe(true)
    expect(isReservedOfflineDocumentHost('doc-abc.doc.leapmux.invalid')).toBe(true)
    expect(isReservedOfflineDocumentHost('DOC-ABC.DOC.LEAPMUX.INVALID...')).toBe(true)
    expect(isReservedOfflineDocumentHost('doc.leapmux.internal')).toBe(true)
    expect(isReservedOfflineDocumentHost('doc-xyz.doc.leapmux.internal.')).toBe(true)
    expect(isReservedOfflineDocumentHost('doc-xyz.doc.leapmux.internal...')).toBe(true)
  })

  it('rejects empty strings and non-reserved hosts including suffix lookalikes', () => {
    expect(isReservedOfflineDocumentHost('')).toBe(false)
    expect(isReservedOfflineDocumentHost('   ')).toBe(false)
    expect(isReservedOfflineDocumentHost('notdoc.leapmux.invalid')).toBe(false)
    expect(isReservedOfflineDocumentHost('doc.leapmux.invalid.example.com')).toBe(false)
    expect(isReservedOfflineDocumentHost('localhost')).toBe(false)
    expect(isReservedOfflineDocumentHost('example.com')).toBe(false)
  })
})
