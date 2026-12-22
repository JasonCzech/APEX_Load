# Building APEX Load Images Behind Artifactory

This guide covers in-house container builds in environments that can reach only
a corporate JFrog Artifactory instance (or equivalent private mirrors) and
cannot pull base images or packages from Docker Hub, npmjs, proxy.golang.org,
the Alpine CDN, Debian mirrors, or Playwright's CDN. It also covers
[pushing the images to Azure Container Registry](#pushing-to-azure-container-registry).

The builds need BuildKit (Docker 23 or later, or `docker buildx`). The
Dockerfiles have no `# syntax=docker/dockerfile:1` line because BuildKit would
fetch that frontend from Docker Hub before `BASE_REGISTRY` applies.

## Settings

Everything is off by default: with no setting, the builds use the public
sources.

`make docker-*`, `compose.mirror.yaml`, `scripts/ha-lab/lab.py` and
`scripts/multiproject/stack.py` read the variable in the first column. With
`docker build`, pass the second column as `--build-arg` or `--secret`.

| Variable | Build arg | Default | Purpose |
|---|---|---|---|
| `APEXLOAD_BUILD_BASE_REGISTRY` | `BASE_REGISTRY` | `docker.io` | Prefix of every base image. See [Base images](#base-images) for the `library/` namespace. |
| `APEXLOAD_BUILD_GOPROXY` | `GOPROXY` | `https://proxy.golang.org,direct` | Go module proxy, or a comma- or pipe-separated list. |
| `APEXLOAD_BUILD_GOSUMDB` | `GOSUMDB` | `sum.golang.org` | Go checksum database. `off` if it is unreachable and Artifactory verifies modules. |
| `APEXLOAD_BUILD_NPM_CONFIG_REGISTRY` | `NPM_CONFIG_REGISTRY` | `https://registry.npmjs.org/` | npm registry used by `npm ci`. |
| `APEXLOAD_BUILD_APK_MIRROR` | `APK_MIRROR` | empty | Replaces `dl-cdn.alpinelinux.org/alpine`. |
| `APEXLOAD_BUILD_APT_MIRROR` | `APT_MIRROR` | empty | Replaces `deb.debian.org/debian`. |
| `APEXLOAD_BUILD_APT_SECURITY_MIRROR` | `APT_SECURITY_MIRROR` | `<APT_MIRROR>-security` | Replaces `deb.debian.org/debian-security`. Requires `APT_MIRROR`. |
| `APEXLOAD_BUILD_PLAYWRIGHT_DOWNLOAD_HOST` | `PLAYWRIGHT_DOWNLOAD_HOST` | empty | Mirror of [Playwright's browser CDN](#playwright-browser-mirror). |
| `APEXLOAD_BUILD_JFROG_USER` | `JFROG_USER` | `token` | User name sent with the token to the Go, apk and apt mirrors. |
| `APEXLOAD_BUILD_JFROG_LOGIN_HOSTS` | `JFROG_LOGIN_HOSTS` | empty | [Hosts that may receive the token](#which-hosts-receive-the-token). |
| `APEXLOAD_BUILD_JFROG_TOKEN_FILE` | secret `jfrog_token` | none | File that holds the Artifactory token. |
| `APEXLOAD_BUILD_ARTIFACTORY_CA_FILE` | secret `artifactory_ca` | none | PEM bundle of the [private CA](#private-ca) that signs the mirrors' certificates. |

The Makefile ignores the bare names. A shell that exports `GOPROXY` or
`NPM_CONFIG_REGISTRY` for other work therefore does not change what an image is
built from. A bare name on the command line of a `docker-*` target is an error.

`make` and the Python scripts read exported variables; `make` also takes them
on its command line. They do not read `.env`. Only `docker compose` does, when
you run it [by hand](#docker-compose-and-the-labs).

Trailing slashes in a mirror URL do not matter. Do not end the host name with a
dot: apk and apt then reject the certificate.

## Complete Example

```bash
export APEXLOAD_BUILD_BASE_REGISTRY=artifactory.corp.internal/docker-remote/library
export APEXLOAD_BUILD_GOPROXY=https://artifactory.corp.internal/artifactory/api/go/go-virtual
export APEXLOAD_BUILD_GOSUMDB=off
export APEXLOAD_BUILD_NPM_CONFIG_REGISTRY=https://artifactory.corp.internal/artifactory/api/npm/npm-virtual/
export APEXLOAD_BUILD_APK_MIRROR=https://artifactory.corp.internal/artifactory/alpine-remote
export APEXLOAD_BUILD_APT_MIRROR=https://artifactory.corp.internal/artifactory/debian-remote
export APEXLOAD_BUILD_APT_SECURITY_MIRROR=https://artifactory.corp.internal/artifactory/debian-security-remote
export APEXLOAD_BUILD_PLAYWRIGHT_DOWNLOAD_HOST=https://artifactory.corp.internal/artifactory/playwright-remote
export APEXLOAD_BUILD_JFROG_USER=ci-builder
export APEXLOAD_BUILD_JFROG_LOGIN_HOSTS=artifactory.corp.internal
export APEXLOAD_BUILD_JFROG_TOKEN_FILE=/path/to/jfrog-token
export APEXLOAD_BUILD_ARTIFACTORY_CA_FILE=/path/to/corporate-ca.pem

make docker-controller
make docker-generator
make docker-browser-generator
make docker-java-vuser-runner
```

The same build with `docker build`, which is also how to build the experimental
Java host images under `runners/java_vuser/`:

```bash
docker build \
  --build-arg BASE_REGISTRY=artifactory.corp.internal/docker-remote/library \
  --build-arg GOPROXY=https://artifactory.corp.internal/artifactory/api/go/go-virtual \
  --build-arg GOSUMDB=off \
  --build-arg NPM_CONFIG_REGISTRY=https://artifactory.corp.internal/artifactory/api/npm/npm-virtual/ \
  --build-arg APT_MIRROR=https://artifactory.corp.internal/artifactory/debian-remote \
  --build-arg APT_SECURITY_MIRROR=https://artifactory.corp.internal/artifactory/debian-security-remote \
  --build-arg PLAYWRIGHT_DOWNLOAD_HOST=https://artifactory.corp.internal/artifactory/playwright-remote \
  --build-arg JFROG_USER=ci-builder \
  --build-arg JFROG_LOGIN_HOSTS=artifactory.corp.internal \
  --secret id=jfrog_token,src=/path/to/jfrog-token \
  --secret id=artifactory_ca,src=/path/to/corporate-ca.pem \
  -t apexload-controller:0.1.0 \
  -f Dockerfile.controller .
```

Secret file paths must not contain commas, because `--secret` takes a
comma-separated value.

### Docker Compose and the labs

`make docker-local-up` and `make docker-local-data-up` add
`compose.mirror.yaml` when at least one setting is exported or given to `make`.
By hand, where the settings may also be in `.env`:

```bash
docker compose -f compose.yaml -f compose.mirror.yaml up --build -d
```

Compose loads `compose.override.yaml` by itself only when no `-f` is given.
`make docker-local-up` names an existing override file for you, last. By hand,
add `-f compose.override.yaml` at the end. With a mirror setting,
`make docker-local-up` also ignores `COMPOSE_FILE`, because `-f` replaces it.
`make docker-local-data-up` never loads an override file.

`scripts/ha-lab/lab.py build` and every `scripts/multiproject/stack.py` command
that builds images read the same variables.

These entry points still pull the images they only run (Alpine, Prometheus,
PostgreSQL, Redis, HAProxy and similar) from their public registries, so
configure a registry mirror in the Docker daemon or load those images
beforehand.

## Base Images

Every `FROM` line keeps its `@sha256:` digest, so a mirror must preserve
digests. An Artifactory Docker remote repository does. If you copy the images
instead, use a tool that copies by digest and keeps every platform, such as
`skopeo copy --all` or `crane copy`.

The base images (`node`, `golang`, `alpine`, `debian`) are Docker Official
Images. Docker Hub stores them in the `library/` namespace, and Docker adds
that namespace only for `docker.io` itself. Through a remote repository, put it
in `BASE_REGISTRY`:

```text
BASE_REGISTRY=artifactory.corp.internal/docker-remote/library
              -> artifactory.corp.internal/docker-remote/library/alpine:3.24@sha256:...
```

Leave `/library` out if you copied the images to paths without it. To check a
path, run `docker buildx imagetools inspect <BASE_REGISTRY>/alpine:3.24`.

BuildKit pulls base images before any build step runs, so the `jfrog_token` and
`artifactory_ca` secrets do not apply to them:

- **Login:** run `docker login artifactory.corp.internal` first.
- **Private CA, Docker Engine builder:** put the CA in
  `/etc/docker/certs.d/artifactory.corp.internal/ca.crt`. Docker Desktop uses
  the operating system's trust store.
- **Private CA, `docker-container` builder:** create the builder with
  `--buildkitd-config` and a file that sets
  `[registry."artifactory.corp.internal"]` and `ca=["/path/to/corporate-ca.pem"]`.

## Private CA

Without `artifactory_ca`, npm, Go, apk, apt and the Playwright download trust
only public certificate authorities, and a mirror with a corporate certificate
fails with an unknown-authority error.

The secret is a PEM file with one or more certificates. It must not contain a
private key. It is trusted in addition to the public roots, for the download
steps only, including the first `apk` or `apt-get` command, which runs before
the image has a `ca-certificates` package.

The CA does not become part of the image. If the running application must also
trust it, configure that on the deployment, for example with the Helm chart's
trusted CA setting.

## Which Hosts Receive the Token

The token is sent only over `https://`. It is never sent to the public defaults
(`registry.npmjs.org`, `proxy.golang.org`, `sum.golang.org`,
`dl-cdn.alpinelinux.org`, `deb.debian.org`, `security.debian.org`) or to
`PLAYWRIGHT_DOWNLOAD_HOST`.

| `JFROG_LOGIN_HOSTS` | Hosts that receive the token |
|---|---|
| Empty (default) | The hosts of `NPM_CONFIG_REGISTRY`, `APK_MIRROR`, `APT_MIRROR` and `APT_SECURITY_MIRROR`, and the first private host in `GOPROXY`. Later `GOPROXY` hosts are fallbacks and get no token. |
| `host` or `host:port`, comma-separated | Only configured mirrors on this list. An entry without a port covers every port. |

Set the list whenever you pass a token, so that a mistyped or changed mirror URL
cannot receive it. You need it when `GOPROXY` names two of your own hosts, or
when a mirror belongs to someone else.

Each download step prints the hosts that receive the token, and a note when the
list leaves a mirror out. It never prints the token. Naming a public default
host in the list is an error.

Do not put credentials in a mirror URL; `user:password@` is rejected.

## Playwright Browser Mirror

`Dockerfile.controller` and `Dockerfile.browser-generator` install the Chromium
build that the pinned Playwright driver (1.61.1) names. `Dockerfile` and the
Java images do not download from Playwright.

Create a generic remote repository whose upstream URL is exactly:

```text
https://cdn.playwright.dev
```

Do not add a path. Playwright also uses
`https://cdn.playwright.dev/dbazure/download/playwright`, but the x64 Chromium
files do not exist under that prefix. Playwright appends these paths to
`PLAYWRIGHT_DOWNLOAD_HOST`:

| Platform | Path |
|---|---|
| `linux/amd64` | `/builds/cft/149.0.7827.55/linux64/chrome-linux64.zip` |
| `linux/amd64` | `/builds/cft/149.0.7827.55/linux64/chrome-headless-shell-linux64.zip` |
| `linux/amd64` | `/builds/ffmpeg/1011/ffmpeg-linux.zip` |
| `linux/arm64` | `/builds/chromium/1228/chromium-linux-arm64.zip` |
| `linux/arm64` | `/builds/chromium/1228/chromium-headless-shell-linux-arm64.zip` |
| `linux/arm64` | `/builds/ffmpeg/1011/ffmpeg-linux-arm64.zip` |

The numbers change with the Playwright version; they come from
`browsers.json` in the driver package. If you upload the files instead of
proxying them, keep these paths.

Playwright's installer cannot send credentials. The repository must allow
anonymous reads or sit behind a proxy that adds them.

## What Ends Up in the Image

Every download step runs through `scripts/docker/mirror.sh`, which is mounted
for that step and not copied. The token, the CA and the rewritten package
sources live in one temporary directory that is deleted before the layer is
saved. `/etc/apt` and `/etc/apk/repositories` keep their public sources.

The build args of the final stage, including the mirror URLs, are visible in
`docker history`. They contain no credentials, but they do name your internal
hosts.

## Pushing to Azure Container Registry

```bash
make docker-push-acr ACR_NAME=myregistry
```

This logs in with `az acr login`, builds the controller and generator images on
this machine for `linux/amd64`, and pushes them. The mirror settings above
apply. You need Docker with buildx, the Azure CLI, and push permission on the
registry. On an Arm machine the build is emulated and slow.

If the registry has public access disabled, run the target on a machine inside
its network. The login server is `<ACR_NAME>.azurecr.io` in lower case. For
another one, such as in a sovereign cloud, also set `ACR_LOGIN_SERVER`.

The image tag is `VERSION`, with `+` replaced by `-` because a tag cannot
contain `+`. Pass `VERSION` to choose it.

### Building in Azure instead

`az acr build` cannot build these images. It does not use BuildKit and rejects
`RUN --mount` ([Azure/acr issue 721](https://github.com/Azure/acr/issues/721)).

An ACR task file that sets `DOCKER_BUILDKIT=1` is an alternative. Users report
in that issue that this works; **this repository has not tested it**.
Microsoft's
[ACR Tasks YAML reference](https://learn.microsoft.com/en-us/azure/container-registry/container-registry-tasks-reference-yaml#build)
documents the variable but does not mention `RUN --mount`. Try it on a
non-production registry first:

```yaml
# acr-task.yaml
version: v1.1.0
stepTimeout: 7200
steps:
  - build: -t $Registry/apexload-controller:{{.Values.tag}} --build-arg BINARY=controller --build-arg VERSION={{.Values.tag}} -f Dockerfile.controller .
    env: ["DOCKER_BUILDKIT=1"]
  - push: ["$Registry/apexload-controller:{{.Values.tag}}"]
```

```bash
az acr run --registry myregistry --file acr-task.yaml --set tag=0.1.0 --timeout 7200 .
```

Shared ACR agents cannot reach a registry that has public access disabled; that
needs a dedicated agent pool in the virtual network.

## Runtime Browser Download Limitation

The controller's `playwright.Install` path (`pkg/recorder/browser/recorder.go:326-328`)
attempts to download Playwright browser binaries at runtime if none are present.
In air-gapped or Artifactory-only environments that download path cannot
succeed. Both `Dockerfile.controller` and `Dockerfile.browser-generator`
pre-install Chromium into `/ms-playwright`, `Dockerfile` pre-installs Alpine's
musl Chromium, and production posture (`APEXLOAD_ENV=production`) disables
runtime browser installation.
