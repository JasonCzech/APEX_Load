ARG BASE_REGISTRY=docker.io

FROM ${BASE_REGISTRY}/golang:1.26.12-alpine3.24@sha256:331a6c8bb44067c328e5bf9b1dece056b1583432ece8f14fd160166c12fc98ef AS go-builder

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

ARG VERSION=dev
ARG COMMIT=
ARG BUILD_TIME=
ARG BI=github.com/jasonczech/apexload/pkg/buildinfo
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags "-s -w -X ${BI}.Version=${VERSION} -X ${BI}.Commit=${COMMIT} -X ${BI}.BuildTime=${BUILD_TIME}" \
    -o /apexload-java-vuser-runner ./cmd/apexload-java-vuser-runner

FROM ${BASE_REGISTRY}/alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf AS harness-builder

ARG APK_MIRROR=""
ARG JFROG_USER=token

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
		run_apk --repositories-file "${repos}" add --no-cache openjdk21-jdk; \
	else \
		apk add --no-cache openjdk21-jdk; \
	fi
WORKDIR /src
COPY runners/java_vuser/Harness.java ./Harness.java
COPY runners/java_vuser/apexload/ ./apexload/
COPY runners/java_vuser/lrapi/lr.java ./lrapi/lr.java
COPY runners/java_vuser/lrapi/SlotBridge.java ./lrapi/SlotBridge.java
COPY runners/java_vuser/fixtures/SmokeActions.java ./fixtures/SmokeActions.java
RUN mkdir -p /classes \
    && javac --release 17 -d /classes lrapi/lr.java Harness.java apexload/data/*.java apexload/bridge/Native*.java \
    && jar --create --file /java-vuser-runner.jar --main-class Harness -C /classes . \
    && mkdir -p /smoke \
    && javac --release 17 -d /smoke fixtures/SmokeActions.java
# Shared JVMs (APEXLOAD_JAVA_VUSER_SHARED_JVM) load the slot host and the
# per-VUser lr shim from these jars; the runner finds them beside the harness.
# Keep in step with the Makefile's java-vuser-slot-runtime target.
RUN mkdir -p /slot-api /slot-shim \
    && javac --release 8 -d /slot-api apexload/bridge/SlotRuntime.java apexload/host/SlotLoader.java apexload/host/SlotWorker.java apexload/host/PooledHost.java apexload/host/PooledWire.java apexload/host/PooledMain.java apexload/host/GCPauses.java apexload/data/*.java apexload/bridge/Native*.java \
    && jar --create --file /apexload-slot-api.jar -C /slot-api . \
    && javac --release 8 -cp /slot-api -d /slot-shim lrapi/lr.java lrapi/SlotBridge.java \
    && jar --create --file /apexload-slot-shim.jar -C /slot-shim .

FROM ${BASE_REGISTRY}/alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf

ARG APK_MIRROR=""
ARG JFROG_USER=token

# A JDK, not just the runtime: the runner compiles imported Java Vuser source
# (/v1/compile) with the script's runtime, as VuGen does. The jmods serve only
# jlink, so they are dropped (about 80 MB). Upgrading the base packages first
# keeps a fixed OS CVE (the Trivy gate) from waiting for a base-image bump.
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
		run_apk --repositories-file "${repos}" add --no-cache ca-certificates curl openjdk21-jdk; \
	else \
		apk upgrade --no-cache; \
		apk add --no-cache ca-certificates curl openjdk21-jdk; \
	fi; \
	rm -rf /usr/lib/jvm/java-21-openjdk/jmods \
	&& mkdir -p /opt/apexload/java-vuser /opt/java /tmp \
	&& ln -s /usr/lib/jvm/java-21-openjdk /opt/java/openjdk \
	&& chown -R 65532:65532 /opt/apexload /tmp

COPY --from=go-builder /apexload-java-vuser-runner /usr/local/bin/apexload-java-vuser-runner
COPY --from=harness-builder /java-vuser-runner.jar /opt/apexload/java-vuser/java-vuser-runner.jar
COPY --from=harness-builder /smoke/SmokeActions.class /opt/apexload/java-vuser/smoke/SmokeActions.class
COPY --from=harness-builder /apexload-slot-api.jar /opt/apexload/java-vuser/apexload-slot-api.jar
COPY --from=harness-builder /apexload-slot-shim.jar /opt/apexload/java-vuser/apexload-slot-shim.jar

ENV JAVA_HOME=/opt/java/openjdk \
    JRE_HOME=/opt/java/openjdk \
    PATH=/opt/java/openjdk/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    APEXLOAD_JAVA_VUSER_RUNNER_ADDR=127.0.0.1:8098 \
    APEXLOAD_JAVA_VUSER_HARNESS_JAR=/opt/apexload/java-vuser/java-vuser-runner.jar \
    APEXLOAD_JAVA_VUSER_DEFAULT_JDK_HOME=/opt/java/openjdk \
    APEXLOAD_JAVA_VUSER_WORK_DIR=/tmp

EXPOSE 8098
# This stock non-privileged image intentionally has no writable cgroup
# delegation. It can serve legacy full_lifecycle requests; persistent phase
# lifecycle capability is advertised only when an operator runs it in a
# separately governed environment with strong process containment.
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/apexload-java-vuser-runner"]
