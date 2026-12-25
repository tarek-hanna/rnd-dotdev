version := "0.1.0"
commit := `git rev-parse --short HEAD 2>/dev/null || echo none`
install_dir := env_var_or_default("INSTALL_DIR", env_var("HOME") + "/.local/bin")

# Download and tidy Go module dependencies
setup:
    go mod download && go mod tidy

# Build the dotdev binary with version metadata
build:
    go build -ldflags "-X dotdev/internal/version.Version={{version}} -X dotdev/internal/version.Commit={{commit}}" -o dotdev ./cmd/dotdev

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
