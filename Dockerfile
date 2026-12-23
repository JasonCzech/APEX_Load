ARG BASE_REGISTRY=docker.io
ARG PLAYWRIGHT_DRIVER_VERSION=1.61.1

FROM ${BASE_REGISTRY}/node:24.24.0-alpine3.24@sha256:0a86784c21bbebb1d901d01fcfb06659da580c0d7e81a712d93e4fa2fb3a89f0 AS dashboard-builder

ARG PLAYWRIGHT_DRIVER_VERSION
ARG VERSION=dev
ARG BUILD_TIME=
ARG NPM_CONFIG_REGISTRY=https://registry.npmjs.org/
ARG JFROG_LOGIN_HOSTS=""

WORKDIR /src
COPY dashboard/package.json dashboard/package-lock.json ./dashboard/
COPY dashboard/scripts/check-node-version.mjs ./dashboard/scripts/check-node-version.mjs
# check-node-version.mjs resolves the pin from ../../.nvmrc, i.e. /src/.nvmrc.
# It must be copied alongside the script: without it the preinstall gate below
# throws ENOENT and the image build fails before npm ci ever runs.
COPY .nvmrc ./.nvmrc
RUN npm --prefix dashboard run check:node
# Every step that downloads runs through scripts/docker/mirror.sh, which applies
# the optional mirror build args and the jfrog_token and artifactory_ca secrets
# (deployments/ARTIFACTORY_BUILDS.md). It is mounted, never copied.
RUN --mount=type=bind,source=scripts/docker,target=/run/apexload-build,ro \
	--mount=type=secret,id=jfrog_token \
	--mount=type=secret,id=artifactory_ca \
	sh /run/apexload-build/mirror.sh npm --prefix dashboard ci --ignore-scripts
RUN actual="$(node -p "require('./dashboard/node_modules/playwright-core-go/package.json').version")" \
	&& test "${actual}" = "${PLAYWRIGHT_DRIVER_VERSION}" \
	|| { echo "locked playwright-core driver ${actual} does not match ${PLAYWRIGHT_DRIVER_VERSION}" >&2; exit 1; }
