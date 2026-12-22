ARG BASE_REGISTRY=docker.io
ARG PLAYWRIGHT_DRIVER_VERSION=1.61.1

FROM ${BASE_REGISTRY}/node:24.24.0-alpine3.24@sha256:0a86784c21bbebb1d901d01fcfb06659da580c0d7e81a712d93e4fa2fb3a89f0 AS dashboard-builder

ARG PLAYWRIGHT_DRIVER_VERSION
ARG VERSION=dev
ARG BUILD_TIME=
ARG NPM_CONFIG_REGISTRY=https://registry.npmjs.org/

WORKDIR /src
COPY dashboard/package.json dashboard/package-lock.json ./dashboard/
COPY dashboard/scripts/check-node-version.mjs ./dashboard/scripts/check-node-version.mjs
# check-node-version.mjs resolves the pin from ../../.nvmrc, i.e. /src/.nvmrc.
# It must be copied alongside the script: without it the preinstall gate below
# throws ENOENT and the image build fails before npm ci ever runs.
COPY .nvmrc ./.nvmrc
RUN npm --prefix dashboard run check:node
RUN --mount=type=secret,id=jfrog_token \
	set -eu; \
	case "${NPM_CONFIG_REGISTRY}" in \
		*[[:space:]]*) echo "NPM_CONFIG_REGISTRY must not contain whitespace" >&2; exit 2 ;; \
		*\\*) echo "NPM_CONFIG_REGISTRY must not contain backslashes" >&2; exit 2 ;; \
	esac; \
	parsed="$(REG="${NPM_CONFIG_REGISTRY}" node -e ' \
		const raw = process.env.REG; \
		if (!/^https?:\/\/[^\/?#]/i.test(raw)) { process.stderr.write("NPM_CONFIG_REGISTRY must use http:// or https:// with a non-empty host\n"); process.exit(2); } \
		let u; \
		try { u = new URL(raw); } catch { process.stderr.write("NPM_CONFIG_REGISTRY must be a valid URL\n"); process.exit(2); } \
		if (u.protocol !== "http:" && u.protocol !== "https:") { process.stderr.write("NPM_CONFIG_REGISTRY must use http:// or https://\n"); process.exit(2); } \
		if (u.search || u.hash || raw.includes("?") || raw.includes("#")) { process.stderr.write("NPM_CONFIG_REGISTRY must not contain query strings or fragments\n"); process.exit(2); } \
		if (u.username || u.password || raw.replace(/^[a-zA-Z]+:\/\//, "").split(/[\/?#]/)[0].includes("@")) { process.stderr.write("NPM_CONFIG_REGISTRY must not contain embedded credentials; use --secret id=jfrog_token\n"); process.exit(2); } \
		const host = u.hostname.toLowerCase().replace(/\.+$/, ""); \
		const p = u.pathname.endsWith("/") ? u.pathname : u.pathname + "/"; \
		u.pathname = p; \
		process.stdout.write(u.protocol + "\t" + host + "\t" + u.host + p + "\t" + u.href); \
	')"; \
	tab="$(printf '\t')"; \
	proto="${parsed%%"${tab}"*}"; rest="${parsed#*"${tab}"}"; \
	host="${rest%%"${tab}"*}"; rest="${rest#*"${tab}"}"; \
	scope="${rest%%"${tab}"*}"; reg="${rest#*"${tab}"}"; \
	npmrc="$(mktemp /tmp/jfrog-npmrc.XXXXXX)"; \
	chmod 600 "${npmrc}"; \
	trap 'rm -f "${npmrc}"' EXIT; \
	tok=""; \
	if [ -f /run/secrets/jfrog_token ]; then \
		cr="$(printf '\r')"; \
		tok="$(cat /run/secrets/jfrog_token)"; \
		while :; do case "${tok}" in *"${cr}") tok="${tok%"${cr}"}" ;; *) break ;; esac; done; \
	fi; \
	if [ -n "${tok}" ] && [ -n "${host}" ] && [ "${host}" != "registry.npmjs.org" ]; then \
		if [ "${proto}" = "http:" ]; then \
			echo "authenticated NPM_CONFIG_REGISTRY must use https://" >&2; exit 2; \
		fi; \
		case "${tok}" in \
			*[[:space:]]*) echo "jfrog_token must not contain whitespace" >&2; exit 2 ;; \
		esac; \
		printf '//%s:_authToken=%s\n' "${scope}" "${tok}" > "${npmrc}"; \
		NPM_CONFIG_REGISTRY="${reg}" NPM_CONFIG_USERCONFIG="${npmrc}" npm --prefix dashboard ci --ignore-scripts; \
	else \
		NPM_CONFIG_REGISTRY="${reg}" npm --prefix dashboard ci --ignore-scripts; \
	fi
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

WORKDIR /src
COPY go.mod go.sum ./
COPY third_party/playwright-go/ ./third_party/playwright-go/
RUN --mount=type=secret,id=jfrog_token \
	set -eu; \
	case "${GOPROXY}" in \
		*[[:space:]]*) echo "GOPROXY must not contain whitespace" >&2; exit 2 ;; \
	esac; \
	old_ifs="${IFS}"; \
	IFS=',|'; \
	set -f; \
	for entry in ${GOPROXY}; do \
		case "${entry}" in \
			*://*) ;; \
			*) continue ;; \
		esac; \
		scheme="$(printf '%s' "${entry%%://*}" | tr '[:upper:]' '[:lower:]')"; \
		case "${scheme}" in \
			http|https) ;; \
			*) continue ;; \
		esac; \
		authority_raw="${entry#*://}"; \
		authority_raw="${authority_raw%%/*}"; authority_raw="${authority_raw%%\?*}"; authority_raw="${authority_raw%%#*}"; \
		if [ -z "${authority_raw}" ]; then \
			echo "GOPROXY URL must include a non-empty host" >&2; exit 2; \
		fi; \
		case "${authority_raw}" in \
			*@*) echo "GOPROXY must not contain embedded credentials; use --secret id=jfrog_token" >&2; exit 2 ;; \
		esac; \
	done; \
	set +f; \
	IFS="${old_ifs}"; \
	netrc="$(mktemp /tmp/jfrog-netrc.XXXXXX)"; \
	chmod 600 "${netrc}"; \
	trap 'rm -f "${netrc}"' EXIT; \
	tok=""; \
	if [ -f /run/secrets/jfrog_token ]; then \
		cr="$(printf '\r')"; \
		tok="$(cat /run/secrets/jfrog_token)"; \
		while :; do case "${tok}" in *"${cr}") tok="${tok%"${cr}"}" ;; *) break ;; esac; done; \
	fi; \
	if [ -n "${tok}" ]; then \
		if [ -z "${JFROG_USER}" ]; then \
			echo "JFROG_USER must not be empty for .netrc" >&2; exit 2; \
		fi; \
		case "${JFROG_USER}" in \
			*[[:space:]]*) echo "JFROG_USER must not contain whitespace for .netrc" >&2; exit 2 ;; \
		esac; \
		case "${tok}" in \
			*[[:space:]]*) echo "jfrog_token must not contain whitespace for .netrc" >&2; exit 2 ;; \
		esac; \
		seen=" "; \
		old_ifs="${IFS}"; \
		IFS=',|'; \
		set -f; \
		for entry in ${GOPROXY}; do \
			case "${entry}" in \
				*://*) ;; \
				*) continue ;; \
			esac; \
			scheme="$(printf '%s' "${entry%%://*}" | tr '[:upper:]' '[:lower:]')"; \
			case "${scheme}" in \
				http|https) ;; \
				*) continue ;; \
			esac; \
			authority="${entry#*://}"; \
			authority="${authority%%/*}"; authority="${authority%%\?*}"; authority="${authority%%#*}"; \
			authority="$(printf '%s' "${authority}" | tr '[:upper:]' '[:lower:]')"; \
			case "${authority}" in \
				\[*\]:*) host="${authority#\[}"; host="${host%%\]*}"; port="${authority#*\]:}"; auth_norm="[${host}]:${port}" ;; \
				\[*\]) host="${authority#\[}"; host="${host%%\]*}"; port=""; auth_norm="[${host}]" ;; \
				*:*) host="${authority%%:*}"; port="${authority#*:}"; auth_norm="${host}:${port}" ;; \
				*) host="${authority}"; port=""; auth_norm="${host}" ;; \
			esac; \
			while :; do case "${host}" in *.) host="${host%.}" ;; *) break ;; esac; done; \
			if [ -n "${port}" ]; then \
				case "${auth_norm}" in \[*) auth_norm="[${host}]:${port}" ;; *) auth_norm="${host}:${port}" ;; esac; \
			else \
				case "${auth_norm}" in \[*) auth_norm="[${host}]" ;; *) auth_norm="${host}" ;; esac; \
			fi; \
			case "${auth_norm}${host}" in \
				*[[:space:]]*) echo "GOPROXY authority must not contain whitespace for .netrc" >&2; exit 2 ;; \
			esac; \
			case "${host}" in \
				""|direct|off|proxy.golang.org|sum.golang.org) continue ;; \
			esac; \
			if [ "${scheme}" = "http" ]; then \
				echo "authenticated GOPROXY must use https://" >&2; exit 2; \
			fi; \
			case "${seen}" in \
				*" ${auth_norm} "*) continue ;; \
			esac; \
			seen="${seen}${auth_norm} "; \
			printf 'machine %s login %s password %s\n' "${auth_norm}" "${JFROG_USER}" "${tok}" >> "${netrc}"; \
		done; \
		set +f; \
		IFS="${old_ifs}"; \
	fi; \
	if [ -s "${netrc}" ]; then \
		GOPROXY="${GOPROXY}" GOSUMDB="${GOSUMDB}" NETRC="${netrc}" go mod download; \
	else \
		GOPROXY="${GOPROXY}" GOSUMDB="${GOSUMDB}" go mod download; \
	fi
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
# Accepted for build-arg parity with Debian images; Alpine installs musl Chromium via apk.
ARG PLAYWRIGHT_DOWNLOAD_HOST=""
# PLAYWRIGHT_DRIVER_VERSION must match playwrightCliVersion in
# playwright-community/playwright-go (see go.mod) — playwright.Run() refuses
# to start with a mismatched driver.
# Upgrade the base packages first so a fixed OS CVE (the Trivy gate) does not
# wait for the next base-image digest bump; the Debian images do the same.
RUN --mount=type=secret,id=jfrog_token \
	set -eu; \
	repos=""; \
	netrc=""; \
	trap 'if [ -n "${repos}" ]; then rm -f "${repos}"; fi; if [ -n "${netrc}" ]; then rm -f "${netrc}"; fi' EXIT; \
	run_apk() { \
		if [ -n "${netrc}" ]; then \
			NETRC="${netrc}" apk "$@"; \
		else \
			apk "$@"; \
		fi; \
	}; \
	if [ -n "${APK_MIRROR}" ]; then \
		mirror="${APK_MIRROR%/}"; \
		case "${mirror}" in \
			*[[:space:]]*) echo "APK_MIRROR must not contain whitespace" >&2; exit 2 ;; \
		esac; \
		case "${mirror}" in \
			http://*|https://*) ;; \
			*) echo "APK_MIRROR must use http:// or https://" >&2; exit 2 ;; \
		esac; \
		case "${mirror}" in \
			http://*) authority="${mirror#http://}" ;; \
			https://*) authority="${mirror#https://}" ;; \
		esac; \
		authority="${authority%%/*}"; authority="${authority%%\?*}"; authority="${authority%%#*}"; \
		if [ -z "${authority}" ]; then \
			echo "APK_MIRROR must include a non-empty host" >&2; exit 2; \
		fi; \
		case "${authority}" in \
			*@*) echo "APK_MIRROR must not contain embedded credentials; use --secret id=jfrog_token" >&2; exit 2 ;; \
		esac; \
		case "${authority}" in \
			\[*\]:*) host="${authority#\[}"; host="${host%%\]*}" ;; \
			\[*\]) host="${authority#\[}"; host="${host%%\]*}" ;; \
			*) host="${authority%%:*}" ;; \
		esac; \
		host="$(printf '%s' "${host}" | tr '[:upper:]' '[:lower:]')"; \
		while :; do case "${host}" in *.) host="${host%.}" ;; *) break ;; esac; done; \
		if [ -z "${host}" ]; then \
			echo "APK_MIRROR must include a non-empty host" >&2; exit 2; \
		fi; \
		case "${host}" in \
			*[[:space:]]*) echo "APK_MIRROR host must not contain whitespace" >&2; exit 2 ;; \
		esac; \
		tok=""; \
		if [ -f /run/secrets/jfrog_token ]; then \
			cr="$(printf '\r')"; \
			tok="$(cat /run/secrets/jfrog_token)"; \
			while :; do case "${tok}" in *"${cr}") tok="${tok%"${cr}"}" ;; *) break ;; esac; done; \
		fi; \
		if [ -n "${tok}" ] && [ -n "${host}" ] && [ "${host}" != "dl-cdn.alpinelinux.org" ]; then \
			case "${mirror}" in \
				http://*) echo "authenticated APK_MIRROR must use https://" >&2; exit 2 ;; \
			esac; \
			case "${tok}" in \
				*[[:space:]]*) echo "jfrog_token must not contain whitespace for APK_MIRROR auth" >&2; exit 2 ;; \
			esac; \
			if [ -z "${JFROG_USER}" ]; then \
				echo "JFROG_USER must not be empty for APK_MIRROR auth" >&2; exit 2; \
			fi; \
			case "${JFROG_USER}" in \
				*[[:space:]]*) echo "JFROG_USER must not contain whitespace for APK_MIRROR auth" >&2; exit 2 ;; \
			esac; \
			netrc="$(mktemp /tmp/jfrog-netrc.XXXXXX)"; \
			chmod 600 "${netrc}"; \
			printf 'machine %s login %s password %s\n' "${host}" "${JFROG_USER}" "${tok}" > "${netrc}"; \
		fi; \
		repos="$(mktemp /tmp/apk-repos.XXXXXX)"; \
		chmod 600 "${repos}"; \
		MIRROR="${mirror}" awk ' \
			function replace_prefixes(s,    out, p1, p2, m1, m2) { \
				p1 = "https://dl-cdn.alpinelinux.org/alpine"; \
				p2 = "http://dl-cdn.alpinelinux.org/alpine"; \
				out = ""; \
				while (length(s) > 0) { \
					m1 = index(s, p1); \
					m2 = index(s, p2); \
					if (m1 == 0 && m2 == 0) { out = out s; break; } \
					if (m1 > 0 && (m2 == 0 || m1 <= m2)) { \
						out = out substr(s, 1, m1 - 1) ENVIRON["MIRROR"]; \
						s = substr(s, m1 + length(p1)); \
					} else { \
						out = out substr(s, 1, m2 - 1) ENVIRON["MIRROR"]; \
						s = substr(s, m2 + length(p2)); \
					} \
				} \
				return out; \
			} \
			{ print replace_prefixes($0); }' /etc/apk/repositories > "${repos}"; \
		run_apk --repositories-file "${repos}" upgrade --no-cache; \
		run_apk --repositories-file "${repos}" add --no-cache ca-certificates; \
		if [ "$BINARY" = "generator" ] || [ "$BINARY" = "controller" ]; then \
			run_apk --repositories-file "${repos}" add --no-cache chromium nodejs nss freetype harfbuzz ttf-freefont; \
		fi; \
	else \
		apk upgrade --no-cache; \
		apk add --no-cache ca-certificates; \
		if [ "$BINARY" = "generator" ] || [ "$BINARY" = "controller" ]; then \
			apk add --no-cache chromium nodejs nss freetype harfbuzz ttf-freefont; \
		fi; \
	fi; \
	if [ "$BINARY" = "generator" ] || [ "$BINARY" = "controller" ]; then \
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
