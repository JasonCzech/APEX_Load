#!/bin/sh
# Runs one package-manager command of an image build, honoring the optional
# mirror build args and BuildKit secrets (deployments/ARTIFACTORY_BUILDS.md).
#
#   mirror.sh npm|go|apk|apt-get <args...>    run that tool
#   mirror.sh playwright <command...>         run a Playwright browser install,
#                                             which also calls apt-get itself
#
# Dockerfiles bind-mount this directory for the RUN step, so it never becomes
# part of an image. Everything written here goes to one temporary directory
# that is removed on exit: the image keeps its stock package sources and never
# contains the token, the private CA or a mirror address.
#
# Secrets (both optional; an empty file counts as absent):
#   jfrog_token      token for the mirrors
#   artifactory_ca   PEM bundle trusted in addition to the public roots
# Must run under both busybox ash and dash, before any package is installed.
set -eu

here="$(dirname "$0")"
token_secret=/run/secrets/jfrog_token
ca_secret=/run/secrets/artifactory_ca
system_roots=/etc/ssl/certs/ca-certificates.crt
# Debian slim images ship no roots; their first apt step mounts these from the
# builder stage.
bootstrap_roots=/tmp/bootstrap-ca.crt

die() {
	echo "$*" >&2
	exit 2
}

# _apt, the unprivileged user apt downloads as, must be able to enter this.
work="$(mktemp -d /tmp/apexload-mirror.XXXXXX)"
trap 'rm -rf "${work}"' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
chmod 755 "${work}"

# --- Private CA -------------------------------------------------------------

ca_bundle=""
setup_ca() {
	[ -s "${ca_secret}" ] || return 0
	grep -q -e '-----BEGIN CERTIFICATE-----' "${ca_secret}" ||
		die "artifactory_ca must be a PEM certificate bundle"
	if grep -q -e 'PRIVATE KEY-----' "${ca_secret}"; then
		die "artifactory_ca must not contain a private key"
	fi
	ca_bundle="${work}/ca-bundle.crt"
	# Added to the public roots, not instead of them: a build may use a
	# private mirror for one ecosystem and the public default for another.
	for roots in "${system_roots}" "${bootstrap_roots}"; do
		if [ -s "${roots}" ]; then
			cat "${roots}" >"${ca_bundle}"
			echo >>"${ca_bundle}"
			break
		fi
	done
	cat "${ca_secret}" >>"${ca_bundle}"
	chmod 644 "${ca_bundle}"
	# Go and OpenSSL; apk's libfetch; curl; Node (npm and Playwright).
	export SSL_CERT_FILE="${ca_bundle}"
	export SSL_CA_CERT_FILE="${ca_bundle}"
	export CURL_CA_BUNDLE="${ca_bundle}"
	export NODE_EXTRA_CA_CERTS="${ca_bundle}"
}

# --- URLs -------------------------------------------------------------------

# trim_slashes URL prints URL without trailing slashes, so that joining a path
# to it never yields a double slash.
trim_slashes() {
	trimmed="$1"
	while :; do
		case "${trimmed}" in
			*/) trimmed="${trimmed%/}" ;;
			*) break ;;
		esac
	done
	printf '%s' "${trimmed}"
}

# split_url NAME URL validates URL and sets url_scheme, url_host (no port) and
# url_authority (host[:port]), lower-cased and without a trailing host dot, for
# comparisons. typed_host and typed_authority keep the spelling of the URL.
split_url() {
	case "$2" in
		*[[:space:]]*) die "$1 must not contain whitespace" ;;
		*://*) ;;
		*) die "$1 must use http:// or https://" ;;
	esac
	url_scheme="$(printf '%s' "${2%%://*}" | tr '[:upper:]' '[:lower:]')"
	case "${url_scheme}" in
		http | https) ;;
		*) die "$1 must use http:// or https://" ;;
	esac
	url_authority="${2#*://}"
	url_authority="${url_authority%%[/?#]*}"
	[ -n "${url_authority}" ] || die "$1 must include a non-empty host"
	case "${url_authority}" in
		*@*) die "$1 must not contain embedded credentials; use --secret id=jfrog_token" ;;
		*\\*) die "$1 must not contain backslashes" ;;
	esac
	typed_authority="${url_authority}"
	case "${typed_authority}" in
		\[*) typed_host="${typed_authority%%\]*}]" ;;
		*) typed_host="${typed_authority%%:*}" ;;
	esac
	split_authority "${url_authority}"
	[ -n "${url_host}" ] || die "$1 must include a non-empty host"
}

