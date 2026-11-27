# One-shot helper image for the HA lab: link probes, tc netem and psql.
# Same Alpine digest as the repository's runtime images.
FROM alpine:3.24@sha256:294b683cb724975bec92580e1e685676bd4b50bda910ddb8c51d4cabeaec77e6
RUN apk add --no-cache iproute2 postgresql16-client redis curl netcat-openbsd coreutils
ENTRYPOINT []
CMD ["sh"]
