# Tenable.io Terraform Provider

## Project Overview

Custom Terraform provider for managing Tenable.io (Vulnerability Management) resources via the Tenable API.

## Development Environment

This project uses a **VS Code devcontainer** (Dockerfile-local). All tooling — Go, Terraform, linters, security scanners — is installed inside the container. You are always running inside the devcontainer; there is no need for Docker-in-Docker or sidecar exec.

Every tool in `Dockerfile-local` is pinned to an explicit version via `ARG` (Terraform, golangci-lint, goreleaser, delve, tfplugindocs, gosec, govulncheck) — do not reintroduce `@latest`. `GOFLAGS` is deliberately left unset so the container uses Go's default `-mod=readonly`, matching CI: with `-mod=mod`, anything that shells out to `go build` (notably `tfplugindocs` during `make docs`) can silently rewrite `go.mod`/`go.sum`. `go get` and `go mod tidy` still work when you actually intend a dependency change.

### Claude Code memory

Claude Code's auto-memory for this project lives in `.claude/memory/` and is
committed, so it survives a container rebuild and is shared with the branch.
`.devcontainer/setup-claude-memory.sh` (run by `postCreateCommand`) points
`autoMemoryDirectory` there via `.claude/settings.local.json`. That setting
cannot go in the checked-in `.claude/settings.json`, which Claude Code ignores
for it, and it needs the absolute checkout path, which differs between a
codespace and the local devcontainer. Run the script by hand if the container
predates it, then restart Claude Code.

## Tech Stack

- **Language**: Go 1.26+
- **Framework**: Terraform Plugin Framework (hashicorp/terraform-plugin-framework)
- **Terraform**: 1.14+
- **Linter**: golangci-lint v2
- **Security**: gosec, govulncheck
- **Release**: goreleaser v2
- **Docs**: tfplugindocs

## Tenable API

- **Base URL**: `https://cloud.tenable.com`
- **Auth**: `X-ApiKeys: accessKey=ACCESS_KEY;secretKey=SECRET_KEY;` header
- **User-Agent**: `Integration/1.0 (Tenable; TerraformProvider; Build/VERSION)`
- **Docs**: https://developer.tenable.com
- **LLM index**: https://developer.tenable.com/llms.txt — the root file only lists section indexes; the useful one is https://developer.tenable.com/reference/llms.txt, and any reference page can be fetched as markdown by appending `.md` to its URL.

Do not assume the API round-trips a field in the shape it accepts it. Several endpoints echo back a different structure than they take (see Tags below), so check the response schema of a GET before mapping it to state.

## Project Structure

```
src/
├── main.go                      # Provider entry point
├── go.mod / go.sum
├── GNUmakefile
├── .goreleaser.yml
├── internal/
│   ├── provider/                # Provider registration (provider.go) and
│   │                            # settings resolution (config.go)
│   ├── client/                  # Tenable API HTTP client
│   ├── resources/               # Terraform resources (CRUD)
│   └── datasources/             # Terraform data sources (read-only)
├── examples/                    # Example .tf files (used by tfplugindocs)
└── templates/                   # Doc templates for tfplugindocs

mockapi/                         # Python/FastAPI fake of the Tenable.io API
├── tenableio_mock/              # app factory, config/quirks, routers, store
└── tests/                       # pytest suite, no credentials needed
```

## Commands

```bash
# Build
cd src && make build

# Test
cd src && make test

# Acceptance tests (needs real Tenable.io creds)
cd src && make testacc

# Lint
cd src && make lint

# Security (gosec + govulncheck)
cd src && make security

# Generate docs
cd src && make docs

# Install locally for dev
cd src && make install

# Run full pre-commit checks (lint + security + tests)
bash .githooks/pre-commit
```

## Mock API

`mockapi/` is a Python/FastAPI in-memory fake of every Tenable.io endpoint the
client calls. It lets the provider be exercised end to end without credentials.
Full detail in [mockapi/README.md](mockapi/README.md).

```bash
cd mockapi && make venv     # one-off
cd mockapi && make test     # pytest suite
cd mockapi && make run      # serves on 0.0.0.0:8080
```

The devcontainer's `compose-local.yaml` runs it as a `mockapi` service and sets
`TENABLEIO_BASE_URL=http://mockapi:8080` on the Go container, so local provider
runs hit the mock by default. Unset or override that variable to reach a live
tenant.