split_authority() {
	url_authority="$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]')"
	case "${url_authority}" in
		\[*\]*)
			url_host="${url_authority%%\]*}]"
			url_port="${url_authority#*\]}"
			[ "${url_host}" != "[]" ] || url_host=""
			;;
		*:*)
			url_host="${url_authority%%:*}"
			url_port=":${url_authority#*:}"
			;;
		*)
			url_host="${url_authority}"
			url_port=""
			;;
	esac
	while :; do
		case "${url_host}" in
			*.) url_host="${url_host%.}" ;;
			*) break ;;
		esac
	done
	url_authority="${url_host}${url_port}"
}

# replace_prefixes FILE OLD NEW [OLD NEW...] prints FILE with every OLD URL
# replaced, in one literal pass, so a mirror URL that itself contains an
# upstream URL is not rewritten again. The longest OLD wins at a position.
replace_prefixes() {
	file="$1"
	shift
	pairs=""
	for item in "$@"; do pairs="${pairs}${item} "; done
	PAIRS="${pairs}" awk '
		BEGIN { n = split(ENVIRON["PAIRS"], pair, " ") }
		{
			s = $0
			out = ""
			while (length(s) > 0) {
				best = 0
				for (i = 1; i < n; i += 2) {
					pos = index(s, pair[i])
					if (pos > 0 && (best == 0 || pos < at || (pos == at && length(pair[i]) > length(pair[best])))) {
						best = i
						at = pos
					}
				}
				if (best == 0) break
				out = out substr(s, 1, at - 1) pair[best + 1]
				s = substr(s, at + length(pair[best]))
			}
			print out s
		}' "${file}"
}

# --- Token ------------------------------------------------------------------

is_public_host() {
	case "$1" in
		registry.npmjs.org | registry.yarnpkg.com | \
			proxy.golang.org | sum.golang.org | \
			dl-cdn.alpinelinux.org | deb.debian.org | security.debian.org | \
			cdn.playwright.dev | playwright.download.prss.microsoft.com) return 0 ;;
	esac
	return 1
}

token=""
login_hosts=" "
load_token() {
	if [ -s "${token_secret}" ]; then
		cr="$(printf '\r')"
		token="$(cat "${token_secret}")"
		while :; do
			case "${token}" in
				*"${cr}") token="${token%"${cr}"}" ;;
				*) break ;;
			esac
		done
	fi
	[ -n "${JFROG_LOGIN_HOSTS:-}" ] || return 0
	case "${JFROG_LOGIN_HOSTS}" in
		*[!]A-Za-z0-9.,:_[-]*) die "JFROG_LOGIN_HOSTS must be a comma-separated list of host or host:port (no scheme, path or wildcard)" ;;
	esac
	old_ifs="${IFS}"
	IFS=,
	set -f
	for entry in ${JFROG_LOGIN_HOSTS}; do
		[ -n "${entry}" ] || continue
		split_authority "${entry}"
		if is_public_host "${url_host}"; then
			die "JFROG_LOGIN_HOSTS must not name the public host ${url_host}"
		fi
		login_hosts="${login_hosts}${url_authority} "
	done
	set +f
	IFS="${old_ifs}"
	[ "${login_hosts}" != " " ] || die "JFROG_LOGIN_HOSTS names no host"
}

