# CLAUDE.md

## Build & Deploy (chore/TNGdwservice)

Images are built on the Mac and pulled by the VM, which is too slow to
build `react-scripts` itself. Services are `backend`, `web`, `db`, `nginx`.

Publishing runs in GitHub Actions, not locally. Bump the tags in
`docker-compose.yaml`, commit, and push the branch — the workflow at
`.github/workflows/build-dwservice.yaml` builds and pushes both images.
It can also be run manually from the Actions tab (`workflow_dispatch`).

To compile locally without publishing:
```bash
make build_images                       # bake for linux/amd64, no push
```

On the VM:
```bash
make deploy                             # git pull && docker compose pull && up -d
```

Builds are pinned to `linux/amd64` in `docker-compose.yaml`. A MacBook
builds arm64 by default, which fails on the VM with `exec format error`.

## Version Tags

Update versions in `docker-compose.yaml` before building:
- `ghcr.io/yuzurihaaa/backend-dwservice:X.XX-internal`
- `ghcr.io/yuzurihaaa/web-dwservice:X.XX-internal`

The `-internal` suffix keeps these distinct from the images master's CI
publishes as `ghcr.io/enctech/api-oa-integrator-{backend,web}`.

`enctech` is a user account, not an organisation. Only that account — or
`GITHUB_TOKEN` acting as this repository — can create packages in its
namespace; repository push access does not extend to it. That is why
publishing runs in Actions rather than from a laptop, and why a personal
PAT fails with `denied: permission_denied: create_package` even with
`write:packages`.

Both Dockerfiles carry `org.opencontainers.image.source`, which links the
published package to this repository so `GITHUB_TOKEN` is authorised for
it.

The packages are private on first push. The VM therefore needs its own
`docker login ghcr.io` with a PAT carrying `read:packages`, or the
packages can be made public from their GitHub page.

## Deployment notes

This branch terminates TLS at nginx (port 3030, 80 redirects to it) using
certs mounted from `./ssl`, which is gitignored. Create it before the
first `up`:
```bash
mkdir -p ssl && cp web/cert/certificate.pem web/cert/private-key.pem ssl/
```

`db` is pinned to `postgres:16` — the data directory at
`/var/lib/postgresql/data` was created by 16 and a newer major will not
start on it without `pg_upgrade`.

Caddy rarely changes - only rebuild when Caddyfile is modified.

## Local simulation

`backend/cmd` holds two simulators for running the OA flow without S&B or
real vendors. Seed the sim configs and sites once with
`backend/cmd/sim-seed.sql` (it does not run on backend start).

- `vendorsim` mocks TNG on `:9091` and Setel on `:9092`
  (`go run ./cmd/vendorsim`). Signatures and API keys are not checked.
  - `GET/POST /_sim/config` on either port reads or changes conditions at
    runtime: reject plates, delay, low balance (failed charge), down (503).
  - `GET /_sim/log?after=N` lists the last 200 vendor requests with request
    and response bodies. Headers are not recorded.
- `sbsim` plays S&B: it posts jobs to the backend and receives the final
  messages (`go run ./cmd/sbsim -ui`, page at `http://localhost:9090/ui`).
  - The page animates entry and exit, edits the vendorsim conditions, and
    logs every S&B job and vendor request in order, each row expandable.
  - `ui.html` is embedded with `go:embed`; restart `sbsim` after editing it.
  - `-facility` (or the page's Facility field) picks the facility. 9999 routes
    to the `sim-tng`/`sim-setel` configs. Any facility whose site belongs to
    a config with a real vendor URL calls that vendor, and its requests do not
    appear in the vendor log.
- Real vendor credentials go in the local DB only, never in git or
  `sim-seed.sql`.

## Leave loop timeout

After an entry is accepted, the backend waits for ENTRY LEAVE_LOOP. If it does
not arrive in time, it cancels the vendor session and records the step
`entry_cancelled_no_leave_loop`; later jobs for that transaction get an empty
final message. The timeout is `integrator_config.leave_loop_timeout_sec`
(default 30), overridden per site by `integrator_site.leave_loop_timeout_sec`.
Both are set on the integrator config page. The entry row stores the
deadline in `oa_transactions.leave_loop_deadline`. A sweeper in the backend
reads due deadlines every second, clears them, and cancels the entries that
are still at `identification_entry_done`. Pending cancels survive a backend
restart. If the backend stops after it clears a deadline and before the
cancel, that one cancel is lost.

## Lane-limited sites

A site's optional `lanes` (S&B entry device numbers, set on the integrator
config page) limits it to those entry lanes at its facilities. When a site
lists the entry lane, only sites listing it verify the entry; the facility's
other sites (e.g. live TNG/Setel) do not see it. Empty serves every lane no
site lists. `*` serves every lane, even one another site lists, and `!5`
never serves lane 5; a site with only `!` entries otherwise acts as empty.
Exits follow the entry's config, so they need no lane setting. Used to give a
production test config one dedicated lane; clear the lanes or delete the
config to hand the lane back.
