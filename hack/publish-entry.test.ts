import { describe, expect, mock, test } from 'bun:test'
import { YAML } from 'bun'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { catalogContainsRelease, recordedDigest, renderEntry, selectMarketplaceDefault, submitEntry } from './publish-entry'

const template = await Bun.file(new URL('../catalog/entry.yaml', import.meta.url)).text()
const digest = `sha256:${'a'.repeat(64)}`
const nextDigest = `sha256:${'b'.repeat(64)}`

describe('renderEntry', () => {
  test('keeps the seed floor and appends the public app image with the only default', () => {
    const entry = renderEntry(template, '0.2.0', digest)
    expect(entry.slug).toBe('contacts')
    expect(entry.display).toEqual({ category: 'collaborate', icon: 'contacts' })
    expect(entry.updatePolicy).toEqual({ default: 'pinned', allowed: ['pinned', 'follow'] })
    expect(entry.publishedAt).toBeNull()
    expect(entry.versions).toHaveLength(2)
    expect(entry.versions[0]).toMatchObject({ name: '0.1.0', stream: '0.1', default: false, served: true })
    expect(entry.versions[0]!.images.web).toStartWith('ghcr.io/appthrust/platform/contacts@sha256:')
    expect(entry.versions[1]).toEqual({ name: '0.2.0', images: { web: `ghcr.io/appthrust/contacts@${digest}` }, stream: '0.2', default: true, served: true })
    const definition = YAML.parse(entry.definitionYAML) as { spec: { versions: unknown; components: unknown[]; releaseIdentityEnvPrefix: string } }
    expect(definition.spec.versions).toEqual(entry.versions)
    expect(definition.spec.components).toHaveLength(2)
    expect(definition.spec.releaseIdentityEnvPrefix).toBe('CONTACTS')
  })

  test('merges persisted history on subsequent tags without mutating it', () => {
    const previous = renderEntry(template, '0.2.0', digest)
    previous.publishedAt = '2026-11-06T00:00:00Z'
    const entry = renderEntry(template, '0.2.1', nextDigest, previous)
    expect(entry.versions.map(version => version.name)).toEqual(['0.1.0', '0.2.0', '0.2.1'])
    expect(entry.versions.filter(version => version.default).map(version => version.name)).toEqual(['0.2.1'])
    expect(entry.versions.every(version => version.served)).toBe(true)
    expect(entry.versions[1]!.images.web).toBe(`ghcr.io/appthrust/contacts@${digest}`)
    expect(entry.publishedAt).toBe(previous.publishedAt)
    expect(previous.versions[1]!.default).toBe(true)
  })

  test('repeating an immutable release does not duplicate it', () => {
    const previous = renderEntry(template, '0.2.0', digest)
    expect(renderEntry(template, '0.2.0', digest, previous)).toEqual(previous)
  })

  test('refuses to replace the floor or an existing image digest', () => {
    expect(() => renderEntry(template, '0.1.0', digest)).toThrow('version 0.1.0 already has different immutable images')
    const previous = renderEntry(template, '0.2.0', digest)
    expect(() => renderEntry(template, '0.2.0', nextDigest, previous)).toThrow('version 0.2.0 already has different immutable images')
  })

  test('rejects malformed release coordinates before publication', () => {
    for (const version of ['v0.2.0', '0.2', '01.2.3', '0.2.0+build', '0.2.0-01']) {
      expect(() => renderEntry(template, version, digest)).toThrow('version must be SemVer')
    }
    for (const invalid of ['latest', `sha256:${'0'.repeat(64)}`, `sha256:${'G'.repeat(64)}`]) {
      expect(() => renderEntry(template, '0.2.0', invalid)).toThrow('digest must be a non-placeholder')
    }
  })
})

