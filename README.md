# Contacts

Contacts is AppThrust's business-card scanning and shared contacts app.
The **Japan Haiku** build is for organization-approved cards and always
requires review. **0.4.0** uses Global Haiku for fictional cards only.
These are separate installations, not a switch on an existing key.
New Marketplace installations default to **0.5.0** (Japan Haiku, pinned).
Existing installations keep their selected version and database.
The Go server in `cmd/server` serves the React SPA,
`/api/contacts/v1/*`, `/config`, and `/launcher` from one origin behind the OIDC
edge. The SPA uses the session cookie and never handles tokens. PostgreSQL stores
application data. The standalone release does not install Directory or the
legacy gateway. Multi-card splitting and Directory links below refer to the
legacy installation.

The app is released independently of the platform. Source was imported from
`appthrust/platform` commit `27347914ee15817f27a42055160b42506edc73e6`, paths
`cmd/contacts-server` and `dashboard/packages/contacts`.
The original design and API contract are in
[the Contacts design](https://github.com/appthrust/platform/tree/main/design/platform/builtin-app-contacts)
(`README.md`, `auto-registration.md`, and `sheet-split.md`).

## Screens

| Path | Screen |
| --- | --- |
| `/` (`?card=<id>`) | Scan: drop zone or camera picker, grouped multi-card sheets, per-card OCR status, automatic registration with undo, and review with the original sheet. Reading cards poll every 3 seconds. |
| `/contacts` (`?q&company&tag&known=me`) | Search and filters, grouped by company, and "met by N". |
| `/contacts/<id>` | Contact header, automatic-registration badge, card gallery, encounters with Directory links, editing with `If-Match`, tags, history, admin merge, and archive. |
| `/companies`, `/companies/<id>` | Companies and their contacts, editing, and admin merge. |
| `/duplicates` | Proposed duplicate pairs with a choice of which contact to keep. |
| `/settings` | OCR engine and image locality, admin-selectable OCR model, registration policy, thresholds, required fields, privacy defaults, CSV export, and counts. |

## Develop

Use Go 1.26 or newer and Bun 1.4.1. The public Go SDK is
[`github.com/appthrust/appserver-go`](https://github.com/appthrust/appserver-go)
`v0.7.2`; there are no platform module dependencies or local replacements.

```sh
go build ./... && go test ./...
go vet ./...
cd web
export NODE_AUTH_TOKEN="$(gh auth token)"
bun install --frozen-lockfile
bun run typecheck
bun run build:image
```

The two shared npm packages, `@appthrust/app-launcher` and
`@appthrust/platform-dashboard-i18n`, use the published `^0.1.0` versions from
GitHub Packages. `web/.npmrc` reads `NODE_AUTH_TOKEN`; use a token with package read
access. The registry-resolved `web/bun.lock` is committed. The Tailwind source scan
includes the installed launcher package so its styles are bundled.

Run these in separate terminals from `web/`:

```sh
bun run mock   # in-memory API on 127.0.0.1:5246 (CONTACTS_MOCK_PORT)
bun run dev    # Vite on :5248 (CONTACTS_PORT), proxies /api, /config, /launcher
```

Against a real server instead of the mock, set `CONTACTS_API_UPSTREAM=<origin>` and
either `CONTACTS_DEV_BEARER=<token>` for a local Go server or
`CONTACTS_DEV_COOKIE_FILE=<file>` holding the Cookie header of an authenticated
browser session. From the repository root, run the server with:

```sh
go run ./cmd/server --static-dir web/dist
```

Configure `PLATFORM_API_URL`, `PLATFORM_PROJECT_ID`, the `PLATFORM_*` identity
settings, and `CONTACTS_DATABASE_URL` (or `DATABASE_URL`) for a real integration.
`CONTACTS_DIRECTORY_URL` and `CONTACTS_DIRECTORY_PUBLIC_URL` configure Directory;
`CONTACTS_LLM_URL` and optional `CONTACTS_LLM_MODEL` configure OCR through AI
Gateway. `CONTACTS_PUBLIC_URL` must be an HTTPS origin. The listen default is
`:8080`; `--static-dir` or `CONTACTS_STATIC_DIR` overrides `/srv/contacts`.

The default image remains `gcr.io/distroless/static:nonroot`, runs as user `65532`, exposes
`8080`, serves the SPA from `/srv/contacts`, and starts `/contacts-server`.
OCR is a Go client of AI Gateway, not a dependency on a native OCR executable.
One card is read at a time. A read may take up to 330 seconds, just above the 300
seconds AI Gateway and the in-Project model servers allow one completion, so a
CPU-only model such as `llm` (`gemma3:4b`, about 160 seconds per card on 2 CPUs)
finishes instead of failing with `context deadline exceeded`. Cards uploaded
meanwhile stay `pending` and are read in order.

### Japan Haiku (0.5.0)

In Marketplace select **Contacts → 0.5.0 → pinned** for a new installation
with its own Project database. Do not reuse a 0.4.0 installation, database
or consent. Keep sign-in required and connect the Web component to Platform.
For a local build use `--target haiku-jp-vision`.

To enable reading, follow the [Japan Haiku Gateway requirements](https://github.com/appthrust/platform/blob/main/docs/guides/operations/ai-gateway.md#allow-real-data-with-japan-haiku).
An administrator must enable real data in the organization policy and
explicitly allow `jp.anthropic.claude-haiku-5-5` in the Project. Select the
dedicated real-data connection for the Web component, not a Global model.
A connection does not prove permission. The Gateway checks access, Japan
inference (Tokyo or Osaka), disabled invocation logging and the dedicated
Bedrock Project's `none` retention before dispatch.

Upload only images your organization authorizes, including the background.
Use one card per image. Confirm each upload or retry; API clients send
`X-Contacts-Japan-Image: haiku-jp-vision`. Contacts sends the normalized
JPEG and extraction instructions through the Project Gateway, never to a
fallback model. The Gateway's retention requirement does **not** apply to
Contacts: its Project database stores card images, extractions and contacts.
Check the fields and visibility before creating a contact or linking to one.

For storage without AI, choose manual entry (`X-Contacts-Japan-Image: manual`
on upload). Such images are never queued. A later read requires a separate
confirmation. Without a connection, when reading is off, or if the Gateway
refuses a request, enter the details by hand. Settings allow review or
reading off, never automatic creation or linking.

### Global Application Vision (fictional cards only)

The default Docker target `haiku-vision` uses `global.anthropic.claude-haiku-5-5`.
For a local build use the same package secret as below. `nova-vision` selects
Nova 2 Lite for comparisons. The `contacts` target and unmodified `go run`
use the legacy Chat Completions client.

In Marketplace select **Contacts → 0.4.0 → pinned** for a new installation
on the shared runtime. Use production, a fresh Project PostgreSQL database
and authenticated access. In the Web component's Connections tab select AI
Gateway and enable `global.anthropic.claude-haiku-5-5`. The installation
and both policy layers must explicitly allow that profile. Installing the
app does not grant Bedrock access. The connection supplies
`OPENAI_BASE_URL`, `OPENAI_API_KEY` and TLS trust. This build never uses
`CONTACTS_LLM_URL`, model overrides, model discovery or sheet splitting.

Upload one fictional card per image. On each upload or retry, a signed-in
member must confirm that the entire image is fictional and may be sent abroad
by the displayed reader (set `X-Contacts-Fictional-Image` to the current
`ocr.extractor` from `/me`). This is not a PII detector. Never use
real cards. Contacts sends the normalized JPEG to the Project gateway's
`/v1/responses` with `store: false`. Contacts still stores the card and its
extractions. Without a connection, with reading off, for WebP/HEIC or for
normalized images over 2 MiB, enter the details by hand.

Review is the default: compare the proposed fields with the image and correct
misread names or departments before saving. An administrator can explicitly
enable automatic registration. Confidence scores are model estimates, not
verified accuracy. Missing scores, low confidence or ambiguous matches need
review even if the email is an exact match.

### Mock behavior

The mock (`web/src/dev/mock-contacts.ts`, fixtures in `mock-fixtures.ts`) seeds
three members (山田 admin and caller, 佐藤, and 鈴木 without a Directory person),
four companies, twelve contacts with two duplicate pairs, two private contacts,
one draft, two automatically registered contacts, and one low-confidence review.

OCR is fake only in this development mock: uploads stay pending for
`MOCK_OCR_DELAY_MS` (default 2000), then read the next of three canned cards and
register according to the project's `GET`/`PUT /settings` policy. With defaults,
a new person read at 0.92 is AutoCreated, 伊藤 さくら with a known email is
AutoLinked, and a 0.45 read waits for review. `POST /cards/{id}/unlink` undoes a
registration. The mock gateway offers `gemma3:4b` (appthrust, in-cluster),
`gpt-5-mini` (openai, external), and `qwen3-vl-4b-instruct-fp8` (vision, in-cluster).
Changing the model changes the next read and locality notice, not the release
default (`gemma3:4b`).

An upload whose filename contains `sheet` is split into 3–6 cards: a digit 3–6
selects the count, otherwise it is `3 + size mod 4`. Each card is an SVG drawing
of a different person; the third is read at 0.48 and waits for review. The sheet
image is owner/admin-only and is removed with its last card. Set `MOCK_ROLE` to
anything other than `Admin` for a plain member, or `MOCK_OCR=off` for unavailable
OCR and no sheet splitting.

`GET /api/contacts/v1/openapi.json` reads the server's committed document at
`cmd/server/internal/api/openapi.json` unchanged. The existing mock contract test
checks that every documented operation is handled.

| Request | Effect |
| --- | --- |
| `POST /api/contacts/v1/__mock/reset` | Reseed. |
| `POST /api/contacts/v1/__mock/caller` `{memberId, admin?}` | Switch the signed-in member. |
| `POST /api/contacts/v1/__mock/ocr` `{available?, delayMs?, failNext?, model?, local?}` | Configure availability, delay, next failure, reported model, and locality. |

### Checks and local image

```sh
go build ./... && go test ./...
go vet ./...
bun test hack/
(cd web && bun install --frozen-lockfile && bun run build:image)
(cd web && bun run typecheck && bun run test)
NODE_AUTH_TOKEN="$(gh auth token)" docker build --platform linux/amd64 \
  --secret id=NODE_AUTH_TOKEN,env=NODE_AUTH_TOKEN -t contacts-local .
```

PostgreSQL integration tests skip unless `BUILTIN_APPSERVER_TEST_DATABASE_URL` or
`BUILDER_CONSOLE_TEST_DATABASE_URL` supplies a test database that allows isolated
schema creation. Publisher tests use mocked HTTP and no live service.

## Catalog and release

`catalog/entry.yaml` preserves the complete specification and every served version
from the read-only `appthrust-ink-pmc001` Contacts ApplicationStackDefinition. Its
compatibility floor is `0.1.0`, retaining the original immutable
`ghcr.io/appthrust/platform/contacts@sha256:ee76d16fc359a16fc46be2e5f08e1b94c0dfe3b6f2ca624154158dd301e76002`
image. The published catalog carries the rest of the immutable version history.

When a release is authorized, push a `v<semver>` tag. The publisher workflow:

1. Builds a `0.5.0-ink.N` (Japan) or `0.4.0-ink.N` (Global) candidate
   for Linux amd64 and arm64 and signs
   its image index. After acceptance, record its exact version and digest in
   the publisher. The stable tag verifies the candidate signature and signed
   catalog before signing the same index, without rebuilding it.
2. Preserves the current default and prior versions. Publishes each candidate
   in `candidate-<version>` and its approved release in `pinned-<version>`.
   The signed standalone Web and Project PostgreSQL declarations both pin
   the Web digest. Previous versions retain their dependencies and streams.
3. PUTs `/api/v1/catalog/entries/contacts` and POSTs `/api/v1/catalog/publish`.
   HTTP 202 `{id, state: "queued"}` means Cloud dispatched publication; HTTP 200
   `{id, state: "snapshot"}` causes the workflow to mint a Cloud-scoped GitHub App
   token and dispatch `catalog-publish` with the snapshot ID.
4. Waits up to 10 minutes for the signed catalog artifact to contain the exact
   Contacts version and digest. It verifies the index digest and the Cloud
   catalog-publish workflow signature; dispatch alone is not success.

The workflow is guarded to `appthrust/contacts` and serialized by
`contacts-catalog-publish`. It needs repository secret `CLOUD_CATALOG_ADMIN_TOKEN`,
variable `CLOUD_API_URL` (default `https://api.appthrust.com`), and organization
secrets `APPTHRUST_GITHUB_ACTIONS_APP_ID` and
`APPTHRUST_GITHUB_ACTIONS_APP_PRIVATE_KEY`. The GitHub App must be installed for
`appthrust/cloud` with repository dispatch permission. GitHub Packages must grant
this repository read access to the shared npm packages. `GITHUB_TOKEN` enters the
Docker build only as the `NODE_AUTH_TOKEN` BuildKit secret. The GHCR image package
must be public after the first release.

To change the default for new installations, first publish and verify the
stable version. Review the default selection in the publisher, then run
**Publish Contacts catalog listing** on `main` with `set_default` enabled.
This changes the recorded default, not the image or any installed app.
Ordinary listing updates do not select a version.

The publisher CLI is:

```sh
bun hack/publish-entry.ts submit --version 0.4.0-ink.1 --digest sha256:<image-index-digest>
bun hack/publish-entry.ts await --version 0.4.0 --digest sha256:<image-index-digest>
```

`await` uses ORAS and Cosign; it needs no Cloud admin token. `follow` and
in-place upgrades are not supported for 0.4.0 or 0.5.0.
`/releasez` reports catalog-rendered
`CONTACTS_RELEASE_VERSION` and `CONTACTS_ARTIFACT_DIGEST`.

Migration authority:
[First-party app repositories](https://github.com/appthrust/platform/blob/main/design/platform/marketplace-apps/first-party-app-repositories.md),
sections **App repository** and **Migration**.