**The mock is deliberately stricter than convenient.** It echoes back exactly
what it was given and rejects what the real API rejects, because a mock more
forgiving than production certifies provider bugs as passing. Two consequences
worth remembering when a test fails against it:

- It reproduces the request/response divergences documented under Tags above —
  stringified `filters.asset`, `property`→`field`, readable operators→short
  codes, single values collapsed to bare strings — plus the scan `POST`/`GET`
  key renames and the empty bodies several writes return.
- `POST /tags/categories` answers 400 on a duplicate name rather than returning
  the existing category. `POST /tags/values` with a `category_name` *does*
  create or reuse one. That asymmetry is real, not a mock artefact.

Where the docs genuinely leave a behaviour unresolved, the mock does not guess:
it implements the conservative reading and exposes the alternative as an
environment variable (`MOCK_OMITTED_DESCRIPTION`, `MOCK_OMITTED_FILTERS`,
`MOCK_LOWERCASE_CATEGORY_NAMES`, `MOCK_SCAN_DETAILS_SETTINGS`,
`MOCK_SCAN_UPDATE_ECHO`, `MOCK_POLICY_DETAILS_SETTINGS`,
`MOCK_OMITTED_SCAN_SETTINGS`, `MOCK_SCAN_EDITOR`). **A correct provider passes under every
combination** — testing one setting proves nothing. `MOCK_OMITTED_DESCRIPTION=preserves`
and `MOCK_LOWERCASE_CATEGORY_NAMES=1` reproduce the "Provider produced
inconsistent result after apply" failures on `.description` and `.name`; the two
scan variables, left at their defaults, reproduce the live behaviour that a scan
details response echoes none of the settings it was sent (see Scans below).

`src/internal/client/mockapi_integration_test.go` drives the real client
against the mock to prove the two agree on the wire. It skips unless
`TENABLEIO_MOCK_URL` is set, so `make test` stays credential-free:

```bash
cd mockapi && make run
cd src && TENABLEIO_MOCK_URL=http://127.0.0.1:8080 go test ./internal/client/ -run Mock -v
```

Every request is recorded at `GET /__mock/requests`. Each record carries
`body_keys`, the keys physically present in the body — asserting a key is
*absent* is how a Go `omitempty` that drops a meaningful empty string gets
caught, which value inspection cannot do.

## CI Pipeline

GitHub Actions workflow (`.github/workflows/ci.yml`):
- **lint** and **security** run in parallel
- **build** (+ tests + coverage) runs only after both pass (`needs: [lint, security]`)
- Weekly scheduled run (Monday 04:25 UTC) for CodeQL and security checks
- Security job: CodeQL analysis, gosec (SARIF), govulncheck (JSON artifact)
- Build job: tests with coverage, Cobertura XML report, PR coverage comment
- `release.yml` releases `main` after a successful CI run; `gs-ops.yml` is the manual entry point (`ci`, `cd`, `cicd`, on any branch, with an optional version). It calls `ci.yml` and `release.yml` rather than repeating them, so change the steps there
- `.github/scripts/next-version.sh` decides the version for both. Off `main` an automatic version is always a beta, pre-release tags never count as the last version, and a commit already released is skipped (the weekly CI run used to release it again)
- Dependabot is configured for Go module and GitHub Actions updates (`.github/dependabot.yml`)

## Pre-commit Hook

The `.githooks/pre-commit` hook runs lint, gosec, govulncheck, and tests before each commit. Activate with `make setup` (from `src/`), which sets `core.hooksPath` to `.githooks/`. The same checks are available as a VS Code task ("Pre-commit Hook") for manual runs.

## Provider Configuration

Every provider setting resolves from three sources, in order (see `resolveSettings` in `src/internal/provider/config.go`):

1. The attribute in the `provider` block
2. The **prefixed** environment variable, when the `prefix` attribute is set
3. The unprefixed `TENABLEIO_*` environment variable

Fallback is **per variable, not per group**: an aliased provider can set only `TENABLEIO_EU_PROXY_AUTH_VALUE` and still inherit the shared `TENABLEIO_ACCESS_KEY`/`TENABLEIO_SECRET_KEY`. This is what makes multiple provider instances (one per region, per proxy, per tenant) workable:

