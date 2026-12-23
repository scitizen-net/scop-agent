# Building SCOP Agent

Download the [source archive](https://github.com/scitizen-net/scop-agent/releases/download/v0.13.0/SCOPAgent_0.13.0_Offline_Source.zip) or clone this repository, then run:

```sh
sh ./build-release.sh ./dist
```

Requirements: Go 1.24 or later, Python 3 and a POSIX shell. All Go dependencies are included in `vendor/`, so no network access is needed. To use `python` instead of `python3`, set `PYTHON=python`.

The script runs the tests, builds `SCOPAgent.exe` (Windows x64) and `SCOPAgent.bin` (Linux x64) and checks the Windows icon.

On Linux the agent needs X11 or XWayland for the overlay, a StatusNotifierItem tray, and `xclip`, `xsel` or `wl-paste` to paste the game passphrase.

Release files can be checked against `SHA256SUMS.txt` on the release page.

Third-party code in `vendor/` and `hpack/` keeps its own license.
