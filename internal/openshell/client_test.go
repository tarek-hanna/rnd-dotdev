package openshell

import "testing"

func TestIsRemoteImage(t *testing.T) {
	cases := []struct {
		image string
		want  bool
	}{
		{"ghcr.io/tarek-hanna/rnd-dotdev/openshell-agent:0.1.1", true},
		{"ghcr.io/tarek-hanna/rnd-dotdev/openshell-agent:latest", true},
		{"docker.io/library/ubuntu:26.04", true},
		{"localhost:5000/openshell-agent:dev", true},
		{"localhost/openshell-agent:dev", true},
		{"dotdev/openshell-agent:latest", false},
		{"openshell-agent:latest", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsRemoteImage(tc.image); got != tc.want {
			t.Errorf("IsRemoteImage(%q) = %v, want %v", tc.image, got, tc.want)
		}
	}
}
