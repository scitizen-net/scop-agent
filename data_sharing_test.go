package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDataSharingOffUntilAgreed(t *testing.T) {
	dir := t.TempDir()
	a := &Application{configPath: filepath.Join(dir, "config.json"), config: AppConfig{Token: "token"}}
	a.loadDataSharing()
	if a.dataSharingEnabled() || a.dataSharing.Asked {
		t.Fatal("game data sharing must be off and unasked on first start")
	}
	a.setDataSharing(false)
	b := &Application{configPath: a.configPath}
	b.loadDataSharing()
	if b.dataSharingEnabled() || !b.dataSharing.Asked {
		t.Fatalf("declined choice not saved: %+v", b.dataSharing)
	}
	a.setDataSharing(true)
	b.loadDataSharing()
	if !b.dataSharingEnabled() || !b.dataSharing.Asked {
		t.Fatalf("accepted choice not saved: %+v", b.dataSharing)
	}
	if _, err := os.Stat(dataSharingFile(a.configPath) + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("temporary file left behind")
	}
}

func TestDataSharingTextsTranslated(t *testing.T) {
	for _, lang := range []string{"en", "ru", "uk"} {
		msg, ok := dataSharingTexts[lang]
		if !ok || msg[0] == "" || msg[1] == "" {
			t.Fatalf("missing data sharing notice for %s", lang)
		}
		if trayTranslations[lang]["share_data"] == "" {
			t.Fatalf("missing tray label for %s", lang)
		}
	}
}
