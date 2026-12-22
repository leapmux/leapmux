import { mkdtempSync, readFileSync, readlinkSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { linkWorkerBinary, parsePublishedPort, removeRecordedContainers, SSH_HOST_DOCKERFILE, sshHostConfig, sshHostImageTag, useSshEnvironment } from './siteSshHost'

describe('siteSshHost', () => {
  let dir: string

  /**
   * A worker binary under the test directory. A literal target such as `/builds/linux/leapmux` is impossible here:
   * Node on Windows resolves a rooted path with no drive against the drive of the current directory, so the link
   * then reads back as `D:\builds\linux\leapmux`.
   */
  const build = (os: string) => join(dir, 'builds', os, 'leapmux')

  beforeEach(() => {
    dir = mkdtempSync(join(tmpdir(), 'site-ssh-host-'))
  })

  afterEach(() => {
    rmSync(dir, { recursive: true, force: true })
  })

  it('tags the image by the Dockerfile, so an edit builds a new image', () => {
    expect(sshHostImageTag()).toMatch(/^leapmux-site-media-ssh:[0-9a-f]{12}$/)
    expect(sshHostImageTag()).toBe(sshHostImageTag(SSH_HOST_DOCKERFILE))
    expect(sshHostImageTag(`${SSH_HOST_DOCKERFILE}\n`)).not.toBe(sshHostImageTag())
  })

  it('installs no LeapMux on the machine, so the gateway must upload it', () => {
    expect(SSH_HOST_DOCKERFILE).not.toMatch(/leapmux(?!-site-media)/i)
    expect(SSH_HOST_DOCKERFILE).toContain('openssh-server git')
  })

  it('reaches the container on loopback, and keeps its host key under the alias because the port changes', () => {
    const config = sshHostConfig({
      alias: 'ml-train',
      user: 'dev',
      port: 55001,
      identityFile: '/run/key',
      knownHostsPath: '/run/known_hosts',
    })
    expect(config.split('\n')).toEqual([
      'Host ml-train',
      '  HostName 127.0.0.1',
      '  Port 55001',
      '  User dev',
      '  IdentityFile "/run/key"',
      '  IdentitiesOnly yes',
      '  IdentityAgent none',
      '  UserKnownHostsFile "/run/known_hosts"',
      '  HostKeyAlias ml-train',
      '',
    ])
  })

  it('reads the published port from docker port', () => {
    expect(parsePublishedPort('127.0.0.1:55001\n')).toBe(55001)
    expect(parsePublishedPort('127.0.0.1:1')).toBe(1)
    expect(parsePublishedPort('127.0.0.1:65535')).toBe(65535)
  })

  it('refuses a port that is not on loopback or not a port', () => {
    expect(() => parsePublishedPort('')).toThrow(/did not publish/)
    expect(() => parsePublishedPort('0.0.0.0:55001')).toThrow(/did not publish/)
    expect(() => parsePublishedPort('[::1]:55001')).toThrow(/did not publish/)
    expect(() => parsePublishedPort('127.0.0.1:0')).toThrow(/did not publish/)
    expect(() => parsePublishedPort('127.0.0.1:65536')).toThrow(/did not publish/)
  })

  it('replaces the link to the worker binary', () => {
    const link = join(dir, 'worker-binary')
    linkWorkerBinary(link, build('darwin'))
    expect(readlinkSync(link)).toBe(build('darwin'))
    linkWorkerBinary(link, build('linux'))
    expect(readlinkSync(link)).toBe(build('linux'))
  })

  it('gives the gateway the environment of one phase, and restores the one before it', () => {
    const files = {
      configPath: join(dir, 'ssh_config'),
      knownHostsPath: join(dir, 'known_hosts'),
      workerBinaryLink: join(dir, 'worker-binary'),
    }
    writeFileSync(files.configPath, 'Host staging-box\n')
    writeFileSync(files.knownHostsPath, 'staging-box ssh-ed25519 AAAA\n')
    linkWorkerBinary(files.workerBinaryLink, build('darwin'))

    const restore = useSshEnvironment(files, {
      sshConfig: 'Host ml-train\n',
      workerBinary: build('linux'),
    })
    expect(readFileSync(files.configPath, 'utf8')).toBe('Host ml-train\n')
    expect(readFileSync(files.knownHostsPath, 'utf8')).toBe('')
    expect(readlinkSync(files.workerBinaryLink)).toBe(build('linux'))

    restore()
    expect(readFileSync(files.configPath, 'utf8')).toBe('Host staging-box\n')
    expect(readFileSync(files.knownHostsPath, 'utf8')).toBe('staging-box ssh-ed25519 AAAA\n')
    expect(readlinkSync(files.workerBinaryLink)).toBe(build('darwin'))
  })

  it('runs no Docker command for a run that recorded no container', async () => {
    // No record exists, so the call returns before it looks for the docker executable.
    await expect(removeRecordedContainers(dir)).resolves.toBeUndefined()
  })
})
