VERSION ?= 0.1.0
BIN     := bin/agyhub
INSTALL ?= $(HOME)/.local/bin/agyhub
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build install test clean

build:
	go build -ldflags="$(LDFLAGS)" -o $(BIN) ./cmd/agyhub

install: build
	mkdir -p $(dir $(INSTALL))
	cp $(BIN) $(INSTALL)
	chmod 755 $(INSTALL)

test:
	go test -v -race ./tests/...

clean:
	rm -rf bin dist
