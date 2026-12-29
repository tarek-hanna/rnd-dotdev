package dockerfile

import (
	"strings"
	"testing"
)

func TestValidatePackageName(t *testing.T) {
	valid := []string{"git", "build-essential", "libstdc++6", "python3.12", "g++", "0ad"}
	for _, pkg := range valid {
		if err := ValidatePackageName(pkg); err != nil {
			t.Errorf("ValidatePackageName(%q) returned unexpected error: %v", pkg, err)
		}
	}

	invalid := []string{"", "Git", "-flag", "pkg;rm -rf /", "pkg name", "pkg/sub", "pkg$(id)"}
	for _, pkg := range invalid {
		if err := ValidatePackageName(pkg); err == nil {
			t.Errorf("ValidatePackageName(%q) expected error, got nil", pkg)
		}
	}
}

func TestGenerateWorkspaceLayer(t *testing.T) {
	df, err := GenerateWorkspaceLayer("dotdev/openshell-agent:latest", []string{"build-essential", "", "libsqlite3-dev", "build-essential"})
	if err != nil {
		t.Fatalf("GenerateWorkspaceLayer failed: %v", err)
	}
	for _, want := range []string{
		"FROM dotdev/openshell-agent:latest",
		"USER root",
		"apt-get install -y --no-install-recommends build-essential libsqlite3-dev",
		"USER agent",
		"WORKDIR /workspace",
	} {
		if !strings.Contains(df, want) {
			t.Fatalf("Dockerfile missing %q:\n%s", want, df)
		}
	}
	if strings.Count(df, "build-essential") != 1 {
		t.Fatalf("expected deduplicated package list:\n%s", df)
	}

	cases := []struct {
		name string
		base string
		pkgs []string
	}{
		{"empty base", "", []string{"git"}},
		{"leading dash base", "--bad", []string{"git"}},
		{"whitespace base", "ubuntu 26.04", []string{"git"}},
		{"newline base", "ubuntu\nRUN id", []string{"git"}},
		{"invalid pkg", "dotdev/openshell-agent:latest", []string{"git;id"}},
		{"empty pkgs", "dotdev/openshell-agent:latest", nil},
		{"blank pkgs", "dotdev/openshell-agent:latest", []string{"", "  "}},
	}
	for _, tc := range cases {
		if _, err := GenerateWorkspaceLayer(tc.base, tc.pkgs); err == nil {
			t.Errorf("%s: expected error, got nil", tc.name)
		}
	}
}
