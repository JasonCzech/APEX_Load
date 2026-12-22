# Building APEX Load Images Behind Artifactory

This guide covers in-house container builds in environments that can reach only
a corporate JFrog Artifactory instance (or equivalent private mirrors) and
cannot pull base images or packages from Docker Hub, npmjs, proxy.golang.org,
Alpine CDN, Debian mirrors, or Playwright's CDN.

> Note: The Dockerfiles intentionally omit `# syntax=docker/dockerfile:1`
> because BuildKit fetches that frontend image from Docker Hub **before**
> applying `BASE_REGISTRY`. BuildKit's built-in secret mount syntax
> (`--mount=type=secret,id=jfrog_token`) works natively in Docker 23+.

## Build Arguments

All build arguments default to upstream public sources, so unauthenticated
default builds remain unchanged.

| Build arg | Default | Purpose |
|---|---|---|
| `BASE_REGISTRY` | `docker.io` | Prefix for all non-`scratch` `FROM` base images (`node`, `golang`, `alpine`, `debian`). **Mirrors must preserve exact `@sha256:` digests.** |
| `GOPROXY` | `https://proxy.golang.org,direct` | Go module proxy virtual repo URL (comma- or pipe-separated list supported). |
| `GOSUMDB` | `sum.golang.org` | Go checksum database (set to `off` if air-gapped and verified by Artifactory). |
| `NPM_CONFIG_REGISTRY` | `https://registry.npmjs.org/` | npm virtual repo URL used by `npm ci`. |
| `APK_MIRROR` | `""` | Alpine mirror replacing `dl-cdn.alpinelinux.org/alpine`. |
| `APT_MIRROR` | `""` | Debian mirror replacing `deb.debian.org/debian`. |
| `APT_SECURITY_MIRROR` | `""` | Optional Debian security mirror replacing `deb.debian.org/debian-security` (requires `APT_MIRROR`; defaults to `${APT_MIRROR}-security`). |
| `PLAYWRIGHT_DOWNLOAD_HOST` | `""` | Playwright browser CDN mirror (used by `Dockerfile.controller` and `Dockerfile.browser-generator`; accepted as a no-op by Alpine `Dockerfile` for flag parity). Must allow unauthenticated access or sit behind an auth-injecting proxy. |
| `JFROG_USER` | `token` | Username written alongside the BuildKit secret token for `.netrc`, `apt` `auth.conf.d`, and `apk` repository auth. |

## Supplying Credentials Safely

Pass the Artifactory token as a **BuildKit secret**, never as a `--build-arg`:

```bash
export BASE_REGISTRY=artifactory.corp.internal/docker-virtual
export GOPROXY=https://artifactory.corp.internal/artifactory/api/go/go-virtual
export GOSUMDB=off
export NPM_CONFIG_REGISTRY=https://artifactory.corp.internal/artifactory/api/npm/npm-virtual/
export APK_MIRROR=https://artifactory.corp.internal/artifactory/alpine-virtual
export APT_MIRROR=https://artifactory.corp.internal/artifactory/debian-virtual
export APT_SECURITY_MIRROR=https://artifactory.corp.internal/artifactory/debian-security-virtual
export PLAYWRIGHT_DOWNLOAD_HOST=https://artifactory.corp.internal/artifactory/playwright-remote
export JFROG_USER=ci-builder
export JFROG_TOKEN_FILE=/path/to/jfrog-token

make docker-controller
make docker-generator
make docker-browser-generator
make docker-java-vuser-runner
```

Or invoke `docker build` directly (including for the experimental Java host
images under `runners/java_vuser/`):

```bash
docker build \
  --build-arg BASE_REGISTRY="${BASE_REGISTRY}" \
  --build-arg GOPROXY="${GOPROXY}" \
  --build-arg GOSUMDB="${GOSUMDB}" \
  --build-arg NPM_CONFIG_REGISTRY="${NPM_CONFIG_REGISTRY}" \
  --build-arg APT_MIRROR="${APT_MIRROR}" \
  --build-arg APT_SECURITY_MIRROR="${APT_SECURITY_MIRROR}" \
  --build-arg PLAYWRIGHT_DOWNLOAD_HOST="${PLAYWRIGHT_DOWNLOAD_HOST}" \
  --build-arg JFROG_USER="${JFROG_USER}" \
  --secret id=jfrog_token,src="${JFROG_TOKEN_FILE}" \
  -t "${BASE_REGISTRY}/apexload-controller:0.1.0" \
  -f Dockerfile.controller .
```

