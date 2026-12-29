version := "0.1.0"
commit := `git rev-parse --short HEAD 2>/dev/null || echo none`
install_dir := env_var_or_default("INSTALL_DIR", env_var("HOME") + "/.local/bin")

# Download and tidy Go module dependencies
setup:
    go mod download && go mod tidy

# Build the dotdev binary with version metadata
build:
    go build -ldflags "-X dotdev/internal/version.Version={{version}} -X dotdev/internal/version.Commit={{commit}}" -o dotdev ./cmd/dotdev

# Build the local OpenShell agent sandbox image (dotdev/openshell-agent:latest)
openshell-build-image *ARGS:
    docker build -f docker/openshell-agent.Dockerfile -t dotdev/openshell-agent:latest {{ARGS}} .

# Stop and remove OpenShell leftovers (Homebrew service/formula, dotdev openshell config, logs, and driver)
openshell-clean:
    @if [ -f "$HOME/.config/dotdev/openshell/gateway.pid" ]; then \
        kill "$(cat "$HOME/.config/dotdev/openshell/gateway.pid")" 2>/dev/null || true; \
        rm -f "$HOME/.config/dotdev/openshell/gateway.pid"; \
    fi
    @if command -v brew >/dev/null 2>&1; then \
        if [ "$(sysctl -n hw.optional.arm64 2>/dev/null)" = "1" ] && [ -x /opt/homebrew/bin/brew ]; then \
            arch -arm64 /opt/homebrew/bin/brew services stop openshell 2>/dev/null || true; \
            arch -arm64 /opt/homebrew/bin/brew uninstall openshell 2>/dev/null || true; \
        else \
            brew services stop openshell 2>/dev/null || true; \
            brew uninstall openshell 2>/dev/null || true; \
        fi; \
    fi
    rm -rf "$HOME/.config/dotdev/openshell"
    rm -f "$HOME/.local/libexec/openshell/openshell-driver-docker"
    rm -f "/opt/homebrew/var/log/openshell/openshell-gateway.out.log" "/opt/homebrew/var/log/openshell/openshell-gateway.err.log" 2>/dev/null || true
    @echo "OpenShell leftovers removed (Phase 1 dotdev containers and state.json untouched)."

# Run Go unit tests
test *ARGS:
    go test {{ARGS}} ./...

# Run static checks (go vet and golangci-lint if installed)
lint:
    go vet ./...
    @if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run; else echo "golangci-lint not installed; skipping"; fi

# Format Go source files
fmt:
    gofmt -w .

# Build and install dotdev into INSTALL_DIR (default: ~/.local/bin)
install: build
    install -d "{{install_dir}}"
    install -m 755 dotdev "{{install_dir}}/dotdev"
