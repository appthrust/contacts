import { createHash } from 'node:crypto'
import { execFile } from 'node:child_process'
import { appendFile } from 'node:fs/promises'
import { isDeepStrictEqual, parseArgs, promisify } from 'node:util'
import { YAML } from 'bun'
import { loadListing, type Listing, type MediaBlob, uploadMedia, validateListing } from './catalog-listing'

const catalogRepository = 'ghcr.io/appthrust/catalog'
const imageRepository = 'ghcr.io/appthrust/contacts'
const standaloneWebAI = 'platform.appthrust.io/standalone-web-ai-v1'
const projectPostgres = 'platform.appthrust.io/project-postgresql-v1'
const sharedHTTP = 'platform.appthrust.io/shared-http-v1'
const globalHaiku = { target: 'haiku-vision' } as const
const japanHaiku = { target: 'haiku-jp-vision' } as const
const marketplaceDefault = '0.5.0'
const priorDefault = '0.3.8'

// A stable tag may only promote the index explicitly accepted on ink.
const promotions = new Map<string, { source: string; digest: string }>([
  ['0.4.0', { source: '0.4.0-ink.1', digest: 'sha256:fff5c2389064ccca850867238e30dcd7e7ed5445f7424943c2fff30a7a143350' }],
  ['0.5.0', { source: '0.5.0-ink.1', digest: 'sha256:cf738e3e9bdec8d93b98cd15dc15260f00c0d6a6f05df46130065587c13d2090' }],
])

// A tag either builds one fixed target or promotes a verified index, never both.
function publicationFor(version: string) {
  if (/^0\.4\.0-ink\.[1-9]\d*$/.test(version)) return globalHaiku
  if (/^0\.5\.0-ink\.[1-9]\d*$/.test(version)) return japanHaiku
  return promotions.get(version)
}

function standaloneStream(version: string): string | undefined {
  const release = publicationFor(version)
  if (release) return `${'target' in release ? 'candidate' : 'pinned'}-${version}`
}
const digestPattern = /^sha256:[a-f0-9]{64}$/
const versionPattern = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-(?:0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*)(?:\.(?:0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*))*)?$/
const exec = promisify(execFile)

export interface CatalogVersion {
  name: string
  images: Record<string, string>
  stream: string
  minPlatformVersion?: string
  default: boolean
  served?: boolean
}

export interface CatalogEntry {
  slug: string
  definitionYAML: string
  versions: CatalogVersion[]
  updatePolicy: { default: 'pinned' | 'follow'; allowed: Array<'pinned' | 'follow'> }
  display: { category?: string; icon?: string }
  listing?: Listing
  publishedAt: string | null
}

interface Definition {
  apiVersion: string
  kind: string
  metadata: { name: string; annotations?: Record<string, string> }
  spec: {
    display: { category: string; iconRef?: { name: string } }
    versions: CatalogVersion[]
    updatePolicy: CatalogEntry['updatePolicy']
  }
}

function validateVersion(version: string) {
  if (version.length > 63 || !versionPattern.test(version)) {
    throw new Error('version must be SemVer without a v prefix or build metadata (at most 63 characters)')
  }
  const release = publicationFor(version)
  if (!release && !/^0\.[1-3]\.\d+$/.test(version)) {
    throw new Error('unsupported release; stable publication is blocked until a candidate is accepted')
  }
  return release
}

function validatePublication(version: string) {
  const release = validateVersion(version)
  if (!release) throw new Error('legacy tags require their original release source')
  return release
}

export function validateRelease(version: string, digest: string): void {
  const release = validateVersion(version)
  if (release && 'digest' in release && release.digest !== digest) throw new Error('stable publication is blocked for an unaccepted digest')
  if (!digestPattern.test(digest) || digest === `sha256:${'0'.repeat(64)}`) {
    throw new Error('digest must be a non-placeholder sha256 image index digest')
  }
}

function parseDefinition(template: string): Definition {
  const definition = YAML.parse(template) as Definition
  if (definition.apiVersion !== 'appthrust.io/v1alpha1' || definition.kind !== 'ApplicationStackDefinition' || definition.metadata.name !== 'contacts') {
    throw new Error('template must be the contacts ApplicationStackDefinition')
  }
  return definition
}