describe('pinned Haiku publication', () => {
  const first = '0.4.0-ink.1'
  const second = '0.4.0-ink.2'
  const accepted = 'sha256:fff5c2389064ccca850867238e30dcd7e7ed5445f7424943c2fff30a7a143350'
  const japan = '0.5.0-ink.1'
  const japanAccepted = 'sha256:cf738e3e9bdec8d93b98cd15dc15260f00c0d6a6f05df46130065587c13d2090'
  const web = 'platform.appthrust.io/standalone-web-ai-v1'
  const postgres = 'platform.appthrust.io/project-postgresql-v1'
  const image = `ghcr.io/appthrust/contacts@${nextDigest}`
  const prior = renderEntry(template, '0.3.8', digest)
  type Document = { metadata: { annotations: Record<string, string> }; spec: { versions: typeof prior.versions } }

  test('selects only the tag-bound build target or the accepted index for the workflow', async () => {
    const dir = await mkdtemp(join(tmpdir(), 'contacts-release-'))
    try {
      const select = (version: string, ...args: string[]) => Bun.spawnSync({
        cmd: [process.execPath, join(import.meta.dir, 'publish-entry.ts'), 'validate-version', '--version', version, ...args],
        env: { GITHUB_OUTPUT: join(dir, version) },
      })
      for (const [version, output] of [
        [second, 'target=haiku-vision\n'],
        [japan, 'target=haiku-jp-vision\n'],
        ['0.5.0-ink.12', 'target=haiku-jp-vision\n'],
        ['0.4.0', `source=${first}\naccepted=${accepted}\n`],
        ['0.5.0', `source=${japan}\naccepted=${japanAccepted}\n`],
      ] as const) {
        expect(select(version).exitCode).toBe(0)
        expect(await Bun.file(join(dir, version)).text()).toBe(output)
      }
      expect(select(japan, '--target', 'haiku-vision').exitCode).not.toBe(0)
      expect(select('0.5.1').exitCode).not.toBe(0)
      expect(select('0.3.8').exitCode).not.toBe(0)
    } finally {
      await rm(dir, { recursive: true, force: true })
    }
  })

  test('adds Japan as a separate standalone pin without changing signed Global or legacy history', async () => {
    const stable = renderEntry(template, '0.4.0', accepted, renderEntry(template, first, accepted, prior))
    const entry = renderEntry(template, japan, nextDigest, stable)
    expect(entry.versions.slice(0, -1)).toEqual(stable.versions)
    expect(entry.versions.at(-1)).toEqual({
      name: japan, stream: `candidate-${japan}`, default: false, served: true, images: { web: image },
    })
    const before = YAML.parse(stable.definitionYAML) as Document
    const after = YAML.parse(entry.definitionYAML) as Document
    expect(after.spec).toEqual({ ...before.spec, versions: entry.versions })
    for (const [key, pin] of [
      [web, image],
      [postgres, { database: { image, minimumLogicalStorageBytes: 1073741824 } }],
    ] as const) {
      expect(JSON.parse(after.metadata.annotations[key]!)).toEqual({
        ...JSON.parse(before.metadata.annotations[key]!), [japan]: pin,
      })
    }
    const index = { schemaVersion: 1, entries: [entry] }
    expect(catalogContainsRelease(index, japan, nextDigest)).toBeTrue()
    expect(catalogContainsRelease(index, '0.4.0', accepted)).toBeTrue()
    expect(await recordedDigest(japan, 'https://catalog.example', 'test', async () => Response.json({ data: [entry] }))).toBe(nextDigest)
    expect(renderEntry(template, japan, nextDigest, entry)).toEqual(entry)
    expect(() => renderEntry(template, japan, digest, entry)).toThrow('different immutable images')
    expect(() => renderEntry(template, '0.5.0', nextDigest, entry)).toThrow('stable publication is blocked')

    after.metadata.annotations[postgres] = before.metadata.annotations[postgres]!
    expect(() => renderEntry(template, second, digest, { ...entry, definitionYAML: YAML.stringify(after) }))
      .toThrow(`cannot retrofit standalone enrollment for ${japan}`)
  })

  test('retains legacy installations and grants only the selected Web and PostgreSQL pins', () => {
    const entry = renderEntry(template, first, nextDigest, prior)
    expect(entry.versions.slice(0, -1)).toEqual(prior.versions)
    expect(entry.versions.at(-1)).toEqual({ name: first, images: { web: image }, default: false, served: true, stream: `candidate-${first}` })
    const definition = YAML.parse(entry.definitionYAML) as Document
    expect(definition.spec).toEqual({ ...(YAML.parse(prior.definitionYAML) as Document).spec, versions: entry.versions })
    expect(JSON.parse(definition.metadata.annotations[web])).toEqual({ [first]: image })
    expect(JSON.parse(definition.metadata.annotations[postgres])).toEqual({ [first]: { database: { image, minimumLogicalStorageBytes: 1073741824 } } })
    expect(renderEntry(template, first, nextDigest, entry)).toEqual(entry)
    const later = renderEntry(template, second, digest, { ...entry, versions: entry.versions.map(({ served, ...v }) => v) })
    expect(later.versions.filter(v => v.default).map(v => v.name)).toEqual(['0.3.8'])
    expect(later.versions.slice(0, -1)).toEqual(entry.versions)
    expect(catalogContainsRelease({ schemaVersion: 1, entries: [later] }, first, nextDigest)).toBeTrue()
    expect(() => renderEntry(template, first, digest, later)).toThrow('different immutable images')
  })

  test('refuses altered enrollment, duplicate bindings and an index that disagrees with its document', () => {
    const entry = renderEntry(template, first, nextDigest, prior)
    const definition = YAML.parse(entry.definitionYAML) as Document
    const annotations = definition.metadata.annotations
    for (const change of [
      {}, { [web]: annotations[web] },
      { ...annotations, [web]: `{"${first}":"${image}","${first}":"${image}"}` },
      { ...annotations, [postgres]: JSON.stringify({ [first]: { database: { image, minimumLogicalStorageBytes: 1 } } }) },
      { ...annotations, 'platform.appthrust.io/shared-http-v1': JSON.stringify({ [first]: {} }) },
    ]) {
      definition.metadata.annotations = change
      expect(() => renderEntry(template, second, digest, { ...entry, definitionYAML: YAML.stringify(definition) }))
        .toThrow(/cannot retrofit|invalid platform|Shared HTTP/)
    }
    entry.versions.at(-1)!.default = true
    expect(catalogContainsRelease({ schemaVersion: 1, entries: [entry] }, first, nextDigest)).toBeFalse()
    expect(() => renderEntry(template, second, digest, entry)).toThrow('catalog and definition disagree')
  })

  test('recovers the recorded candidate index and rejects a changed Marketplace default', async () => {
    const entry = renderEntry(template, first, nextDigest, prior)
    const fetcher = async () => Response.json({ data: [entry] })
    expect(await recordedDigest(first, 'https://catalog.example', 'test', fetcher)).toBe(nextDigest)
    expect(await recordedDigest(second, 'https://catalog.example', 'test', fetcher)).toBeNull()
    entry.versions[0]!.default = true
    entry.versions[1]!.default = false
    expect(catalogContainsRelease({ schemaVersion: 1, entries: [entry] }, first, nextDigest)).toBeFalse()
  })

  test.each([
    ['0.4.0', first, second, accepted],
    ['0.5.0', japan, '0.5.0-ink.2', japanAccepted],
  ])('promotes only the accepted index for %s, preserving all history', (version, source, other, pin) => {
    const tested = renderEntry(template, source, pin, prior)
    const stable = renderEntry(template, version, pin, tested)
    expect(stable.versions.slice(0, -1)).toEqual(tested.versions)
    expect(stable.versions.at(-1)).toEqual({
      name: version, stream: `pinned-${version}`, served: true, default: false, images: tested.versions.at(-1)!.images,
    })
    const doc = YAML.parse(stable.definitionYAML) as Document
    for (const key of [web, postgres]) {
      const pins = JSON.parse(doc.metadata.annotations[key]!)
      expect(pins[version]).toEqual(pins[source])
    }
    expect(catalogContainsRelease({ schemaVersion: 1, entries: [stable] }, version, pin)).toBeTrue()
    expect(renderEntry(template, version, pin, stable)).toEqual(stable)
    expect(() => renderEntry(template, version, pin, prior)).toThrow('accepted Contacts candidate')
    expect(() => renderEntry(template, version, pin, renderEntry(template, source, nextDigest, prior))).toThrow('accepted Contacts candidate')
    expect(() => renderEntry(template, version, pin, renderEntry(template, other, pin, prior))).toThrow('accepted Contacts candidate')
    expect(() => renderEntry(template, version, nextDigest, tested)).toThrow('stable publication is blocked')
  })

  test('selects only the published Japan release and preserves the pin across later publications', () => {
    const global = renderEntry(template, '0.4.0', accepted, renderEntry(template, first, accepted, prior))
    const trial = renderEntry(template, japan, japanAccepted, global)
    expect(() => selectMarketplaceDefault(trial)).toThrow('already be published')
    const stable = renderEntry(template, '0.5.0', japanAccepted, trial)
    const selected = selectMarketplaceDefault(stable)
    const expected = stable.versions.map(v => ({ ...v, default: v.name === '0.5.0' }))
    expect(selected.versions).toEqual(expected)
    expect(stable.versions.filter(v => v.default).map(v => v.name)).toEqual(['0.3.8'])
    const before = YAML.parse(stable.definitionYAML) as Document
    expect(YAML.parse(selected.definitionYAML)).toEqual({ ...before, spec: { ...before.spec, versions: expected } })
    expect(selectMarketplaceDefault(selected)).toEqual(selected)
    const next = renderEntry(template, '0.5.0-ink.2', nextDigest, selected)
    expect(next.versions.filter(v => v.default).map(v => v.name)).toEqual(['0.5.0'])
    for (const [version, pin] of [['0.4.0', accepted], [japan, japanAccepted], ['0.5.0', japanAccepted]] as const) {
      expect(catalogContainsRelease({ schemaVersion: 1, entries: [next] }, version, pin)).toBeTrue()
    }
    const candidateDefault = trial.versions.map(v => ({ ...v, default: v.name === japan }))
    expect(() => selectMarketplaceDefault({ ...trial, versions: candidateDefault })).toThrow('unexpected Contacts default')
    expect(() => selectMarketplaceDefault({ ...stable, versions: selected.versions })).toThrow('catalog and definition disagree')
    expect(() => selectMarketplaceDefault({ ...stable, updatePolicy: { ...stable.updatePolicy, default: 'follow' } })).toThrow('update policy')
  })

  test('never sends a stable or malformed release to Cloud before approval', async () => {
    const fetcher = mock(async () => Response.json({ data: [] }))
    for (const version of [
      '0.4.0', '0.4.1', '0.4.0-ink.0', '0.4.0-rc.1', '0.4.0-ink.1.extra',
      '0.5.0', '0.5.1-ink.1', '0.5.0-ink.0', '0.5.0-rc.1', '0.5.0-ink.1.extra', '0.6.0-ink.1',
    ]) {
      await expect(submitEntry(template, version, digest, 'https://catalog.example', 'test', fetcher))
        .rejects.toThrow('stable publication is blocked')
    }
    await expect(submitEntry(template, '0.3.9', digest, 'https://catalog.example', 'test', fetcher)).rejects.toThrow('legacy tags')
    expect(fetcher).not.toHaveBeenCalled()
    await expect(submitEntry(template, first, digest, 'https://catalog.example', 'test', fetcher)).rejects.toThrow('existing default')
    expect(fetcher).toHaveBeenCalledTimes(1)
  })
})

