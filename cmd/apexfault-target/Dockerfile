# This standard-library-only command does not need the dashboard or application dependencies.
FROM golang:1.26.12-alpine3.24@sha256:331a6c8bb44067c328e5bf9b1dece056b1583432ece8f14fd160166c12fc98ef AS builder
WORKDIR /src
COPY cmd/apexfault-target/*.go ./
RUN CGO_ENABLED=0 GO111MODULE=off go build -trimpath -ldflags='-s -w' -o /apexfault-target .

FROM scratch
COPY --from=builder /apexfault-target /apexfault-target
USER 65532:65532
EXPOSE 8090
ENTRYPOINT ["/apexfault-target"]
