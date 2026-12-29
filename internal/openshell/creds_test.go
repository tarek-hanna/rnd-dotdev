package openshell

import (
	"bytes"
	"strings"
	"testing"
)

func TestValidateCredKey(t *testing.T) {
	valid := []string{"API_KEY", "_TOKEN", "openrouter_key_1", "A", "Z9_"}
	for _, k := range valid {
		if err := ValidateCredKey(k); err != nil {
			t.Errorf("ValidateCredKey(%q) unexpected error: %v", k, err)
		}
	}

	invalid := []string{
		"", "1KEY", "MY-KEY", "MY KEY", "KEY=VAL", "a.b", "KEY\n",
		"LD_PRELOAD", "LD_LIBRARY_PATH", "DYLD_INSERT_LIBRARIES", "ld_preload",
		"PATH", "path", "HOME", "SHELL", "USER", "LOGNAME", "TMPDIR",
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
	}
	for _, k := range invalid {
		if err := ValidateCredKey(k); err == nil {
			t.Errorf("ValidateCredKey(%q) expected error, got nil", k)
		}
	}
}

func TestReadSecretFromEnv(t *testing.T) {
	const key = "DOTDEV_OPENSHELL_TEST_SECRET"

	if _, err := ReadSecretFromEnv(key); err == nil {
		t.Fatal("expected error when env var is unset")
	}

	t.Setenv(key, "")
	if _, err := ReadSecretFromEnv(key); err == nil {
		t.Fatal("expected error when env var is empty")
	}

	t.Setenv(key, "super-secret-value")
	got, err := ReadSecretFromEnv(key)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "super-secret-value" {
		t.Fatalf("got %q, want %q", got, "super-secret-value")
	}
}

func TestReadSecretFromStdin(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{"plain", "tok123", "tok123", false},
		{"trailing lf", "tok123\n", "tok123", false},
		{"trailing crlf", "tok123\r\n", "tok123", false},
		{"empty", "", "", true},
		{"only newline", "\r\n", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadSecretFromStdin(strings.NewReader(tc.input))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for input %q", tc.input)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReadSecretInteractiveNonTTY(t *testing.T) {
	var buf bytes.Buffer
	if _, err := ReadSecretInteractive("TEST_KEY", &buf); err == nil {
		t.Fatal("expected error when stdin is not a terminal")
	}
}

func TestNormalizeHost(t *testing.T) {
	valid := map[string]string{
		"github.com":         "github.com",
		"  API.GitHub.COM  ": "api.github.com",
		"openrouter.ai":      "openrouter.ai",
	}
	for in, want := range valid {
		got, err := NormalizeHost(in)
		if err != nil {
			t.Errorf("NormalizeHost(%q) unexpected error: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("NormalizeHost(%q) = %q, want %q", in, got, want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"https://github.com",
		"http://openrouter.ai",
		"github.com/org/repo",
		"api github.com",
		"api\tgithub.com",
		"-example.com",
		"example.com:443",
	}
	for _, in := range invalid {
		if _, err := NormalizeHost(in); err == nil {
			t.Errorf("NormalizeHost(%q) expected error, got nil", in)
		}
	}
}