test('catalog readback requires the exact slug, version and image digest', () => {
  const entry = renderEntry(template, '0.2.0', digest)
  expect(catalogContainsRelease({ schemaVersion: 1, entries: [entry] }, '0.2.0', digest)).toBe(true)
  expect(catalogContainsRelease({ schemaVersion: 1, entries: [entry] }, '0.2.0', nextDigest)).toBe(false)
  expect(catalogContainsRelease({ schemaVersion: 1, entries: [entry] }, '0.2.1', digest)).toBe(false)
  expect(catalogContainsRelease({ schemaVersion: 1, entries: [{ ...entry, slug: 'directory' }] }, '0.2.0', digest)).toBe(false)
  expect(catalogContainsRelease({ entries: [entry] }, '0.2.0', digest)).toBe(false)
})

describe('submitEntry', () => {
  const previous = renderEntry(template, '0.3.8', nextDigest)
  const candidate = '0.4.0-ink.1'
  for (const [status, state] of [[202, 'queued'], [200, 'snapshot']] as const) {
    test(`returns the ${state} snapshot without polling when publication returns ${status}`, async () => {
      const fetcher = mock(async (url: string, init: RequestInit) => {
        expect(init.headers).toEqual({ authorization: 'Bearer admin-token', 'content-type': 'application/json' })
        if (url.endsWith('/entries')) {
          expect(init.method).toBe('GET')
          return Response.json({ data: [previous] })
        }
        if (url.endsWith('/entries/contacts')) {
          expect(init.method).toBe('PUT')
          expect(JSON.parse(init.body as string)).toEqual(renderEntry(template, candidate, digest, previous))
          return Response.json({})
        }
        expect(url).toBe('https://catalog.example/api/v1/catalog/publish')
        expect(init.method).toBe('POST')
        return Response.json({ id: 'immutable-snapshot', state }, { status })
      })
      expect(await submitEntry(template, candidate, digest, 'https://catalog.example', 'admin-token', fetcher))
        .toEqual({ id: 'immutable-snapshot', state })
      expect(fetcher).toHaveBeenCalledTimes(3)
    })
  }

  for (const [status, publication] of [
    [200, { id: 'snapshot', state: 'queued' }],
    [202, { id: 'snapshot', state: 'snapshot' }],
    [200, { state: 'snapshot' }],
    [200, { id: 'snapshot\nstate=queued', state: 'snapshot' }],
    [202, { id: 'snapshot', state: 'complete' }],
    [500, { error: 'dispatch failed' }],
  ] as const) {
    test(`rejects invalid publication response ${status} ${JSON.stringify(publication)}`, async () => {
      const fetcher = mock(async (url: string) => {
        if (url.endsWith('/entries')) return Response.json({ data: [previous] })
        if (url.endsWith('/entries/contacts')) return Response.json({})
        return Response.json(publication, { status })
      })
      await expect(submitEntry(template, candidate, digest, 'https://catalog.example', 'admin-token', fetcher))
        .rejects.toThrow(status === 500 ? 'POST /catalog/publish failed (500)' : 'catalog publish response must contain')
      expect(fetcher).toHaveBeenCalledTimes(3)
    })
  }
})
