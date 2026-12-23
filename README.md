# SCOP Agent

SCOP Agent shows what is happening in your Star Citizen game right on your screen and on any other device.

- **Overlay on top of the game.** Speed, altitude, fuel, shields, hull, health, oxygen and more, always in view. Place the tiles where you like.
- **Second screen.** Open your ship and character panels on a tablet, phone or second monitor in the browser.
- **Control from the panel.** Turn on lights, toggle systems and use other ship actions from your tablet with one tap.
- **Warning sound** when your health gets critical.
- **English, Russian and Ukrainian.**

## Download

**[Download for Windows](https://github.com/scitizen-net/scop-agent/releases/latest/download/SCOPAgent.exe)** · [Download for Linux](https://github.com/scitizen-net/scop-agent/releases/latest/download/SCOPAgent.bin)

Run the file you downloaded. The SCOP icon appears in the system tray next to the clock. Everything is controlled from that icon.

On Linux, make the file executable first: `chmod +x SCOPAgent.bin`.

## Connect to the game

In Star Citizen, open **Options → Comms, FOIP, VR & Head Tracking** and set **Game Telemetry** to **Yes**. Until you do, SCOP Agent shows this path over the game.

That's it. SCOP Agent finds the game's passphrase by itself, also after you create a new one. If the tray ever says the passphrase is missing or rejected, click **Game Telemetry Passphrase** in that menu to copy it and choose **Paste game passphrase** in the SCOP tray menu. On Linux, pasting needs `xclip`, `xsel` or `wl-paste`.

To control the game from your tablet, also set **Game Telemetry Actions** to **Yes** in the same menu.

## Second screen

Click the SCOP icon in the tray, choose **Open SCOP Agent page** and sign in to [SCOP](https://scop.scitizen.net/agent/). There you can open the ship and character panels on any device and set up the overlay.

The second screen works only when game data sharing is on (see [Your data](#your-data)).

## Tips

- The overlay works best when the game runs in windowed or borderless mode.
- Press **Ctrl+Alt+Home** in the game to show or hide the overlay. You can change the key or turn it off on the SCOP Agent page, in **Settings**.
- To move the tiles, choose **Edit tiles** in the tray menu and drag them on the screen.
- When a new version is out, SCOP Agent tells you in the tray menu. Choose it there to download the new version.

## Your data

- The overlay works entirely on your computer.
- The game passphrase stays on your computer. It is sent only to the game.
- At the first start the agent asks whether you want to share your game data with SCOP. Sharing is voluntary and is off until you choose **Yes**.
- With sharing on, the agent sends to your SCOP account only what the features need: ship and character status and location for the second screen, and balance, contracts and game events for the wallet and organization monitoring on the site.
- With sharing off, no game data leaves your computer and the overlay still works. The agent only checks GitHub for a new version.
- You can withdraw your consent at any time in the tray menu: **Share game data with SCOP**. Data that was already sent can be deleted in your account settings on the SCOP website or by writing to [support@scitizen.net](mailto:support@scitizen.net). The decision to share is yours, and the author of SCOP Agent is not responsible for it.
- Questions and problems: [open an issue](https://github.com/scitizen-net/scop-agent/issues).

---

SCOP Agent is an independent community project. It is not made, endorsed or supported by Cloud Imperium Games or Roberts Space Industries. Star Citizen is a trademark of Cloud Imperium Games.

SCOP Agent is free and open source under the [MIT License](LICENSE). Developers can find build instructions in [BUILDING.md](BUILDING.md).
