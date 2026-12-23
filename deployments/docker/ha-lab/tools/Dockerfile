# One-shot helper image for the HA lab: link probes, tc netem and psql.
# Same Alpine digest as the repository's runtime images. scripts/ha-lab/lab.py
# passes scripts/docker as the named build context "mirror".
ARG BASE_REGISTRY=docker.io
FROM ${BASE_REGISTRY}/alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
ARG APK_MIRROR=""
ARG JFROG_USER=token
ARG JFROG_LOGIN_HOSTS=""
RUN --mount=type=bind,from=mirror,target=/run/apexload-build,ro \
	--mount=type=secret,id=jfrog_token \
	--mount=type=secret,id=artifactory_ca \
	sh /run/apexload-build/mirror.sh apk add --no-cache iproute2 postgresql16-client redis curl netcat-openbsd coreutils
ENTRYPOINT []
CMD ["sh"]
