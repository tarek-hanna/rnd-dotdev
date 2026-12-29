package openshell

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"golang.org/x/term"
)

var validCredKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidateCredKey verifies that key matches ^[A-Za-z_][A-Za-z0-9_]*$ and is not
// a reserved system or dynamic-loader environment variable.
func ValidateCredKey(key string) error {
	if !validCredKeyRe.MatchString(key) {
		return fmt.Errorf("invalid credential key %q: must match ^[A-Za-z_][A-Za-z0-9_]*$", key)
	}
	upper := strings.ToUpper(key)
	if strings.HasPrefix(upper, "LD_") || strings.HasPrefix(upper, "DYLD_") {
		return fmt.Errorf("credential key %q is not allowed (reserved dynamic loader prefix)", key)
	}
	switch upper {
	case "PATH", "HOME", "SHELL", "USER", "LOGNAME", "TMPDIR",
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY":
		return fmt.Errorf("credential key %q is not allowed (reserved system environment variable)", key)
	}
	return nil
}

// ReadSecretInteractive prompts on out and reads a hidden secret from stdin using
// term.ReadPassword. It fails if stdin is not a terminal or if the entered value is empty.
func ReadSecretInteractive(key string, out io.Writer) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", fmt.Errorf("stdin is not a terminal; use --stdin or --from-env to provide %s", key)
	}

	if out != nil {
		_, _ = fmt.Fprintf(out, "Enter value for %s: ", key)
	}
	raw, err := term.ReadPassword(fd)
	if out != nil {
		_, _ = fmt.Fprintln(out)
	}
	if err != nil {
		return "", fmt.Errorf("read secret for %s: %w", key, err)
	}

	val := strings.TrimRight(string(raw), "\r\n")
	if val == "" {
		return "", fmt.Errorf("secret value for %s cannot be empty", key)
	}
	return val, nil
}

// ReadSecretFromEnv reads the named environment variable using os.LookupEnv.
// It fails loudly if the variable is unset or empty.
func ReadSecretFromEnv(key string) (string, error) {
	val, ok := os.LookupEnv(key)
	if !ok {
		return "", fmt.Errorf("environment variable %s is not set", key)
	}
	if val == "" {
		return "", fmt.Errorf("environment variable %s is empty", key)
	}
	return val, nil
}

// ReadSecretFromStdin reads all bytes from r, trims trailing CR/LF characters,
// and fails if the resulting value is empty.
func ReadSecretFromStdin(r io.Reader) (string, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return "", fmt.Errorf("read secret from stdin: %w", err)
	}
	val := strings.TrimRight(string(data), "\r\n")
	if val == "" {
		return "", fmt.Errorf("secret value from stdin cannot be empty")
	}
	return val, nil
}

// NormalizeHost trims whitespace, lowercases domain, and rejects empty strings,
// URL schemes, paths, or internal whitespace.
func NormalizeHost(domain string) (string, error) {
	h := strings.ToLower(strings.TrimSpace(domain))
	if h == "" {
		return "", fmt.Errorf("host domain cannot be empty")
	}
	if strings.Contains(h, "://") {
		return "", fmt.Errorf("host %q must not include a URL scheme", domain)
	}
	if strings.Contains(h, "/") {
		return "", fmt.Errorf("host %q must not include a path", domain)
	}
	if strings.ContainsAny(h, " \t\r\n") {
		return "", fmt.Errorf("host %q must not contain whitespace", domain)
	}
	if strings.HasPrefix(h, "-") {
		return "", fmt.Errorf("host %q must not start with '-'", domain)
	}
	if strings.Contains(h, ":") {
		return "", fmt.Errorf("host %q must not include a port", domain)
	}
	return h, nil
}
