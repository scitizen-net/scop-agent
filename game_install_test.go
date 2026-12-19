package main

import (
	"os"
	"path/filepath"

	"testing"
)

// Real 4.10 build_manifest.id JSON supplied from a running Star Citizen install.
func TestGameInstallationFromJSONManifest(t *testing.T) {
	root := filepath.Join(t.TempDir(), "LIVE")
	if err := os.MkdirAll(filepath.Join(root, "Bin64"), 0700); err != nil {
		t.Fatal(err)
	}
	manifest := `{
    "Data": {
        "Branch": "sc-alpha-4.10.0",
        "BuildDateStamp": "Wed Nov 18 2026",
        "BuildId": "80cee23f-e14a-4ecd-8ed8-3b32b208fcd0",
        "BuildTimeStamp": "03:19:46 PM CST",
        "Config": "shipping",
        "Platform": "pc",
        "RequestedP4ChangeNum": "13220821",
        "Shelved_Change": "",
        "Tag": "public",
        "Version": "4.10.201.48085"
    }
}`
	if err := os.WriteFile(filepath.Join(root, "build_manifest.id"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(root, "Bin64", "StarCitizen.exe")
	got, err := inspectRunningInstallation(executable)
	if err != nil {
		t.Fatal(err)
	}
	if got.Executable != executable || got.Root != root || got.Channel != "LIVE" || got.Version != "4.10.201.48085" || got.Build != "13220821" || got.Major != 4 {
		t.Fatalf("unexpected JSON manifest parse: %+v", got)
	}
}

func TestGameInstallationRejectsInvalidJSONManifest(t *testing.T) {
	root := filepath.Join(t.TempDir(), "PTU")
	if err := os.MkdirAll(filepath.Join(root, "Bin64"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "build_manifest.id"), []byte(`{"Data":{"Version": }}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := inspectRunningInstallation(filepath.Join(root, "Bin64", "StarCitizen.exe")); err == nil {
		t.Fatal("expected invalid JSON error")
	}
}

// Real 5.0 PTU build_manifest.id JSON supplied from a running Star Citizen install.
func TestGameInstallationFromPTUJSONManifest(t *testing.T) {
	root := filepath.Join(t.TempDir(), "PTU")
	if err := os.MkdirAll(filepath.Join(root, "Bin64"), 0700); err != nil {
		t.Fatal(err)
	}
	manifest := `{ 
    "Data": {
        "Branch": "sc-alpha-5.0.0",
        "BuildDateStamp": "Wed Nov 25 2026",
        "BuildId": "920399e6-cfaf-4fcf-9381-c36c9fc7d667",
        "BuildTimeStamp": "07:03:32 PM CST",
        "Config": "shipping",
        "Platform": "pc",
        "RequestedP4ChangeNum": "13284307",
        "Shelved_Change": "13189109",
        "Tag": "public",
        "Version": "5.0.202.46035"
    }
}`
	if err := os.WriteFile(filepath.Join(root, "build_manifest.id"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(root, "Bin64", "StarCitizen.exe")
	got, err := inspectRunningInstallation(executable)
	if err != nil {
		t.Fatal(err)
	}
	if got.Executable != executable || got.Root != root || got.Channel != "PTU" || got.Version != "5.0.202.46035" || got.Build != "13284307" || got.Major != 5 {
		t.Fatalf("unexpected PTU JSON manifest parse: %+v", got)
	}
}

func TestGameVersionLabelIndependentFromProtocol(t *testing.T) {
	a := &Application{}
	if v := a.gameVersionLabel(); v != "" || a.gameSupportsActionCatalog() {
		t.Fatalf("unknown game must not be labeled or probed: %q", v)
	}
	a.gameInstall = gameInstallation{Channel: "LIVE", Version: "4.10.201.48085", Build: "13220821", Major: 4}
	if v := a.gameVersionLabel(); v != "Star Citizen 4.10-live.13220821" || a.gameSupportsActionCatalog() {
		t.Fatalf("4.10 should display installed build but not probe action RPC: %q", v)
	}
	a.gameInstall = gameInstallation{Channel: "PTU", Version: "5.0.202.46035", Build: "13284307", Major: 5}
	if v := a.gameVersionLabel(); v != "Star Citizen 5.0-ptu.13284307" || a.gameSupportsActionCatalog() {
		t.Fatalf("superseded experimental build should not enable action RPC: %q", v)
	}
	a.gameInstall = gameInstallation{Channel: "EPTU", Version: "5.1.0.20", Major: 5}
	if a.gameSupportsActionCatalog() {
		t.Fatal("unknown 5.1 command API must not be assumed available")
	}
}

// The manifest cannot reliably identify the public patch number. Every
// changelist is displayed accurately without a hand-maintained mapping.
func TestGameVersionAnyBuildUsesManifest(t *testing.T) {
	a := &Application{}
	a.gameInstall = gameInstallation{Channel: "LIVE", Version: "4.10.201.48085", Build: "13299999", Major: 4}
	if got := a.gameVersionLabel(); got != "Star Citizen 4.10-live.13299999" {
		t.Fatalf("new LIVE changelist must come from the running manifest: %q", got)
	}
	a.gameInstall = gameInstallation{Channel: "PTU", Version: "5.0.202.46035", Build: "13329268", Major: 5}
	if got := a.gameVersionLabel(); got != "Star Citizen 5.0-ptu.13329268" {
		t.Fatalf("new PTU changelist must come from the running manifest: %q", got)
	}
	a.gameInstall = gameInstallation{Channel: "PTU", Version: "5.0.202.46035", Build: "not-a-build", Major: 5}
	if got := a.gameVersionLabel(); got != "Star Citizen 5.0-ptu" {
		t.Fatalf("malformed changelist must not be displayed: %q", got)
	}
}
