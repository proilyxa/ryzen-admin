# Development

Requirements: Go 1.26+, Node.js 22+ (only for the frontend), Docker for image builds.

## Commands

| What | Command |
|---|---|
| Frontend: install and build | `npm --prefix web ci && npm --prefix web run build` (writes to `internal/web/dist/app`) |
| Frontend: lint | `npm --prefix web run lint` |
| Frontend: dev server | `npm --prefix web run dev` (proxies `/api` to `$BACKEND`, default `http://localhost:3023`) |
| Go: checks | `go vet ./... && go test ./...` (work without the built frontend, using the stub) |
| Single test | `go test ./internal/core -run TestUndervolt` |
| Demo backend for the dev server | `RYZENADJ_FAKE=1 ADDR=:3023 DATA_DIR=$(mktemp -d) go run .` |
| Image (tests and frontend build run inside) | `docker build --platform linux/amd64 -t ryzen-admin:local .`, run it with `RYZEN_ADMIN_IMAGE=ryzen-admin:local docker compose up -d` |
| Native binaries | `docker build --platform linux/amd64 --target artifacts .` → `/dist`: `ryzen-admin-linux-amd64`, `ryzenadj` |

Demo from source:

```bash
npm --prefix web ci && npm --prefix web run build   # frontend → internal/web/dist/app
RYZENADJ_FAKE=1 DATA_DIR=$(mktemp -d) go run .
# → http://localhost:3007, /healthz answers "ok"
```

Dev mode with hot reload: run the Go server and Vite side by side; Vite proxies `/api`
to Go (`BACKEND`, default `http://localhost:3023`):

```bash
RYZENADJ_FAKE=1 ADDR=:3023 DATA_DIR=$(mktemp -d) go run .   # terminal 1
npm --prefix web run dev                                   # terminal 2 → http://localhost:5173
```

Without the frontend build the service still starts, but serves a "frontend not built"
stub page (`internal/web/dist/index.html`); the API works.

## Layout

- The backend is a single Go binary, standard library only.
- The frontend (`web/`) is Vite + React 19 + TypeScript + Tailwind CSS v4 +
  [shadcn/ui](https://ui.shadcn.com). `npm --prefix web run build` output is embedded
  into the Go binary (`embed`), so rebuild the binary after frontend changes.
- UI strings (ru / en) are in `web/src/lib/dict.ts` (plus `dict-fan.ts` and
  `dict-freq.ts`). No CDNs; fonts are bundled, so the UI works without internet access.
- `internal/ryzenadj` is the only package that knows the `ryzenadj` binary.

## Dockerfile

Multi-stage, linux/amd64 only (on an ARM Mac use `--platform linux/amd64`):

1. `ryzenadj` — RyzenAdj v0.19.0 built from source in Debian trixie, so glibc and
   libpci3 match Proxmox VE 9 / Debian 13.
2. `web` — the frontend (`node:22`, `npm ci` and `npm run build`).
3. `build` — Go vet, tests and build with the embedded frontend (a failing test fails
   the image).
4. `artifacts` — `/dist` with `ryzen-admin-linux-amd64` and `ryzenadj`, for the native
   install.
5. Runtime (default target) — `debian:trixie-slim` with `libpci3` and `stress-ng`.

## CI and releases

GitHub Actions:

- [.github/workflows/ci.yml](../.github/workflows/ci.yml) — on every push and pull
  request: `go vet ./...`, `go test ./...`, frontend `npm ci`, `lint` and `build`.
- [.github/workflows/release.yml](../.github/workflows/release.yml) — on push to `main`:
  image `ghcr.io/proilyxa/ryzen-admin:main`. On a `v*` tag: images `:<tag>` and
  `:latest`, and a [GitHub Release](https://github.com/proilyxa/ryzen-admin/releases)
  with `ryzen-admin-linux-amd64`, `ryzenadj`, the `deploy/` scripts, the install tarball
  and `SHA256SUMS`.

`.forgejo/workflows/build.yml` does the same for a Forgejo mirror: on push to `main` and
`v*` tags it builds the image (tests run inside), pushes this run's tags and uploads the
native binaries as a run artifact. Registry address comes from the repository variable
`REGISTRY` (e.g. `git.example.com`), the image path is
`<REGISTRY>/<owner>/<repository>`, the token is the secret `REGISTRY_TOKEN`.

To build and deploy over ssh/rsync yourself, see [deploy.md](deploy.md).

## Updating ryzenadj

`ryzenadj` is an external binary, not linked into Ryzen Admin.

- **Native install:** replace the `ryzenadj` file next to the `ryzen-admin` binary, or
  point `RYZENADJ_PATH` at another one (lookup order: `RYZENADJ_PATH`, next to the
  binary, then `PATH`).
- **Docker:** rebuild the image with
  `docker build --platform linux/amd64 --build-arg RYZENADJ_VERSION=<tag> .`
  (default `v0.19.0`).

The output of `ryzenadj -i` and its refusal messages are parsed in the v0.19.0 format.
Fixtures are in `internal/ryzenadj/testdata` (`info_hawkpoint.txt`, `info_noisy.txt`,
`apply_refusals_v0.19.0.txt`). Before switching versions, compare the new version's
output with these fixtures and run `go test ./internal/ryzenadj`.
