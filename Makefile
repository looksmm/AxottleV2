# The main module pins Web, SDK, Engine and Agent together.
export GOWORK := off
GO_BUILD = go build -mod=readonly -trimpath -buildvcs=false
VERSION_PKG = github.com/looksmm/AxottleV2-sdk/version
EMBEDDED = -X $(VERSION_PKG).EngineBase=v2.0.5 -X $(VERSION_PKG).EngineRequired=embedded
AGENT = github.com/looksmm/AxottleV2-agent/cmd/axottle-agent
ENGINE = github.com/looksmm/AxottleV2-engine

.PHONY: build web test integration check browser linux linux-amd64 linux-arm64 package-dev verify-dev migrate-1.9.5-amd64

build: web
	$(GO_BUILD) -ldflags="$(EMBEDDED)" -o axottle ./cmd/axottle-core
	$(GO_BUILD) -o bin/axottle-engine $(ENGINE)/cmd/axottle-engine
	$(GO_BUILD) -o bin/axottle-agent $(AGENT)

web:
	python3 scripts/open-core/build-ui.py

test: web
	python3 -m unittest discover -s scripts/open-core -p test_web_source.py
	python3 -I scripts/open-core/test_rehearsal.py
	python3 -I scripts/open-core/test_release_host.py
	python3 -I scripts/open-core/test_ledger_totals.py
	python3 -m unittest discover -s packaging/security -p test_install_local.py
	node --test internal/statuspage/admin.test.cjs internal/subpage/admin.test.cjs
	node --test scripts/browser/action-layout.test.cjs internal/flowtools/*_test.cjs
	npm --prefix web/admin test
	go test -mod=readonly ./... $(ENGINE)/...
	go -C cmd/axottle-reality-probe test -mod=readonly ./...
	go test -mod=readonly -race $(ENGINE)/runtime/auth $(ENGINE)/runtime/authhttp $(ENGINE)/runtime/coreapi ./internal/core ./internal/coreapi ./internal/coreui ./internal/hostsecurity ./internal/paneltraffic ./internal/staticui

integration:
	go run -mod=readonly ./scripts/open-core/integration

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

# Preserve the signed Agent paired with the former 1.9.5 Core. This only
# builds a standalone migration binary. The panel stays on the dev channel.
migrate-1.9.5-amd64: web
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO_BUILD) -ldflags="-s -w $(EMBEDDED) \
		-X github.com/looksmm/AxottleV2/internal/flowtools.agentBuild=229 \
		-X github.com/looksmm/AxottleV2/internal/flowtools.agentCommit=391911a7c1b0d347cc82393686d273e30e1d4171" \
		-o bin/migration-1.9.5/linux-amd64/axottle ./cmd/axottle-core

linux-amd64 linux-arm64: web
	CGO_ENABLED=0 GOOS=linux GOARCH=$(@:linux-%=%) $(GO_BUILD) -ldflags="-s -w $(EMBEDDED)" -o bin/$@/axottle ./cmd/axottle-core
	CGO_ENABLED=0 GOOS=linux GOARCH=$(@:linux-%=%) $(GO_BUILD) -ldflags="-s -w" -o bin/$@/axottle-engine $(ENGINE)/cmd/axottle-engine
	CGO_ENABLED=0 GOOS=linux GOARCH=$(@:linux-%=%) $(GO_BUILD) -ldflags="-s -w" -o bin/$@/axottle-agent $(AGENT)
