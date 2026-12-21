BINARY := helmify
PKG := ./cmd/helmify
OUT := bin/$(BINARY)

.PHONY: build run test lint fmt vet clean install examples

build:
	go build -o $(OUT) $(PKG)

run: build
	$(OUT)

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -l -w .

lint:
	go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0 run ./...

clean:
	rm -rf bin/ examples/*/output

# Regenerate every example chart and lint each one - useful as a quick
# end-to-end smoke test after changing generator/parser code.
examples: build
	rm -rf examples/yaml-input/output examples/compose-input/output examples/dockerfile-input/output
	$(OUT) generate --input examples/yaml-input/manifests --output examples/yaml-input/output --name webapp --secure --lint
	$(OUT) generate --input examples/compose-input/docker-compose.yml --output examples/compose-input/output --secure --lint
	$(OUT) generate --input examples/dockerfile-input/Dockerfile --output examples/dockerfile-input/output --secure --lint

# Respect explicit GOBIN, otherwise the first configured GOPATH entry.
install:
	go install $(PKG)


# Bounded mutation testing; override FUZZTIME=30s for longer local sessions.
FUZZTIME ?= 5s
.PHONY: check fuzz
check:
	go test -race -timeout 10m ./...
	go vet ./...
	go build ./...
	go mod verify

fuzz:
	go test ./internal/model -run '^$$' -fuzz '^FuzzSanitizeName$$' -fuzztime=$(FUZZTIME) -parallel=2
	go test ./internal/model -run '^$$' -fuzz '^FuzzToInt32$$' -fuzztime=$(FUZZTIME) -parallel=2
	go test ./internal/parser/compose -run '^$$' -fuzz '^FuzzPortBinding$$' -fuzztime=$(FUZZTIME) -parallel=2
	go test ./internal/safeio -run '^$$' -fuzz '^FuzzDecodeYAML$$' -fuzztime=$(FUZZTIME) -parallel=2
	go test ./internal/audit -run '^$$' -fuzz '^FuzzDecodeManifests$$' -fuzztime=$(FUZZTIME) -parallel=2
	go test ./internal/parser/yaml -run '^$$' -fuzz '^FuzzParseManifests$$' -fuzztime=$(FUZZTIME) -parallel=2
	go test ./internal/parser/dockerfile -run '^$$' -fuzz '^FuzzExecCommand$$' -fuzztime=$(FUZZTIME) -parallel=2