function databaseRequirement(image: string) {
  return { database: { image, minimumLogicalStorageBytes: 1073741824 } }
}

function declaration(definition: Definition, key: string): Record<string, unknown> {
  const raw = definition.metadata.annotations?.[key]
  if (raw === undefined) return {}
  const value = JSON.parse(raw)
  // Reject duplicate keys in these compact version-to-pin declarations.
  if (!value || typeof value !== 'object' || Array.isArray(value) || !Object.keys(value).length ||
      JSON.stringify(value) !== raw.replace(/\s/g, '')) throw new Error(`invalid ${key} declaration`)
  return value
}

function readHistory(entry: Pick<CatalogEntry, 'definitionYAML' | 'versions'>) {
  const definition = parseDefinition(entry.definitionYAML)
  const web = declaration(definition, standaloneWebAI)
  const databases = declaration(definition, projectPostgres)
  const shared = declaration(definition, sharedHTTP)
  const indexed = new Map(entry.versions.map(v => [v.name, v]))
  if (indexed.size !== entry.versions.length) throw new Error('duplicate catalog version')
  let pins = 0
  for (const v of definition.spec.versions) {
    const index = indexed.get(v.name)
    if (!index || index.stream !== v.stream || index.default !== v.default || index.minPlatformVersion !== v.minPlatformVersion ||
        (index.served !== undefined && index.served !== v.served) || !isDeepStrictEqual(index.images, v.images)) {
      throw new Error(`catalog and definition disagree for version ${v.name}`)
    }
    indexed.delete(v.name)
    const stream = standaloneStream(v.name)
    if (!stream) {
      if (v.stream.startsWith('candidate-') || v.stream.startsWith('pinned-')) throw new Error('reserved candidate stream')
      continue
    }
    const image = v.images.web
    if (Object.hasOwn(shared, v.name)) throw new Error('standalone and Shared HTTP cannot overlap')
    if (!image?.startsWith(`${imageRepository}@`) || Object.keys(v.images).length !== 1 ||
        (v.default !== false && v.name !== marketplaceDefault) || v.served !== true || v.stream !== stream ||
        web[v.name] !== image || !isDeepStrictEqual(databases[v.name], databaseRequirement(image))) {
      throw new Error(`cannot retrofit standalone enrollment for ${v.name}`)
    }
    validateRelease(v.name, image.slice(imageRepository.length + 1))
    const accepted = promotions.get(v.name)
    if (accepted && web[accepted.source] !== image) throw new Error('missing accepted Contacts candidate')
    pins++
  }
  if (indexed.size || Object.keys(web).length !== pins || Object.keys(databases).length !== pins) {
    throw new Error('catalog annotations must refer only to recorded candidates')
  }
  if (definition.spec.versions.filter(v => v.default).length !== 1) throw new Error('catalog must retain exactly one default')
  return { definition, web, databases }
}

export function renderEntry(template: string, version: string, digest: string, previous?: CatalogEntry, listing?: Listing): CatalogEntry {
  validateRelease(version, digest)
  if (previous && previous.slug !== 'contacts') throw new Error('previous entry must have slug contacts')
  const floor = parseDefinition(template)
  if ([standaloneWebAI, projectPostgres, sharedHTTP].some(key => floor.metadata.annotations?.[key] !== undefined) ||
      floor.spec.versions.some(v => standaloneStream(v.name))) throw new Error('cannot enroll the catalog floor')
  const history = previous && readHistory(previous)
  // All versions share the same dependency graph. Only the signed opt-in
  // version skips installation of Directory and the legacy gateway.
  const definition = history?.definition ?? floor
  const versions = new Map(definition.spec.versions.map(v => [v.name, v]))
  for (const seed of floor.spec.versions) {
    if (!isDeepStrictEqual(versions.get(seed.name)?.images, seed.images)) {
      throw new Error(`version ${seed.name} already has different immutable images`)
    }
  }
  const image = `${imageRepository}@${digest}`
  const accepted = promotions.get(version)
  if (accepted && history?.web[accepted.source] !== image) throw new Error('missing accepted Contacts candidate')
  const existing = versions.get(version)
  if (existing && (existing.images.web !== image || Object.keys(existing.images).length !== 1)) {
    throw new Error(`version ${version} already has different immutable images`)
  }
  if (!existing) {
    const stream = standaloneStream(version)
    if (stream) {
      definition.metadata.annotations = {
        ...definition.metadata.annotations,
        [standaloneWebAI]: JSON.stringify({ ...history?.web, [version]: image }),
        [projectPostgres]: JSON.stringify({ ...history?.databases, [version]: databaseRequirement(image) }),
      }
    } else {
      for (const prior of versions.values()) prior.default = false
    }
    versions.set(version, {
      name: version, images: { web: image }, stream: stream ?? version.split('.').slice(0, 2).join('.'),
      served: true, default: !stream,
    })
  }
  definition.spec.versions = [...versions.values()]
  if (listing) validateListing(listing)
  const carried = listing ?? previous?.listing
  return {
    slug: 'contacts',
    definitionYAML: YAML.stringify(definition),
    versions: definition.spec.versions,
    updatePolicy: definition.spec.updatePolicy,
    display: { category: definition.spec.display.category, icon: definition.spec.display.iconRef?.name },
    ...(carried ? { listing: carried } : {}),
    publishedAt: previous?.publishedAt ?? null,
  }
}

