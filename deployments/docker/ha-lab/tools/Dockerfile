# One-shot helper image for the HA lab: link probes, tc netem and psql.
# Same Alpine digest as the repository's runtime images.
FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
RUN apk add --no-cache iproute2 postgresql16-client redis curl netcat-openbsd coreutils
ENTRYPOINT []
CMD ["sh"]
