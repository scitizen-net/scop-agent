# SCOP Agent integration

SCOP Agent 0.11.0 targets SCCNC 9.0.0: in-game Ops Board orders (plate, then the Comm strip) and the "Opened fire" combat mark need SCCNC 9.0.0; with an older site the agent skips them and works as 0.9.0. The telemetry schema update through the site needs SCCNC 7.11.0 or later; with an older site the agent uses its last saved schema or the built-in one. Free tiles positions of selected diagnostic fields need SCCNC 7.9.6 or later. The site serves one metric catalog and no longer maintains a command switch or a separate response for older clients.

## Connection and permissions

Keep the existing /wp-json/sccnc/v1/copilot/ routes, pairing, account binding, WebRTC and HTTPS transports, layout preferences and tile revisions. A website update never auto-executes a binary.

Game Telemetry Actions is the only command switch. The game profile, authenticated session, current catalog, allowlist, command age and replay checks all apply. An unreadable setting or missing catalog leaves commands unavailable. The presence field actions_ready reports readiness and cannot grant permission.

## Game builds and website data

The agent supports the official Game Telemetry API (Star Citizen SDK 5.0.0, build 13461600 and later), selected only by the numeric manifest changelist in game_install.go. Changing the installation invalidates the session. The agent reads the passphrase from the game profile (GameTelemetryPassphrase in USER/Client/*/Profiles/default/attributes.xml); a pasted passphrase is saved locally (DPAPI on Windows, a user-only file on Linux) and used first until the game rejects it. The passphrase is sent only to the local game service.

The actual channel, independently of the decoder, determines eligibility for LIVE history. Preserve the originating channel and build on queued events. A site must acknowledge scoped telemetry support before the agent uploads telemetry or event batches.
