.PHONY: all build test test-jms-solace-real import-policy-locality performance-smoke performance-evidence clean generator controller apexctl recording-agent collector-agent package-recording-agent desktop desktop-release desktop-api-binaries clients desktop-preflight clients-release java-vuser-runner java-vuser-runner-legacy proto generate lint docker-generator docker-controller docker-browser-generator docker-java-vuser-runner docker-local-up docker-local-down docker-local-logs docker-local-data-up docker-local-data-down docker-local-data-logs docker-local-prometheus-check docker-push docker-push-acr k8s-local-preflight k8s-local-apply k8s-local-status k8s-local-delete k8s-kind-registry-setup k8s-kind-push-images k8s-kind-apply k8s-kind-status k8s-kind-delete k8s-aks-render k8s-aks-apply k8s-aks-status k8s-aks-delete k8s-eks-render k8s-eks-apply k8s-eks-status k8s-eks-delete k8s-onprem-apply k8s-onprem-autoscaling-apply k8s-onprem-status k8s-onprem-delete k8s-smoke-test ha-lab-init ha-lab-build ha-lab-up ha-lab-down ha-lab-status ha-lab-test ha-lab-scenario

VERSION    ?= $(shell ./scripts/resolve-version.sh 2>/dev/null || echo 0.1.0)
COMMIT     ?= $(shell git rev-parse HEAD 2>/dev/null)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
BI := github.com/jasonczech/apexload/pkg/buildinfo
LDFLAGS := -ldflags "-s -w -X $(BI).Version=$(VERSION) -X $(BI).Commit=$(COMMIT) -X $(BI).BuildTime=$(BUILD_TIME)"
GOFLAGS := -trimpath
# Leave discovery to build-desktop-local.sh when Wails is not on PATH; the
# helper also honors custom go env GOBIN/GOPATH installations.
WAILS ?= $(shell command -v wails 2>/dev/null)
WAILS_PLATFORM ?=
AKS_RENDERED_MANIFEST ?= /tmp/apexload-aks.yaml
EKS_RENDERED_MANIFEST ?= /tmp/apexload-eks.yaml

all: build

# Opt-in: `make build WITH_DESKTOP=1` also builds the host-platform desktop app.
# The default build stays pure-Go and zero-dependency.
ifeq ($(WITH_DESKTOP),1)
build: generator collector-agent desktop-api-binaries
else
build: generator controller apexctl recording-agent collector-agent
endif

generator:
	go build $(GOFLAGS) $(LDFLAGS) -o bin/generator ./cmd/generator

.PHONY: controller-analytics
controller-analytics:
	CGO_ENABLED=1 go build $(GOFLAGS) -tags analytics_duckdb $(LDFLAGS) -o bin/controller ./cmd/controller

controller:
	go build $(GOFLAGS) $(LDFLAGS) -o bin/controller ./cmd/controller

apexctl:
	go build $(GOFLAGS) $(LDFLAGS) -o bin/apexctl ./cmd/apexctl

recording-agent:
	go build $(GOFLAGS) $(LDFLAGS) -o bin/apexload-record-agent ./cmd/apexload-record-agent

collector-agent:
	go build $(GOFLAGS) $(LDFLAGS) -o bin/apexload-collector-agent ./cmd/apexload-collector-agent

.PHONY: apexllm-target
apexllm-target:
	go build $(GOFLAGS) $(LDFLAGS) -o bin/apexllm-target ./cmd/apexllm-target

package-recording-agent:
	./scripts/package-recording-agent.sh

desktop:
	VERSION="$(VERSION)" COMMIT="$(COMMIT)" BUILD_TIME="$(BUILD_TIME)" WAILS="$(WAILS)" WAILS_PLATFORM="$(WAILS_PLATFORM)" ./scripts/build-desktop-local.sh

