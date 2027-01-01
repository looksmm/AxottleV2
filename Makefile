# The main module pins Web, SDK, Engine and Agent together.
export GOWORK := off
GO_BUILD = go build -mod=readonly -trimpath -buildvcs=false
VERSION_PKG = github.com/looksmm/AxottleV2-sdk/version
FLOW_PKG = github.com/looksmm/AxottleV2/internal/flowtools
PAIRED_AGENT = -X $(FLOW_PKG).agentBuild=229 -X $(FLOW_PKG).agentCommit=391911a7c1b0d347cc82393686d273e30e1d4171
RELEASE_AGENT = -X $(FLOW_PKG).agentBuild=243 -X $(FLOW_PKG).agentCommit=ff83e4d9b9e336c95eadafbe1f2b425975d350e5
EMBEDDED = -X $(VERSION_PKG).EngineBase=v2.0.5 -X $(VERSION_PKG).EngineRequired=embedded
BUILD_AGENT = python3 -I scripts/open-core/package_agent.py build
ENGINE = github.com/looksmm/AxottleV2-engine

.PHONY: build web test integration check check-xray browser linux linux-amd64 linux-arm64 package-dev verify-dev package-release migrate-1.9.5-amd64

build: web
	$(GO_BUILD) -ldflags="$(EMBEDDED)" -o axottle ./cmd/axottle-core
	$(GO_BUILD) -o bin/axottle-engine $(ENGINE)/cmd/axottle-engine
	$(BUILD_AGENT) bin/axottle-agent "" ""

web:
	python3 scripts/open-core/build-ui.py

test: web
	python3 -m unittest discover -s scripts/open-core -p test_web_source.py
	python3 -B -m unittest discover -s scripts/open-core -p 'test_*_kit.py'
	python3 -I scripts/open-core/test_rehearsal.py
	python3 -I scripts/open-core/test_release_host.py
	python3 -I scripts/open-core/test_ledger_totals.py
	python3 -I scripts/open-core/test_check_xray.py
	python3 -m unittest discover -s packaging/security -p test_install_local.py
	python3 -B -m unittest discover -s packaging/subscription-pages -p 'test_*.py'
	node --test packaging/subscription-pages/partner-edge/health.test.cjs
	node --test internal/statuspage/admin.test.cjs internal/subpage/admin.test.cjs internal/subpage/horizon/web/account.test.cjs
	node --test scripts/browser/action-layout.test.cjs internal/flowtools/*_test.cjs
	npm --prefix web/admin test
	go test -mod=readonly ./... $(ENGINE)/...
	go -C cmd/axottle-reality-probe test -mod=readonly ./...
	go test -mod=readonly -race $(ENGINE)/runtime/auth $(ENGINE)/runtime/authhttp $(ENGINE)/runtime/coreapi ./internal/core ./internal/coreapi ./internal/coreui ./internal/hostsecurity ./internal/paneltraffic ./internal/staticui

integration:
	go run -mod=readonly ./scripts/open-core/integration

# Deliberately opt-in. The ordinary source build must not fetch extra kernels.
check-xray:
	test -n "$(XRAY_LAB_DIR)"
	python3 -I scripts/open-core/check_xray.py "$(XRAY_LAB_DIR)" $(if $(XRAY_SUMS),--checksums "$(XRAY_SUMS)")

browser: web
	npm --prefix scripts/browser ci --ignore-scripts --no-fund --no-audit
	scripts/browser/node_modules/.bin/playwright install --only-shell chromium
	AXOTTLE_PANEL_FIXTURE=embedded go test -mod=readonly -count=1 -run '^TestPanelBrowser$$' -v ./internal/core

check: test build
	go mod verify
	go vet -mod=readonly ./...
	./axottle version
	./bin/axottle-engine version
	./bin/axottle-agent version

linux: linux-amd64 linux-arm64

package-dev: linux
	python3 scripts/open-core/package_dev.py

# Run only on a clean build. Test keys never become release identities.
verify-dev: package-dev
	AXOTTLE_TEST_RELEASE_COMMIT="$$(git rev-parse --verify HEAD)" python3 -I scripts/open-core/test_release_bundle.py

# Public packages are always rebuilt in isolation from bin/dev. Signing is a
# separate offline operation. Never provide a signing key to a build job.
package-release: web
	python3 -I scripts/open-core/package_release.py

# Preserve the signed Agent paired with the former 1.9.5 Core. This only
# builds a standalone migration binary. The panel stays on the dev channel.
migrate-1.9.5-amd64: web
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO_BUILD) -ldflags="-s -w $(EMBEDDED) $(PAIRED_AGENT)" \
		-o bin/migration-1.9.5/linux-amd64/axottle ./cmd/axottle-core

# Internal target. The Python packager has already validated the version and revision.
.PHONY: release-binaries
release-binaries:
	test -n "$(RELEASE_OUT)" && test -n "$(RELEASE_VERSION)" && test -n "$(RELEASE_COMMIT)" && test -n "$(RELEASE_BUILD)"
	CGO_ENABLED=0 GOOS=linux GOARCH=$(RELEASE_ARCH) $(GO_BUILD) -ldflags="$(STAMP) $(EMBEDDED) $(RELEASE_AGENT) -X $(FLOW_PKG).Build=$(RELEASE_BUILD) -X $(FLOW_PKG).distribution=archive-v1" -o "$(RELEASE_OUT)/axottle" ./cmd/axottle-core
	$(BUILD_AGENT) "$(RELEASE_OUT)/axottle-agent" "$(STAMP)" "$(RELEASE_ARCH)"
	CGO_ENABLED=0 GOOS=linux GOARCH=$(RELEASE_ARCH) $(GO_BUILD) -ldflags="$(STAMP)" -o "$(RELEASE_OUT)/axottle-watch" ./cmd/axottle-watch
	CGO_ENABLED=0 GOOS=linux GOARCH=$(RELEASE_ARCH) $(GO_BUILD) -ldflags="$(STAMP) -X $(VERSION_PKG).EngineBase=v2.0.5" -o "$(RELEASE_OUT)/axottle-engine" $(ENGINE)/cmd/axottle-engine

STAMP = -s -w -X $(VERSION_PKG).Version=$(RELEASE_VERSION) -X $(VERSION_PKG).Commit=$(RELEASE_COMMIT) \
	-X $(VERSION_PKG).Release=axottle@$(RELEASE_VERSION) -X $(VERSION_PKG).Dist=linux-$(RELEASE_ARCH)-$(RELEASE_COMMIT)

linux-amd64 linux-arm64: web
	CGO_ENABLED=0 GOOS=linux GOARCH=$(@:linux-%=%) $(GO_BUILD) -ldflags="-s -w $(EMBEDDED)" -o bin/$@/axottle ./cmd/axottle-core
	CGO_ENABLED=0 GOOS=linux GOARCH=$(@:linux-%=%) $(GO_BUILD) -ldflags="-s -w" -o bin/$@/axottle-engine $(ENGINE)/cmd/axottle-engine
	$(BUILD_AGENT) bin/$@/axottle-agent "-s -w" "$(@:linux-%=%)"
