.PHONY: build test lint clean proto docker-base docker-build install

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

install-sh: build docker-build
	@# Install binaries
	@mkdir -p $(PREFIX)/bin
	@echo "==> Installing to $(PREFIX)/bin/"
	@install bin/cloche bin/cloched bin/cloche-agent $(PREFIX)/bin/

# The boot-time service helper. `$(INIT_SCRIPT) managed` succeeds when a
# cloched systemd unit / init.d script is installed and INSTALL_LAUNCHER=1 is
# set; then the daemon is stopped and started through the service manager so
# it and a nohup copy never fight over the ports.
PID_SCRIPT = bash scripts/cloched-pid.sh
INIT_SCRIPT = PREFIX="$(PREFIX)" INSTALL_LAUNCHER="$(INSTALL_LAUNCHER)" bash scripts/install-init-script.sh

install: build docker-build
	@# Build the network sidecar image (checks its files against the checksums
	@# compiled into cloche first). Also built on first use if this fails.
	-bin/cloche network build
	@# If a service unit is installed, stop cloched through the service manager
	@# first so it does not restart the daemon behind our back.
	@# Then stop the daemon (graceful via CLI, fallback to kill of its pid) and
	@# wait for that pid -- from the daemon's pid file, never a match on the
	@# process name, which also finds cloched test processes in dev containers
	@# -- to actually exit rather than assuming a fixed sleep is enough. A
	@# daemon hung in shutdown can survive well past 1s, still holding its
	@# ports; starting the new daemon while that's true causes its web
	@# listener to fail to bind (see serveWebWithRetry in cmd/cloched).
	@echo "==> Stopping cloched..."
	@pid=$$($(PID_SCRIPT) current); \
	if [ -z "$$pid" ]; then \
		pid=$$($(PID_SCRIPT) listener); \
		if [ -n "$$pid" ] && ! $(PID_SCRIPT) is-cloched "$$pid"; then \
			echo "==> ERROR: pid $$pid listens on the gRPC port but is not cloched; not stopping it, aborting install"; \
			exit 1; \
		fi; \
		if [ -n "$$pid" ]; then \
			echo "==> No live pid file; waiting on pid $$pid, the listener on the gRPC port"; \
		else \
			echo "==> WARNING: no cloched pid found; will wait for the gRPC port to be free"; \
		fi; \
	fi; \
	if $(INIT_SCRIPT) managed; then \
		$(INIT_SCRIPT) stop || echo "==> WARNING: stopping cloched through the service manager failed"; \
	fi; \
	cloche shutdown 2>/dev/null || { [ -z "$$pid" ] || kill "$$pid" 2>/dev/null; } || true; \
	if [ -n "$$pid" ] && ! $(PID_SCRIPT) wait "$$pid"; then \
		echo "==> ERROR: cloched (pid $$pid) did not exit, aborting install"; \
		exit 1; \
	fi; \
	if [ -z "$$pid" ] && ! $(PID_SCRIPT) wait-port; then \
		echo "==> ERROR: the gRPC port is still in use, aborting install"; \
		exit 1; \
	fi
	@# Install binaries
	@mkdir -p $(PREFIX)/bin
	@echo "==> Installing to $(PREFIX)/bin/"
	@install bin/cloche bin/cloched bin/cloche-agent $(PREFIX)/bin/
	@# Register cloched to start on boot (systemd unit or init.d script), only
	@# with INSTALL_LAUNCHER=1. Never fails the install. Unless a unit was
	@# already installed (restart via the service manager), sudo is first
	@# requested here, after the binaries are installed.
	@$(INIT_SCRIPT) || true
	@# Restart daemon: through the service manager when a unit is installed
	@# and INSTALL_LAUNCHER=1 is set, otherwise (or if that fails) directly with nohup.
	@echo "==> Starting cloched..."
	@log="$${CLOCHE_LOG:-$$HOME/.config/cloche/cloched.log}"; \
	mkdir -p "$$(dirname "$$log")"; \
	if $(INIT_SCRIPT) managed; then \
		$(INIT_SCRIPT) start || { \
			echo "==> WARNING: starting cloched through the service manager failed, starting it directly"; \
			nohup $(PREFIX)/bin/cloched >> "$$log" 2>&1 & \
		}; \
	else \
		nohup $(PREFIX)/bin/cloched >> "$$log" 2>&1 & \
	fi
	@pid=$$($(PID_SCRIPT) started) && echo "==> cloched running (pid $$pid)" || (echo "==> ERROR: cloched failed to start, check $${CLOCHE_LOG:-$$HOME/.config/cloche/cloched.log}" && exit 1)
	@echo "==> Done"

clean:
	rm -rf bin/
