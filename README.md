<p align="center">
  <img src="build/icon.svg" width="96" height="96" alt="">
</p>
<h1 align="center">Strongroom</h1>
<p align="center">
  A desktop app for Azure Key Vault, on macOS, Windows and Linux.
</p>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/dark.png">
  <img src="docs/images/light.png" alt="An open vault with its secrets. One has just been copied, and a line at the bottom counts down until the clipboard is cleared.">
</picture>

- **Find a vault by typing a part of its name.** All vaults that Azure shows you are listed at once, across subscriptions. Paste the address of a secret, and you are there.
- **Filter the vaults by subscription, resource group and region.** The list then shows those that fit, also among the pinned ones, and together with what you type.
- **Find a secret without knowing its vault.** When you ask for it, Strongroom reads the lists of all your vaults, which have names, dates and tags, and keeps the names to search in, with when each thing expires and whether it is enabled. It reads no value for that, and tells you which vaults did not let it look.
- **See what expires, in all vaults at once.** The same look lists what has expired and what expires in the next 30 days, each with the nearest to today first, and what has no expiry date at all. What is disabled says so.
- **Copy a secret without showing it.** The clipboard is cleared after 30 seconds, or after a time that you choose.
- **See secrets, keys and certificates** with their versions, dates and tags, in the columns that you choose. Drag the line between two headings to make a column wider or narrower. Search forgives typos, and takes regular expressions.
- **Give each part of the window the room that you want.** Drag the edge of the list of vaults or of an item's details, or move it with the arrow keys. A double click puts it back.
- **Create and change secrets.** Strongroom can make up a strong value for you, and import many secrets from a CSV file, or save them to one. If somebody saved a wrong value, make an older version the current one again. Save certificates as files, also as a `.pfx` with the private key.
- **Copy secrets to another vault.** One secret, or all that the list shows, goes there with its current value, content type, tags and dates, and no value passes through a file. What the other vault has already stays as it is. Under another name, a copy can stay in its vault.
- **Compare two vaults.** Strongroom puts their secrets side by side, and marks what only one of them has and where expiry, state, content type or tags differ. When you ask for it, it reads the values and tells you which are the same and which are not, without showing one. What is missing can be copied over.
- **Delete secrets, and bring them back.** Strongroom only deletes what Azure still keeps for a while.
- **Make keys and certificates, and delete them.** A new key is an RSA or an EC key, of the size or on the curve that you choose. A key gets a new version of its own kind, and its older versions stay, so what was encrypted with them can still be read. A new certificate signs itself: Strongroom asks no certificate authority for one. A certificate that you have as a PFX or a PEM file, with its private key, can be imported. A certificate is deleted with its key and its secret. As with a secret, Strongroom only deletes what Azure still keeps for a while.
- **Work on several secrets at once.** Select rows with a click while you hold ⌘ or Shift, on Windows and Linux Ctrl or Shift, then copy them to another vault, save them to a file, switch them on or off, or delete them. Strongroom asks once for all of them. One question before it switches or deletes is for at most 50 secrets, and names each of them. Afterwards it names every secret that it has changed, the one where it stopped, those that it has not tried, and those that it has left as they are because they have changed since the question or have two versions from the same second. Of those that were switched so already, belong to a certificate, could not be brought back or are not in the vault, it says how many there are, with the first twelve names.
- **See everything that is deleted in a vault.** One list has its deleted secrets, keys and certificates, with the day on which Azure removes each for good. Bring one back, or purge it if it holds a name that you need: Strongroom cannot undo that, and a vault with purge protection does not allow it.
- **Learn why a vault refuses you.** If you manage it, you can give yourself access, or let your address through its firewall, right there.
- **Activate a role that you only get for a time.** Where a vault from your list refuses you, and your company has a role for you in Microsoft Entra Privileged Identity Management that opens it or a part of it, choose the role right there, with how long you need it and why. Strongroom shows where the role will be active, and what it opens if that is not all of the vault, before it asks Azure for it.
- **Give yourself an access policy.** Where a vault from your list uses access policies and they keep you out, or do not let you read or change something in it, and you manage the vault, tick what you need right there: reading, writing or deleting, for secrets, keys and certificates. Strongroom adds that to what your policy allows already and takes nothing away, and no tick allows purging. Before it changes anything, it tells you all that the policy will allow then. Afterwards, what the policy lets you read of the vault shows up by itself. Nothing else does: no value is read and no change is tried again until you ask.
- **Open a terminal for a vault.** Your system's own terminal opens in a new window, with the vault's name in `KEY_VAULT_NAME`, its subscription in `AZURE_SUBSCRIPTION_ID` and your tenant in `AZURE_TENANT_ID`. `az` in it is your own, with its own sign-in: Strongroom gives the terminal no sign-in and no secret.
- **Keep to the rules of your company.** An administrator can set for a whole computer which app Strongroom signs in as, that it does not look for new versions or does not install them, how long a copied secret stays at most, and that no secret goes into a file. The settings show what is set by your organization. [How to set such rules](docs/ADMINISTRATORS.md).

