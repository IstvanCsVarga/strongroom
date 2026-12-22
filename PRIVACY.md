# Privacy

Strongroom collects nothing. It has no telemetry, no analytics and no crash reports of its own, and the people who make it have no server that it could send anything to. What Microsoft tells them about copies from its Store is [below](#what-microsoft-tells-the-publisher).

## What Strongroom talks to

- **Microsoft's sign-in and Azure:** `login.microsoftonline.com`, `management.azure.com` and your vaults at `*.vault.azure.net`. It signs you in there, and shows and changes what your account may see. If you sign in with your browser, you do that on Microsoft's page, so Strongroom never sees your password. What Microsoft and the owner of your directory keep about this, such as the log of a vault, is up to them: see [Microsoft's privacy statement](https://privacy.microsoft.com/privacystatement).
- **GitHub:** `github.com` and `release-assets.githubusercontent.com`. Strongroom asks there for newer versions when it starts and once a day. GitHub learns the address that the question comes from, and nothing about you or your vaults. You can switch this off in the settings. A copy that the Microsoft Store has installed never asks, because the Store brings the new versions.

Strongroom itself connects to no other address. If your computer is set to use a proxy, all of this goes through it.

If the Azure CLI is on your computer, Strongroom asks `az` for its session: when you sign in with it, and whenever Strongroom starts, unless you have signed in with your browser or signed out. `az` is Microsoft's program. It talks to Microsoft by itself, and tells Microsoft how it is used unless you have [switched that off](https://learn.microsoft.com/cli/azure/azure-cli-configuration).

## What stays on your computer

- **Your settings:** the theme, the columns, how wide you have made them and the parts of the window, the vaults that you have pinned or opened by their address, the subscriptions that you have folded away, your directory, how and as whom to sign in again, and what to do about new versions.
- **Your sign-in,** so that you do not have to sign in every time. It is in the Keychain on macOS, and in an encrypted file on Windows and Linux. Signing out deletes it.
- **What the window needs,** in a folder of its own. On Windows the window is WebView2, which is a part of Windows. If it crashes, it keeps a part of its memory in a file there, which can hold a secret that was on the screen. It [sends that to Microsoft](https://learn.microsoft.com/microsoft-edge/webview2/concepts/data-privacy), if you have allowed Windows to do so.

Apart from that, Strongroom writes no secret to disk or to a log, except into a file that you ask for. A secret that you copy is on your clipboard until Strongroom clears it, after the time in the settings.

## What Microsoft tells the publisher

Whoever publishes an app in the Microsoft Store gets figures about it from Microsoft: how many people got it and in which countries, on how many devices and for how long it is used, and how often it crashed or stopped answering, with the place in the program where that happened. Microsoft takes these from Windows and from the Store, not from Strongroom. From a computer with a Windows Insider build, Microsoft can add a copy of a part of the app's memory at that moment, and a secret that the app held then can be in it. How much Windows shares is up to you: see "Diagnostics & feedback" in the settings of Windows.

None of this is so for a copy from GitHub, Homebrew or another place.

## Questions

Ask in an [issue](https://github.com/IstvanCsVarga/strongroom/issues). To report a security problem, see [SECURITY.md](SECURITY.md). The [threat model](docs/threat-model.md) says how all of this is tested.