```terraform
provider "tenableio" {
  alias  = "eu"
  prefix = "TENABLEIO_EU"   # reads TENABLEIO_EU_ACCESS_KEY, TENABLEIO_EU_SECRET_KEY, ...
}
```

Rules enforced in `config.go`:

- A prefix is trimmed of trailing `_` and must match `^[A-Za-z_][A-Za-z0-9_]*$`, so it can only produce valid env var names.
- An environment variable that is set but **empty** counts as unset and falls through to the next source.
- `proxy_auth_header` and `proxy_auth_value` are validated **together on the resolved values** (not on the config), since each half can arrive from a different source. Exactly one of the two set is an error; neither set is fine (no header is sent).
- An aliased provider that declares no proxy settings of its own inherits the shared `TENABLEIO_PROXY_AUTH_*` pair — the fallback is not special-cased for credentials. To opt a single instance *out* of an inherited proxy, set both attributes to `""` in its provider block: a configured attribute beats the environment even when empty. Setting only one to `""` is rejected, because the other half would still be inherited.
- **Sharing happens through the environment only.** Terraform configures each provider block independently, so an attribute written into the default `provider "tenableio"` block is invisible to every aliased block — the provider never sees it. Splitting the pair across sources is the trap this causes: header in the default block's HCL, value in `TENABLEIO_PROXY_AUTH_VALUE`, and every alias resolves a value with no header and fails with "Missing Proxy Auth Header". Both proxy diagnostics point this out via `aliasHint`. Anything meant to be shared across instances belongs in an environment variable, not in one provider block.
- Any provider attribute that is unknown at plan time is a hard error — provider config must be resolvable during plan.
- Diagnostics name the variable *that instance actually reads* (`TENABLEIO_EU_ACCESS_KEY`, not `TENABLEIO_ACCESS_KEY`).

## Environment Variables

Each of these also has a prefixed form (`<PREFIX>_ACCESS_KEY` etc.) when `prefix` is set on the provider block:

- `TENABLEIO_ACCESS_KEY` — Tenable.io API access key
- `TENABLEIO_SECRET_KEY` — Tenable.io API secret key
- `TENABLEIO_BASE_URL` — Override base URL (default: `https://cloud.tenable.com`)
- `TENABLEIO_PROXY_AUTH_HEADER` — Name of an extra HTTP header sent on every API request (e.g. `Proxy-Authorization`)
- `TENABLEIO_PROXY_AUTH_VALUE` — Value for that header

Not prefixable:

- `TF_ACC` — Set to `1` to run acceptance tests
- `TF_LOG` — Terraform log level (default: INFO in devcontainer)

## Tags and Dynamic Tag Filters

A tag value is **static** (applied to assets manually) or **dynamic** (Tenable.io applies it automatically to every asset matching a set of rules — what the UI presents as filters on asset class, IPv4, operating system, and so on). What makes a tag dynamic is the presence of a `filters` object on `POST /tags/values` or `PUT /tags/values/{uuid}`; the API then reports `type: "dynamic"`.

`tenableio_tag_value` exposes this as a nested `filters.asset.and` / `filters.asset.or` list of `{property, operator, values}` rules. `tenableio_tag_asset_filters` (`GET /tags/assets/filters`) lists every property usable as a rule, its supported operators, and its dropdown options — that endpoint is the source of truth for valid `property`/`operator` values, so point users at it rather than hard-coding a list.

**The request and response shapes differ, and this drives most of the implementation:**

| | Request (POST/PUT) | Response (GET details) |
|---|---|---|
| `filters.asset` | JSON object | JSON-formatted **string** |
| attribute key | `property` | `field` |
| operator | readable (`equals`) | short code (`eq`, `match`, `wc`) |
| value | string *or* array of strings | either |

Consequences baked into the code, do not "simplify" them away:

- `client.TagRule` has custom `MarshalJSON`/`UnmarshalJSON` ([tags.go](src/internal/client/tags.go)) — it emits `property` and collapses a single value to a bare string, and it parses both `property` and `field` plus both value forms. `TagValueResponseFilters.ParseAssetRules()` decodes the stringified response.
- Because the echo cannot be compared verbatim with configuration, `reconcileFilters` in [tag_value.go](src/internal/resources/tag_value.go) keeps the **configured** rules authoritative while the tag stays dynamic. Only coarse drift is detected: a tag turned static out-of-band clears `filters` from state, and a tag with no filters in state (import, or made dynamic out-of-band) adopts the parsed response rules.
- Removing `filters` from a dynamic tag forces replacement (`filtersRemovalRequiresReplace` plan modifier), because the API does not document whether omitting `filters` on update preserves or clears the rules.