# token_applies NAME succeeds when the token may go to the URL last split. An
# entry without a port in JFROG_LOGIN_HOSTS allows every port of that host.
token_applies() {
	[ -n "${token}" ] || return 1
	if is_public_host "${url_host}"; then return 1; fi
	if [ -n "${JFROG_LOGIN_HOSTS:-}" ]; then
		case "${login_hosts}" in
			*" ${url_authority} "* | *" ${url_host} "*) ;;
			*)
				echo "note: $1 host ${url_authority} is not in JFROG_LOGIN_HOSTS; the token is not sent to it" >&2
				return 1
				;;
		esac
	fi
	[ "${url_scheme}" = https ] || die "authenticated $1 must use https://"
	case "${token}" in
		*[[:space:]]*) die "jfrog_token must not contain whitespace" ;;
	esac
}

# announce HOST names each host that receives the token, once.
announced=" "
announce() {
	case "${announced}" in
		*" $1 "*) return 0 ;;
	esac
	announced="${announced}$1 "
	hint=""
	[ -n "${JFROG_LOGIN_HOSTS:-}" ] || hint=" (set JFROG_LOGIN_HOSTS to restrict it)"
	echo "note: sending the token to $1${hint}" >&2
}

# add_netrc FILE MACHINE TYPED appends one login for the machine, and one for
# its spelling in the URL: Go compares the two as exact strings.
add_netrc() {
	[ -n "${JFROG_USER:-}" ] || die "JFROG_USER must not be empty"
	case "${JFROG_USER}" in
		*[[:space:]]*) die "JFROG_USER must not contain whitespace" ;;
	esac
	if [ ! -e "$1" ]; then
		: >"$1"
		chmod 600 "$1"
	fi
	for machine in "$2" "$3"; do
		if ! grep -q -F -e "machine ${machine} login " "$1"; then
			printf 'machine %s login %s password %s\n' "${machine}" "${JFROG_USER}" "${token}" >>"$1"
		fi
	done
	announce "$2"
}

# --- Tools ------------------------------------------------------------------

run_npm() {
	parsed="$(node "${here}/parse-url.cjs" NPM_CONFIG_REGISTRY)"
	{
		read -r url_scheme
		read -r url_host
		read -r url_authority
		read -r registry_scope
		read -r registry
	} <<-EOF
		${parsed}
	EOF
	export NPM_CONFIG_REGISTRY="${registry}"
	if token_applies NPM_CONFIG_REGISTRY; then
		: >"${work}/npmrc"
		chmod 600 "${work}/npmrc"
		printf '//%s:_authToken=%s\n' "${registry_scope}" "${token}" >"${work}/npmrc"
		export NPM_CONFIG_USERCONFIG="${work}/npmrc"
		announce "${url_authority}"
	fi
	npm "$@"
}

run_go() {
	case "${GOPROXY:-}" in
		*[[:space:]]*) die "GOPROXY must not contain whitespace" ;;
	esac
	case "${GOSUMDB:-}" in
		*@*) die "GOSUMDB must not contain embedded credentials" ;;
	esac
	first=""
	proxies="$(printf '%s' "${GOPROXY:-}" | sed -e 's#//*\([,|]\)#\1#g' -e 's#//*$##')"
	old_ifs="${IFS}"
	IFS=',|'
	set -f
	for entry in ${GOPROXY:-}; do
		case "${entry}" in
			[Hh][Tt][Tt][Pp]://* | [Hh][Tt][Tt][Pp][Ss]://*) ;;
			*) continue ;; # direct, off, file://
		esac
		split_url GOPROXY "${entry}"
		token_applies GOPROXY || continue
		# Without an allow-list only the first private proxy is taken to be
		# the mirror; later entries are fallbacks that may belong to others.
		if [ -z "${JFROG_LOGIN_HOSTS:-}" ]; then
			first="${first:-${url_authority}}"
			if [ "${url_authority}" != "${first}" ]; then
				echo "note: the token is not sent to the GOPROXY fallback ${url_authority}; name it in JFROG_LOGIN_HOSTS to allow it" >&2
				continue
			fi
		fi
		add_netrc "${work}/netrc" "${url_authority}" "${typed_authority}"
	done
	set +f
	IFS="${old_ifs}"
	if [ -s "${work}/netrc" ]; then export NETRC="${work}/netrc"; fi
	export GOPROXY="${proxies}"
	go "$@"
}

