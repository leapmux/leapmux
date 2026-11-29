// The checks of security.txt, of the integrity of each CDN asset, and of the immutable assets of the built site.

import { existsSync, readFileSync } from 'node:fs'
import { relative, resolve } from 'node:path'
import { walkFilesByExtension, withDocument } from './built-site.mjs'

export function externalCdnIntegrityErrors(html, file) {
  return withDocument(html, (document) => {
    const errors = []
    for (const el of document.querySelectorAll('link[href^="https://cdn.jsdelivr.net/"], script[src^="https://cdn.jsdelivr.net/"]')) {
      const url = el.getAttribute('href') ?? el.getAttribute('src') ?? ''
      const integrity = el.getAttribute('integrity') ?? ''
      const crossorigin = el.getAttribute('crossorigin') ?? ''
      if (!integrity.startsWith('sha384-'))
        errors.push(`${file}: external CDN asset ${url} lacks sha384 integrity`)
      if (crossorigin !== 'anonymous')
        errors.push(`${file}: external CDN asset ${url} lacks crossorigin="anonymous"`)
    }
    return errors
  })
}

/**
 * Find each stylesheet that a page loads from another host. Such a stylesheet blocks the first
 * paint until that host answers, so the landing page must load none.
 */
export function thirdPartyStylesheetErrors(html, file) {
  return withDocument(html, (document) => {
    return Array.from(document.querySelectorAll('link[rel~="stylesheet"]'), link => link.getAttribute('href') ?? '')
      .filter(href => /^(?:https?:)?\/\//i.test(href))
      .map(href => `${file}: loads the stylesheet ${href} from another host, which blocks the first paint`)
  })
}

/** RFC 9116 recommends an expiry date of less than one year ahead. */
const SECURITY_TXT_MAX_VALIDITY_MS = 366 * 24 * 60 * 60 * 1000

/**
 * Check /.well-known/security.txt (RFC 9116): a contact, the canonical URL, and an expiry date
 * that lies ahead of `now` by at most one year. A reader must not trust the file after that date.
 */
export function verifySecurityTxt(publicDir, now = new Date()) {
  const rel = '.well-known/security.txt'
  const path = resolve(publicDir, rel)
  if (!existsSync(path))
    return [`${rel}: missing security contact file`]
  const fields = new Map()
  for (const line of readFileSync(path, 'utf8').split('\n')) {
    const match = line.match(/^([A-Z][\w-]*):\s*(\S.*)$/i)
    if (match && !fields.has(match[1].toLowerCase()))
      fields.set(match[1].toLowerCase(), match[2].trim())
  }
  const errors = []
  if (!/^(?:https:\/\/|mailto:)\S+$/.test(fields.get('contact') ?? ''))
    errors.push(`${rel}: Contact must be an https:// or a mailto: address`)
  if (!(fields.get('canonical') ?? '').endsWith('/.well-known/security.txt'))
    errors.push(`${rel}: Canonical must be the URL of this file`)
  const expires = new Date(fields.get('expires') ?? '')
  const validFor = expires.getTime() - now.getTime()
  if (Number.isNaN(validFor))
    errors.push(`${rel}: Expires must be a date`)
  else if (validFor <= 0)
    errors.push(`${rel}: Expires lies in the past`)
  else if (validFor > SECURITY_TXT_MAX_VALIDITY_MS)
    errors.push(`${rel}: Expires lies more than one year ahead`)
  return errors
}

/** The directories whose files _headers marks immutable, because a production build gives each file a hashed name. */
const IMMUTABLE_DIRECTORIES = ['css', 'images/docs', 'js']

/**
 * One error for each file under IMMUTABLE_DIRECTORIES whose name holds no hash of its content. A browser keeps such a
 * file for a year, so a later build that changes the file under the same name would never reach that browser.
 */
export function immutableAssetErrors(publicDir) {
  const errors = []
  for (const directory of IMMUTABLE_DIRECTORIES) {
    const root = resolve(publicDir, directory)
    if (!existsSync(root))
      continue
    // An empty extension matches every file.
    for (const file of walkFilesByExtension(root, '')) {
      const rel = relative(publicDir, file).replace(/\\/g, '/')
      if (!/(?:\.[0-9a-f]{64}|_hu_[0-9a-f]{8,})\.[a-z0-9]+$/.test(rel))
        errors.push(`${rel}: _headers marks /${directory}/* immutable, but the name of the file holds no hash of its content`)
    }
  }
  return errors.sort()
}