Limits from the API: 40 rules per tag, 1,024 values per rule, 1 MB request body.

**Unverified against a live tenant** (implemented from docs only) — confirm with `TF_ACC=1` before relying on them: static→dynamic conversion via update, the exact response echo format, and clear-on-omit semantics.

## Scan Templates

Tenable's UI says "scan template" for two different things, and the API keeps
them apart:

| | API | Terraform |
|---|---|---|
| Tenable-provided (read-only) | `GET /editor/{type}/templates[/{uuid}]` | `tenableio_{scan,policy}_template[s]_tenable` data sources |
| User-defined | `/policies` — the API calls them policies | `tenableio_scan_template_custom` resource, `tenableio_scan_template[s]_custom` data sources (`tenableio_policy` / `tenableio_policies` are deprecated) |

- **There are two template lists, `scan` and `policy`.** A scan takes its
  `template_uuid` from the scan list; a policy takes its base from the policy
  list. The docs never say a template keeps the same uuid in both, so the mock
  gives each list its own and `client.TemplateType` keeps them apart. Do not
  merge the two data sources into one with a shared uuid.
- **Titles are not unique.** A network template and its agent counterpart can
  share one ("Malware Scan"), so a title lookup takes `is_agent` to
  disambiguate and fails, listing the candidates, rather than picking one.
  `is_agent`/`is_was` are "boolean or null" on the wire; the client keeps them
  as `*bool` and the data sources expose null as `false`.
- **Lookup errors list every valid name.** A failed lookup should never send a
  user to the API to find out what to type.
- **User-defined lookups read only `GET /policies`.** The list is documented
  field by field (`client.PolicySummary`) and carries all the metadata.
  User-defined names are not unique, so a name lookup is exact and fails on a
  duplicate, pointing at lookup by `id`.

### User-defined templates: three shapes

| | Carries |
|---|---|
| `POST`/`PUT /policies[/{id}]` | `{uuid, settings, plugins}`; `settings` is one flat object with `name`, `description` and every template setting side by side |
| `GET /policies/{id}` | the same nesting back, every setting a **string** (except `max_compliance_check_timeout` and `http_reauth_delay`, which may be integers), and **no metadata** |
| `GET /policies` | flat summaries: owner, sharing, timestamps — **no settings** |

So a full read is two calls (`GetPolicyDetails` + `FindPolicy`). The old
`tenableio_policy` decoded the details as a flat object with metadata, which
meant every create failed with `stored name as ""`.

`tenableio_scan_template_custom` rules, each load-bearing:

- **The typed settings come from one table.** `scanSettings` in
  [scan_template_settings.go](src/internal/resources/scan_template_settings.go)
  lists 171 settings generated from the Create scan reference (block, API key,
  kind, network/agent family, choices, range). Schema, request, read-back, echo
  check and plan checks in `scan_template_blocks.go` are all driven from it, so
  adding a setting is adding a row. Where an enum and its own prose disagree, the
  row holds the union: an over-strict validator blocks working configuration,
  while an invalid value is still caught by the echo check.
- **Setting attributes are Optional, never Computed.** Every template has a
  default for everything; adopting those into state would make every unconfigured
  attribute a diff. Only configured settings are sent, tracked and verified.
- **Removing a setting or a plugin family forces replacement** (`ModifyPlan`).
  The docs say PUT preserves any setting it is not sent, so it cannot be cleared
  in place.
- **A missing setting is "not reported", not "cleared".** The documented details
  example omits settings whose toggle is off (the web crawler under
  `scan_webapps`, file-scan locations under `enable_file_scanning`). Read keeps
  state for those, and create/update list them in a warning instead of failing —
  the scan-description lesson again. A reported value that differs fails the
  apply through `requireEcho`.
- **The plan checks the template** against the policy template list: a uuid from
  the scan list (the error names it), a compliance template (`compliance`,
  `agent_compliance`, `scap`, `agent_scap` — those need audits and belong to the
  planned `tenableio_policy_template_custom`), and settings documented only for
  network or only for agent templates, which Tenable.io would silently discard.
