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

# Stop and remove OpenShell leftovers (Homebrew service/formula, dotdev config, logs, and driver)
openshell-clean:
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
    @echo "OpenShell leftovers removed."

# Run Go unit tests
test *ARGS:
    go test {{ARGS}} ./...

# Run Go unit tests with race detector and generate coverage profile
cover:
    go test -race -covermode=atomic -coverprofile=coverage.out ./...
    go tool cover -func=coverage.out

# Generate HTML coverage report from coverage.out
cover-html: cover
    go tool cover -html=coverage.out -o coverage.html

# Enforce coverage thresholds via go-test-coverage (if installed)
cover-check: cover
    @if command -v go-test-coverage >/dev/null 2>&1; then go-test-coverage --config=.testcoverage.yml; else echo "go-test-coverage not installed; skipping"; fi

# Run static checks (go vet and golangci-lint if installed)
lint:
    go vet ./...
    @if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run; else echo "golangci-lint not installed; skipping"; fi

# Lint Markdown documentation (if markdownlint-cli2 is installed)
docs-lint:
    @if command -v markdownlint-cli2 >/dev/null 2>&1; then markdownlint-cli2; else echo "markdownlint-cli2 not installed; skipping"; fi

# Run Semgrep SAST scan (optional args, e.g. --sarif --output semgrep.sarif)
semgrep *ARGS:
    semgrep scan --config auto {{ARGS}}

# Run Trivy vulnerability, misconfiguration, and secret scan (optional args)
trivy *ARGS:
    trivy fs --scanners vuln,misconfig,secret --severity HIGH,CRITICAL {{ARGS}} .

# Run all security scans (Semgrep + Trivy)
security: semgrep trivy

# Format Go source files
fmt:
    gofmt -w .

# Build and install dotdev into INSTALL_DIR (default: ~/.local/bin)
install: build
    install -d "{{install_dir}}"
    install -m 755 dotdev "{{install_dir}}/dotdev"
