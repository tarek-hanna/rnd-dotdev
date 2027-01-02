package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"dotdev/internal/openshell"
	"dotdev/internal/web"
)

const (
	defaultWebPortStart = 7777
	defaultWebPortEnd   = 7799
)

func newWebCmd() *cobra.Command {
	var (
		portFlag      int
		remoteFlag    bool
		httpsPortFlag int
		readOnlyFlag  bool
		noOpenFlag    bool
	)

	cmd := &cobra.Command{
		Use:   "web",
		Short: "Start the Mission Control web dashboard in the foreground",
		Long: `Starts dotdev's embedded Mission Control web dashboard strictly on 127.0.0.1.
Pass --remote to also expose the dashboard privately over your tailnet via
'tailscale serve' (HTTPS only, never Funnel). Generates a one-time pairing QR
code and short code on startup; press Ctrl+C to stop and clean up Tailscale Serve.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if portFlag < 0 || portFlag > 65535 {
				return &exitError{code: 2, err: fmt.Errorf("invalid --port %d (must be between 1 and 65535)", portFlag)}
			}
			if httpsPortFlag < 0 || httpsPortFlag > 65535 {
				return &exitError{code: 2, err: fmt.Errorf("invalid --https-port %d (must be between 1 and 65535)", httpsPortFlag)}
			}
			if httpsPortFlag > 0 && !remoteFlag {
				return &exitError{code: 2, err: fmt.Errorf("--https-port requires --remote")}
			}

			ln, boundPort, err := listenLoopbackWeb(portFlag)
			if err != nil {
				return err
			}
			defer ln.Close()

			localURL := fmt.Sprintf("http://localhost:%d", boundPort)
			remoteURL := ""
			var (
				tsBin     string
				httpsPort int
			)

			ctx, stopSig := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stopSig()

			if remoteFlag {
				tsBin, err = openshell.LookPathTailscale()
				if err != nil {
					return err
				}
				dnsName, err := openshell.TailscaleDNSName(ctx, tsBin)
				if err != nil {
					return err
				}
				globCfg, _ := openshell.LoadConfig()
				activeServePorts := tailscaleServeHTTPSPorts(ctx, tsBin)
				remoteKey := webRemoteKey(boundPort)
				httpsPort = httpsPortFlag
				if httpsPort == 0 {
					httpsPort, err = pickWebHTTPSPort(globCfg, activeServePorts)
					if err != nil {
						return err
					}
				} else {
					if err := checkWebHTTPSPortConflict(globCfg, remoteKey, httpsPort, activeServePorts); err != nil {
						return err
					}
				}
				if err := openshell.TailscaleServeStart(ctx, tsBin, httpsPort, boundPort); err != nil {
					return err
				}
				if httpsPort == 443 {
					remoteURL = fmt.Sprintf("https://%s", dnsName)
				} else {
					remoteURL = fmt.Sprintf("https://%s:%d", dnsName, httpsPort)
				}
				defer func() {
					teardownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					if err := openshell.TailscaleServeStop(teardownCtx, tsBin, httpsPort); err != nil {
						fmt.Fprintf(cmd.ErrOrStderr(), "Warning: failed to stop tailscale serve on :%d: %v\n", httpsPort, err)
					} else {
						fmt.Fprintf(cmd.OutOrStdout(), "Stopped tailscale serve on :%d.\n", httpsPort)
					}
					if err := unregisterWebRemote(boundPort); err != nil {
						fmt.Fprintf(cmd.ErrOrStderr(), "Warning: failed to remove web remote mapping %s: %v\n", remoteKey, err)
					}
				}()
				if err := registerWebRemote(boundPort, httpsPort, remoteURL); err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "Warning: failed to persist web remote mapping %s: %v\n", remoteKey, err)
				}
			}

			sessionsPath, _ := openshell.WebSessionsPath()
			srv, err := web.NewServer(web.Options{
				Service:      web.NewDefaultService(),
				SessionsPath: sessionsPath,
				ReadOnly:     readOnlyFlag,
				LocalURL:     localURL,
				RemoteURL:    remoteURL,
				BaseContext:  ctx,
				OnRevoke: func(newPairing web.PairingCode) {
					printRevokePairing(cmd.OutOrStdout(), newPairing)
				},
			})
			if err != nil {
				return fmt.Errorf("initialize web server: %w", err)
			}
			defer srv.Close()

			primaryURL := localURL
			if remoteURL != "" {
				primaryURL = remoteURL
			}
			pairing, err := srv.Auth().GeneratePairing(primaryURL)
			if err != nil {
				return fmt.Errorf("generate pairing code: %w", err)
			}
			termQR, err := web.RenderTerminalQR(pairing.URL)
			if err != nil {
				return fmt.Errorf("render pairing QR: %w", err)
			}

			printWebBanner(cmd.OutOrStdout(), localURL, remoteURL, readOnlyFlag, pairing, termQR)

			if !noOpenFlag {
				openBrowserURL(localURL)
			}

			httpSrv := &http.Server{
				Handler:           srv.Handler(),
				BaseContext:       func(net.Listener) context.Context { return ctx },
				ReadHeaderTimeout: 10 * time.Second,
			}

			errCh := make(chan error, 1)
			go func() {
				if serveErr := httpSrv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
					errCh <- serveErr
					return
				}
				errCh <- nil
			}()

			select {
			case <-ctx.Done():
				fmt.Fprintln(cmd.OutOrStdout(), "\nShutting down dotdev web...")
				srv.Close()
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = httpSrv.Shutdown(shutdownCtx)
				return <-errCh
			case serveErr := <-errCh:
				return serveErr
			}
		},
	}

	cmd.Flags().IntVar(&portFlag, "port", 0, "Loopback port to bind (default: 7777, or next free port up to 7799)")
	cmd.Flags().BoolVar(&remoteFlag, "remote", false, "Expose dashboard privately over Tailscale HTTPS (tailscale serve)")
	cmd.Flags().IntVar(&httpsPortFlag, "https-port", 0, "Tailscale HTTPS port to serve on (requires --remote)")
	cmd.Flags().BoolVar(&readOnlyFlag, "read-only", false, "Disable all mutating dashboard controls (monitoring mode)")
	cmd.Flags().BoolVar(&noOpenFlag, "no-open", false, "Do not automatically open the dashboard in your browser")
	return cmd
}

func listenLoopbackWeb(explicitPort int) (net.Listener, int, error) {
	if explicitPort > 0 {
		addr := fmt.Sprintf("127.0.0.1:%d", explicitPort)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return nil, 0, fmt.Errorf("bind %s: %w", addr, err)
		}
		return ln, explicitPort, nil
	}
	for p := defaultWebPortStart; p <= defaultWebPortEnd; p++ {
		addr := fmt.Sprintf("127.0.0.1:%d", p)
		ln, err := net.Listen("tcp", addr)
		if err == nil {
			return ln, p, nil
		}
	}
	return nil, 0, fmt.Errorf("no free loopback port found between %d and %d; specify --port", defaultWebPortStart, defaultWebPortEnd)
}

func webRemoteKey(boundPort int) string {
	return fmt.Sprintf("web:%d", boundPort)
}

func registerWebRemote(boundPort, httpsPort int, remoteURL string) error {
	cfg, err := openshell.LoadConfig()
	if err != nil {
		return err
	}
	if cfg.Remotes == nil {
		cfg.Remotes = make(map[string]openshell.RemoteEntry)
	}
	cfg.Remotes[webRemoteKey(boundPort)] = openshell.RemoteEntry{
		Name:      fmt.Sprintf("web-%d", boundPort),
		Port:      boundPort,
		HTTPSPort: httpsPort,
		URL:       remoteURL,
		UpdatedAt: time.Now().UTC(),
	}
	return cfg.Save()
}

func unregisterWebRemote(boundPort int) error {
	cfg, err := openshell.LoadConfig()
	if err != nil {
		return err
	}
	if cfg.Remotes == nil {
		return nil
	}
	key := webRemoteKey(boundPort)
	if _, exists := cfg.Remotes[key]; !exists {
		return nil
	}
	delete(cfg.Remotes, key)
	return cfg.Save()
}

func tailscaleServeHTTPSPorts(ctx context.Context, tsBin string) map[int]struct{} {
	if strings.TrimSpace(tsBin) == "" {
		return nil
	}
	queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(queryCtx, tsBin, "serve", "status", "--json")
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return parseTailscaleServeHTTPSPorts(out)
}

func parseTailscaleServeHTTPSPorts(raw []byte) map[int]struct{} {
	used := make(map[int]struct{})
	if len(bytes.TrimSpace(raw)) == 0 {
		return used
	}
	var status struct {
		TCP map[string]json.RawMessage `json:"TCP"`
		Web map[string]json.RawMessage `json:"Web"`
	}
	if err := json.Unmarshal(raw, &status); err != nil {
		return used
	}
	for portKey := range status.TCP {
		if p, err := strconv.Atoi(strings.TrimSpace(portKey)); err == nil && p >= 1 && p <= 65535 {
			used[p] = struct{}{}
		}
	}
	for hostPort := range status.Web {
		hp := strings.TrimSpace(hostPort)
		if hp == "" {
			continue
		}
		if _, portStr, err := net.SplitHostPort(hp); err == nil {
			if p, err := strconv.Atoi(portStr); err == nil && p >= 1 && p <= 65535 {
				used[p] = struct{}{}
			}
		} else if !strings.Contains(hp, ":") {
			used[443] = struct{}{}
		}
	}
	return used
}

func pickWebHTTPSPort(globCfg *openshell.Config, activeServePorts map[int]struct{}) (int, error) {
	used := make(map[int]struct{})
	if globCfg != nil {
		for _, r := range globCfg.Remotes {
			if r.HTTPSPort > 0 {
				used[r.HTTPSPort] = struct{}{}
			}
		}
	}
	for p := range activeServePorts {
		if p > 0 {
			used[p] = struct{}{}
		}
	}
	for p := 8443; p <= 8543; p++ {
		if _, taken := used[p]; !taken {
			return p, nil
		}
	}
	return 0, fmt.Errorf("no free Tailscale HTTPS port found between 8443 and 8543; specify --https-port")
}

func checkWebHTTPSPortConflict(globCfg *openshell.Config, selfKey string, httpsPort int, activeServePorts map[int]struct{}) error {
	var ownedBySelf bool
	if globCfg != nil {
		for key, r := range globCfg.Remotes {
			if key == selfKey {
				if r.HTTPSPort == httpsPort {
					ownedBySelf = true
				}
				continue
			}
			if r.HTTPSPort == httpsPort {
				return fmt.Errorf("Tailscale HTTPS port %d is already in use by remote %q (pass --https-port <other>)", httpsPort, key)
			}
		}
	}
	if _, taken := activeServePorts[httpsPort]; taken && !ownedBySelf {
		return fmt.Errorf("Tailscale HTTPS port %d is already served by an active tailscale serve mapping (pass --https-port <other>)", httpsPort)
	}
	return nil
}

func printWebBanner(out io.Writer, localURL, remoteURL string, readOnly bool, pairing web.PairingCode, termQR string) {
	fmt.Fprintln(out, "dotdev Mission Control")
	fmt.Fprintf(out, "  Local:        %s\n", localURL)
	if remoteURL != "" {
		fmt.Fprintf(out, "  Remote:       %s (Tailscale private HTTPS)\n", remoteURL)
	}
	if readOnly {
		fmt.Fprintln(out, "  Mode:         read-only")
	}
	fmt.Fprintf(out, "  Pairing code: %s (expires at %s)\n", pairing.ShortCode, pairing.ExpiresAt.Local().Format(time.Kitchen))
	fmt.Fprintln(out, "\nScan QR code to pair your browser (or enter the pairing code at /login):")
	fmt.Fprint(out, termQR)
	fmt.Fprintln(out, "Press Ctrl+C to stop.")
}

func printRevokePairing(out io.Writer, pairing web.PairingCode) {
	termQR, err := web.RenderTerminalQR(pairing.URL)
	var buf bytes.Buffer
	fmt.Fprintln(&buf, "\nAll sessions were revoked. Generated a fresh pairing code:")
	fmt.Fprintf(&buf, "  Pairing code: %s (expires at %s)\n", pairing.ShortCode, pairing.ExpiresAt.Local().Format(time.Kitchen))
	if err == nil {
		fmt.Fprintln(&buf, "\nScan QR code to re-pair your browser (or enter the pairing code at /login):")
		fmt.Fprint(&buf, termQR)
	}
	_, _ = io.WriteString(out, buf.String())
}

func browserOpenerForOS(goos, display, waylandDisplay string) string {
	switch goos {
	case "darwin":
		return "open"
	case "linux":
		if strings.TrimSpace(display) != "" || strings.TrimSpace(waylandDisplay) != "" {
			return "xdg-open"
		}
		return ""
	default:
		return ""
	}
}

func openBrowserURL(target string) {
	opener := browserOpenerForOS(runtime.GOOS, os.Getenv("DISPLAY"), os.Getenv("WAYLAND_DISPLAY"))
	if opener == "" {
		return
	}
	bin, err := exec.LookPath(opener)
	if err != nil {
		return
	}
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	_ = exec.Command(bin, target).Start()
}