/**
 * Replaces only the listing of the entry the catalog already records. Versions,
 * policy and display stay exactly as stored: a listing change never implies a
 * release. Requires a published entry; the first tag publish carries the
 * listing itself.
 */
export function renderListingUpdate(current: CatalogEntry, listing: Listing): CatalogEntry {
  if (current.slug !== 'contacts') throw new Error('current entry must have slug contacts')
  validateListing(listing)
  return { ...current, listing }
}

function recognizedDefault(versions: CatalogVersion[]): boolean {
  const defaults = versions.filter(v => v?.default === true)
  if (defaults.length !== 1) return false
  const selected = defaults[0]!
  return selected.served !== false && (selected.name === priorDefault ||
    (selected.name === marketplaceDefault && selected.stream === standaloneStream(marketplaceDefault) &&
      selected.images?.web === `${imageRepository}@${promotions.get(marketplaceDefault)!.digest}`))
}

// A default change never adds a version or enrolls an existing image. Validate
// the stored definition, both signed pins and the accepted candidate first.
export function selectMarketplaceDefault(current: CatalogEntry): CatalogEntry {
  if (current.slug !== 'contacts' || current.updatePolicy.default !== 'pinned' || !recognizedDefault(current.versions)) {
    throw new Error('unexpected Contacts default or update policy')
  }
  const { definition, web } = readHistory(current)
  if (!web[marketplaceDefault] || !isDeepStrictEqual(current.updatePolicy, definition.spec.updatePolicy)) {
    throw new Error('the approved Contacts release must already be published with its pinned policy')
  }
  if (current.versions.some(v => v.name === marketplaceDefault && v.default)) return current
  for (const v of definition.spec.versions) v.default = v.name === marketplaceDefault
  return {
    ...current,
    definitionYAML: YAML.stringify(definition),
    versions: current.versions.map(v => ({ ...v, default: v.name === marketplaceDefault })),
  }
}

export function catalogContainsRelease(index: unknown, version: string, digest: string): boolean {
  if (!index || typeof index !== 'object' || !('schemaVersion' in index) || index.schemaVersion !== 1 ||
    !('entries' in index) || !Array.isArray(index.entries)) return false
  const entries = index.entries.filter(entry => entry?.slug === 'contacts')
  const versions: CatalogVersion[] = entries[0]?.versions
  if (entries.length !== 1 || !Array.isArray(versions)) return false
  const matches = versions.filter(v => v?.name === version)
  const pin = matches[0]
  if (matches.length !== 1 || pin?.images?.web !== `${imageRepository}@${digest}` || Object.keys(pin.images).length !== 1) return false
  const stream = standaloneStream(version)
  return !stream || (pin.stream === stream && pin.served !== false &&
    (pin.default === false || version === marketplaceDefault) && recognizedDefault(versions))
}

async function command(args: string[], deadline: number): Promise<string> {
  const remaining = deadline - Date.now()
  if (remaining <= 0) throw new Error('catalog publication deadline exceeded')
  const { stdout } = await exec(args[0]!, args.slice(1), { timeout: Math.min(30_000, remaining), maxBuffer: 16 * 1024 * 1024 })
  return stdout
}