- **Credentials, audits and uploaded-file settings are not in it yet.** PUT does
  not document `credentials` or `audits`, so changing either will force
  replacement when they land.
- `tenableio_policy` migrates with a `moved` block (`MoveState`); the template
  keeps its id.

Typed attributes for user-defined templates are generated from a catalogue of
each template's input definitions, which the docs do not publish.
`src/tools/templatecatalog` exports it from a live tenant (GETs only; tenant
populated inputs such as `folder_id` and `scanner_id` are redacted, anything
else that looks tenant-specific is listed under `review`):

```bash
cd src && TENABLEIO_ACCESS_KEY=... TENABLEIO_SECRET_KEY=... \
  go run ./tools/templatecatalog -out template-catalog.json
```

## Scans: Settings That Are Never Read Back

`GET /scans/{id}` describes a scan *result*, not the settings that created it.
Its `info` object carries neither those settings nor the audit timestamps, and
two separate production failures came out of assuming otherwise. Confirmed
absent against a live tenant: `description`, `scan_time_window`,
`creation_date`, `last_modification_date`.

| | Echoes the submitted settings? |
|---|---|
| `POST /scans` → `{"scan": {...}}` | yes |
| `PUT /scans/{id}` | only when it answers with a body, and then as a **bare** object, not wrapped in `"scan"` |
| `GET /scans/{id}` → `{"info": {...}}` | **no** |

The old code read those fields into plain `string`/`int`, so an absent key became
`""` or `0`, and every refresh invented a change:

- **description** — `Read` wiped it from state, the next plan proposed restoring
  the configured text, and the `Update` that followed compared its own plan
  against `info.description` — `""` again — and aborted with *"Tenable.io stored
  description as "" but the configuration asked for …"*. The apply could never
  succeed, and nothing on screen pointed at the read.
- **scan_time_window** — the same mechanism with a quieter symptom: `180 -> 0` on
  refresh, `0 -> 180` on plan, forever. The Computed attributes alongside it
  (`status`, `creation_date`, `last_modification_date`) then showed as "known
  after apply" on every run, which is a consequence of the update rather than
  drift of their own.

What the code does now, and why each piece is load-bearing:

- Every `ScanInfo` field the resource maps into state is a pointer, and so are
  the `ScanDetail` fields that settle Computed attributes. **nil means "the
  response did not carry the field", which is not the same as the zero value.**
  Only `object_id` and `name` stay plain. The rule in reverse: a plain field
  asserts the API always reports it.
- The `readReported*` family in [helpers.go](src/internal/resources/helpers.go)
  keeps the existing state value when the API reports nothing, and leaves a null
  attribute null when the report is empty so an unset Optional does not acquire
  `""` and diff forever. It is the counterpart to `readOptional*`, for responses
  that always carry the field and where empty means empty.
- Computed attributes still have to be settled with something *known*: create
  starts from null, so an unreported `status` is null rather than a fabricated
  `""`; update starts from the prior state value, because a stale
  `last_modification_date` is invisible to Terraform while a zero one is a
  visible lie.
- `requireEcho` runs on the description only when some response actually carried
  one: the `PUT` echo first (`UpdateScan` returns it; `Scan` is nil for an empty
  body), then the details response. When neither does, the description is simply
  unverifiable and state keeps the planned value — which is what was sent.
- An out-of-band edit to a field no response reports goes undetected. That is
  accepted deliberately.

### Template settings on a scan

`GET /editor/scan/{id}` is the one response that reports the settings a scan is
configured with. It answers with the UI's form, not an object: nested inputs whose
`id` is the API key and whose `default` is the stored value.
`client.EditorSettings` flattens it, and `scan_settings.go` holds everything the
scan does with it. Rules, each load-bearing:

- **The blocks come from the `scanSettings` table**, shared with
  `tenableio_scan_template_custom`. Adding a row adds it to both.
- **Removing a setting warns; it never replaces the scan.** Replacing a scan deletes
  its results. This is deliberately different from the template resource.
- **Only the selected option of an input is followed.** The same key can sit under
  several options with different values.
- **`scanConfig.Setting` drops any value the setting is not documented to take**, and
  empty ones. The form is documented only by example, so a value that cannot be
  compared counts as not reported rather than as drift.