# Help & documentation articles are bundled into the dashboard by
# dashboard/src/helpContent.ts's import.meta.glob() at build time, resolved
# against whatever exists on disk in THIS stage — not the full repo checkout.
# Copy every doc path the help catalog can reference (docs/help-content-catalog.json),
# not just a hand-picked few, or articles silently go missing from the built bundle
# while still working in `npm run dev` (which sees the whole repo).
COPY docs/*.md ./docs/
COPY docs/guides/*.md ./docs/guides/
COPY docs/help-content-catalog.json docs/dsl.schema.json ./docs/
COPY mcp/README.md ./mcp/README.md
COPY deployments/README.md ./deployments/README.md
COPY deployments/docker/README.md ./deployments/docker/README.md
COPY deployments/helm/apexload/README.md ./deployments/helm/apexload/README.md
COPY deployments/k8s/local/README.md ./deployments/k8s/local/README.md
COPY deployments/k8s/onprem/README.md ./deployments/k8s/onprem/README.md
COPY deployments/k8s/aks/README.md ./deployments/k8s/aks/README.md
COPY deployments/k8s/eks/README.md ./deployments/k8s/eks/README.md
COPY deployments/k8s/aks-scaleout/README.md ./deployments/k8s/aks-scaleout/README.md
COPY deployments/k8s/eks-scaleout/README.md ./deployments/k8s/eks-scaleout/README.md
COPY deployments/k8s/onprem-scaleout/README.md ./deployments/k8s/onprem-scaleout/README.md
COPY deployments/azure/appservice/README.md ./deployments/azure/appservice/README.md
COPY dashboard/ ./dashboard/
# The dashboard build deliberately writes to /src/pkg/api/static, matching the
# go:embed path used by the controller. Building it here makes image contents
# independent from any locally generated or committed frontend bundle.
RUN APEXLOAD_UX_VERSION="${VERSION}" APEXLOAD_UX_BUILD_TIME="${BUILD_TIME}" \
	npm --prefix dashboard run build

FROM ${BASE_REGISTRY}/golang:1.26.12-alpine3.24@sha256:331a6c8bb44067c328e5bf9b1dece056b1583432ece8f14fd160166c12fc98ef AS builder

ARG GOPROXY=https://proxy.golang.org,direct
ARG GOSUMDB=sum.golang.org
ARG JFROG_USER=token
ARG JFROG_LOGIN_HOSTS=""

WORKDIR /src
COPY go.mod go.sum ./
COPY third_party/playwright-go/ ./third_party/playwright-go/
RUN --mount=type=bind,source=scripts/docker,target=/run/apexload-build,ro \
	--mount=type=secret,id=jfrog_token \
	--mount=type=secret,id=artifactory_ca \
	sh /run/apexload-build/mirror.sh go mod download
COPY . .
COPY --from=dashboard-builder /src/pkg/api/static/ ./pkg/api/static/

ARG BINARY=generator
ARG GO_BUILD_TAGS=standard
ARG VERSION=dev
ARG COMMIT=
ARG BUILD_TIME=
ARG BI=github.com/jasonczech/apexload/pkg/buildinfo
RUN case "${GO_BUILD_TAGS}" in \
		standard) build_tags="" ;; \
		enterprise) build_tags="jms_solace_real,jms_servicebus_real,kafka_real,eventhubs_real" ;; \
		*) echo "unsupported GO_BUILD_TAGS profile: ${GO_BUILD_TAGS} (expected standard or enterprise)" >&2; exit 2 ;; \
	esac \
	&& if [ -n "${build_tags}" ]; then set -- -tags "${build_tags}"; else set --; fi \
	&& CGO_ENABLED=0 GOOS=linux go build -trimpath "$@" \
		-ldflags "-s -w -X ${BI}.Version=${VERSION} -X ${BI}.Commit=${COMMIT} -X ${BI}.BuildTime=${BUILD_TIME}" \
		-o /app ./cmd/${BINARY}

FROM ${BASE_REGISTRY}/alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
ARG BINARY=generator
ARG PLAYWRIGHT_DRIVER_VERSION
ARG APK_MIRROR=""
ARG JFROG_USER=token
ARG JFROG_LOGIN_HOSTS=""
# PLAYWRIGHT_DRIVER_VERSION must match playwrightCliVersion in
# playwright-community/playwright-go (see go.mod) — playwright.Run() refuses
# to start with a mismatched driver.
# Upgrade the base packages first so a fixed OS CVE (the Trivy gate) does not
# wait for the next base-image digest bump; the Debian images do the same.
RUN --mount=type=bind,source=scripts/docker,target=/run/apexload-build,ro \
	--mount=type=secret,id=jfrog_token \
	--mount=type=secret,id=artifactory_ca \
	set -eu; \
	mirror() { sh /run/apexload-build/mirror.sh "$@"; }; \
	mirror apk upgrade --no-cache; \
	mirror apk add --no-cache ca-certificates; \
	if [ "$BINARY" = "generator" ] || [ "$BINARY" = "controller" ]; then \
		mirror apk add --no-cache chromium nodejs nss freetype harfbuzz ttf-freefont; \
		if [ -x /usr/bin/chromium-browser ]; then \
			ln -sf /usr/bin/chromium-browser /usr/bin/google-chrome; \
		elif [ -x /usr/bin/chromium ]; then \
			ln -sf /usr/bin/chromium /usr/bin/google-chrome; \
		fi; \
	fi
COPY --from=dashboard-builder /src/dashboard/node_modules/playwright-core-go/ /opt/playwright-driver/package/
RUN if [ "$BINARY" = "generator" ] || [ "$BINARY" = "controller" ]; then \
		actual="$(node /opt/playwright-driver/package/cli.js --version)"; \
		test "${actual}" = "Version ${PLAYWRIGHT_DRIVER_VERSION}" \
		|| { echo "runtime Playwright driver ${actual} does not match Version ${PLAYWRIGHT_DRIVER_VERSION}" >&2; exit 1; }; \
	fi
COPY --from=builder /app /usr/local/bin/app
# Browser runtime wiring (controller and generator images; inert elsewhere):
# - the driver lives at a fixed path readable by any uid (readOnlyRootFilesystem-safe)
# - Playwright drives Alpine's musl-built Chromium instead of its own
#   glibc-only managed build (APEXLOAD_BROWSER_EXECUTABLE override)
# - HOME gives uid 65532 (no passwd entry) a writable scratch root under /tmp
ENV PLAYWRIGHT_DRIVER_PATH=/opt/playwright-driver \
	PLAYWRIGHT_NODEJS_PATH=/usr/bin/node \
	APEXLOAD_BROWSER_EXECUTABLE=/usr/bin/google-chrome \
	APEXLOAD_ADDR=0.0.0.0:8080 \
	HOME=/tmp
RUN mkdir -p /data /tmp /opt/playwright-driver /var/lib/apexload-bruno \
	&& chown -R 65532:65532 /data /tmp /var/lib/apexload-bruno
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/app"]