async function catalogLayer(digest: string, deadline: number): Promise<string> {
  const bytes = await command(['oras', 'blob', 'fetch', '--output', '-', `${catalogRepository}@${digest}`], deadline)
  if (`sha256:${createHash('sha256').update(bytes).digest('hex')}` !== digest) throw new Error('catalog layer digest mismatch')
  return bytes
}

async function publishedRelease(version: string, digest: string, deadline: number): Promise<boolean> {
  const manifestDigest = (await command(['oras', 'resolve', `${catalogRepository}:latest`], deadline)).trim()
  if (!digestPattern.test(manifestDigest)) throw new Error('catalog manifest has an invalid digest')
  const reference = `${catalogRepository}@${manifestDigest}`
  const manifest = JSON.parse(await command(['oras', 'manifest', 'fetch', reference], deadline))
  const layer = manifest.layers?.[0]
  if (manifest.artifactType !== 'application/vnd.appthrust.app-catalog.v1+json' ||
    layer?.mediaType !== 'application/json' || layer.annotations?.['org.opencontainers.image.title'] !== 'index.json' ||
    !digestPattern.test(layer.digest)) throw new Error('catalog artifact has an invalid index layer')
  const index = JSON.parse(await catalogLayer(layer.digest, deadline))
  if (!catalogContainsRelease(index, version, digest)) return false
  const entry = index.entries.find((e: CatalogEntry) => e.slug === 'contacts')
  const document = manifest.layers.find((item: { annotations?: Record<string, string> }) =>
    item.annotations?.['org.opencontainers.image.title'] === 'definitions/contacts.yaml')
  if (document?.mediaType !== 'application/yaml' || !digestPattern.test(document.digest) ||
      document.digest !== entry.definition?.digest) throw new Error('catalog has no matching Contacts definition layer')
  readHistory({ definitionYAML: await catalogLayer(document.digest, deadline), versions: entry.versions })
  // latest may move before signing completes. Only a matching, trusted artifact
  // is publication proof; never treat the dispatch response as success.
  await command(['cosign', 'verify', '--certificate-oidc-issuer', 'https://token.actions.githubusercontent.com',
    '--certificate-identity', 'https://github.com/appthrust/cloud/.github/workflows/catalog-publish.yml@refs/heads/main', reference], deadline)
  console.log(`Published contacts ${version} in signed catalog ${reference}`)
  return true
}

export interface CatalogPublication {
  id: string
  state: 'queued' | 'snapshot'
}

/**
 * The image digest the catalog already records for `version`, or null. A
 * re-run of the publish workflow (for example after a failed Cloud signing
 * dispatch) must reuse this image instead of building a new one: versions are
 * immutable, so a second build with a different digest is rejected.
 */
export async function recordedDigest(
  version: string,
  baseURL: string,
  token: string,
  fetcher: (url: string, init: RequestInit) => Promise<Response> = fetch,
): Promise<string | null> {
  const response = await fetcher(`${baseURL}/api/v1/catalog/entries`, {
    method: 'GET',
    headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
    signal: AbortSignal.timeout(30_000),
    redirect: 'error',
  })
  if (response.status !== 200) throw new Error(`GET /catalog/entries failed (${response.status})`)
  const current = await response.json() as { data: CatalogEntry[] }
  if (!Array.isArray(current.data)) throw new Error('catalog entries response must contain data[]')
  const recorded = current.data.find(entry => entry.slug === 'contacts')?.versions.find(entry => entry.name === version)
  if (!recorded) return null
  const image = recorded.images.web
  if (typeof image !== 'string' || !image.startsWith(`${imageRepository}@`) || Object.keys(recorded.images).length !== 1) {
    throw new Error(`version ${version} is recorded with an unexpected image set`)
  }
  const digest = image.slice(imageRepository.length + 1)
  if (!digestPattern.test(digest)) throw new Error(`version ${version} is recorded with an invalid digest`)
  return digest
}

interface CatalogClient {
  request(path: string, method: string, body?: unknown): Promise<Response>
  entryRequest(path: string, method: string, body?: unknown): Promise<unknown>
  currentEntry(): Promise<CatalogEntry | undefined>
  publish(): Promise<CatalogPublication>
}