Your company does not have to register an app for it, though [it can](docs/TROUBLESHOOTING.md#signing-in), and you do not need the Azure CLI.

## Install

Get the file for your computer from the [releases page](https://github.com/IstvanCsVarga/strongroom/releases):

| Computer | File |
|---|---|
| macOS 13 or newer, Apple silicon or Intel | `Strongroom-*.dmg` |
| Windows 10 or 11, x64 or ARM | `Strongroom-*-setup.exe`, or from the [Microsoft Store](https://apps.microsoft.com/detail/9MWN6S0T16NX) |
| Ubuntu 24.04, Debian 13, or newer | `strongroom_*_amd64.deb`, on ARM `strongroom_*_arm64.deb` |
| Fedora | `strongroom_*_amd64.rpm`, on ARM `strongroom_*_arm64.rpm` |

After 2.0.0, Strongroom tells you when there is a newer version. On macOS and Windows it can also install it, either when you say so or always when you quit. Choose that in the settings, or switch it all off there. On Linux, install the new package.

Version 2.0.0 cannot do any of this yet. To hear of new ones, choose **Watch**, then **Custom** and **Releases** at the top of this page.

### macOS

Open the disk image and drag Strongroom to Applications. Or use [Homebrew](https://brew.sh):

```sh
brew install --cask istvancsvarga/tap/strongroom
```

Strongroom is not signed with a certificate from Apple yet, so macOS refuses to open it the first time:

1. Open Strongroom. When macOS says that it cannot check the app, choose **Done**.
2. In System Settings, go to **Privacy & Security** and scroll down to **Security**. Choose **Open Anyway** next to Strongroom. The button is there for about an hour.
3. Confirm with the password of your Mac.

If you download a new version yourself, macOS wants this again. After every update you have to sign in again.

### Windows

The easiest way is the [Microsoft Store](https://apps.microsoft.com/detail/9MWN6S0T16NX), where Strongroom is called "Strongroom for Azure Key Vault". Microsoft has tried and signed that copy, so Windows does not warn about it, and the Store installs its new versions.

Or run the installer from the releases page. It needs no administrator, and installs Strongroom only for you. If your PC does not have WebView2 yet, it gets that from Microsoft. It is not signed yet, so Windows may say that it protected your PC. Then choose **More info** and **Run anyway**.

### Linux

```sh
sudo apt install ./strongroom_*_amd64.deb   # Ubuntu, Debian
sudo dnf install ./strongroom_*_amd64.rpm   # Fedora
```

### Check a download

GitHub signs where every file was built. The [GitHub CLI](https://cli.github.com) checks that:

```sh
gh attestation verify Strongroom-*.dmg --repo IstvanCsVarga/strongroom
```

After 2.0.0, the owner also signs the checksums of each release. With [the owner's key](internal/update/signers) and `SHA256SUMS` and `SHA256SUMS.sig` from the release:

```sh
ssh-keygen -Y verify -f signers -I strongroom -n strongroom-release -s SHA256SUMS.sig < SHA256SUMS
shasum -a 256 --check --ignore-missing SHA256SUMS
```

## Sign in

Choose **Sign in with your browser**, which opens Microsoft's own sign-in page. It may say "Microsoft Azure CLI", because Strongroom signs in under that name. If you have already run `az login`, Strongroom starts with that session.

What you can do in a vault depends on your roles there:

| To | You need |
|---|---|
| see a vault in the list | any role that can read it in the Azure portal, such as Reader |
| read secrets | Key Vault Secrets User |
| create, change, delete, bring back and purge secrets | Key Vault Secrets Officer |
| create keys and give them new versions, delete, bring back and purge keys | Key Vault Crypto Officer |
| create, import, delete, bring back and purge certificates | Key Vault Certificates Officer |
| see keys and certificates | Key Vault Reader |
| save a certificate with its private key | Key Vault Certificate User |

A vault that Azure does not list for you can still be opened: type its full name where it says **Find a vault**.

Vaults with access policies instead of roles work as well. If something does not, see [Troubleshooting](docs/TROUBLESHOOTING.md).

## Shortcuts

Use Ctrl instead of ⌘ on Windows and Linux.

| | |
|---|---|
| ⌘K | Find a vault |
| ⌘F | Find something in the open vault |
| ⇧⌘C | Copy the chosen secret |
| ⌘N | New secret |
| ⌘R | Refresh |
| ⌘A | Select everything that the list shows, while the list has the keyboard |
| ⌘ or ⇧ with a click, ⇧ with ↑ or ↓ | Select several rows |
| ⌘W | Close the vault |
| ⌘T | Open a terminal for the open vault |
| ⌘, | Settings |
| ⇧F10 | The menu that a right click opens |

A right click on a vault, on a tab or on something in a vault opens a menu with what you can do there.

## Security

- Strongroom talks to Azure and to Microsoft's sign-in. To find newer versions, it also asks GitHub when it starts and once a day, unless you switch that off. It sends nothing about you or your vaults there, and collects nothing.
- It only tells you about a version, and only installs one, if its owner has signed it with a key that is not on GitHub.
- It never writes a secret to disk or to a log, except into a file that you ask for.
- A copied secret goes from Azure to the clipboard without passing through the window. Clipboard histories are asked to skip it.
- Your sign-in is kept in the Keychain on macOS, and in an encrypted file on Windows and Linux. On Linux, the key to it is gone after a restart.
- Nothing changes in Azure before you have said yes in a dialog of your system.

The [threat model](docs/threat-model.md) says what Strongroom protects against, how that is tested, and what it cannot do. Nobody from outside has audited it yet. To report a problem, see [SECURITY.md](SECURITY.md). [PRIVACY.md](PRIVACY.md) says what leaves your computer and what stays on it.

## If you know Key Vault Explorer

Up to version 1, this was Key Vault Explorer, an app in C#. Strongroom is written from scratch in Go and takes over no settings or pinned vaults. The two can be installed side by side. The last version of the old app is [1.0.9](https://github.com/IstvanCsVarga/strongroom/releases/tag/v1.0.9), and its code is in [that tag](https://github.com/IstvanCsVarga/strongroom/tree/v1.0.9).

## Help and contribute

- [Troubleshooting](docs/TROUBLESHOOTING.md), also how to remove Strongroom without a trace
- [Questions and ideas](https://github.com/IstvanCsVarga/strongroom/discussions)
- [Building it yourself](docs/BUILDING.md) and [contributing](CONTRIBUTING.md)

## Thanks

This began as a fork of [AzureKeyVaultExplorer](https://github.com/cricketthomas/AzureKeyVaultExplorer) by [@cricketthomas](https://github.com/cricketthomas). Strongroom is made with [Wails](https://wails.io), [React](https://react.dev) and the [Azure SDK for Go](https://github.com/Azure/azure-sdk-for-go).

It has the [MIT licence](LICENSE). Azure is a trademark of Microsoft, which has nothing to do with this project.
