package openshell

import (
	"testing"

	"gopkg.in/yaml.v3"
)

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

func TestProviderNameFor(t *testing.T) {
	cases := []struct {
		key      string
		ws       string
		wantName string
		wantType string
	}{
		{"OPENROUTER_API_KEY", "", "openrouter", "openrouter"},
		{"GH_TOKEN", "", "github", "github"},
		{"GITHUB_TOKEN", "", "github", "github"},
		{"MY_API_KEY", "", "my-api-key", "my-api-key"},
	}
	for _, tc := range cases {
		gotName, gotType := ProviderNameFor(tc.key, tc.ws)
		if gotName != tc.wantName || gotType != tc.wantType {
			t.Errorf("ProviderNameFor(%q, %q) = (%q, %q), want (%q, %q)",
				tc.key, tc.ws, gotName, gotType, tc.wantName, tc.wantType)
		}
	}

	// Verify workspace+key pairs never collide (e.g. a + B_C vs a-b + C).
	n1, t1 := ProviderNameFor("B_C", "a")
	n2, t2 := ProviderNameFor("C", "a-b")
	if n1 == n2 {
		t.Fatalf("provider ID collision: %q == %q", n1, n2)
	}
	if n1 != t1 || n2 != t2 {
		t.Fatalf("expected profile ID to equal provider type: (%q,%q), (%q,%q)", n1, t1, n2, t2)
	}
}

func TestBuildProfileYAML(t *testing.T) {
	raw := buildProfileYAML(
		"test-id",
		"Name: \"quoted\"\ninjected: true",
		"desc\ninjected: true",
		"inference",
		true,
		"token",
		[]string{"MY_TOKEN"},
		[]string{"api.example.com"},
	)
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("buildProfileYAML produced invalid YAML: %v\n%s", err, raw)
	}
	if _, injected := doc["injected"]; injected {
		t.Fatalf("YAML injection occurred:\n%s", raw)
	}
	if doc["inference_capable"] != true {
		t.Fatalf("expected inference_capable=true, got %v", doc["inference_capable"])
	}

	rawNoInf := buildProfileYAML("id2", "disp", "desc", "source_control", false, "token", []string{"GH_TOKEN"}, []string{"api.github.com"})
	var doc2 map[string]any
	if err := yaml.Unmarshal([]byte(rawNoInf), &doc2); err != nil {
		t.Fatalf("invalid YAML: %v", err)
	}
	if _, ok := doc2["inference_capable"]; ok {
		t.Fatalf("expected inference_capable to be omitted when false:\n%s", rawNoInf)
	}
}