function catalogClient(baseURL: string, token: string, fetcher: (url: string, init: RequestInit) => Promise<Response>): CatalogClient {
  async function request(path: string, method: string, body?: unknown): Promise<Response> {
    return fetcher(`${baseURL}/api/v1/catalog/${path}`, {
      method,
      headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: AbortSignal.timeout(30_000),
      redirect: 'error',
    })
  }
  async function entryRequest(path: string, method: string, body?: unknown): Promise<unknown> {
    const response = await request(path, method, body)
    if (response.status !== 200) throw new Error(`${method} /catalog/${path} failed (${response.status})`)
    return response.json()
  }
  return {
    request,
    entryRequest,
    async currentEntry() {
      const current = await entryRequest('entries', 'GET') as { data: CatalogEntry[] }
      if (!Array.isArray(current.data)) throw new Error('catalog entries response must contain data[]')
      return current.data.find(entry => entry.slug === 'contacts')
    },
    async publish() {
      const response = await request('publish', 'POST')
      if (response.status !== 200 && response.status !== 202) throw new Error(`POST /catalog/publish failed (${response.status})`)
      const publication = await response.json() as CatalogPublication
      if (typeof publication.id !== 'string' || !publication.id || /[\r\n]/.test(publication.id) ||
        !(response.status === 202 && publication.state === 'queued' || response.status === 200 && publication.state === 'snapshot')) {
        throw new Error('catalog publish response must contain a queued (202) or snapshot (200) snapshot id')
      }
      return publication
    },
  }
}

export async function submitEntry(
  template: string,
  version: string,
  digest: string,
  baseURL: string,
  token: string,
  fetcher: (url: string, init: RequestInit) => Promise<Response> = fetch,
  listing?: { listing: Listing; media: MediaBlob[] },
): Promise<CatalogPublication> {
  validatePublication(version)
  validateRelease(version, digest)
  const client = catalogClient(baseURL, token, fetcher)
  const previous = await client.currentEntry()
  const entry = renderEntry(template, version, digest, previous, listing?.listing)
  if (standaloneStream(version) && (!previous || !recognizedDefault(entry.versions))) {
    throw new Error('expected a recognized existing default for Contacts')
  }
  if (listing) await uploadMedia(listing.media, baseURL, token, fetcher)
  await client.entryRequest('entries/contacts', 'PUT', entry)
  return client.publish()
}

/** Uploads screenshots, replaces the stored entry's listing, and requests a publication. */
export async function submitListing(
  source: { listing: Listing; media: MediaBlob[] },
  baseURL: string,
  token: string,
  fetcher: (url: string, init: RequestInit) => Promise<Response> = fetch,
): Promise<CatalogPublication> {
  const client = catalogClient(baseURL, token, fetcher)
  const current = await client.currentEntry()
  if (!current) throw new Error('catalog has no contacts entry yet; publish a release tag first')
  await uploadMedia(source.media, baseURL, token, fetcher)
  await client.entryRequest('entries/contacts', 'PUT', renderListingUpdate(current, source.listing))
  return client.publish()
}

async function optionalListing(): Promise<{ listing: Listing; media: MediaBlob[] } | undefined> {
  const catalogDir = new URL('../catalog/', import.meta.url)
  if (!(await Bun.file(new URL('listing.yaml', catalogDir)).exists())) return undefined
  return loadListing(catalogDir)
}

