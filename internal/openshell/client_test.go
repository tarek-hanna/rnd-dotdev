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
		{"MY_API_KEY", "", "my-api-key", "generic"},
		{"OPENROUTER_API_KEY", "work-a", "dotdev-ws-work-a-openrouter-api-key", "generic"},
		{"GH_TOKEN", "work-a", "dotdev-ws-work-a-gh-token", "generic"},
	}
	for _, tc := range cases {
		gotName, gotType := ProviderNameFor(tc.key, tc.ws)
		if gotName != tc.wantName || gotType != tc.wantType {
			t.Errorf("ProviderNameFor(%q, %q) = (%q, %q), want (%q, %q)",
				tc.key, tc.ws, gotName, gotType, tc.wantName, tc.wantType)
		}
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
