package main

import (
	"os"
	"path/filepath"
)

// The last pasted game telemetry passphrase is kept on this computer and
// reused until the player pastes a new one. It is never part of AppConfig
// and is never sent to the website.
const passphraseFile = "game-passphrase"

func (a *Application) passphrasePath() string {
	if a.configPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(a.configPath), passphraseFile)
}

func (a *Application) loadPassphrase() string {
	path := a.passphrasePath()
	if path == "" {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	plain, err := unprotectSecret(raw)
	if err != nil || !validPassphrase(string(plain)) {
		logLine("game: saved passphrase unreadable; paste it again")
		return ""
	}
	return string(plain)
}

func (a *Application) storePassphrase(pass string) {
	path := a.passphrasePath()
	if path == "" {
		return
	}
	data, err := protectSecret([]byte(pass))
	if err != nil {
		logLine("game: passphrase could not be protected: " + err.Error())
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		logLine("game: passphrase could not be saved: " + err.Error())
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		logLine("game: passphrase could not be saved: " + err.Error())
	}
}
