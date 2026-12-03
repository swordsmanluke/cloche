.PHONY: build test lint clean proto docker-base docker-build docker-dra install

PREFIX ?= $(HOME)/.local
VERSION ?= $(shell git describe --tags --always 2>/dev/null || echo "dev")

build:
	go build -o bin/cloche ./cmd/cloche
	go build -o bin/cloched ./cmd/cloched
	go build -o bin/cloche-agent ./cmd/cloche-agent
	go build -o bin/clo ./cmd/clo

test:
	go test ./... -v

test-short:
	go test ./... -short

lint:
	go vet ./...

proto:
	mkdir -p api/clochepb
	protoc --proto_path=api/proto/cloche/v1 \
		--go_out=api/clochepb --go_opt=paths=source_relative \
		--go-grpc_out=api/clochepb --go-grpc_opt=paths=source_relative \
		api/proto/cloche/v1/cloche.proto

docker-base:
	docker build -f docker/cloche-base/Dockerfile \
		-t cloche-base:latest \
		-t cloche-base:$(VERSION) \
		.

docker-build: docker-base
	@# .cloche/Dockerfile has an optional COPY of .cloche/credentials/. The
	@# directory is gitignored and only present on cloche developer machines;
	@# create an empty placeholder so the COPY always has a source.
	@mkdir -p .cloche/credentials
	docker build -t cloche-agent:latest -f .cloche/Dockerfile .
	@$(MAKE) --no-print-directory docker-dra

# Locked-down image for DRAs (docs/dras.md).
docker-dra:
	docker build -f docker/cloche-dra/Dockerfile \
		-t cloche-dra:latest -t cloche-dra:$(VERSION) .

install-sh: build docker-build
	@# Install binaries
	@mkdir -p $(PREFIX)/bin
	@echo "==> Installing to $(PREFIX)/bin/"
	@install bin/cloche bin/cloched bin/cloche-agent $(PREFIX)/bin/

# The boot-time service helper. `$(INIT_SCRIPT) managed` succeeds when a
# cloched systemd unit / init.d script is installed (and NO_INIT_SCRIPT is not
# set); then the daemon is stopped and started through the service manager so
# it and a nohup copy never fight over the ports.
INIT_SCRIPT = PREFIX="$(PREFIX)" NO_INIT_SCRIPT="$(NO_INIT_SCRIPT)" bash scripts/install-init-script.sh

install: build docker-build
	@# If a service unit is installed, stop cloched through the service manager
	@# first so it does not restart the daemon behind our back.
	@# Then stop any remaining daemon (graceful via CLI, fallback to kill), then wait for
	@# it to actually exit rather than assuming a fixed sleep is enough. A
	@# daemon hung in shutdown can survive well past 1s, still holding its
	@# ports — starting the new daemon while that's true causes its web
	@# listener to fail to bind (see serveWebWithRetry in cmd/cloched).
	@echo "==> Stopping cloched..."
	@if $(INIT_SCRIPT) managed; then \
		$(INIT_SCRIPT) stop || echo "==> WARNING: stopping cloched through the service manager failed"; \
	fi
	@cloche shutdown 2>/dev/null || pkill -x cloched 2>/dev/null || true
	@for i in $$(seq 1 30); do \
		pgrep -x cloched > /dev/null || break; \
		sleep 1; \
	done
	@if pgrep -x cloched > /dev/null; then \
		echo "==> cloched still running after 30s, sending SIGKILL"; \
		pkill -9 -x cloched 2>/dev/null || true; \
		for i in $$(seq 1 10); do \
			pgrep -x cloched > /dev/null || break; \
			sleep 1; \
		done; \
	fi
	@if pgrep -x cloched > /dev/null; then \
		echo "==> ERROR: cloched did not exit, aborting install"; \
		exit 1; \
	fi
	@# Install binaries
	@mkdir -p $(PREFIX)/bin
	@echo "==> Installing to $(PREFIX)/bin/"
	@install bin/cloche bin/cloched bin/cloche-agent $(PREFIX)/bin/
	@# Register cloched to start on boot (systemd unit or init.d script).
	@# Never fails the install; NO_INIT_SCRIPT=1 skips it. Unless a unit was
	@# already installed (restart via the service manager), sudo is first
	@# requested here, after the binaries are installed.
	@$(INIT_SCRIPT) || true
	@# Restart daemon: through the service manager when a unit is installed,
	@# otherwise (or if that fails) directly with nohup.
	@echo "==> Starting cloched..."
	@if $(INIT_SCRIPT) managed; then \
		$(INIT_SCRIPT) start || { \
			echo "==> WARNING: starting cloched through the service manager failed, starting it directly"; \
			nohup $(PREFIX)/bin/cloched > /tmp/cloched.log 2>&1 & \
		}; \
	else \
		nohup $(PREFIX)/bin/cloched > /tmp/cloched.log 2>&1 & \
	fi
	@sleep 1
	@pgrep -x cloched > /dev/null && echo "==> cloched running (pid $$(pgrep -x cloched))" || (echo "==> ERROR: cloched failed to start, check /tmp/cloched.log" && exit 1)
	@echo "==> Done"

clean:
	rm -rf bin/
