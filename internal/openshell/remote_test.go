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