- **The editor call is allowed to fail.** It needs the Standard role, scans only Scan
  Operator. A failure is a warning when settings are tracked, and silent otherwise.
- **Import adopts only what differs from the template's defaults**, so the first plan
  names what the configuration is missing.
- **`scanner_id` and `folder_id` are Optional+Computed.** An update without them moves
  the scan to the default cloud scanner and the main folder (documented).
- **`info.scanner_id` is a uuid or `AUTO-ROUTED`**, not the numeric id. Decode scanners
  as `client.ScannerRef`, and never write a uuid into the numeric attribute.
- Not implemented: `owner_id` (update-only, and a transfer takes away the access the
  next update needs), `scheduleScan` and `scanner_type` (their relation to `enabled`
  and `scanner_id` is undocumented), uploaded-file settings, `credentials`,
  `plugins` and `audits`.

**Unverified against a live tenant**: that a scan's form reports stored values in
`default` for every setting, and what an update does to a setting it is not sent.

## Import IDs

| Resource | `terraform import` takes |
|---|---|
| `scan` | numeric id, `schedule_uuid`, or `uuid` |
| `exclusion`, `agent_group` | numeric id or uuid (the API's own path parameter takes both) |
| `folder`, `policy`, `scan_template_custom` | numeric id only |
| `network`, `tag_category`, `tag_value` | uuid |

- Validate the ID with `numericImportID` or `importRef`
  ([import_id.go](src/internal/resources/import_id.go)), never a bare
  `strconv` call: the error has to say what to pass and which data source lists it.
- **A scan import reads `GET /scans` as well.** It resolves a uuid to the id and is
  the only response with the template (`wizard_uuid`, documented as the
  Tenable-provided one, then `template_uuid`). `scanner_name` in the details
  response is the scanner's name; it was once decoded as the template uuid, and
  the mock agreed.
- **Initialise every collection attribute in an import's state model.** A zero
  `types.List` has no element type and `State.Set` fails with "Value Conversion
  Error". That broke every scan import. `import_test.go` runs `ImportState`
  against the real schema, which is what catches it.

## Reconciling API Responses with the Plan

Terraform requires the value applied to equal the value planned for every
attribute known during planning. Writing an API echo over a known plan value
turns any server-side normalisation into an unrecoverable "Provider produced
inconsistent result after apply", naming neither the attribute nor the cause.
Three rules follow, and all three are load-bearing:

1. **Create and Update write back only computed-only attributes.** Each affected
   resource has an `applyComputed` for that path; `mapToState` (mapping
   everything) is for Read and ImportState, where the API is the source of
   truth. An Optional+Computed attribute with no default is unknown at plan time
   and must be settled from the response — guard those with `IsUnknown()`.

2. **Divergence is an error, not a warning.** `requireEcho` in
   [helpers.go](src/internal/resources/helpers.go) compares the echo against the
   planned value and fails the apply, naming the attribute and both values. Call
   it *after* `State.Set` so a created object is still recorded rather than
   leaked. Keeping the plan value silently would trade a crash for a plan that
   proposes the same change on every run and never settles, with nothing on
   screen explaining why.

   **The message is a diagnostic channel, not just a complaint.** On a
   production machine, logs often cannot be collected and the apply command
   cannot be changed, so the error text on screen is the only thing that comes
   back. `requireEcho` therefore takes optional notes, and `echoSource` builds
   one from three things the operator cannot otherwise see: the exact URL that
   answered, the keys that object carried (`PresentKeys`, recorded by the
   scan unmarshalers — key names only, never values), and whether
   `HTTP(S)_PROXY` routes that URL through a proxy. Those distinguish a
   normalising tenant from a gateway, a stub, or a `base_url` pointing
   somewhere unexpected — all of which present identically as "stored `""`".

3. **Whitespace is rejected during validation.** `NoSurroundingWhitespace()` in
   [validators.go](src/internal/resources/validators.go) goes on every string
   attribute sent to Tenable.io, which trims these fields server-side. Silent
   trimming is not an option: a plan modifier may only change a Computed
   attribute, and most of these are Required. Rejecting at validate time also
   catches it before any API call.

Three related traps:

- **A field the API accepts on write but does not return on read must not be
  mapped as if the zero value meant empty.** Decode it as a pointer and keep
  state when it is nil, or the provider invents a change on every refresh:
  failing the apply where an echo check covers the field, and looping between the
  configured value and zero where one does not. See Scans above.
- **An Optional attribute the server populates must also be Computed.**
  Otherwise the value the API chose sits in state against a null configuration
  and diffs forever. `launch` on `tenableio_scan` is the worked example.
  `readOptionalString` and the `readReported*` family adopt API values so import
  works, so they are only safe on Optional+Computed attributes.
- **A request field backing an attribute with a `Default` must not be tagged
  `omitempty`.** The schema promises a value is always present, so eliding it
  when it is empty means the API never learns the user cleared it. `omitempty`
  stays only where absence is meaningful — `filters` on a tag value, the
  mutually exclusive `category_uuid`/`category_name`, and the scan and exclusion
  fields with no default. Covered by `TestRequestsSendClearedFieldsExplicitly`.

Errors returned by `internal/client` are always wrapped with `%w`, so anything
inspecting them must use `errors.As`, never a type assertion. `IsNotFound` did
the latter and therefore always returned false, which left every resource unable
to detect out-of-band deletion.

## QA

`qa/` runs real Terraform against the mock. `./qa/run.sh` builds the provider,
points Terraform at it with `dev_overrides` (no registry, no `terraform init`),
and drives four stacks (`tags`, `core`, `templates`, `scans`) through apply → re-plan →
re-apply → import (`core` and `scans`) → destroy under four mock profiles. Details in [qa/README.md](qa/README.md).

The assertion that earns its keep is **the second plan being empty**: that is
what proves the provider persisted exactly what it planned. `qa/guards/` holds
configuration that must *fail* `terraform validate`, and `EXPECT_APPLY_ERROR` in
`run.sh` lists stack/profile pairs where the apply is supposed to stop with a
provider error — under the `normalise` profile a clean apply would be the bug.

## Conventions

- Provider name: `tenableio`
- Resource naming: `tenableio_<resource>` (e.g., `tenableio_scan`, `tenableio_folder`)
- Data source naming: `tenableio_<resource>` or `tenableio_<resources>` (plural for lists)
- Use Terraform Plugin Framework (not SDKv2)
- All API calls go through the centralized client in `internal/client/`
- One file per resource/data source
- Provider settings resolution lives in `internal/provider/config.go`, not in `Configure` — keep `Configure` a thin caller of `resolveSettings` so the resolution logic stays unit-testable without a Terraform run
- Adding a provider attribute means touching four places: the model struct and schema in `provider.go`, `resolveSettings` in `config.go`, the attribute list in `provider_test.go`, and `examples/provider/main.tf` (then `make docs`)
- Adding a resource or data source means registering it in `provider.go` **and** adding it to the expected list in `provider_test.go`, which asserts the full inventory
- JSON quirks (custom `MarshalJSON`/`UnmarshalJSON`, response shapes that differ from request shapes) belong in `internal/client/` behind plain Go types, so resources never deal with raw JSON. Cover each quirk with a table-driven unit test in `internal/client/<name>_test.go` — these run without credentials, unlike acceptance tests

## Adding New Resources or Data Sources

When adding a new resource or data source, documentation must be created alongside the code:

1. **Example file** — Create `src/examples/resources/tenableio_<name>/main.tf` (or `data-sources/` for data sources) with realistic usage showing required and key optional attributes.

2. **Template file** — Create `src/templates/resources/<name>.md.tmpl` (or `data-sources/`) using this structure:
   ```
   ---
   page_title: "{{.Name}} {{.Type}} - {{.ProviderName}}"
   subcategory: ""
   description: |-
   {{ .Description | plainmarkdown | trimspace | prefixlines "  " }}
   ---

   # {{.Name}} ({{.Type}})

   {{ .Description | trimspace }}

   ## Example Usage

   {{ tffile (printf "examples/resources/%s/main.tf" .Name) }}

   {{ .SchemaMarkdown | trimspace }}
   ```
   For data sources, replace `resources` with `data-sources` in the `tffile` path.

3. **Regenerate docs** — Run `cd src && make docs` which outputs to the repo-root `docs/` directory (where the Terraform Registry reads from).

4. **Naming** — Template files use the resource name without the provider prefix (e.g., `folder.md.tmpl` not `tenableio_folder.md.tmpl`). Example directories use the full name (e.g., `tenableio_folder/`).
