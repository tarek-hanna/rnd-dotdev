package dockerfile

import (
	"archive/tar"
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// DefaultBaseImage is the default base image used when none is configured.
const DefaultBaseImage = "ubuntu:26.04"

var (
	packageNameRegexp = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]*$`)
	basePackages      = []string{"ca-certificates", "curl"}
)

// ValidatePackageName verifies that pkg contains only safe Debian/Ubuntu package name characters.
func ValidatePackageName(pkg string) error {
	if !packageNameRegexp.MatchString(pkg) {
		return fmt.Errorf("invalid apt package name %q: must match %s", pkg, packageNameRegexp.String())
	}
	return nil
}

// Generate renders an in-memory Dockerfile for a dotdev container.
// If baseImage is empty, DefaultBaseImage is used. extraPackages are validated,
// deduplicated, and appended after the default baseline packages.
func Generate(baseImage string, extraPackages []string) (string, error) {
	base := strings.TrimSpace(baseImage)
	if base == "" {
		base = DefaultBaseImage
	}
	if strings.HasPrefix(base, "-") || strings.ContainsAny(base, " \t\r\n") {
		return "", fmt.Errorf("invalid base image %q: must not start with '-' or contain whitespace or newlines", base)
	}

	seen := make(map[string]struct{}, len(basePackages)+len(extraPackages))
	packages := make([]string, 0, len(basePackages)+len(extraPackages))

	for _, pkg := range basePackages {
		seen[pkg] = struct{}{}
		packages = append(packages, pkg)
	}

	for _, raw := range extraPackages {
		pkg := strings.TrimSpace(raw)
		if err := ValidatePackageName(pkg); err != nil {
			return "", err
		}
		if _, exists := seen[pkg]; exists {
			continue
		}
		seen[pkg] = struct{}{}
		packages = append(packages, pkg)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "FROM %s\n", base)
	b.WriteString("ENV DEBIAN_FRONTEND=noninteractive\n")
	fmt.Fprintf(&b, "RUN apt-get update \\\n")
	fmt.Fprintf(&b, "    && apt-get install -y --no-install-recommends %s \\\n", strings.Join(packages, " "))
	b.WriteString("    && rm -rf /var/lib/apt/lists/*\n")
	b.WriteString("WORKDIR /workspace\n")
	b.WriteString("CMD [\"sleep\", \"infinity\"]\n")

	return b.String(), nil
}

// GenerateWorkspaceLayer renders an in-memory Dockerfile layering apt packages
// on top of an existing unprivileged OpenShell base image.
func GenerateWorkspaceLayer(baseImage string, extraPackages []string) (string, error) {
	base := strings.TrimSpace(baseImage)
	if base == "" {
		return "", fmt.Errorf("base image cannot be empty")
	}
	if strings.HasPrefix(base, "-") || strings.ContainsAny(base, " \t\r\n") {
		return "", fmt.Errorf("invalid base image %q: must not start with '-' or contain whitespace or newlines", base)
	}

	seen := make(map[string]struct{}, len(extraPackages))
	packages := make([]string, 0, len(extraPackages))
	for _, raw := range extraPackages {
		pkg := strings.TrimSpace(raw)
		if pkg == "" {
			continue
		}
		if err := ValidatePackageName(pkg); err != nil {
			return "", err
		}
		if _, exists := seen[pkg]; exists {
			continue
		}
		seen[pkg] = struct{}{}
		packages = append(packages, pkg)
	}
	if len(packages) == 0 {
		return "", fmt.Errorf("no valid packages provided")
	}

	var b strings.Builder
	fmt.Fprintf(&b, "FROM %s\n", base)
	b.WriteString("USER root\n")
	b.WriteString("ENV DEBIAN_FRONTEND=noninteractive\n")
	b.WriteString("RUN apt-get update \\\n")
	fmt.Fprintf(&b, "    && apt-get install -y --no-install-recommends %s \\\n", strings.Join(packages, " "))
	b.WriteString("    && rm -rf /var/lib/apt/lists/*\n")
	b.WriteString("USER agent\n")
	b.WriteString("WORKDIR /workspace\n")
	return b.String(), nil
}

// BuildContextTar creates an in-memory tar archive containing a single Dockerfile entry.
func BuildContextTar(dockerfileContent string) (io.Reader, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)

	data := []byte(dockerfileContent)
	header := &tar.Header{
		Name: "Dockerfile",
		Mode: 0o600,
		Size: int64(len(data)),
	}
	if err := tw.WriteHeader(header); err != nil {
		return nil, fmt.Errorf("write tar header: %w", err)
	}
	if _, err := tw.Write(data); err != nil {
		return nil, fmt.Errorf("write tar content: %w", err)
	}
	if err := tw.Close(); err != nil {
		return nil, fmt.Errorf("close tar archive: %w", err)
	}

	return &buf, nil
}
