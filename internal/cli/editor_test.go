package cli

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestBuildEditorRemoteURIs(t *testing.T) {
	host := "openshell-dotdev-rnd-dotdev.default"

	gotVS := buildVSCodeRemoteURI(host, "/workspace/projects")
	wantVS := "vscode-remote://ssh-remote+openshell-dotdev-rnd-dotdev.default/workspace/projects"
	if gotVS != wantVS {
		t.Fatalf("buildVSCodeRemoteURI = %q, want %q", gotVS, wantVS)
	}

	gotVSFrag := buildVSCodeRemoteURI(host, "/workspace/projects/issue#123")
	wantVSFrag := "vscode-remote://ssh-remote+openshell-dotdev-rnd-dotdev.default/workspace/projects/issue%23123"
	if gotVSFrag != wantVSFrag {
		t.Fatalf("buildVSCodeRemoteURI (fragment) = %q, want %q", gotVSFrag, wantVSFrag)
	}

	gotZed := buildZedRemoteURI(host, "/workspace/projects")
	wantZed := "ssh://openshell-dotdev-rnd-dotdev.default/workspace/projects"
	if gotZed != wantZed {
		t.Fatalf("buildZedRemoteURI = %q, want %q", gotZed, wantZed)
	}

	gotZedFrag := buildZedRemoteURI(host, "/workspace/projects/issue#123")
	wantZedFrag := "ssh://openshell-dotdev-rnd-dotdev.default/workspace/projects/issue%23123"
	if gotZedFrag != wantZedFrag {
		t.Fatalf("buildZedRemoteURI (fragment) = %q, want %q", gotZedFrag, wantZedFrag)
	}
}

func TestIsSandboxRunning(t *testing.T) {
	cases := []struct {
		status string
		want   bool
	}{
		{"running", true},
		{"Running", true},
		{"  READY  ", true},
		{"ready", true},
		{"stopped", false},
		{"missing", false},
		{"", false},
		{"   ", false},
	}
	for _, tc := range cases {
		if got := isSandboxRunning(tc.status); got != tc.want {
			t.Errorf("isSandboxRunning(%q) = %v, want %v", tc.status, got, tc.want)
		}
	}
}

func TestEditorFallbackPathsForOS(t *testing.T) {
	home := "/home/dev"
	cases := []struct {
		name   string
		goos   string
		editor string
		want   []string
	}{
		{"darwin code", "darwin", "code", []string{macOSVSCodeBin}},
		{"darwin zed", "darwin", "zed", []string{macOSZedBin}},
		{"linux code", "linux", "code", []string{"/usr/bin/code", "/snap/bin/code"}},
		{"linux zed", "linux", "zed", []string{filepath.Join(home, ".local", "bin", "zed")}},
		{"other", "windows", "code", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := editorFallbackPathsForOS(tc.goos, tc.editor, home); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("editorFallbackPathsForOS(%q, %q, %q) = %v, want %v", tc.goos, tc.editor, home, got, tc.want)
			}
		})
	}
}
