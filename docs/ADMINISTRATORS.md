# For administrators

An organization can set rules for Strongroom on the computers that it manages. Strongroom keeps to them, and its settings show the user what is "Set by your organization".

- [What a rule can say](#what-a-rule-can-say)
- [How rules count](#how-rules-count)
- [Windows](#windows)
- [macOS](#macos)
- [Linux](#linux)
- [What rules are not](#what-rules-are-not)
- [What was not tried](#what-was-not-tried)

## What a rule can say

The names and values are the same on every system. Write the names as they are here.

| Name | Value | What Strongroom does |
|---|---|---|
| `AppID` and `AppTenant` | Text: the **Application (client) ID** and the **Directory (tenant) ID** of [the app that you have registered for Strongroom](TROUBLESHOOTING.md#signing-in). Both have to be there | It signs in with the browser as this app, and the user cannot set another one or none |
| `Updates` | Text: `off` or `tell` | With `off`, it never asks GitHub whether there is a newer version, and says nothing about one. With `tell`, it says that there is a newer version and shows what is new, and never installs it: that is up to you |
| `ClipboardSeconds` | A whole number above 0 | A copied secret stays on the clipboard for so many seconds at most. The user can choose a shorter time, and no longer "Never" |
| `FilesWithSecrets` | `0` or `false` | It saves no file with the value of a secret or with a private key: neither secrets as a CSV file nor a certificate with its private key. A certificate without its key and the public part of a key can still be saved, and secrets can still be imported from a file. `1` or `true` is the same as no rule |

A name that Strongroom does not know changes nothing. What it makes of a name that is written otherwise than here depends on the system:

- **Windows.** Capitals do not matter, because the registry does not tell them from small letters. Strongroom asks for these names and no others, so it does not notice a name that it does not know.
- **macOS.** A name only counts as it is written here. Strongroom asks for these names and no others, so `updates` is ignored without a word, as every name is that it does not know.
- **Linux.** Capitals do not matter. The settings and the page for signing in tell the user every name in the file that Strongroom does not know, also one that is only there as a note. A name that is there twice, also in other capitals, counts as one that Strongroom did not understand.

## How rules count

**A rule only takes away.** It never switches on what the user has switched off, and never makes a time longer. Somebody who has chosen 10 seconds keeps them under a rule of 60, and somebody who does not want to hear of new versions does not hear of them under `tell`.

**What the user has chosen stays theirs.** Strongroom does not write a rule into the user's settings. When you take a rule away, what the user had chosen before counts again.

**Rules are read when Strongroom starts.** A rule that you set or take away counts from the next time that it starts.

**What Strongroom does not understand counts as the strictest.** If a name is there with a value of the wrong kind, or one that it does not know, such as `Updates` with `sometimes` or `ClipboardSeconds` with `0`, then for that name:

| Name | What counts |
|---|---|
| `AppID` or `AppTenant` | Nobody can sign in with the browser. The window says that the rules name an app that Strongroom cannot use. That is also so if only one of the two is there, and the window then says which one is missing |
| `Updates` | `off` |
| `ClipboardSeconds` | 10 seconds, the shortest time that the settings offer |
| `FilesWithSecrets` | No files with secrets |

On Windows and Linux, if the rules are there and Strongroom cannot read them at all, all four count like that. On a Mac they do not: macOS does not tell Strongroom when it could not read the values of a profile, and they then count as not set.

The settings tell the user which names Strongroom did not understand, without their values, so that they can tell you. The page for signing in does too, for somebody whom a rule about the app keeps from signing in. It then says that only the session of the Azure CLI works, and not that the browser opens Microsoft's page.

## Windows

Strongroom reads the values of the key `HKEY_LOCAL_MACHINE\SOFTWARE\Policies\Strongroom`, which is the computer's. Only administrators can write there. It never reads the same key under `HKEY_CURRENT_USER`, which is the user's. So a group policy only counts under **Computer Configuration**, and not under **User Configuration**.

A text is a string value (`REG_SZ`), and a number is a DWORD (`REG_DWORD`). This file sets all of them. Its two IDs are made up. Put those of your app in their place, or nobody can sign in with the browser:

```reg
Windows Registry Editor Version 5.00

[HKEY_LOCAL_MACHINE\SOFTWARE\Policies\Strongroom]
"AppID"="abcdef01-2345-6789-abcd-ef0123456789"
"AppTenant"="22222222-2222-2222-2222-222222222222"
"Updates"="off"
"ClipboardSeconds"=dword:0000003c
"FilesWithSecrets"=dword:00000000
```

`0000003c` is 60. Import the file as an administrator with the Registry Editor or with `reg import`, or have a group policy or your device management set the same values. There is no template for the Group Policy editor.

## macOS

Strongroom reads the preferences that a configuration profile sets for `io.github.istvancsvarga.strongroom`, and only those that macOS calls forced. What a user sets with `defaults write io.github.istvancsvarga.strongroom` is not a rule.

A text is a string, a number is an integer, and `FilesWithSecrets` is `<false/>`. This profile sets all of them. Every ID in it is made up. Put those of your app in place of `AppID` and `AppTenant`, or nobody can sign in with the browser, and identifiers and UUIDs of your own in place of the four of the profile:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>PayloadType</key>
			<string>io.github.istvancsvarga.strongroom</string>
			<key>PayloadIdentifier</key>
			<string>com.example.strongroom.rules</string>
			<key>PayloadUUID</key>
			<string>1B8E2B0C-6C1D-4B7E-9A51-3F0D2C7A9E10</string>
			<key>PayloadVersion</key>
			<integer>1</integer>
			<key>AppID</key>
			<string>abcdef01-2345-6789-abcd-ef0123456789</string>
			<key>AppTenant</key>
			<string>22222222-2222-2222-2222-222222222222</string>
			<key>Updates</key>
			<string>off</string>
			<key>ClipboardSeconds</key>
			<integer>60</integer>
			<key>FilesWithSecrets</key>
			<false/>
		</dict>
	</array>
	<key>PayloadDisplayName</key>
	<string>Rules for Strongroom</string>
	<key>PayloadIdentifier</key>
	<string>com.example.strongroom</string>
	<key>PayloadScope</key>
	<string>System</string>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>7C4F5E2A-0B3D-4E8F-8A6B-5D1E9F2C3A40</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
</dict>
</plist>
```

`PayloadScope` with `System` says that the profile is for the computer, and not for one user. Save it as a `.mobileconfig` file and send it to the computers with your device management.

## Linux

Strongroom reads the file `/etc/strongroom/policy.json`, which is one JSON object. A text is a string, a number is a number, and `FilesWithSecrets` is `false`. The two IDs here are made up. Put those of your app in their place, or nobody can sign in with the browser:

```json
{
  "AppID": "abcdef01-2345-6789-abcd-ef0123456789",
  "AppTenant": "22222222-2222-2222-2222-222222222222",
  "Updates": "off",
  "ClipboardSeconds": 60,
  "FilesWithSecrets": false
}
```

The file and its folder have to belong to root, and nobody else may be able to write to them. Everybody has to be able to read them:

```sh
sudo install -d -o root -g root -m 755 /etc/strongroom
sudo install -o root -g root -m 644 policy.json /etc/strongroom/policy.json
```

If the file or the folder belongs to somebody else, if its group or everybody can write to it, if one of the two is a link, or if the file is anything else than a plain file, Strongroom ignores the file. Its settings and the page for signing in say so, and what the file has to be. Rules that others can write would let one user of a computer take things away from another. A file that is root's and that Strongroom cannot read counts as rules that it did not understand, so all four are at their strictest.

On Linux, Strongroom never installs a new version itself, with or without a rule.

## What rules are not

**They hold Strongroom, and not the user.** Somebody who may run other programs can save a secret to a file with `az` or the Azure portal, and can run a copy of Strongroom that was built without the rules. To keep people from that, use what Azure and your device management have for it.

**`FilesWithSecrets` is about files, and about nothing else.** Strongroom still shows the value of a secret and copies it, also that of the secret which belongs to a certificate and holds its private key. It still copies secrets to another vault. Whoever wants a file can paste a value into one.

**`Updates` does nothing for the copy from the Microsoft Store.** The Store installs the new versions of that copy, and Strongroom never looks for them there, with or without a rule.

**The app is for signing in with the browser.** Strongroom still offers the session of the Azure CLI, which uses no app of yours: to Microsoft that is the Azure CLI. If only your app may sign in, block the Azure CLI in your tenant as well.

**A sign-in that was made as another app is not picked up.** If somebody has signed in before you set `AppID`, Strongroom deletes what it has stored for that sign-in at its next start, and they sign in again as your app. If it cannot delete that, it says so and does not sign in with the browser. It tries again at the next sign-in and at its next start.

## What was not tried

No test and nobody has tried a configuration profile from a device management on macOS, or a group policy or the real key under `HKEY_LOCAL_MACHINE` on Windows.

- **Windows.** A test writes a key of its own under `HKEY_CURRENT_USER` and reads it with the function that reads the real key. Nobody has tried the copy from the Microsoft Store with rules in the registry.
- **macOS.** The tests read preference files of their own. That macOS calls a value forced or not was seen there, and by hand once: values that a profile had set for another program were forced, and values that the user had set were not.
- **Linux.** The tests run as an ordinary user in a folder of their own, where the owner that Strongroom looks for is that user. No test has a file of root's in `/etc`.

If a rule does not count on a computer of yours, [report it](https://github.com/IstvanCsVarga/strongroom/issues/new/choose), with the system and how the rule got there, and without the IDs.

To see the settings under rules without a managed computer, [build Strongroom](BUILDING.md) and start its demo with a file as the one for Linux: `STRONGROOM_DEMO_RULES=policy.json go run -tags demo .` Only the demo knows this variable, and it shows made-up vaults.
