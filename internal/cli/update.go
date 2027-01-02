package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"dotdev/internal/version"
)

const (
	latestReleaseAPIURL = "https://api.github.com/repos/tarek-hanna/rnd-dotdev/releases/latest"
	releaseDownloadBase = "https://github.com/tarek-hanna/rnd-dotdev/releases/download"
)

type ghRelease struct {
	TagName string `json:"tag_name"`
}

func newUpdateCmd() *cobra.Command {
	var checkOnly bool

	cmd := &cobra.Command{
		Use:   "update",
		Short: "Check for a newer dotdev release and update the binary in place",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 60*time.Second)
			defer cancel()

			out := cmd.OutOrStdout()
			latest, err := fetchLatestTag(ctx)
			if err != nil {
				return err
			}

			current := strings.TrimPrefix(strings.TrimSpace(version.Version), "v")
			latestClean := strings.TrimPrefix(strings.TrimSpace(latest), "v")

			cmp := compareSemver(current, latestClean)
			if cmp >= 0 {
				fmt.Fprintf(out, "dotdev %s is already up to date (latest: %s).\n", current, latestClean)
				return nil
			}

			fmt.Fprintf(out, "Update available: %s -> %s\n", current, latestClean)
			if checkOnly {
				fmt.Fprintln(out, "Run `dotdev update` to install it.")
				return nil
			}

			asset := releaseAssetName()
			if asset == "" {
				return fmt.Errorf("unsupported platform %s/%s for automatic update", runtime.GOOS, runtime.GOARCH)
			}

			exePath, err := os.Executable()
			if err != nil {
				return fmt.Errorf("locate current dotdev binary: %w", err)
			}
			exePath, err = filepath.EvalSymlinks(exePath)
			if err != nil {
				return fmt.Errorf("resolve dotdev binary path: %w", err)
			}

			tmpDir, err := os.MkdirTemp("", "dotdev-update-*")
			if err != nil {
				return fmt.Errorf("create temp directory: %w", err)
			}
			defer os.RemoveAll(tmpDir)

			baseURL := fmt.Sprintf("%s/%s", releaseDownloadBase, latest)
			binPath := filepath.Join(tmpDir, asset)
			sumsPath := filepath.Join(tmpDir, "checksums.txt")

			fmt.Fprintf(out, "Downloading %s (%s)...\n", asset, latest)
			if err := downloadFile(ctx, baseURL+"/"+asset, binPath); err != nil {
				return fmt.Errorf("download %s: %w", asset, err)
			}
			if err := downloadFile(ctx, baseURL+"/checksums.txt", sumsPath); err != nil {
				return fmt.Errorf("download checksums.txt: %w", err)
			}

			if err := verifyChecksum(binPath, sumsPath, asset); err != nil {
				return err
			}

			if err := replaceBinaryAtomic(binPath, exePath); err != nil {
				return fmt.Errorf("replace %s: %w", exePath, err)
			}

			fmt.Fprintf(out, "Updated dotdev to %s (%s).\n", latestClean, exePath)
			return nil
		},
	}

	cmd.Flags().BoolVar(&checkOnly, "check", false, "Only check whether a newer release is available")
	return cmd
}

func fetchLatestTag(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestReleaseAPIURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "dotdev/"+version.Version)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("check latest release: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("check latest release: GitHub API returned HTTP %d", resp.StatusCode)
	}
	var rel ghRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return "", fmt.Errorf("parse latest release response: %w", err)
	}
	if strings.TrimSpace(rel.TagName) == "" {
		return "", fmt.Errorf("latest release response missing tag_name")
	}
	return strings.TrimSpace(rel.TagName), nil
}

func releaseAssetName() string {
	osName := runtime.GOOS
	arch := runtime.GOARCH
	if osName == "darwin" && arch == "amd64" {
		if out, err := exec.Command("sysctl", "-n", "hw.optional.arm64").Output(); err == nil && strings.TrimSpace(string(out)) == "1" {
			arch = "arm64"
		}
	}
	return releaseAssetNameForPlatform(osName, arch)
}

func releaseAssetNameForPlatform(osName, arch string) string {
	switch osName + "/" + arch {
	case "darwin/arm64", "darwin/amd64", "linux/amd64", "linux/arm64":
		return fmt.Sprintf("dotdev-%s-%s", osName, arch)
	default:
		return ""
	}
}

func downloadFile(ctx context.Context, url, dest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "dotdev/"+version.Version)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}

	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func verifyChecksum(binPath, sumsPath, asset string) error {
	sumsData, err := os.ReadFile(sumsPath)
	if err != nil {
		return fmt.Errorf("read checksums.txt: %w", err)
	}
	var expected string
	for _, line := range strings.Split(string(sumsData), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") == asset {
			expected = strings.ToLower(fields[0])
			break
		}
	}
	if expected == "" {
		return fmt.Errorf("checksum entry not found for %s", asset)
	}

	f, err := os.Open(binPath)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if actual != expected {
		return fmt.Errorf("checksum mismatch for %s: expected %s, got %s", asset, expected, actual)
	}
	return nil
}

func replaceBinaryAtomic(src, dest string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	dir := filepath.Dir(dest)
	tmp, err := os.CreateTemp(dir, ".dotdev-update-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return err
	}
	tmpName = ""
	return nil
}

func compareSemver(a, b string) int {
	pa := parseSemver(a)
	pb := parseSemver(b)
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}

func parseSemver(v string) [3]int {
	var out [3]int
	parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(v), "v"), ".")
	for i := 0; i < 3 && i < len(parts); i++ {
		n, err := strconv.Atoi(parts[i])
		if err == nil {
			out[i] = n
		}
	}
	return out
}