run_apk() {
	if [ -z "${APK_MIRROR:-}" ]; then
		apk "$@"
		return
	fi
	mirror="$(trim_slashes "${APK_MIRROR}")"
	split_url APK_MIRROR "${mirror}"
	if token_applies APK_MIRROR; then
		# apk matches netrc machines by host name, never with a port.
		add_netrc "${work}/netrc" "${url_host}" "${typed_host}"
		export NETRC="${work}/netrc"
	fi
	replace_prefixes /etc/apk/repositories \
		https://dl-cdn.alpinelinux.org/alpine "${mirror}" \
		http://dl-cdn.alpinelinux.org/alpine "${mirror}" >"${work}/repositories"
	apk --repositories-file "${work}/repositories" "$@"
}

# setup_apt points apt at a configuration in the temporary directory through
# APT_CONFIG, which also reaches the apt-get that Playwright runs. /etc/apt is
# only read.
setup_apt() {
	apt_conf="${work}/apt.conf"
	if [ -z "${APT_MIRROR:-}" ] && [ -n "${APT_SECURITY_MIRROR:-}" ]; then
		die "APT_SECURITY_MIRROR requires APT_MIRROR to be set"
	fi
	if [ -n "${ca_bundle}" ]; then
		echo "Acquire::https::CaInfo \"${ca_bundle}\";" >>"${apt_conf}"
	elif [ ! -s "${system_roots}" ] && [ -s "${bootstrap_roots}" ]; then
		echo "Acquire::https::CaInfo \"${bootstrap_roots}\";" >>"${apt_conf}"
	fi
	if [ -n "${APT_MIRROR:-}" ]; then
		mirror="$(trim_slashes "${APT_MIRROR}")"
		security="${APT_SECURITY_MIRROR:-${mirror}-security}"
		security="$(trim_slashes "${security}")"
		mkdir "${work}/sources.list.d" "${work}/auth.conf.d"
		for url in "${mirror}" "${security}"; do
			split_url APT_MIRROR/APT_SECURITY_MIRROR "${url}"
			if token_applies APT_MIRROR/APT_SECURITY_MIRROR; then
				add_netrc "${work}/auth.conf.d/jfrog.conf" "${url_authority}" "${typed_authority}"
			fi
		done
		: >"${work}/sources.list"
		for source in /etc/apt/sources.list /etc/apt/sources.list.d/*.list /etc/apt/sources.list.d/*.sources; do
			[ -f "${source}" ] || continue
			replace_prefixes "${source}" \
				https://deb.debian.org/debian-security "${security}" \
				http://deb.debian.org/debian-security "${security}" \
				https://deb.debian.org/debian "${mirror}" \
				http://deb.debian.org/debian "${mirror}" >"${work}/${source#/etc/apt/}"
		done
		cat >>"${apt_conf}" <<-EOF
			Dir::Etc::sourcelist "${work}/sources.list";
			Dir::Etc::sourceparts "${work}/sources.list.d";
			Dir::Etc::netrcparts "${work}/auth.conf.d";
		EOF
	fi
	if [ -s "${apt_conf}" ]; then export APT_CONFIG="${apt_conf}"; fi
}

[ "$#" -ge 2 ] || die "usage: mirror.sh npm|go|apk|apt-get|playwright <args...>"
tool="$1"
shift
setup_ca
load_token
case "${tool}" in
	npm) run_npm "$@" ;;
	go) run_go "$@" ;;
	apk) run_apk "$@" ;;
	apt-get)
		setup_apt
		apt-get "$@"
		;;
	playwright)
		if [ -n "${PLAYWRIGHT_DOWNLOAD_HOST:-}" ]; then
			node "${here}/parse-url.cjs" PLAYWRIGHT_DOWNLOAD_HOST >/dev/null
			PLAYWRIGHT_DOWNLOAD_HOST="$(trim_slashes "${PLAYWRIGHT_DOWNLOAD_HOST}")"
			export PLAYWRIGHT_DOWNLOAD_HOST
		fi
		setup_apt
		"$@"
		;;
	*) die "mirror.sh: unknown tool ${tool}" ;;
esac
