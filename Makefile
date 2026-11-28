VERSION ?= $(shell git describe --tags --always --dirty)
LDFLAGS := -s -w -X main.version=$(VERSION)
PLATFORMS := darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64

.PHONY: build test integration release

build:
	go build -ldflags '$(LDFLAGS)' -o kubectl-topo ./cmd/kubectl-topo

test:
	go vet ./...
	go test ./...

# integration runs test/integration against a kind cluster it creates and deletes; needs docker, kind and kubectl.
integration:
	go test -tags integration -count=1 -timeout 15m ./test/integration/

# release writes dist/kubectl-topo_<os>_<arch>.tar.gz (the binary and LICENSE) and prints the sha256 of each for .krew.yaml.
release:
	rm -rf dist
	for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; bin=kubectl-topo; [ $$os = windows ] && bin=kubectl-topo.exe; \
		mkdir -p dist/$${os}_$${arch} && \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags '$(LDFLAGS)' -o dist/$${os}_$${arch}/$$bin ./cmd/kubectl-topo && \
		cp LICENSE dist/$${os}_$${arch}/ && \
		COPYFILE_DISABLE=1 tar -czf dist/kubectl-topo_$${os}_$${arch}.tar.gz -C dist/$${os}_$${arch} $$bin LICENSE || exit 1; \
	done
	cd dist && shasum -a 256 *.tar.gz
