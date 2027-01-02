version := "0.1.0"
commit := `git rev-parse --short HEAD 2>/dev/null || echo none`
home_dir := env_var("HOME")
install_dir := env_var_or_default("INSTALL_DIR", home_dir + "/.local/bin")
export PATH := "/workspace/config/bun/bin:" + home_dir + "/.bun/bin:" + home_dir + "/.local/go/bin:/usr/local/go/bin:" + env_var("PATH")

# Download and tidy Go module dependencies (auto-installs Go into ~/.local/go if missing)
setup-go:
    #!/usr/bin/env bash
    set -euo pipefail
    if ! command -v go >/dev/null 2>&1; then
        go_ver="$(awk '/^go / {print $2; exit}' go.mod)"
        os="$(uname -s | tr '[:upper:]' '[:lower:]')"
        case "$(uname -m)" in
            x86_64|amd64) arch="amd64" ;;
            arm64|aarch64) arch="arm64" ;;
            *) echo "Unsupported architecture: $(uname -m)" >&2; exit 1 ;;
        esac
        case "$os" in
            linux|darwin) ;;
            *) echo "Unsupported OS for automatic Go install: $os" >&2; exit 1 ;;
        esac
        tarball="go${go_ver}.${os}-${arch}.tar.gz"
        url="https://go.dev/dl/${tarball}"
        sha_url="https://dl.google.com/go/${tarball}.sha256"
        tmp="$(mktemp -t "${tarball}.XXXXXX")"
        trap 'rm -f "$tmp"' EXIT
        echo "Go not found in PATH; installing Go ${go_ver} (${os}/${arch}) into ${HOME}/.local/go..."
        curl -fsSL "$url" -o "$tmp"
        if expected_sha="$(curl -fsSL "$sha_url" 2>/dev/null | tr -d '[:space:]')" && [ "${#expected_sha}" -eq 64 ]; then
            if command -v sha256sum >/dev/null 2>&1; then
                actual_sha="$(sha256sum "$tmp" | awk '{print $1}')"
            elif command -v shasum >/dev/null 2>&1; then
                actual_sha="$(shasum -a 256 "$tmp" | awk '{print $1}')"
            else
                actual_sha=""
            fi
            if [ -n "$actual_sha" ] && [ "$actual_sha" != "$expected_sha" ]; then
                echo "SHA-256 mismatch for ${tarball}: expected ${expected_sha}, got ${actual_sha}" >&2
                exit 1
            fi
        fi
        rm -rf "${HOME}/.local/go"
        mkdir -p "${HOME}/.local"
        tar -C "${HOME}/.local" -xzf "$tmp"
    fi
    go mod download && go mod tidy

# Install frontend dependencies in web/ (auto-installs Bun into /workspace/config/bun in sandboxes or ~/.bun on hosts)
setup-js:
    #!/usr/bin/env bash
    set -euo pipefail
    if ! command -v bun >/dev/null 2>&1; then
        if ! command -v unzip >/dev/null 2>&1; then
            echo "unzip is required to install Bun (on Ubuntu/Debian: sudo apt-get install -y unzip)" >&2
            exit 1
        fi
        if [ -d /workspace/config ]; then
            bun_dir="/workspace/config/bun"
        else
            bun_dir="${HOME}/.bun"
        fi
        echo "Bun not found in PATH; installing Bun into ${bun_dir}..."
        curl -fsSL https://bun.sh/install | BUN_INSTALL="$bun_dir" bash
    fi
    cd web
    if [ -f bun.lock ]; then
        bun install --frozen-lockfile
    else
        bun install
    fi
    touch node_modules

# Install both Go and frontend dependencies
setup: setup-go setup-js

# Format Go source files
fmt-go:
    gofmt -w .

# Format frontend source files
fmt-js:
    cd web && bun run fmt

# Format both Go and frontend source files
fmt: fmt-go fmt-js

# Run Go static checks (go vet and golangci-lint if installed)
lint-go:
    go vet ./...
    @if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run; else echo "golangci-lint not installed; skipping"; fi

# Run frontend lint and TypeScript typecheck
lint-js:
    cd web && bun run lint && bun run typecheck

# Run both Go and frontend static checks
lint: lint-go lint-js

# Run Go unit tests
test-go *ARGS:
    go test {{ARGS}} ./...

# Run frontend unit tests
test-js *ARGS:
    cd web && bun run test {{ARGS}}

# Run both Go and frontend unit tests
test: test-go test-js

# Run Go unit tests with race detector and generate coverage profile
cover-go:
    go test -race -covermode=atomic -coverprofile=coverage.out ./...
    go tool cover -func=coverage.out

# Run frontend unit tests with coverage
cover-js:
    cd web && bun run test:coverage

# Run both Go and frontend coverage
cover: cover-go cover-js

# Generate HTML coverage report from Go coverage.out
cover-html: cover-go
    go tool cover -html=coverage.out -o coverage.html

# Enforce Go coverage thresholds via go-test-coverage (if installed)
cover-check: cover-go
    @if command -v go-test-coverage >/dev/null 2>&1; then go-test-coverage --config=.testcoverage.yml; else echo "go-test-coverage not installed; skipping"; fi

# Build the frontend bundle into internal/web/dist
build-js:
    @if ! command -v bun >/dev/null 2>&1 || [ ! -d web/node_modules ] || [ web/package.json -nt web/node_modules ] || { [ -f web/bun.lock ] && [ web/bun.lock -nt web/node_modules ]; }; then just setup-js; fi
    cd web && bun run build

# Build the dotdev Go binary with version metadata
build-go:
    @if ! command -v go >/dev/null 2>&1; then just setup-go; fi
    go build -ldflags "-X dotdev/internal/version.Version={{version}} -X dotdev/internal/version.Commit={{commit}}" -o dotdev ./cmd/dotdev

# Build frontend assets and embed them into the dotdev binary
build: build-js build-go

# Start Vite dev server with HMR for local frontend development
dev-web:
    cd web && bun run dev --host 0.0.0.0 --port 5173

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

# Build and install Go-only dotdev binary into INSTALL_DIR (uses committed placeholder UI)
install-go: build-go
    install -d "{{install_dir}}"
    install -m 755 dotdev "{{install_dir}}/dotdev"

# Build and install dotdev (with embedded web UI) into INSTALL_DIR (default: ~/.local/bin)
install: build
    install -d "{{install_dir}}"
    install -m 755 dotdev "{{install_dir}}/dotdev"