Each `RUN` step reads `/run/secrets/jfrog_token` into a temporary file (mode
`0600`) and removes it via `trap ... EXIT` before the layer commits:

- `npm ci`: temporary `NPM_CONFIG_USERCONFIG` file under `/tmp`.
- `go mod download`: temporary `NETRC` file under `/tmp` (supports both `,` and `|` `GOPROXY` separators and preserves explicit `host:port` authorities).
- `apk`: temporary credential-free `--repositories-file` and temporary `NETRC`
  file under `/tmp` (never modifies `/etc/apk/repositories` and never embeds
  credentials in repository URLs that `apk` logs on warnings/errors; uses
  single-pass literal replacement rather than `sed`). Note that `apk-tools`
  `NETRC` matches hostnames without `:port`.
- `apt-get` / Playwright `--with-deps`: temporary `/etc/apt/auth.conf.d/jfrog.conf`
  removed via `trap` in the same `RUN` layer (single-pass literal replacement for
  `.list`/`.sources`, preserving non-standard `host:port` authorities). Because
  `debian:trixie-slim` does not preinstall `ca-certificates`, the initial
  `apt-get` layer bind-mounts `/etc/ssl/certs/ca-certificates.crt` from the
  `builder` stage via `Acquire::https::CaInfo` so `https://` mirrors verify TLS
  during bootstrap. (Corporate internal CAs are not injected by these build args
  and must be added to the base image or build layer separately.)

Credentials from `--secret id=jfrog_token` are never sent to upstream public
defaults (`registry.npmjs.org`, `proxy.golang.org`, `sum.golang.org`,
`dl-cdn.alpinelinux.org`, `deb.debian.org`, `security.debian.org`). Authenticated
`NPM_CONFIG_REGISTRY`, `GOPROXY`, `APK_MIRROR`, `APT_MIRROR`, and
`APT_SECURITY_MIRROR` mirrors must use `https://`
(Debian `apt_auth.conf(5)` only matches `https` when entries omit a scheme, and
credentials are never sent over cleartext `http://`). Multi-line secrets with
embedded CR/LF are rejected. `JFROG_TOKEN_FILE` must
not contain commas (BuildKit's `--secret` flag uses CSV syntax). Inline
`user:pass@` credentials in mirror/proxy URL build args (`NPM_CONFIG_REGISTRY`,
`GOPROXY`, `APK_MIRROR`, `APT_MIRROR`, `APT_SECURITY_MIRROR`,
`PLAYWRIGHT_DOWNLOAD_HOST`) are rejected; supply credentials for `npm`, `go`,
`apk`, and `apt` through `--secret id=jfrog_token`. Note that Playwright's
Node installer (`cli.js install`) does not read `/run/secrets/jfrog_token`,
`auth.conf.d`, or `.netrc`, so `PLAYWRIGHT_DOWNLOAD_HOST` must allow
unauthenticated access or sit behind an auth-injecting proxy.

`PLAYWRIGHT_DOWNLOAD_HOST` is scoped strictly to the install command and is not
persisted in final runtime `ENV`.

## Digest-Preserving Base Image Mirroring

Every non-`scratch` `FROM` line keeps its exact `@sha256:` digest pin. When
mirroring into Artifactory, copy images by digest (for example using `skopeo`
or `crane copy` or an Artifactory Docker remote cache) so the manifest digest
matches unchanged.

## Runtime Browser Download Limitation

The controller's `playwright.Install` path (`pkg/recorder/browser/recorder.go:326-328`)
attempts to download Playwright browser binaries at runtime if none are present.
In air-gapped or Artifactory-only environments that download path cannot
succeed. Both `Dockerfile.controller` and `Dockerfile.browser-generator`
pre-install Chromium into `/ms-playwright`, `Dockerfile` pre-installs Alpine's
musl Chromium, and production posture (`APEXLOAD_ENV=production`) disables
runtime browser installation.