desktop-release: desktop
	VERSION="$(VERSION)" COMMIT="$(COMMIT)" BUILD_TIME="$(BUILD_TIME)" APEXLOAD_DESKTOP_PACKAGE_PLATFORM="$(WAILS_PLATFORM)" ./scripts/package-desktop.sh

# Every binary in this group imports pkg/api, whose embedded static assets are
# replaced by the desktop/Vite build. Keep those Go compilations behind desktop
# as a single recursive make edge so `make -j build WITH_DESKTOP=1` cannot read
# pkg/api/static while Vite is writing it.
desktop-api-binaries: desktop
	$(MAKE) --no-print-directory controller apexctl recording-agent VERSION="$(VERSION)" COMMIT="$(COMMIT)" BUILD_TIME="$(BUILD_TIME)"

# clients builds the controller plus the HOST-platform Wails desktop app in one
# step, sharing VERSION/COMMIT/BUILD_TIME so both binaries carry identical
# buildinfo. Desktop apps CANNOT be cross-compiled to other OSes from a single
# machine (Wails links native webview libraries), so this builds only the
# current host's desktop app. For all-platform signed packages use the CI matrix
# in .github/workflows/desktop.yml.
clients: desktop
	$(MAKE) --no-print-directory controller VERSION="$(VERSION)" COMMIT="$(COMMIT)" BUILD_TIME="$(BUILD_TIME)"
	@echo "Built bin/controller and the host-platform desktop app (desktop/build/bin/)."

# desktop-preflight fails early with actionable guidance when the desktop
# toolchain (wails CLI, node/npm, and on Linux the gtk/webkit2gtk dev headers)
# is missing, instead of surfacing a cryptic wails/npm error.
desktop-preflight:
	WAILS="$(WAILS)" WAILS_PLATFORM="$(WAILS_PLATFORM)" ./scripts/build-desktop-local.sh --check

# clients-release builds the controller plus a packaged host-platform desktop
# app (host platform only; signing/notarization still require the CI secrets).
clients-release: desktop-release
	$(MAKE) --no-print-directory controller VERSION="$(VERSION)" COMMIT="$(COMMIT)" BUILD_TIME="$(BUILD_TIME)"
	@echo "Built bin/controller and a packaged host-platform desktop app (dist/desktop/)."

