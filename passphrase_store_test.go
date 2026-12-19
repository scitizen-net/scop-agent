package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPassphrasePersistsUntilReplaced(t *testing.T) {
	dir := t.TempDir()
	a := &Application{configPath: filepath.Join(dir, "config.json")}
	if got := a.loadPassphrase(); got != "" {
		t.Fatalf("unexpected passphrase %q", got)
	}
	a.storePassphrase("game pass 123")
	info, err := os.Stat(a.passphrasePath())
	if err != nil {
		t.Fatal(err)
	}
	// Windows reports no Unix permission bits; there the file is protected by DPAPI.
	if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		t.Fatalf("passphrase file readable by others: %v", info.Mode())
	}
	restarted := &Application{configPath: a.configPath}
	if got := restarted.loadPassphrase(); got != "game pass 123" {
		t.Fatalf("passphrase not restored: %q", got)
	}
	restarted.storePassphrase("new pass")
	if got := restarted.loadPassphrase(); got != "new pass" {
		t.Fatalf("new passphrase not saved: %q", got)
	}
	if err := os.WriteFile(a.passphrasePath(), []byte("\x01bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := a.loadPassphrase(); got != "" {
		t.Fatalf("invalid passphrase accepted: %q", got)
	}
}

func TestDetectedGameReusesSavedPassphrase(t *testing.T) {
	a := &Application{gamePassphrase: "saved-pass"}
	g := gameInstallation{Executable: "StarCitizen.exe", Build: "13461600"}
	a.replaceSessionLocked(g, a.gamePassphrase)
	if a.session == nil || a.session.passphrase != "saved-pass" || a.session.protocol != protocolTelemetry {
		t.Fatalf("saved passphrase not used: %+v", a.session)
	}
}

func TestPassphraseReadFromGameProfile(t *testing.T) {
	root := filepath.Join(t.TempDir(), "LIVE")
	old := filepath.Join(root, "USER", "Client", "0", "Profiles", "default")
	newer := filepath.Join(root, "USER", "Client", "1", "profiles", "Default")
	for _, dir := range []string{old, newer} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(dir, body string) {
		if err := os.WriteFile(filepath.Join(dir, "attributes.xml"), []byte("<Attributes Version=\"35\">"+body+"</Attributes>"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(old, `<Attr name="GameTelemetryPassphrase" value="old-pass"/>`)
	write(newer, `<Attr name="GameTelemetryEnabled" value="1"/><Attr name="GameTelemetryTriggerActions" value="1"/><Attr name="GameTelemetryPassphrase" value="pilot&amp;vanguard"/>`)
	future := time.Now().Add(time.Minute)
	if err := os.Chtimes(filepath.Join(newer, "attributes.xml"), future, future); err != nil {
		t.Fatal(err)
	}
	p := readGameProfile(gameInstallation{Root: root, Build: "13461600"})
	if p.passphrase != "pilot&vanguard" || !p.actions {
		t.Fatalf("profile not read: %+v", p)
	}
	if p := readGameProfile(gameInstallation{Root: root, Build: "13461599"}); p.passphrase != "" {
		t.Fatal("profile read for an unsupported build")
	}
	for body, want := range map[string]string{
		`<Attr name="GameTelemetryPassphrase" value="  "/>`:      "",
		`<Attr name="GameTelemetryPassphrase" value="pilot-é"/>`: "",
		`<Attr name="Other" value="x"/>`:                         "",
	} {
		if got := profilePassphrase(strings.NewReader("<Attributes>" + body + "</Attributes>")); got != want {
			t.Fatalf("%s: got %q", body, got)
		}
	}
}

func TestPassphraseChoice(t *testing.T) {
	a := &Application{}
	if got := a.effectivePassphraseLocked("profile-pass"); got != "profile-pass" {
		t.Fatal(got)
	}
	a.gamePassphrase = "pasted-pass"
	if got := a.effectivePassphraseLocked("profile-pass"); got != "pasted-pass" {
		t.Fatal(got)
	}
	a.rejectedPassphrase = "pasted-pass"
	if got := a.effectivePassphraseLocked("profile-pass"); got != "profile-pass" {
		t.Fatal("rejected paste kept:", got)
	}
	a.rejectedPassphrase = "profile-pass"
	a.gamePassphrase = ""
	if got := a.effectivePassphraseLocked("profile-pass"); got != "" {
		t.Fatal("rejected profile passphrase retried")
	}
}
