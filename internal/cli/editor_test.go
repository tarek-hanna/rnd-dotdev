package cli

import "testing"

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
