// The checks of the download links and the release indexes of the built site against the release manifest.

import { existsSync, readFileSync } from 'node:fs'
import { relative, resolve } from 'node:path'
import { normalizeText, walkFilesByExtension, withDocument } from './built-site.mjs'
import { CHANNELS } from './release-assets.mjs'

/** The asset lines of a release index (/releases/<channel>.txt), sorted, so two indexes compare by content. */
function releaseIndexLines(assets) {
  return Object.entries(assets)
    .map(([role, asset]) => `${role} ${asset.sha256} ${asset.size} ${asset.url}`)
    .sort()
}

/**
 * Check the download links of the built site against the release manifest that the build read
 * (site/data/release.json, or null when the build had none):
 *
 * - Each direct download link leads to the file of the default channel that it states.
 * - The download page links every file of that channel, and states both Homebrew commands.
 * - /releases/<channel>.txt, which static/install.sh reads, holds the files of its channel, and
 *   /releases/<tag>.txt holds the files of each release that the manifest lists.
 *
 * A build without release data must offer no direct link, and its indexes must state that the
 * channel has no release.
 */
export function verifyReleaseLinks(publicDir, manifest) {
  const errors = []
  const channels = manifest?.available
    ? manifest.channels
    : {}
  const release = manifest?.available
    ? channels[manifest.default_channel]
    : undefined
  const assetsByName = new Map(Object.values(release?.assets ?? {}).map(asset => [asset.name, asset]))

  for (const file of walkFilesByExtension(publicDir, '.html')) {
    const html = readFileSync(file, 'utf8')
    if (!html.includes('data-lm-download-file') && !html.includes('data-asset-role'))
      continue
    const rel = relative(publicDir, file).replace(/\\/g, '/')
    withDocument(html, (document) => {
      const links = [
        ...Array.from(document.querySelectorAll('a[data-lm-download-file]'), link => [
          link,
          link.getAttribute('data-lm-download-file'),
          assetsByName,
        ]),
        ...Array.from(document.querySelectorAll('a[data-asset-role]'), link => [
          link,
          link.getAttribute('data-asset-role'),
          new Map(Object.entries(release?.assets ?? {})),
        ]),
      ]
      for (const [link, key, assets] of links) {
        const asset = assets.get(key)
        if (!asset)
          errors.push(`${rel}: offers ${key}, which the release manifest does not hold`)
        else if (link.getAttribute('href') !== asset.url)
          errors.push(`${rel}: the link of ${key} differs from the release manifest`)
      }
    })
  }

  if (release) {
    const downloadPath = resolve(publicDir, 'download/index.html')
    if (!existsSync(downloadPath)) {
      errors.push('download/index.html: missing built HTML page')
    }
    else {
      withDocument(readFileSync(downloadPath, 'utf8'), (document) => {
        const offered = new Set(Array.from(document.querySelectorAll('a[data-asset-role]'), link => link.getAttribute('data-asset-role')))
        for (const role of Object.keys(release.assets)) {
          if (!offered.has(role))
            errors.push(`download/index.html: offers no link for ${role}`)
        }
        const text = normalizeText(document.body.textContent ?? '')
        const { tap, desktop_cask: desktopCask, cli_cask: cliCask } = release.homebrew
        for (const command of [`brew install --cask ${tap}/${desktopCask}`, `brew install ${tap}/${cliCask}`]) {
          if (!text.includes(command))
            errors.push(`download/index.html: lacks the command ${JSON.stringify(command)}`)
        }
      })
    }
  }

  // The index of each channel, and default.txt, the index of the default channel, which the
  // installer reads when no channel is chosen. Each states its channel in a comment.
  const indexes = [
    ...CHANNELS.map(channel => ({
      file: channel,
      channel,
      expected: channels[channel],
      absent: `no ${channel} release`,
    })),
    {
      file: 'default',
      channel: release ? manifest.default_channel : 'none',
      expected: release,
      absent: 'no release',
    },
    ...(manifest?.releases ?? []).map(listed => ({
      file: listed.tag,
      channel: listed.channel,
      expected: listed,
    })),
  ]
  for (const { file, channel, expected, absent } of indexes) {
    const rel = `releases/${file}.txt`
    const indexPath = resolve(publicDir, rel)
    if (!existsSync(indexPath)) {
      errors.push(`${rel}: missing release index`)
      continue
    }
    const text = readFileSync(indexPath, 'utf8')
    const lines = text.split('\n').map(line => line.trim()).filter(line => line && !line.startsWith('#')).sort()
    if (!text.split('\n').includes(`# channel: ${channel}`))
      errors.push(`${rel}: must state "channel: ${channel}"`)
    if (!expected) {
      if (lines.length > 0 || !/^# status: none$/m.test(text))
        errors.push(`${rel}: must state "status: none" and hold no file, because the manifest has ${absent}`)
    }
    else if (JSON.stringify(lines) !== JSON.stringify(releaseIndexLines(expected.assets))) {
      errors.push(`${rel}: differs from the release manifest`)
    }
  }
  return errors
}

/**
 * One error for each command to copy and each file link of the download page (`html`) that its Markdown export
 * (`markdown`) does not state. A coding agent reads the export, as llms.txt tells it to, so the export must offer
 * what the page offers.
 */
export function downloadExportErrors(html, markdown) {
  return withDocument(html, (document, window) => {
    const errors = []
    for (const code of window.document.querySelectorAll('.copy-prompt-body code')) {
      const command = code.textContent.trim()
      if (!markdown.includes(command))
        errors.push(`download/index.md: states no command ${JSON.stringify(command)} of the download page`)
    }
    for (const link of window.document.querySelectorAll('a[data-asset-role]')) {
      const href = link.getAttribute('href')
      if (!markdown.includes(`(${href})`))
        errors.push(`download/index.md: states no link to ${JSON.stringify(href)} of the download page`)
    }
    return errors
  })
}

/** Read the release manifest that the build read, or null when the build had none. */
export function readReleaseManifest(root) {
  const manifestPath = resolve(root, 'site/data/release.json')
  return existsSync(manifestPath)
    ? JSON.parse(readFileSync(manifestPath, 'utf8'))
    : null
}