async function main(): Promise<void> {
  const [subcommand, ...args] = Bun.argv.slice(2)
  const { values } = parseArgs({ args, options: { version: { type: 'string' }, digest: { type: 'string' } }, strict: true })
  if (subcommand === 'validate-version' || subcommand === 'recorded') {
    if (!values.version || values.digest !== undefined) throw new Error(`usage: bun hack/publish-entry.ts ${subcommand} --version <semver>`)
    const release = validatePublication(values.version)
    if (subcommand === 'validate-version') {
      const output = 'target' in release
        ? `target=${release.target}\n`
        : `source=${release.source}\naccepted=${release.digest}\n`
      if (process.env.GITHUB_OUTPUT) await appendFile(process.env.GITHUB_OUTPUT, output)
      return
    }
    const token = process.env.CLOUD_CATALOG_ADMIN_TOKEN
    if (!token) throw new Error('CLOUD_CATALOG_ADMIN_TOKEN is required')
    const baseURL = (process.env.CLOUD_API_URL ?? 'https://api.appthrust.com').replace(/\/$/, '')
    const digest = await recordedDigest(values.version, baseURL, token)
    if (process.env.GITHUB_OUTPUT) await appendFile(process.env.GITHUB_OUTPUT, `digest=${digest ?? ''}\n`)
    console.log(digest ? `Catalog already records ${values.version} as ${digest}` : `Catalog has no image for ${values.version}`)
    return
  }
  if (subcommand === 'validate-listing') {
    const source = await optionalListing()
    if (!source) throw new Error('catalog/listing.yaml not found')
    console.log(`Listing valid: ${Object.keys(source.listing.locales).join(',')} locales, ${source.listing.highlights?.length ?? 0} highlights, ${source.media.length} screenshots (${source.media.reduce((sum, media) => sum + media.size, 0)} bytes)`)
    return
  }
  if (subcommand === 'listing' || subcommand === 'set-default') {
    if (args.length) throw new Error(`usage: bun hack/publish-entry.ts ${subcommand}`)
    const token = process.env.CLOUD_CATALOG_ADMIN_TOKEN
    if (!token) throw new Error('CLOUD_CATALOG_ADMIN_TOKEN is required')
    const baseURL = (process.env.CLOUD_API_URL ?? 'https://api.appthrust.com').replace(/\/$/, '')
    let publication: CatalogPublication
    if (subcommand === 'set-default') {
      const client = catalogClient(baseURL, token, fetch)
      const current = await client.currentEntry()
      if (!current) throw new Error('catalog has no contacts entry')
      const selected = selectMarketplaceDefault(current)
      if (selected !== current) await client.entryRequest('entries/contacts', 'PUT', selected)
      publication = await client.publish()
    } else {
      const source = await optionalListing()
      if (!source) throw new Error('catalog/listing.yaml not found')
      publication = await submitListing(source, baseURL, token)
    }
    if (process.env.GITHUB_OUTPUT) {
      await appendFile(process.env.GITHUB_OUTPUT, `snapshot_id=${publication.id}\nstate=${publication.state}\n`)
    }
    console.log(`Catalog snapshot ${publication.id}: ${publication.state}`)
    return
  }
  if ((subcommand !== 'submit' && subcommand !== 'await') || !values.version || !values.digest) {
    throw new Error('usage: bun hack/publish-entry.ts <submit|await|recorded|listing|validate-listing> --version <semver> [--digest <sha256:hex>]')
  }
  validateRelease(values.version, values.digest)
  if (subcommand === 'submit') {
    const token = process.env.CLOUD_CATALOG_ADMIN_TOKEN
    if (!token) throw new Error('CLOUD_CATALOG_ADMIN_TOKEN is required')
    const baseURL = (process.env.CLOUD_API_URL ?? 'https://api.appthrust.com').replace(/\/$/, '')
    const template = await Bun.file(new URL('../catalog/entry.yaml', import.meta.url)).text()
    const publication = await submitEntry(template, values.version, values.digest, baseURL, token, fetch, await optionalListing())
    if (process.env.GITHUB_OUTPUT) {
      await appendFile(process.env.GITHUB_OUTPUT, `snapshot_id=${publication.id}\nstate=${publication.state}\n`)
    }
    console.log(`Catalog snapshot ${publication.id}: ${publication.state}`)
    return
  }
  const deadline = Date.now() + 10 * 60_000
  while (Date.now() < deadline) {
    try {
      if (await publishedRelease(values.version, values.digest, deadline)) return
      console.log('Catalog does not yet contain the released version and image digest')
    } catch (error) {
      console.error(`Catalog not yet verified: ${error instanceof Error ? error.message : String(error)}`)
    }
    await Bun.sleep(Math.min(15_000, Math.max(0, deadline - Date.now())))
  }
  throw new Error(`catalog did not publish the signed contacts ${values.version} image within 10 minutes`)
}

if (import.meta.main) {
  main().catch(error => {
    console.error(error instanceof Error ? error.message : String(error))
    process.exitCode = 1
  })
}
