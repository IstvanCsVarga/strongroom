# Building Strongroom

## What you need

- [Go](https://go.dev/dl/). If yours is older than the one in [go.mod](../go.mod), it fetches that by itself.
- [Node](https://nodejs.org) 26.
- A C compiler, except on Windows. On macOS, `xcode-select --install` brings one.
- On Ubuntu and Debian: `sudo apt install build-essential libgtk-4-dev libwebkitgtk-6.0-dev libxcb1-dev`

On Windows, use Git Bash for everything here.

Get the code, and the tool of [Wails](https://wails.io) that builds it:

```sh
git clone https://github.com/IstvanCsVarga/strongroom.git
cd strongroom
go install "github.com/wailsapp/wails/v3/cmd/wails3@$(go list -m -f '{{.Version}}' github.com/wailsapp/wails/v3)"
export PATH="$PATH:$(go env GOPATH)/bin"
```

## Build and run

```sh
wails3 build
bin/strongroom
```

While you work on it, `wails3 dev` runs the app, and builds and starts it again after every change.

Ubuntu 24.04 and newer only let installed programs make the sandbox in which WebKit keeps the page. To run your own build there, lift that until the next restart: `sudo sysctl kernel.apparmor_restrict_unprivileged_userns=0`

## Try it without Azure

The demo has made-up tenants and vaults, also ones that refuse you. After `wails3 build`:

```sh
go run -tags demo .            # in a window
go run -tags "server demo" .   # in your browser, at http://localhost:8080
```

In the browser, the demo has a clipboard of its own and answers every question with yes. Only the demo can run in a browser.

To see Strongroom under [the rules of an organization](ADMINISTRATORS.md), write them into a file as the one for Linux, and name it in `STRONGROOM_DEMO_RULES` when you start the demo. Only the demo reads that variable, and its test needs the tag: `go test -tags demo ./internal/policy`

## Test

```sh
go test ./...
(cd frontend && npm test)
```

Both need what `wails3 build` makes. More tests open the app in real windows and type into them, so keep your hands off for a minute:

```sh
go test -tags "demo production" .
```

On Linux, `build/linux/desktop.sh x11` in front of a command runs it in a desktop that nobody sees. `gnome` and `sway` work as well. A few tests would change your clipboard or the look of your desktop. They only run with `CI=1`.

## Package

```sh
wails3 package VERSION=2.0.0
```

This makes a `.dmg` on macOS, and a `.deb` and an `.rpm` on Linux, all in `bin`. The installer for Windows is made on Linux, with `nsis` installed: `wails3 package GOOS=windows VERSION=2.0.0`

The packages for the Microsoft Store are made on Windows, with `makepri` and `makeappx` from the Windows SDK on the `PATH`: `wails3 task package:store VERSION=2.0.0`. Their manifest and icons are in `build/windows/store`. Nobody can install them as they are, because it is the Store that signs them.

`build/darwin/check.sh` and `build/linux/check.sh` start what was packaged and look at how it is protected. [build.yml](../.github/workflows/build.yml) shows how CI uses all of this.

`build/icon.svg` is the icon. The ones for macOS and Windows were made from it by hand.

## Release

1. Push a tag with the version, such as `v2.0.0`. GitHub builds and tests everything, then makes a draft that only maintainers see.
2. Sign it with the owner's key: `build/sign.sh v2.0.0 ~/.ssh/strongroom-release`. Do that in the clone that you have tagged: it downloads the files, and only signs if GitHub has built all of them from your commit.
3. Try these files.
4. Write in the notes what is new for people, and publish the draft. From then on, Strongroom tells everybody about it, and installs it for those who want that.
5. Put the new version and the checksum of the `.dmg` into `Casks/strongroom.rb` of the [tap for Homebrew](https://github.com/IstvanCsVarga/homebrew-tap).

Without the signature, nobody hears of a release.

### The owner's key

Strongroom trusts the keys in `internal/update/signers` and nobody else, not even GitHub. Each one is an ordinary SSH key that is used for nothing else:

```sh
ssh-keygen -t ed25519 -f ~/.ssh/strongroom-release -C strongroom-release
```

Give it a passphrase. Keep it off GitHub, and out of any service that builds. The public half goes into `signers`, as a line with `strongroom`, `ssh-ed25519` and the long text from the `.pub` file.

Make a second key the same way, add it too, and keep it somewhere else, such as on a USB stick in a drawer. If the first one is lost or stolen, only a release that is signed with the second one can take its place: people's copies know no others.
