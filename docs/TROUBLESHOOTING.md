# Troubleshooting

If your problem is not here, [ask](https://github.com/IstvanCsVarga/strongroom/discussions) or [report it](https://github.com/IstvanCsVarga/strongroom/issues/new/choose). Never send the value of a secret along, also not in a picture.

- [Strongroom does not open](#strongroom-does-not-open)
- [Signing in](#signing-in)
- [Vaults](#vaults)
- [Networks and proxies](#networks-and-proxies)
- [Copying](#copying)
- [The terminal](#the-terminal)
- [The log](#the-log)
- [Remove Strongroom](#remove-strongroom)

## Strongroom does not open

**macOS says that it cannot check the app.** The [README](../README.md#macos) has the three steps that help. If **Open Anyway** is not there, open Strongroom once more and look again.

**Windows says that it protected your PC.** Choose **More info**, then **Run anyway**. If there is no such button, your company forbids programs without a certificate, and only its administrators can change that.

**Windows says that Smart App Control has blocked it.** This part of Windows 11 makes no exceptions for single programs. Strongroom will only run there once it is signed.

**On Linux, the window closes at once or stays empty.** WebKit shows the window's page in a sandbox, and Ubuntu 24.04 only lets installed programs make one. Install the package instead of copying the program from it.

## New versions

**There is no button to install a new version.** On Linux, the package manager does that. On macOS, Strongroom has to be in a folder that you can change, such as Applications, and not still in the disk image. On Windows, it has to come from the installer. Otherwise, download the new version from the releases page. A rule of your organization can also be the reason: the settings then say so, and [the page for administrators](ADMINISTRATORS.md) says what such rules are.

**"Installing it did not work the last time."** The new version may need a later macOS than yours. If not, on macOS, look whether System Settings has Strongroom under **Privacy & Security**, **App Management**, and allow it there. On Windows, a virus scanner, or Strongroom in another session of yours, may have kept the old program open. Then choose **Install** again. Strongroom does not do that by itself, so that it does not fail every day. You can always install the new version from the releases page over the old one.

## Signing in

**Microsoft's page says "Microsoft Azure CLI".** That is right. Strongroom signs in under that name, so that nobody has to register an app for it. The sign-in records of your company show the same name.

**The browser shows an error that starts with AADSTS, or says that you don't have access to this.** To Microsoft, Strongroom is the Azure CLI. If your company has blocked that, or only lets some people use it, this is where you find out. The text next to the code says what somebody who manages your tenant has to allow. The session of `az` is no way around it, because it is the same app to Microsoft. An app of your company is one, see below.

**Your company wants Strongroom to have its own app.** Then Microsoft's page and the sign-in records show that app, and your company decides who may use it and for what. Somebody who manages your tenant does this once, in the [Microsoft Entra admin center](https://entra.microsoft.com):

1. Under **App registrations**, choose **New registration**. Give it a name, and keep it to accounts in your own directory.
2. Under **Authentication**, add the platform **Mobile and desktop applications** with the address `http://localhost`. It needs no secret and no certificate.
3. Under **API permissions**, add the delegated permission `user_impersonation` of **Azure Service Management** and that of **Azure Key Vault**. Then choose **Grant admin consent**.
4. To let only some people use it, find the app under **Enterprise apps**, set **Assignment required?** to **Yes** in its **Properties**, and add them under **Users and groups**.
5. Give everybody the **Application (client) ID** and the **Directory (tenant) ID** from the **Overview** of the registration.

In Strongroom, sign out, choose **Use an app of your company**, and enter both. Only do that with IDs that come from your company: whoever runs an app can use what you allow it. If Microsoft's page then says that it does not know the app, compare the two IDs. The app only signs in to the tenant that it is registered in. It is only for signing in with the browser, not for the session of `az`. Your company can also set the app for a whole computer with a rule: the two fields then say "Set by your organization" and take nothing, and [the page for administrators](ADMINISTRATORS.md) says how that is done.

**"The sign-in was not finished in the browser."** The page was closed, or something in the browser got in the way. Try again, and keep the page open until it says that you are done.

**You have to sign in again after an update on macOS.** Without a certificate from Apple, every version is another app to macOS, and it would want the password of your Mac before a new one may use the old sign-in. Strongroom deletes that sign-in instead.

**You have to sign in again after a restart on Linux.** The key to your sign-in is only in the kernel's memory.

**"The Azure CLI is not installed", but it is.** Strongroom looks for `az` on your PATH, where Homebrew, pipx and Microsoft's installers put it, and on the PATH that your login shell sets up. Put it into one of these places, or sign in with your browser.

**The Azure CLI's account changes.** Strongroom notices when you run `az login` as somebody else, and asks before it goes on with that account. Signing in with the browser is independent of the Azure CLI.

## Vaults

**A vault is missing.** Look at the tenant at the bottom left. Click it to see your other tenants. If the vault is in this one, Azure may not list it for you, for example if you only have the role Key Vault Secrets User. Type its full name where it says **Find a vault**, then press Enter.

**"You don't have access to this."** The window says what you need. A new role can take ten minutes to work. If you manage the vault, **Give yourself access** adds the roles Key Vault Secrets User and Key Vault Reader. If your company gives you a role for a time, with Microsoft Entra Privileged Identity Management, and Strongroom finds one that opens what the vault refuses, **Activate a role…** is there as well: choose the role, how long you need it and why. Strongroom only looks for one if Azure lists the vault for you. Each role says where it will be active, which can be much more than this vault, and Strongroom cannot end it before its time. A role can open a part of a vault only, such as its secrets. The dialog says so, and the rest stays refused. A role such as Key Vault Reader shows the secrets by name and does not read their values. The dialog says that as well. If the vault then refuses to show or copy a value, and Strongroom finds a role for you that reads values, that refusal has **Activate a role…** too, with those roles only. Once Azure says that the role is active, what the role opens shows up by itself, which can take some minutes. A value never comes by itself: press **Show value** or **Copy value** again then. If the window says that Azure does not let you read the value yet, your new role may need more time: Azure can take up to ten minutes, so try again in a little while. The window says the same after **Give yourself access**. If somebody has to approve the role first, the window says so: try the vault, or the value, again afterwards. A role that wants a ticket number can only be activated in the Azure portal. If Azure wants you to sign in again first, for example with a second factor, the window says so and offers the sign-in: activate the role once more afterwards. Where Azure only says no to the request for that reason, the window tells you to activate the role in the Azure portal. If the vault uses access policies instead of roles, the next entry is about that.

**The vault uses access policies, and they do not allow you something.** If Azure lists the vault for you, the window offers **Give yourself an access policy…** where the vault keeps you out. The details of an item offer it as well where the vault does not let you delete the item, give a key a new version or make an older version of a secret the current one, and where it does not let you see the value of a secret, what a key or a certificate is like, or the versions of an item. A copy that the vault refuses is told in the bar at the bottom, which has no such offer: press **Show value** to get the offer. Tick what you need for secrets, keys and certificates. Reading shows what is there and reads it, writing makes things and new versions of them, and deleting deletes them and brings them back. Writing and deleting are of no use in Strongroom without reading, so reading is ticked along with them. Strongroom adds what you tick to what your policy allows already, and never takes anything away. No tick allows purging: that and everything else in a policy is for the Azure portal. Before anything changes, Strongroom asks you, and says all that the policy will allow then. After your yes the dialog closes, and the window says that your policy has changed. What the policy lets you read and the vault did not show comes by itself: the window looks for it every ten seconds, for up to ten minutes, and says so meanwhile. Nothing else comes by itself. What the details said that the vault had refused goes, a change is not tried again, and no value is shown or copied: ask for it once more. If the vault still refuses, it may need a little longer, so try again in a moment. If your policy allows already all that you ticked, Strongroom changes nothing and says so, and the window goes on as after a change: a vault that refuses what its policy allows may not go by that policy yet. Azure only takes the policy from somebody who may change the vault, which takes a role such as Key Vault Contributor. If the window says "You may not change this vault's access policies", ask someone who manages the vault to add what you need to its access policies. If it says "It is not clear whether that worked", your policy may have changed. Strongroom does not send the change again by itself. Where the vault keeps back something that you have ticked reading for, **Read the vault again** shows what it lets you see by now. Where it does not, close the dialog and try once more what the vault refused: that shows whether your policy allows it by now. A vault of another tenant than the one that you are signed in to gets no policy from here. Change to that tenant at the bottom left first.

**"The vault's firewall keeps you out."** Connect through a network that it accepts, such as your company's VPN. If you manage the vault, **Let this address through** adds a rule for yours. Remember to remove it again in the Azure portal when you no longer need it.

**"This vault only takes private connections."** It has no public address, so only your company's network or VPN leads to it.

**A key gets no new version.** A new version is like the current one: the same kind, the same size or curve and the same uses, switched on and valid at once. If the window says that "Strongroom cannot make a version like that", the current version is switched off or not valid yet, has a release policy, can be exported or can be used for nothing. If it says that the key "is a key of a kind that Strongroom does not make", the key is in an HSM, or it is neither an RSA key of 2048, 3072 or 4096 bits nor an EC key on the curve P-256, P-384 or P-521. Either way, make that version in the Azure portal or with the Azure CLI, where you choose each of these yourself.

## Networks and proxies

On macOS and Windows, Strongroom uses the proxy from the system's settings, also if a script chooses it. It leaves out what Windows calls detecting the settings, because that asks the network for a script, and anybody there can answer. If the variable `HTTPS_PROXY` is set, that proxy counts instead, except for the hosts in `NO_PROXY`. On Linux this is the only way. Strongroom does not ask for the password that some proxies want.

If your company looks into encrypted traffic, its certificate has to be among those that your system trusts.

**"Something on your network answers instead of Azure."** Often that is a page where you have to sign in first, for example in a hotel. Open any page in your browser.

**"It is not clear whether that worked", and something on your network answered.** A proxy that looks into the answers can pass a change on to Azure and keep what Azure says about it. The change may have been made then. Strongroom reads the vault again: look at what is there before you try once more.

## Copying

**The clipboard is cleared too early, or not at all.** Choose the time in the settings. Strongroom clears only what it has copied itself. If it crashes, the last secret stays there.

**Your clipboard manager keeps secrets.** Strongroom marks them as secret, and most managers respect that. If yours does not, look for a setting that ignores Strongroom.

**"This desktop does not let Strongroom use the clipboard in the background."** GNOME on Wayland only lets the window in front use the clipboard, so a secret could not be cleared. Install `xwayland` with your package manager, on Fedora `xorg-x11-server-Xwayland`, then start Strongroom again.

## The terminal

**Open a terminal** opens your system's own terminal, with the vault's name in `KEY_VAULT_NAME`, its subscription in `AZURE_SUBSCRIPTION_ID` and your tenant in `AZURE_TENANT_ID`. The shortcut is ⌘T, on Windows and Linux Ctrl+T. A vault that Azure does not list for you has no subscription there, also if that name was set where you started Strongroom. `az` in that terminal is your own, with its own sign-in. Strongroom gives it none.

**`az` is not found there.** Strongroom does not bring it. [Install the Azure CLI](https://learn.microsoft.com/cli/azure/install-azure-cli), then open the terminal again.

**`az` is signed in somewhere else, or not at all.** Run `az login --tenant "$AZURE_TENANT_ID"`. In PowerShell that is `az login --tenant $env:AZURE_TENANT_ID`.

**One of the three names has another value.** The start-up files of your shell run after Strongroom has set the names. If they set one of them as well, theirs counts.

**"Five terminals were opened within a minute."** Strongroom opens at most one terminal in a second and five in a minute, for all vaults together. It says how many seconds to wait.

**"There is no terminal that Strongroom knows."** On Linux, Strongroom looks for `xdg-terminal-exec` and `x-terminal-emulator`, then for what the variable `TERMINAL` names, then for Ptyxis, GNOME Console, GNOME Terminal, Konsole, the terminal of Xfce, kitty, Alacritty, foot and xterm. It finds a program in the folders that `PATH` names by their full path, and in no other. If yours is another one, set `TERMINAL` to its name or its full path where your desktop reads it when you sign in, and start Strongroom again. Strongroom starts it with `-e` and a command, as xterm takes it.

## The log

Strongroom writes no log file. To see what it does, start it from a terminal:

```sh
/Applications/Strongroom.app/Contents/MacOS/strongroom   # macOS
strongroom                                               # Linux
```

The log can name vaults, your tenant and your user ID, but never a secret. Read it before you share it.

## Remove Strongroom

Sign out in the settings first. That deletes your sign-in.

**Windows:** Uninstall it in the system's settings. This also removes everything that it has saved.

**macOS:** Move the app to the Trash. To remove what it has saved as well:

```sh
rm -rf ~/Library/Application\ Support/Strongroom
rm -rf ~/Library/{Caches,WebKit}/io.github.istvancsvarga.strongroom
defaults delete io.github.istvancsvarga.strongroom
```

**Linux:** `sudo apt purge strongroom` or `sudo dnf remove strongroom`. To remove what it has saved as well:

```sh
rm -rf ~/.config/Strongroom ~/.cache/Strongroom
rm -rf ~/.cache/io.github.istvancsvarga.strongroom ~/.local/share/io.github.istvancsvarga.strongroom
```

The roles and firewall rules that you have added with it stay in Azure. You can remove them in the Azure portal.