java-vuser-runner:
	mkdir -p bin/java_vuser
	rm -rf bin/java_vuser/classes bin/java_vuser/apexload-java-vuser-runner.jar
	javac --release 17 -d bin/java_vuser/classes runners/java_vuser/lrapi/lr.java runners/java_vuser/Harness.java runners/java_vuser/apexload/data/*.java runners/java_vuser/apexload/bridge/Native*.java
	jar --create --file bin/java_vuser/apexload-java-vuser-runner.jar --main-class Harness -C bin/java_vuser/classes .
	go build $(GOFLAGS) $(LDFLAGS) -o bin/apexload-java-vuser-runner ./cmd/apexload-java-vuser-runner

# java-vuser-runner-legacy builds the same harness targeted at Java 8 bytecode
# (class file major 52). The standard jar is compiled --release 17, so a Java 8
# JVM cannot load it at all — an operator running APEXLOAD_JAVA_VUSER_ALLOW_LEGACY_JAVA
# against legacy middleware needs this jar, not the default one. It is built
# separately and never replaces the supported artifact.
java-vuser-runner-legacy:
	mkdir -p bin/java_vuser
	rm -rf bin/java_vuser/classes-java8 bin/java_vuser/apexload-java-vuser-runner-java8.jar
	javac --release 8 -nowarn -d bin/java_vuser/classes-java8 runners/java_vuser/lrapi/lr.java runners/java_vuser/Harness.java runners/java_vuser/apexload/data/*.java runners/java_vuser/apexload/bridge/Native*.java
	jar --create --file bin/java_vuser/apexload-java-vuser-runner-java8.jar --main-class Harness -C bin/java_vuser/classes-java8 .
	@echo "Built bin/java_vuser/apexload-java-vuser-runner-java8.jar (Java 8 bytecode)."
	@echo "Point APEXLOAD_JAVA_VUSER_HARNESS_JAR at it and set APEXLOAD_JAVA_VUSER_ALLOW_LEGACY_JAVA=true."

# Experimental slot artifacts are separate from the dedicated harness. Building
# these does not advertise pooled execution or change the default runner path.
.PHONY: java-vuser-slot-runtime
java-vuser-slot-runtime:
	mkdir -p bin/java_vuser/slot-api bin/java_vuser/slot-shim
	javac --release 8 -d bin/java_vuser/slot-api runners/java_vuser/apexload/bridge/SlotRuntime.java runners/java_vuser/apexload/host/SlotLoader.java runners/java_vuser/apexload/host/SlotWorker.java runners/java_vuser/apexload/host/PooledHost.java runners/java_vuser/apexload/host/PooledWire.java runners/java_vuser/apexload/host/PooledMain.java runners/java_vuser/apexload/host/GCPauses.java runners/java_vuser/apexload/data/*.java runners/java_vuser/apexload/bridge/Native*.java
	javac --release 8 -cp bin/java_vuser/slot-api -d bin/java_vuser/slot-shim runners/java_vuser/lrapi/lr.java runners/java_vuser/lrapi/SlotBridge.java
	jar --create --file bin/java_vuser/apexload-slot-api.jar -C bin/java_vuser/slot-api .
	jar --create --file bin/java_vuser/apexload-slot-shim.jar -C bin/java_vuser/slot-shim .

test:
	go test -race -count=1 github.com/mxschmitt/playwright-go -run '^TestAPEX(OwnedHAR|LoadState|RequestTiming|NavigationCommit)'
	go test -race -count=1 -timeout=20m ./...

test-jms-solace-real:
	go test -tags jms_solace_real ./pkg/protocol/jms

import-policy-locality:
	bash scripts/check-import-policy-locality.sh
	bash scripts/check-import-policy-locality-selftest.sh

# Safe local diagnostic: writes JSON to stdout and never creates an artifact.
performance-smoke:
	go run ./cmd/apexbench -profile smoke

# Publishable component artifact plumbing. Both paths must be explicit and the
# runner refuses to replace either existing file.
performance-evidence:
	test -n "$(PERF_JSON)" || (echo "PERF_JSON is required" && exit 1)
	test -n "$(PERF_MD)" || (echo "PERF_MD is required" && exit 1)
	./scripts/run-performance-evidence.sh "$(PERF_JSON)" "$(PERF_MD)"

test-cover:
	go test -race -timeout=20m -coverprofile=coverage.out ./...
	go tool cover -html=coverage.out -o coverage.html

lint:
	golangci-lint run ./...

proto:
	protoc --go_out=. --go_opt=paths=source_relative --go-grpc_out=. --go-grpc_opt=paths=source_relative api/proto/generator.proto

# Regenerate committed artifacts: DSL schema/reference (pkg/dsl) and the
# OpenAPI/Swagger spec (docs/swagger.yaml from the controller routing layer).
# Freshness is test-enforced (pkg/dsl/schemagen, pkg/api TestSwaggerYAMLIsFresh).
generate:
	go generate ./...

clean:
	rm -rf bin/ coverage.out coverage.html

# Optional Artifactory / private-mirror build settings (see deployments/ARTIFACTORY_BUILDS.md).
# Each is the variable APEXLOAD_BUILD_<name>, on the command line or exported.
# make does not read the .env file that docker compose reads.
# The bare names are not read: a shell that exports GOPROXY or
# NPM_CONFIG_REGISTRY for other work must not change what an image is built from.
comma := ,
squote := '
MIRROR_BUILD_ARGS := BASE_REGISTRY GOPROXY GOSUMDB NPM_CONFIG_REGISTRY APK_MIRROR APT_MIRROR APT_SECURITY_MIRROR PLAYWRIGHT_DOWNLOAD_HOST JFROG_USER JFROG_LOGIN_HOSTS
shell_quote = '$(subst $(squote),'\'',$(1))'
ifneq ($(filter docker-%,$(MAKECMDGOALS)),)
$(foreach name,$(MIRROR_BUILD_ARGS) JFROG_TOKEN_FILE,$(if $(filter command,$(origin $(name))),$(error $(name)= is not an image build setting; use APEXLOAD_BUILD_$(name)=)))
endif
DOCKER_MIRROR_ARGS = \
	$(foreach name,$(MIRROR_BUILD_ARGS),$(if $(APEXLOAD_BUILD_$(name)),--build-arg $(call shell_quote,$(name)=$(APEXLOAD_BUILD_$(name))))) \
	$(if $(APEXLOAD_BUILD_JFROG_TOKEN_FILE),--secret $(call shell_quote,id=jfrog_token$(comma)src=$(APEXLOAD_BUILD_JFROG_TOKEN_FILE))) \
	$(if $(APEXLOAD_BUILD_ARTIFACTORY_CA_FILE),--secret $(call shell_quote,id=artifactory_ca$(comma)src=$(APEXLOAD_BUILD_ARTIFACTORY_CA_FILE)))
# A development version carries semver build metadata ("+commit"), which an image
# tag cannot contain.
IMAGE_TAG = $(subst +,-,$(VERSION))
IMAGE_BUILD_ARGS = $(DOCKER_MIRROR_ARGS) --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_TIME=$(BUILD_TIME)

docker-generator:
	docker build $(IMAGE_BUILD_ARGS) --build-arg BINARY=generator -t apexload-generator:$(IMAGE_TAG) -f Dockerfile .

docker-controller:
	docker build $(IMAGE_BUILD_ARGS) --build-arg BINARY=controller -t apexload-controller:$(IMAGE_TAG) -f Dockerfile.controller .

docker-browser-generator:
	docker build $(IMAGE_BUILD_ARGS) -t apexload-browser-generator:$(IMAGE_TAG) -f Dockerfile.browser-generator .

docker-java-vuser-runner:
	docker build $(IMAGE_BUILD_ARGS) -t apexload-java-vuser-runner:$(IMAGE_TAG) -f runners/java_vuser/Dockerfile .

# compose.mirror.yaml joins only when a mirror setting is given. Naming files
# turns off Compose's own lookup of an override file, so that is named too.
MIRROR_COMPOSE = $(if $(strip $(DOCKER_MIRROR_ARGS)),-f compose.mirror.yaml)
COMPOSE_OVERRIDE = $(firstword $(wildcard compose.override.yml compose.override.yaml docker-compose.override.yml docker-compose.override.yaml))

docker-local-up:
	docker compose $(if $(MIRROR_COMPOSE),-f compose.yaml $(MIRROR_COMPOSE) $(addprefix -f ,$(COMPOSE_OVERRIDE)) )up --build -d

docker-local-down:
	docker compose down

docker-local-logs:
	docker compose logs -f controller prometheus

docker-local-data-up:
	docker compose -f compose.yaml $(if $(MIRROR_COMPOSE),$(MIRROR_COMPOSE) )-f deployments/docker/compose.data-platform.yaml up --build -d

docker-local-data-down:
	docker compose -f compose.yaml -f deployments/docker/compose.data-platform.yaml down

docker-local-data-logs:
	docker compose -f compose.yaml -f deployments/docker/compose.data-platform.yaml logs -f controller postgres redis prometheus

docker-local-prometheus-check:
	docker run --rm --entrypoint promtool -v "$(CURDIR)/deployments/docker/prometheus/prometheus.yml:/etc/prometheus/prometheus.yml:ro" prom/prometheus:v3.12.0 check config /etc/prometheus/prometheus.yml

# Build and push both images to any registry. Usage:
#   make docker-push REGISTRY=registry.example.internal/apexload
# For production supply-chain controls (SBOM, scan, portable signatures), use
# .github/workflows/release.yml and .github/workflows/publish-onprem.yml.
docker-push: docker-controller docker-generator
	test -n "$(REGISTRY)" || (echo "REGISTRY is required, e.g. make docker-push REGISTRY=registry.example.internal/apexload" && exit 1)
	docker tag apexload-controller:$(IMAGE_TAG) $(REGISTRY)/apexload-controller:$(IMAGE_TAG)
	docker tag apexload-generator:$(IMAGE_TAG) $(REGISTRY)/apexload-generator:$(IMAGE_TAG)
	docker push $(REGISTRY)/apexload-controller:$(IMAGE_TAG)
	docker push $(REGISTRY)/apexload-generator:$(IMAGE_TAG)

k8s-onprem-apply:
	kubectl apply -k deployments/k8s/onprem

k8s-onprem-autoscaling-apply:
	kubectl apply -k deployments/k8s/onprem-autoscaling

k8s-onprem-status:
	kubectl -n apexload get pods,svc,ingress,networkpolicy

k8s-onprem-delete:
	kubectl delete -k deployments/k8s/onprem --ignore-not-found=true

# Build the AKS images here with BuildKit and push them to ACR. Usage:
#   make docker-push-acr ACR_NAME=myregistry
# `az acr build` cannot build these Dockerfiles: it does not use BuildKit and
# rejects RUN --mount. A registry without public access works when this machine
# is inside its network. The login comes first, so a missing permission shows
# before the long builds. AKS node pools and release images are linux/amd64.
# az stores the login under the lower-case server name.
ACR_LOGIN_SERVER ?= $(shell printf %s $(call shell_quote,$(ACR_NAME)) | tr A-Z a-z).azurecr.io
ACR_PLATFORM ?= linux/amd64
docker-push-acr:
	@test -n "$(ACR_NAME)" || { echo "ACR_NAME is required, e.g. make docker-push-acr ACR_NAME=myregistry" >&2; exit 1; }
	@command -v docker >/dev/null || { echo "docker is required: this target builds the images on this machine" >&2; exit 1; }
	@docker buildx version >/dev/null 2>&1 || { echo "docker buildx is required: the Dockerfiles use BuildKit RUN --mount" >&2; exit 1; }
	@command -v az >/dev/null || { echo "the Azure CLI (az) is required to log in to $(ACR_NAME)" >&2; exit 1; }
	az acr login --name $(ACR_NAME)
	docker buildx build --platform $(ACR_PLATFORM) --load $(IMAGE_BUILD_ARGS) --build-arg BINARY=controller -t $(ACR_LOGIN_SERVER)/apexload-controller:$(IMAGE_TAG) -f Dockerfile.controller .
	docker buildx build --platform $(ACR_PLATFORM) --load $(IMAGE_BUILD_ARGS) --build-arg BINARY=generator -t $(ACR_LOGIN_SERVER)/apexload-generator:$(IMAGE_TAG) -f Dockerfile .
	docker push $(ACR_LOGIN_SERVER)/apexload-controller:$(IMAGE_TAG)
	docker push $(ACR_LOGIN_SERVER)/apexload-generator:$(IMAGE_TAG)

k8s-aks-render:
	./scripts/render-aks-manifests.sh --output "$(AKS_RENDERED_MANIFEST)" --image-tag "$(IMAGE_TAG)"

k8s-aks-apply: k8s-aks-render
	kubectl apply -f "$(AKS_RENDERED_MANIFEST)"

k8s-aks-status:
	kubectl -n apexload get pods,svc,ingress,scaledobject

k8s-aks-delete:
	kubectl delete -k deployments/k8s/aks --ignore-not-found=true

k8s-eks-render:
	./scripts/render-eks-manifests.sh --output "$(EKS_RENDERED_MANIFEST)" --image-tag "$(IMAGE_TAG)"

k8s-eks-apply: k8s-eks-render
	kubectl apply -f "$(EKS_RENDERED_MANIFEST)"

k8s-eks-status:
	kubectl -n apexload get pods,svc,ingress,scaledobject

k8s-eks-delete:
	kubectl delete -k deployments/k8s/eks --ignore-not-found=true

k8s-local-preflight:
	./deployments/k8s/local/preflight.sh

k8s-local-apply: k8s-local-preflight
	kubectl apply -k deployments/k8s/local

k8s-local-status:
	kubectl -n apexload-local get pods,svc,pvc

k8s-local-delete:
	kubectl delete -k deployments/k8s/local --ignore-not-found=true

k8s-kind-registry-setup:
	./deployments/k8s/local-kind/ensure-registry.sh

k8s-kind-push-images:
	./deployments/k8s/local-kind/push-images.sh

k8s-kind-apply: k8s-kind-registry-setup k8s-kind-push-images
	kubectl apply -k deployments/k8s/local-kind

k8s-kind-status:
	kubectl -n apexload-local get pods,svc,pvc

k8s-kind-delete:
	kubectl delete -k deployments/k8s/local-kind --ignore-not-found=true

k8s-smoke-test:
	./deployments/k8s/smoke-test.sh

# Experimental dedicated execution-pod supervisor; production construction is
# restricted to Linux PID 1. Local builds do not qualify container containment.
.PHONY: java-host-supervisor
java-host-supervisor:
	mkdir -p bin
	go build $(GOFLAGS) $(LDFLAGS) -o bin/apexload-java-host-supervisor ./cmd/apexload-java-host-supervisor

.PHONY: java-host-broker
java-host-broker:
	mkdir -p bin
	go build $(GOFLAGS) $(LDFLAGS) -o bin/apexload-java-host-broker ./cmd/apexload-java-host-broker

.PHONY: java-host-facade
java-host-facade:
	@mkdir -p bin
	go build $(GOFLAGS) $(LDFLAGS) -o bin/apexload-java-host-facade ./cmd/apexload-java-host-facade

.PHONY: monitor-java-helper test-monitor-java
monitor-java-helper:
	./runners/monitor-java/build.sh

test-monitor-java:
	python3 runners/monitor-java/test_helper.py

.PHONY: ci-local ci-local-full ci-local-postgres install-git-hooks uninstall-git-hooks
ci-local:
	./scripts/ci-local.sh

ci-local-full:
	./scripts/ci-local.sh --full

ci-local-postgres:
	./scripts/ci-local.sh --postgres

install-git-hooks:
	chmod +x scripts/ci-local.sh scripts/git-hooks/pre-push
	git config core.hooksPath scripts/git-hooks
	@echo "Installed git hooks from scripts/git-hooks (pre-push runs ./scripts/ci-local.sh; set APEXLOAD_SKIP_PRE_PUSH=1 to bypass)."

uninstall-git-hooks:
	git config --unset core.hooksPath || true
	@echo "Removed custom core.hooksPath."

# Docker HA lab for leadership and failover audits (deployments/docker/ha-lab/README.md).
# It uses its own compose project (apexload-halab), networks, volumes and host ports.
ha-lab-init:
	python3 scripts/ha-lab/lab.py init

ha-lab-build: ha-lab-init
	python3 scripts/ha-lab/lab.py build

ha-lab-up:
	python3 scripts/ha-lab/lab.py up

ha-lab-down:
	python3 scripts/ha-lab/lab.py down

ha-lab-status:
	python3 scripts/ha-lab/lab.py status

ha-lab-test:
	python3 -m unittest discover -s scripts/ha-lab -p 'test_*.py'

# Usage: make ha-lab-scenario SCENARIO=B3 [ARGS="--policy continue --reps 3"]
ha-lab-scenario:
	test -n "$(SCENARIO)" || (echo "SCENARIO is required, e.g. make ha-lab-scenario SCENARIO=B3" && exit 1)
	scripts/ha-lab/run-scenario.sh $(SCENARIO) $(ARGS)
