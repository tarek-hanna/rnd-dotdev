package dockerfile

import (
	"archive/tar"
	"io"
	"strings"
	"testing"
)

func TestValidatePackageName(t *testing.T) {
	valid := []string{
		"git",
		"vim",
		"build-essential",
		"g++",
		"python3.12",
		"libssl3t64",
		"a",
		"0ad",
	}
	for _, pkg := range valid {
		if err := ValidatePackageName(pkg); err != nil {
			t.Errorf("ValidatePackageName(%q) unexpected error: %v", pkg, err)
		}
	}

	invalid := []string{
		"",
		"Git",
		"-bad",
		".hidden",
		"+plus",
		"foo bar",
		"foo;rm -rf /",
		"foo/bar",
		"pkg\nnewline",
	}
	for _, pkg := range invalid {
		if err := ValidatePackageName(pkg); err == nil {
			t.Errorf("ValidatePackageName(%q) expected error, got nil", pkg)
		}
	}
}

func TestGenerateDefault(t *testing.T) {
	got, err := Generate("", nil)
	if err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	want := strings.Join([]string{
		"FROM ubuntu:26.04",
		"ENV DEBIAN_FRONTEND=noninteractive",
		"RUN apt-get update \\",
		"    && apt-get install -y --no-install-recommends ca-certificates curl \\",
		"    && rm -rf /var/lib/apt/lists/*",
		"WORKDIR /workspace",
		"CMD [\"sleep\", \"infinity\"]",
		"",
	}, "\n")

	if got != want {
		t.Fatalf("Generate() mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestGenerateCustomBaseAndDedupPackages(t *testing.T) {
	got, err := Generate("ubuntu:24.04", []string{
		"git",
		"curl",
		"vim",
		"ca-certificates",
		"git",
		"  build-essential  ",
	})
	if err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	want := strings.Join([]string{
		"FROM ubuntu:24.04",
		"ENV DEBIAN_FRONTEND=noninteractive",
		"RUN apt-get update \\",
		"    && apt-get install -y --no-install-recommends ca-certificates curl git vim build-essential \\",
		"    && rm -rf /var/lib/apt/lists/*",
		"WORKDIR /workspace",
		"CMD [\"sleep\", \"infinity\"]",
		"",
	}, "\n")

	if got != want {
		t.Fatalf("Generate() mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestGenerateInvalidPackage(t *testing.T) {
	if _, err := Generate("ubuntu:26.04", []string{"git", "bad;cmd"}); err == nil {
		t.Fatal("Generate() expected error for invalid package name, got nil")
	}
	if _, err := Generate("", []string{""}); err == nil {
		t.Fatal("Generate() expected error for empty package name, got nil")
	}
}

func TestBuildContextTar(t *testing.T) {
	content, err := Generate("", []string{"jq"})
	if err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	reader, err := BuildContextTar(content)
	if err != nil {
		t.Fatalf("BuildContextTar() unexpected error: %v", err)
	}

	tr := tar.NewReader(reader)
	var entries []string
	var dockerfileBody string

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar.Next() unexpected error: %v", err)
		}
		entries = append(entries, hdr.Name)
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("io.ReadAll() unexpected error: %v", err)
		}
		dockerfileBody = string(data)
	}

	if len(entries) != 1 || entries[0] != "Dockerfile" {
		t.Fatalf("expected single Dockerfile entry, got %v", entries)
	}
	if dockerfileBody != content {
		t.Fatalf("Dockerfile content mismatch:\n--- got ---\n%s\n--- want ---\n%s", dockerfileBody, content)
	}
}
