package openshell

import "testing"

func TestResolveRemoteTarget(t *testing.T) {
	cases := []struct {
		name      string
		arg       string
		portOvr   int
		httpsOvr  int
		wantName  string
		wantPort  int
		wantHTTPS int
		wantErr   bool
	}{
		{name: "opencode preset", arg: "opencode", wantName: "opencode", wantPort: 4096, wantHTTPS: 8443},
		{name: "opencode preset uppercase", arg: "OPENCODE", wantName: "opencode", wantPort: 4096, wantHTTPS: 8443},
		{name: "preset with overrides", arg: "opencode", portOvr: 5000, httpsOvr: 9443, wantName: "opencode", wantPort: 5000, wantHTTPS: 9443},
		{name: "numeric port", arg: "3000", wantName: "port-3000", wantPort: 3000, wantHTTPS: 3000},
		{name: "agy not a port preset", arg: "agy", wantErr: true},
		{name: "invalid name", arg: "unknown-agent", wantErr: true},
		{name: "port out of range", arg: "70000", wantErr: true},
		{name: "empty arg", arg: "  ", wantErr: true},
		{name: "override out of range", arg: "opencode", httpsOvr: 99999, wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveRemoteTarget(tc.arg, tc.portOvr, tc.httpsOvr)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Name != tc.wantName || got.Port != tc.wantPort || got.HTTPSPort != tc.wantHTTPS {
				t.Fatalf("got %+v, want name=%q port=%d https=%d", got, tc.wantName, tc.wantPort, tc.wantHTTPS)
			}
		})
	}
}

func TestParsePortMapping(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    PortMapping
		wantErr bool
	}{
		{name: "single port", raw: "4200", want: PortMapping{HostPort: 4200, SandboxPort: 4200}},
		{name: "with whitespace", raw: " 6060 ", want: PortMapping{HostPort: 6060, SandboxPort: 6060}},
		{name: "matching host and sandbox", raw: "4200:4200", want: PortMapping{HostPort: 4200, SandboxPort: 4200}},
		{name: "unequal remapping rejected", raw: "6060:3000", wantErr: true},
		{name: "empty", raw: "   ", wantErr: true},
		{name: "non-numeric", raw: "abc", wantErr: true},
		{name: "zero port", raw: "0", wantErr: true},
		{name: "out of range", raw: "65536", wantErr: true},
		{name: "sandbox out of range", raw: "4200:70000", wantErr: true},
		{name: "non-loopback prefix rejected", raw: "0.0.0.0:4200:4200", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParsePortMapping(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got %+v", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestParsePortMappingsRejectsDuplicates(t *testing.T) {
	got, err := ParsePortMappings([]string{"4200", "6060"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 2 || got[0].String() != "127.0.0.1:4200->4200" || got[1].String() != "127.0.0.1:6060->6060" {
		t.Fatalf("unexpected mappings: %+v", got)
	}

	if _, err := ParsePortMappings([]string{"4200", "4200:4200"}); err == nil {
		t.Fatal("expected error for duplicate host port 4200")
	}
}
