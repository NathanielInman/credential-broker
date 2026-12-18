<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/Lamproom/brand/main/lockups/credential-broker-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="https://raw.githubusercontent.com/Lamproom/brand/main/lockups/credential-broker-light.svg">
    <img alt="Signal Box - Credential Broker" src="https://raw.githubusercontent.com/Lamproom/brand/main/lockups/credential-broker-dark.svg" height="64">
  </picture>
</p>

<p align="center">
  <a href="https://github.com/Lamproom/credential-broker/actions/workflows/ci.yml"><img src="https://github.com/Lamproom/credential-broker/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/Lamproom/credential-broker/releases/latest"><img src="https://img.shields.io/github/v/release/Lamproom/credential-broker?color=88c0d0&amp;label=release" alt="Latest release"></a>
  <img src="https://img.shields.io/badge/Linux%20%C2%B7%20macOS%20%C2%B7%20Windows%20%C2%B7%20Android-a3be8c" alt="Linux, macOS, Windows and Android">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-b48ead" alt="MIT license"></a>
</p>

<p align="center">
  <img src="./artwork/hero.svg" width="100%" alt="A dark desktop under a floating waybar of frosted pills, whose Signal Box lamp is a frost pie with a 6 beside it. In a terminal Claude runs broker exec --request for CLOUDFLARE_API_TOKEN to deploy storefront. The lamp turns to an amber key and broker's request window springs up: the secret, the hour asked for, the chain that asked, the directory, the command, the agent's reason, and Touch your YubiKey to approve, with its countdown running. A touch grants it for 1h and the window closes; the deploy runs with the token shown as [REDACTED:CLOUDFLARE_API_TOKEN], and the lamp reads 7. A click on the lamp opens the Signal Box panel on Live: 7 secrets in 3 grants, each with a ring of the time left, who asked from where and why, and Revoke and +1h buttons. A click on Register shows the last 24 hours, the deploy's grant and run on top; back on Live, Revoke on the deploy's grant drops it, a toast says Revoked CLOUDFLARE_API_TOKEN, and the lamp reads 6 again. A click outside closes the panel.">
</p>

A local secret store for a machine where AI agents do most of the typing. Agents run commands **with** your secrets and never see them. When one needs a secret, this pops up on your desktop, and on your phone if you're on the couch:

<p align="center">
  <img src="./artwork/request-window.png" alt="broker's request window: an agent asks for GITHUB_TOKEN and DB_PASS for an hour to run ./deploy.sh, with the process chain that asked, its directory, and its stated reason, waiting for a YubiKey touch" width="420">
  <img src="./artwork/phone-request.png" alt="The same request in broker's Android app: the secrets, the duration, the process chain, the directory and command, the agent's unverified reason, and buttons to approve with a security key or deny" width="265">
</p>

You touch your YubiKey (or Touch ID on a Mac), the command runs, and the grant is forgotten an hour later. On the phone you tap a YubiKey on its back, no PIN, straight from a notification ([Approving from your phone](#approving-from-your-phone)). That's the whole human side. The agent's side is two commands:

```sh
broker ls --json        # what secrets exist (names and descriptions, never values)
broker exec --request --reason "Deploying the grant-zone fix to the dev environment." \
  GITHUB_TOKEN DB_PASS -- ./deploy.sh --env dev
```

Prefer a terminal? `broker grant GITHUB_TOKEN DB_PASS --for 1h` does the same thing without the window.

There's no server, no daemon, and no account. Secrets are plain [age](https://age-encryption.org) files on disk, grants live in memory with a timeout (the kernel keyring on Linux, plus a small in-memory agent for sandboxes; that agent alone on macOS and Windows), and every read through broker lands in an audit log with the process tree that asked for it.

You don't need a terminal to see what's going on either. [Signal Box](#signal-box) is an optional lamp for waybar: one glance says whether anything is granted and how long it has left, it turns amber while an agent is waiting on you, and a click opens a panel with every live grant, the requests you missed, what agents ran with each secret, and a key that revokes all of it.

v1 was a client/server broker for teams, with users, scopes, and PGP challenges. v2 is a from-scratch rewrite for one person and the agents working on their machine. The full spec is in [DESIGN.md](./DESIGN.md).

## Why not ~/.zshenv

My tokens used to live in `~/.zshenv`, one `export` per line. That file gets sourced into every shell, which means every agent session starts with every token I own sitting in its environment. One `env`, one `printenv` in a debug step, one stack trace that dumps the environment, and a token is in a transcript that gets uploaded somewhere. Nobody has to be malicious for that to happen.

broker flips it around. Nothing is ambient: a secret only exists in the environment of the one command that needs it, for as long as that command runs, and private values get scrubbed from its output before the agent reads it.

## How it works

```mermaid
flowchart LR
    human["Human<br/>(YubiKey)"] -->|"set, import, grant, revoke"| broker["broker"]
    agent["Agent"] <-->|"ls, exec<br/>redacted output"| broker
    broker <-->|"env vars in<br/>output out"| child["Child process<br/>gh, curl, psql..."]
    broker <-->|"age encrypt / decrypt"| vault[("Vault<br/>age files on disk")]
    broker <-->|"grants with a TTL"| keyring[("Grant store<br/>kernel keyring or grant agent")]
    broker -->|"append"| log[("Audit log")]
```

Secret names are environment variable names (`GITHUB_TOKEN`, `DB_PASS`), and `exec` exports them under that name. Each secret can carry a one-line description so an agent can figure out which one it needs.

### Tiers

Every secret is in one of two tiers.

| | `private` (default) | `public` |
|---|---|---|
| `exec` | needs a live grant | always works |
| `get` | fresh touch every time | prints at once |
| redacted from `exec` output | yes | no |

`public` is for things that aren't really secret but are handy to keep in one place: usernames, hostnames, low-risk tokens. Everything else is `private`.

Writing a private secret only needs the tier's public key, so `set` and `import` never ask for a touch. Only reading does.

### Grants

A grant is you saying "agents can use these for the next two hours." One touch unwraps the private tier key in memory, broker decrypts just the named secrets, and each one goes into the kernel user keyring with a timeout. The key itself is never cached. When the timeout hits, the kernel drops the secret; there's no daemon to forget to stop.

macOS and Windows have no kernel keyring, so there the first grant starts `broker grantd`, a small agent that holds grants in memory only, drops each one on a timer, answers only your user over a private unix socket, and exits once it has held nothing for 30 seconds. broker never writes a granted value to disk (a machine that swaps may), and logging out or rebooting forgets everything. On Linux every grant goes to that agent too, so agents in a sandbox can see it (see [Platforms](#platforms)).

```mermaid
sequenceDiagram
    actor H as Human
    participant B as broker
    participant Y as YubiKey
    participant V as Vault
    participant K as Kernel keyring
    H->>B: broker grant GITHUB_TOKEN DB_PASS --for 2h
    B->>V: read private.key.age
    B->>Y: unwrap the private tier key
    Y-->>H: blinks
    H->>Y: touch
    Y-->>B: private tier key (memory only)
    B->>V: decrypt GITHUB_TOKEN and DB_PASS
    B->>K: add both, timeout 2h
    Note over K: the kernel deletes them at expiry
```

The default duration is `1h` (`default_grant` in `~/.config/broker/config.json`) and the max is `24h` unless you pass `--force`. `broker revoke` drops grants early.

A grant is a copy of the value, so changing the secret later (`broker set`, `import --overwrite`, `restore`, or the `age` CLI) leaves the grant holding the old one. Each grant remembers a hash of the encrypted file it came from, and `exec` checks it: once the secret has changed, `exec` refuses the grant instead of handing out the old value, `ls` shows it as `changed`, and the `no_grant` line lists it under `changed`. `exec --request` asks again, and the window marks the secret as changed and says why it's asking. There's nothing to revoke by hand.

### exec and redaction

`exec` pulls public secrets from disk and private ones from the keyring, starts the command with them in its environment, and passes stdin, signals, and the exit status straight through. Values never go in argv and never touch disk.

When the command's stdout or stderr isn't a terminal (the agent case), broker streams it through a redactor that swaps every private value for `[REDACTED:NAME]`, including values split across reads. When it is a terminal (you), output passes through untouched so interactive tools keep working.

```mermaid
sequenceDiagram
    participant A as Agent
    participant B as broker
    participant K as Kernel keyring
    participant C as Child process
    A->>B: broker exec DB_USER DB_PASS -- psql ...
    B->>K: read DB_PASS
    K-->>B: value
    B->>C: start with DB_USER and DB_PASS in its env
    C-->>B: stdout and stderr
    B->>B: replace private values with [REDACTED:DB_PASS]
    B-->>A: redacted output and the child's exit status
```

```console
$ broker exec DB_USER DB_PASS -- sh -c 'echo "user=$DB_USER pass=$DB_PASS"' | cat
user=nate pass=[REDACTED:DB_PASS]
```

### Copies outside the vault

Some jobs run where broker can't reach, like a NAS that runs a nightly sync with nobody at a desk to approve a grant. The secret has to be copied there, and once it is, broker no longer controls it. What broker can do is remember where the copies are, so a rotated secret doesn't leave a stale one behind. Make the copy through `exec` and say where it goes:

```console
$ broker exec --copy-to rime:/mnt/Iceberg/yard-peer/secrets.env --reason "seed rime's nightly sync" \
    CLOUDFLARE_D1_TOKEN -- sh -c 'printf "CLOUDFLARE_D1_TOKEN=%s\n" "$CLOUDFLARE_D1_TOKEN" | ssh rime "cat > /mnt/Iceberg/yard-peer/secrets.env"'
```

Broker doesn't copy anything itself; the command does. `--copy-to` (repeatable, any text) only records the destination in that exec's audit log line. `broker ls` lists each secret's copies with the day of the latest one, and `set`, `import --overwrite` and `restore` name them when the value changes:

```console
$ broker set CLOUDFLARE_D1_TOKEN
stored CLOUDFLARE_D1_TOKEN in the private tier
CLOUDFLARE_D1_TOKEN was also copied to rime:/mnt/Iceberg/yard-peer/secrets.env on 2026-12-16; update it there (broker forget-copy once it is gone)
```

Running the same `exec --copy-to` again updates the copy and its date. Once a copy is deleted, `broker forget-copy DEST [NAME...]` stops listing it. Copies count from the exec that handed the secrets out, whether or not the command worked, since broker can't tell if the copy landed.

### When there's no grant

Agents never do auth. If a private secret isn't granted, plain `exec` refuses before running anything, exits 77, and prints one JSON line telling the agent exactly what to ask you for.

```console
$ broker exec GITHUB_TOKEN DB_PASS -- ./deploy.sh
{"error":"no_grant","names":["GITHUB_TOKEN","DB_PASS"],"ask_human":"broker grant GITHUB_TOKEN DB_PASS --for 1h"}
```

That works when you have a terminal next to the agent's. In something like T3 you never see the agent's terminal, so `exec --request` (or `broker request` on its own) asks you in the **request window** instead, the one at the [top of this page](#credential-broker).

The secrets and their descriptions come from your vault, and the process chain and directory from `/proc`. Past six secrets the list folds into one line of names, and **Show all** lists them in a box that scrolls on its own, so what approving takes and Deny stay on screen. Secrets that changed or are being extended keep their own rows, and a request for every private secret says so in red. The command is what that `exec` was given to run, and the yellow box is the agent's `--reason`, labeled as its word. Processes pick their own names, so a hostile one can call itself anything (see the [threat model](#threat-model)). Invisible and bidirectional characters show as escapes like `\u{202e}`, so none of it can hide or reorder text. Before approving you can pick another duration from a fixed list, longer than the agent asked for or shorter: 5m, 15m, 1h, 2h, 6h, 12h and 24h, or your own list as `grant_choices` in `~/.config/broker/config.json` (`["30m", "4h", "8h"]`). The agent's ask is picked unless you change it. An agent can also ask to extend a grant you already gave with `broker request NAME --for 8h`: if the grant ends sooner than that, the window tags the secret with the time it has left and approving replaces the grant. Without `--for`, or when the grant already lasts about that long, a live grant needs no window. What approving takes depends on the [unlock zone](#unlock-strength): touch the key on a hardware vault, type the passphrase into the window on a passphrase vault, or click Approve on a plain one. Deny, Escape, or closing the window all say no, and the agent gets `denied` and is told not to ask again. A window that crashes or can't start isn't a no: the phone can still answer, and without one the agent gets `no_grant` with what the window printed. Nobody answering within 2 minutes gets it `request_timeout`.

```mermaid
sequenceDiagram
    actor H as Human
    participant A as Agent
    participant B as broker request
    participant P as broker approve
    participant Y as YubiKey
    A->>B: broker exec --request --reason "..." GITHUB_TOKEN -- ./deploy.sh
    B->>P: systemd-run --user (not the agent's child)
    P->>H: request window: names, who asked, command, reason
    P->>Y: unwrap the private tier key
    Y-->>H: blinks
    H->>Y: touch
    P->>P: grant, timeout 1h
    P-->>B: granted
    B-->>A: deploy output (redacted) and its exit status
```

The approver holds the unwrapped private tier key, so nothing else may read its memory. On Linux a process can read the memory of its own descendants (`kernel.yama.ptrace_scope=1`), so `request` starts the approver through `systemd-run --user`, as a child of your service manager, and the approver marks itself non-dumpable the way ssh-agent does. On macOS the hardened runtime does that job (see [Install](#install)), and the approver also refuses debugger attachment. On Windows the approver and grant agent lock their own process DACL, so other processes of yours can't open them to read memory; an administrator still can. That also keeps the window up if the agent's shell command times out: approve anyway and the agent's next `exec` finds the grant. One window shows at a time; a second request waits behind it, and usually finds its names granted by the time it gets a turn.

If there's no desktop session or broker-dialog isn't installed, and no phone is enrolled (next section), `--request` falls back to the plain `no_grant` line above.

### Approving from your phone

If you drive agents from your phone (T3 on the couch, say), the request window is on a screen you can't see. Enroll the phone and every request also shows up there, with a notification, and you approve it with a YubiKey plugged into the phone.

```sh
broker phone enroll --name pixel --origin https://broker.example.com:8443 \
  --cert ~/.local/share/lego/certificates/broker.example.com.crt \
  --key ~/.local/share/lego/certificates/broker.example.com.key
```

`--origin` has to be a name your phone resolves to this machine on your network, with a real certificate for it: WebAuthn won't run on a bare IP or a self-signed cert. A LAN DNS record plus a Let's Encrypt cert through a DNS-01 challenge does it, and the name never has to resolve publicly. broker remembers the origin and cert paths, so later enrollments only need `--name`.

`enroll` prints a link and a QR code. Open it on the phone with the YubiKey plugged in, tap **Use security key**, touch the key when it blinks, and allow notifications. Then move the key back to the PC, press Enter in the terminal, and touch it there, which adds the phone's key to the vault. The phone page waits for that and says whether it worked, and a test notification follows.

From then on, `--request` shows the request in the window and on the phone. broker serves the phone page from this machine only while a request or an enrollment is open. By default it listens on every interface; pass `--listen 192.168.1.20:8443` (your LAN address) to `enroll` to keep it to one. The page shows the same things the window does, and approving asks the key for one touch. Each answer names the request it's for, so a touch that comes after a request timed out never approves the next one. Whichever answers first wins, the window or the phone, and with no desktop session the phone alone is enough. On Linux, do-not-disturb keeps the window away too: while swaync or dunst has notifications paused (or mako is in a mode named `do-not-disturb`), only the phone is asked, and Signal Box still lists the request. The check runs when a request opens, so turning do-not-disturb off brings the window back from the next request on. The notification on your lock screen only says how many secrets an agent wants; the names and the command are on the page.

How it works: the phone's key never signs anything. At enrollment the page makes a WebAuthn credential on the key and asks for its PRF output (FIDO2 `hmac-secret`) on a random salt. That output derives an ordinary age X25519 key, and the vault's private tier key gets wrapped to it, next to your other unlocks. Approving asks the key for the same output again, which takes a touch. The page sends it back over TLS, and broker checks it against that phone's recipient before it gets anywhere near the vault. It's the hardware zone: without the key in hand there's nothing to send. The answer is the same every time, though, so anyone who ever captures it can open the vault with it, along with any copy of the vault from before `broker phone rm`. If you think that happened, make a fresh vault and rotate the secrets. It's built for Chrome on Android. Safari handed back the wrong PRF output for USB keys as of early 2026 ([WebKit bug 311099](https://bugs.webkit.org/show_bug.cgi?id=311099)).

```sh
broker phone ls          # enrolled phones, and whether notifications are on
broker phone rm pixel    # rewraps the vault without that phone's key (one touch)
```

#### The Android app

Android's WebAuthn insists on the key's FIDO2 PIN even when the page says it doesn't need one, so approving from Chrome means typing a PIN every time. broker's Android app skips that. It talks to the key itself over USB or NFC (CTAP2 `hmac-secret`, no user verification), so a touch approves, same as on the PC: the request screen waits on the key as soon as it opens, with no button to press first. Its notifications are native: the unlocked phone shows the secret names and the agent's reason, the lock screen shows a count unless you let Android show sensitive notifications there, Approve and Deny sit right on the notification, and it goes away once you answer on the desktop.

<p align="center">
  <img src="./artwork/phone-notification.png" alt="broker's notification on an unlocked Pixel: an agent wants GITHUB_TOKEN and DB_PASS for an hour, with its reason, the process chain that asked, a countdown, and Approve and Deny buttons" width="420">
</p>

It needs Android 8 or newer and a YubiKey 5 the phone can reach, tapped on the back over NFC or plugged into USB-C. It's tested on a Pixel with a YubiKey 5C NFC.

Notifications come through Firebase Cloud Messaging. FCM is free and needs no billing account, only a Firebase project on your Google account:

1. In the [Firebase console](https://console.firebase.google.com/), create a project. Analytics can stay off.
2. Add an Android app with the package name `com.nathanielinman.broker` and download its `google-services.json`.
3. In Project settings, Service accounts, generate a new private key.
4. On the PC, run `broker phone fcm KEY.json google-services.json`.

broker copies the key next to its config (0600), so you can delete the download. The APK has no Firebase project built in: the app gets the project's public settings when it enrolls.

Download `broker_*_android.apk` from [Releases](https://github.com/Lamproom/credential-broker/releases/latest) on the phone and open it. Android asks once to allow installs from your browser. Every release is signed with the same key, so the next APK installs over this one and keeps the enrollment. The app and broker on the PC need to be from 2.7.0 or later together: that's when answers started naming their request. Then run `broker phone enroll --name phone` and scan the QR code from the app instead of opening the link in Chrome. The app makes its own credential on the key, which takes two touches, then you press Enter and touch the vault's key on the PC like the page flow. A credential made through Chrome gives a different answer without the PIN, so a phone enrolled through the page needs `broker phone rm` and a fresh enrollment.

You can also build it yourself with `./gradlew assembleRelease` in `android/`. That APK is signed with your key (see `app/build.gradle.kts`), so switching between it and the release one means uninstalling and enrolling again.

FCM doesn't encrypt to the phone the way Web Push does, so its messages only say that a request is waiting and how many secrets it wants. The app fetches the names, the command and the reason from the PC over your network.

Every failure an agent can hit has a stable `error` code. The full table is in the [agent skill](./skills/broker/SKILL.md).

## Install

Linux, macOS, or Windows (see [Platforms](#platforms)). The stock `age` CLI is optional but worth having for [recovery](#recovering-without-broker).

Download the archive for your platform from [Releases](https://github.com/Lamproom/credential-broker/releases/latest) and put `broker` and `broker-dialog` together on your `PATH` (`~/.local/bin` works). The Linux archive also has `broker-board`, the [Signal Box](#signal-box) panel; it goes beside them too, and needs GTK 4, WebKitGTK 6 and gtk4-layer-shell (Debian 13, Ubuntu 25.04, or newer). The Android app is there too, as an APK (see [The Android app](#the-android-app)). `SHA256SUMS` has the checksums, and `gh attestation verify FILE --repo Lamproom/credential-broker` checks that a file came from this repo's release workflow. The Linux builds need GTK 3 and WebKitGTK 4.1 installed; the macOS build is universal and already signed with the hardened runtime. A browser download on macOS is quarantined and Gatekeeper refuses it, so clear that once:

```sh
xattr -d com.apple.quarantine broker broker-dialog
```

Or build from source with Go:

```sh
git clone https://github.com/Lamproom/credential-broker
cd credential-broker
go build -o ~/.local/bin/broker .
(cd broker-dialog && go build -o ~/.local/bin/broker-dialog .)
(cd broker-board && go build -o ~/.local/bin/broker-board .)   # optional: Signal Box, Linux only
```

`broker-dialog` is the request window. It's a separate program so broker itself stays pure Go with nothing to link, and it goes next to `broker`. On Windows the commands differ a little; see below.

### Linux

The window needs GTK 3 and WebKitGTK 4.1, and a YubiKey needs [age-plugin-yubikey](https://github.com/str4d/age-plugin-yubikey), `pcscd`, and `ykman` to set it up:

```sh
sudo pacman -S age gtk3 webkit2gtk-4.1 pcsclite ccid age-plugin-yubikey yubikey-manager
sudo systemctl enable --now pcscd.socket
sudo pacman -S gtk4-layer-shell webkitgtk-6.0   # only for Signal Box
# Debian/Ubuntu: libgtk-3-dev libwebkit2gtk-4.1-dev pcscd yubikey-manager, then cargo install age-plugin-yubikey
# (and libgtk4-layer-shell-dev libwebkitgtk-6.0-dev for Signal Box, Debian 13 or Ubuntu 25.04 and newer)
```

On Arch, `lamproom-credential-broker-bin` packages the release build (all three binaries, with the YubiKey tools and Signal Box's `gtk4-layer-shell` and `webkitgtk-6.0` as optional dependencies). Add [Lamproom/pkgbuilds](https://github.com/Lamproom/pkgbuilds#install) to your paru config once, then:

```sh
paru -Sy --pkgbuilds && paru -S lamproom-credential-broker-bin
```

The window has a fixed size, which Hyprland and most tiling compositors already float. Its Wayland app id is `broker` if you want a rule anyway (`windowrulev2 = float, class:^(broker)$`).

### macOS

The window uses the system's WebKit, so there's nothing to install for it. For Touch ID, get [age-plugin-se](https://github.com/remko/age-plugin-se), which keeps the key in the Mac's Secure Enclave. A YubiKey works too, with no `pcscd` needed:

```sh
brew install age age-plugin-se          # and age-plugin-yubikey ykman for a YubiKey
codesign --force --sign - --options runtime ~/.local/bin/broker ~/.local/bin/broker-dialog
```

The `codesign` line (for builds from source; release builds come signed) matters. It turns on the hardened runtime, under which no other process of yours can attach to broker or read its memory, and that's what protects the approver and the grant agent while they hold secrets. Sign again after every build.

### Windows

The window uses WebView2, which ships with Windows 11 and current Windows 10, so there's nothing to install for it. Build `broker-dialog` as a GUI program so it never opens a console, and put both next to each other on your `PATH`:

```powershell
winget install GoLang.Go FiloSottile.age
mkdir $env:USERPROFILE\.local\bin -Force
go build -o $env:USERPROFILE\.local\bin\broker.exe .
cd broker-dialog; go build -ldflags "-H=windowsgui" -o $env:USERPROFILE\.local\bin\broker-dialog.exe .
```

For a YubiKey, put the Windows build of [age-plugin-yubikey](https://github.com/str4d/age-plugin-yubikey/releases) on your `PATH`; Windows has its smart card service built in. There's no Touch ID equivalent among age plugins on Windows, so the zones there are YubiKey, passphrase, and plain.

### Agent skill

The repo ships a skill at [skills/broker/SKILL.md](./skills/broker/SKILL.md) that triggers on any task needing a token or credential. It tells the agent to find secrets with `broker ls --json`, run commands with `broker exec`, stop on exit 77 and hand you the `ask_human` command verbatim, and treat `[REDACTED:NAME]` as expected. Symlink it so it tracks the repo:

```sh
mkdir -p ~/.claude/skills
ln -s "$PWD/skills/broker" ~/.claude/skills/broker   # from the repo root
```

## Unlock strength

The private tier key is wrapped to one or more **unlock identities**, and those decide how safe the vault really is. broker sorts them into three zones and prints the vault's zone at `init` and `restore`. Any one unlock opens the private tier, so a vault is only as strong as its weakest unlock.

```mermaid
quadrantChart
    title Unlock zones
    x-axis Easy --> Annoying
    y-axis Unprotected --> Protected
    quadrant-1 Safe but slow
    quadrant-2 Use this
    quadrant-3 Tests only
    quadrant-4 Worst of both
    Hardware: [0.2, 0.9]
    Passphrase: [0.75, 0.6]
    Plain: [0.12, 0.08]
```

| | hardware | passphrase | plain |
|---|---|---|---|
| unlock identity | YubiKey 5 over PIV (`age-plugin-yubikey`), Touch ID (`age-plugin-se`), or a security key on an [enrolled phone](#approving-from-your-phone) | identity file encrypted with `age -p` | `AGE-SECRET-KEY` file |
| each grant costs | a touch or a fingerprint | typing the passphrase | nothing |
| on disk | a stub that's useless without the key | scrypt-encrypted key | a key anything running as you can read |
| agent fakes a terminal and runs `grant` | blocked, nobody touched | blocked, it doesn't know the passphrase | works |
| the human secret leaks | a PIN alone opens nothing | anyone can unlock, forever | n/a |

Hardware is the only zone where the key can't leave the device, so it's the only one where a leaked PIN isn't enough. A passphrase is the stop-gap for a machine without a YubiKey. It holds up at rest if it's long (let `age -p` generate one), but once it leaks it's done. Plain is for tests.

Two things look like they belong in between and don't. A U2F-only key (older Titan keys: `fido2-token -I` shows `nocbor`) can't derive a key, so it could only be a check inside broker, and anything that reads the vault files directly walks right around a check. A touch on top of a passphrase sounds stronger but isn't, because the passphrase alone still decrypts the file. broker offers neither.

## Setup

Pick a zone, make the identity file, and point `init` at it.

**Hardware.** A new YubiKey comes with the factory PIN (`123456`), PUK, and management key, so change all three first. The management key has to be TDES: keys on firmware 5.7 and newer ship with AES, which age-plugin-yubikey 0.5 can't use yet ([#92](https://github.com/str4d/age-plugin-yubikey/issues/92)), and the plugin's interactive setup dies with an error after the PIN step.

```sh
ykman piv access change-pin
ykman piv access change-puk
ykman piv access change-management-key -a TDES --generate --protect
mkdir -p ~/.config/broker
age-plugin-yubikey --generate --name broker --touch-policy always --pin-policy never \
  > ~/.config/broker/yubikey-identity.txt
broker init --identity ~/.config/broker/yubikey-identity.txt
```

`--protect` keeps the new management key on the YubiKey behind your PIN, so you never have to handle it. Touch policy `always` is the point of the whole zone: every unlock needs a finger on the key, and nothing running on the machine can fake that (`cached` gives 15 seconds of grace).

The PIN policy is a real choice. `once` means once per smart card session, and every request window is a new session, so you type the PIN *and* touch the key on every approval. The PIN only helps if someone gets the YubiKey and your vault files together, like a stolen laptop with the key still plugged in. Against software on the machine the touch already does the job, and a fake window can ask for a PIN as easily as the real one. I run `never` on a desktop. Both policies are fixed when the key is made, so changing your mind later means a new identity and [switching unlocks](#switching-unlocks).

That file is a stub that points at the hardware, not a key. Got a spare YubiKey? Repeat `--identity` for each one and either can unlock the vault.

On a Mac, Touch ID is the same zone with no extra hardware. `any-biometry` means a fingerprint and nothing else, so it needs one enrolled in Touch ID first; without one, keygen fails with "Authentication failure". The plugin's default, `any-biometry-or-passcode`, also accepts your login password.

```sh
mkdir -p ~/.config/broker
age-plugin-se keygen --access-control any-biometry -o ~/.config/broker/touchid-identity.txt
broker init --identity ~/.config/broker/touchid-identity.txt
```

The key never leaves that Mac's Secure Enclave, so a vault wrapped only to it can't move to another machine. Keep a [backup](#backup-and-restore), or add a YubiKey as a second `--identity`.

**Passphrase.** Press Enter at age's prompt and it generates a 10 word passphrase for you. Write it down.

```sh
mkdir -p ~/.config/broker
age-keygen | age -p -o ~/.config/broker/passphrase-identity.age
broker init --identity ~/.config/broker/passphrase-identity.age
```

`init` asks for the passphrase once to read the identity, then `grant`, a private `get`, and `backup` ask every time. Keep the file: the passphrase opens nothing without it. You can add it next to a YubiKey as a spare (broker tries the hardware first and only asks for the passphrase when that fails), but remember that drops the whole vault to the passphrase zone.

**Plain.** A plain `age-keygen` key with `--insecure-plain-identity`. This is what the tests use.

Then store things. `set` reads the value from a hidden prompt (or stdin with `--stdin`), and new secrets are private:

```sh
broker set GITHUB_TOKEN --desc "GitHub API, repo scope"
broker set DB_USER --public --desc "Postgres user for the dev db"
broker ls
```

The prompt takes one line of up to 4095 bytes (1023 on macOS), which is all a terminal passes on, and refuses anything longer. Keys and other multi-line values go in on stdin: `broker set DEPLOY_KEY --stdin < key.pem`.

```
NAME          TIER     GRANT  DESCRIPTION
DB_USER       public   -      Postgres user for the dev db
GITHUB_TOKEN  private  -      GitHub API, repo scope
```

## Moving off ~/.zshenv

`import` reads `export NAME=value` and `NAME=value` lines, stores them, and tells you which lines are now safe to delete. It never prints values and never edits the file. Anything the shell would have to work out (`$VAR`, `$(cmd)`, `~`) is skipped and reported, and so is anything still referenced by a line that stays behind. Start with a dry run:

```console
$ broker import ~/.zshenv --dry-run
would import (3):
  GITHUB_TOKEN    private  line 3
  OPENAI_API_KEY  private  line 4
  DB_HOST         private  line 5
skipped (2):
  line 2  PATH    variable reference
  line 6  DB_URL  variable reference
kept, still used in /home/nate/.zshenv (1):
  line 5  DB_HOST  used on line 6
after import, safe to delete from /home/nate/.zshenv: lines 3-4
```

Then for real, then delete the listed lines yourself and open a new shell:

```sh
broker import ~/.zshenv
cp ~/.zshenv ~/.zshenv.bak && sed -i '3,4d' ~/.zshenv
```

Everything imports as private unless you pass `--public`. To move a low-risk value to the public tier afterwards, set it again with `broker set DB_HOST --public` (it asks for the value). `--overwrite` replaces names already in the vault.

## Backup and restore

The vault is wrapped to your YubiKey, so losing the key loses the vault. `backup` writes the whole thing (with the private tier key unwrapped, one touch) into a single file encrypted with a passphrase alone:

```sh
broker backup -o ~/broker.backup --generate-passphrase
```

`--generate-passphrase` prints 7 diceware words (about 90 bits) on stderr; write them down somewhere offline. Without it you type your own. The file is safe to keep anywhere (git, a NAS, R2), but its only protection is that passphrase and offline guessing has no rate limit.

`restore` rebuilds the vault and wraps it to your YubiKey again, either the identities stored in the backup (same YubiKey, new machine) or new ones with `--identity`. It refuses to replace an existing vault without `--force`, and it never leaves you with half a vault.

```sh
broker restore ~/broker.backup
broker restore ~/broker.backup --identity ~/.config/broker/new-yubikey.txt --force
```

```mermaid
flowchart LR
    vault[("Vault<br/>wrapped to YubiKey")] -->|"broker backup (touch)"| file["broker.backup<br/>age, passphrase only"]
    file -->|"broker restore + passphrase"| newvault[("Vault on any machine<br/>wrapped to your YubiKey")]
    file -->|"age -d and tar, no broker"| plain["Plain files<br/>private.key + secrets"]
```

### Switching unlocks

The same two commands move a vault you already have to new unlocks: passphrase to YubiKey, an old YubiKey to a new one, or one PIN policy to another. Make the new identity first (see [Setup](#setup)), then:

```sh
broker backup -o ~/broker.backup --generate-passphrase    # unlocks with what you have today
broker restore ~/broker.backup --identity ~/.config/broker/yubikey-identity.txt --force
```

Those two prompts want different secrets. `backup` asks for whatever unlocks the vault now (the old passphrase, or a touch). `restore` asks for the 7 words `backup` just printed, in lowercase (it shrugs off stray or doubled spaces between them; stock `age` won't). `age -d ~/broker.backup > /dev/null && echo ok` checks the words without going near the vault. Every backup prints new words, so only the latest set opens the file.

The secrets and tier keys stay the same; only the wrapping on the private tier key changes. `restore` drops live grants, so agents will ask again once.

Then clean up the old unlock. An old passphrase identity opens nothing in the new vault but still opens any copy of the old one, so delete it along with those copies. A replaced YubiKey identity is still sitting in its slot: `age-plugin-yubikey --list` numbers slots 1 to 20, which are the YubiKey's retired slots `82` to `95` in hex, so age's slot 1 goes with

```sh
ykman piv keys delete 82
ykman piv certificates delete 82
```

### Recovering without broker

A backup is an age file holding a tar laid out like the vault directory, so the stock tools get everything back even if this project disappears:

```sh
mkdir restored
age -d ~/broker.backup | tar -x -C restored      # asks for the passphrase
age -d -i restored/data/private.key restored/data/secrets/private/GITHUB_TOKEN.age
age -d -i restored/data/public.key  restored/data/secrets/public/DB_USER.age
cat restored/data/secrets/private/GITHUB_TOKEN.json   # description and dates
rm -rf restored                                   # it's all plaintext keys, clean up
```

## The audit log

Every command except `ls` and `log` appends a line to `~/.local/state/broker/log.jsonl`, failures included, with the process chain that ran it. A denied `no_grant` is usually the most interesting line in there: it tells you which agent wanted what.

```console
$ broker log --since 24h --name DB_PASS
TIME                 ACTION  RESULT    TIER     NAMES                 DETAIL       FROM
2026-10-21 21:48:45  set     ok        private  DB_PASS               -            zsh < alacritty < systemd
2026-10-21 21:48:45  exec    no_grant  private  GITHUB_TOKEN,DB_PASS  ./deploy.sh  bash < claude < zsh < alacritty < systemd
2026-10-21 21:48:45  grant   ok        private  GITHUB_TOKEN,DB_PASS  for 2h       zsh < alacritty < systemd
2026-10-21 21:48:45  exec    ok        private  GITHUB_TOKEN,DB_PASS  ./deploy.sh  bash < claude < zsh < alacritty < systemd
2026-10-21 21:51:02  exit    ok        private  GITHUB_TOKEN,DB_PASS  ./deploy.sh after 2m17s  bash < claude < zsh < alacritty < systemd
```

Each `exec` that got its secrets is followed by an `exit` when the command finishes, with its exit status (`exit 3` when it failed) and how long it ran. An `exec` with no `exit` is marked `(running)` while its broker is alive; otherwise broker was killed under it. Grants run out with nothing running to log it, so the table adds an `expire` row for each one from its grant's time and duration (unless a revoke or a new grant got there first). `--json` has only what was written.

`--json` prints the raw lines. Values are never logged.

## Signal Box

<p align="center">
  <img src="./artwork/signal-box.png" width="760" alt="Two Signal Box panels. Live: seven secrets in three grants, each with a ring showing its time left (JIRA_API_TOKEN 12 minutes, CLOUDFLARE_API_TOKEN 41 minutes, a homelab bundle of five secrets 6 hours), who asked, where, their reason, a sparkline of runs, and Revoke and +1h buttons. Asks: claude waiting on SENTRY_AUTH_TOKEN with a countdown and its unverified reason, and a missed CLOUDFLARE_API_TOKEN request with Grant now and Dismiss.">
</p>

broker tells you everything, but only if you ask it in a terminal. After my first 18 days of real use the log said agents had asked 338 times and 97 of those asks timed out because nobody was looking, mostly at lunch and dinner. After a miss, the approval that finally came took a median of 2h 35m. Over the same stretch I revoked a grant three times, not because nothing needed revoking but because I never knew what was out. So I built **Signal Box**: a lamp in waybar and a panel that springs out of it.

The lamp is one glyph. Gray means nothing is granted. A pie that drains means something is live, and the pie is the soonest grant's time left; the number beside it is how many secrets are live. A key means an agent is asking right now, or that an ask went unanswered and is waiting for you. The tooltip says the same thing in words. The module's CSS class is the lamp's state, so you can color it in waybar's own stylesheet:

| Class | When |
|---|---|
| `quiet` | Nothing is granted. |
| `live` | Something is granted. |
| `ending` | A grant an agent used in the last ten minutes ends within five. |
| `night` | Something is still granted after `lock.night_after`. |
| `open` | An `alarm` bundle is live: the vault is wide open (below). |
| `asking` | A request window is open. |
| `missed` | A request timed out and you haven't granted or dismissed it. |
| `locked` | The screen lock revoked everything (with `lock.on_screen_lock = "revoke"`). |

Click it and the panel opens out of the icon, on whichever edge and monitor your bar is on. On Hyprland it asks the compositor where the click was. Elsewhere it opens centered. A click anywhere outside it closes it: on Hyprland 0.55 or newer that click, on any monitor, still lands where you aimed it, and your next key goes there. On other compositors it's spent on closing the panel. It has four tabs:

| Tab | What it answers |
|---|---|
| **Live** | What can agents use this minute? One row per grant, not per secret, with a ring for its time left, who asked, from where and why, and how often it has been used since. `r` revokes the selected grant, `R` revokes everything, `e` extends it by an hour. |
| **Asks** | What am I missing? The open request, as the request window shows it, and every request that timed out in the last day. **Grant now** asks for the same secrets for the same time, so the agent's next `exec` finds the grant instead of asking again. |
| **Register** | What did they do with it? The last 24 hours on a strip, and the log folded into episodes: one line for an agent's runs with the same secrets in the same directory, with the count, the failures and why. `/` filters. |
| **Vault** | What's rotting? Every secret with its use over 30 days, and flags: unused for weeks, no description (agents pick secrets by description), a public secret named like a password, a value older than `vault.rotate_after`, and secrets you approve so often they want a bundle. |

Taking access away is free: revoke needs no touch, and the panel does it on the spot. Anything that grants (Grant now, +1h, a bundle) goes through `broker request`, so the panel closes and the request window or your phone asks for the touch exactly as it would for an agent. The panel never holds a secret's value or the private tier key. It reads what broker already exposes without one: names, tiers and grant expiry, the audit log, and a small file each open request writes to `$XDG_RUNTIME_DIR/broker/asks/`.

It needs `broker-board` beside `broker`, with GTK 4, WebKitGTK 6 and `gtk4-layer-shell`. Add the module to waybar:

```jsonc
"custom/broker": {
  "exec": "/usr/bin/broker bar",
  "return-type": "json",
  "on-click": "/usr/bin/broker board",
  "on-click-right": "/usr/bin/broker board --tab asks",
  "on-click-middle": "/usr/bin/broker revoke --all"
}
```

Use full paths (`~/.local/bin/broker` for a build from source): a waybar started by systemd usually doesn't have `~/.local/bin` on its `PATH`. The default glyphs are Nerd Font icons; set `bar.glyphs = "unicode"` if your bar font doesn't have them. `broker board --json` prints everything the panel shows, for scripts.

The panel wears the look every [bar-anchor](https://github.com/Lamproom/bar-anchor) drawer shares (its colors, shapes and opening), and takes their font from `window.drawer` in `~/.config/bar-anchor/style.css`, so it matches Switchyard, Roundhouse and the rest rather than the bar. `~/.config/broker/board.css` goes on top of that. Everything else lives in `~/.config/broker/board.toml`, and an empty or missing file is a working setup:

```toml
[bar]
glyphs = "nerd"              # nerd | unicode
count = true                 # the number of live secrets after the glyph

[board]
namespace = "waybar"         # the bar's layer-shell namespace, which tells the edge
linger = "10m"               # how long the hidden panel stays loaded

[asks]
keep_missed = "24h"

[lock]
on_screen_lock = "keep"      # keep | revoke: drop every grant when hyprlock starts
night_after = "01:00"        # the lamp goes amber if anything is live after this
night_until = "06:00"

[expiry]
warn_before = "5m"
only_if_in_use = true        # only for grants an agent used in the last ten minutes

[vault]
stale_after = "14d"
rotate_after = "180d"

[[bundle]]                   # secrets granted together with one touch
name = "homelab"
secrets = ["SONARR_API_KEY", "RADARR_API_KEY", "PROWLARR_API_KEY", "SABNZBD_API_KEY", "TRUENAS_API_KEY"]
for = "9h"
key = "h"                    # press h on the Live tab

[[bundle]]
name = "cloudflare"
secrets = ["CLOUDFLARE_*"]
for = "2h"

[[bundle]]                   # break glass: every private secret, one touch
name = "open"
secrets = ["*"]
for = "1h"
key = "o"
alarm = true                 # the lamp goes red while it's live
```

A bundle counts only private secrets, since public ones never need a grant.

**Wide open.** When agents have to move fast across everything (an incident, say), an `alarm` bundle of `*` grants the whole vault with one touch, and no agent has to ask again until it ends. While more than half of an alarm bundle is live, the lamp shows an open lock with class `open`, the panel's chip turns red, and the tooltip says when the window closes. Nothing about it is a mode: it's a grant like any other, so it ends on its own, and `R` in the panel or `broker revoke --all` (middle-click on the lamp, with the waybar module above) closes it at once without a touch. Secrets added while it's open aren't in it. Give it a short `for`: while it's live, anything running as you can read every private secret.

Opening any drawer in the bar closes whichever one was open, Signal Box included: every app keeps to [bar-anchor](https://github.com/Lamproom/bar-anchor)'s one-drawer rule, which Signal Box speaks from Go.

Signal Box runs on Linux with Wayland for now. A macOS menu bar extra and a Windows tray flyout are planned; `broker board --json` works everywhere today.

## Threat model

broker is built against **accidental leaks**: tokens ending up in transcripts, logs, committed files, CI output, or a shell environment every process inherits. Against that it does well. Secrets aren't ambient, agents only ever hold the output of a command, private values are redacted from that output, grants expire on their own, and the log shows who asked.

It does not protect against:

- **A hostile agent holding a live grant.** Any process running as your user can read a granted secret from the keyring, or run `exec` and send the value somewhere instead of printing it. Grants are short for a reason.
- **Files the child writes.** Redaction covers the child's stdout and stderr only. If the command writes the token to a file, it's in the file.
- **Transformed values.** The redactor matches exact bytes. A value that comes out base64'd, URL-encoded, or wrapped across two lines isn't caught. Values shorter than 6 bytes aren't redacted at all.
- **A plain vault.** broker refuses human commands without a terminal, but `script` fakes one in a single line, so on a plain vault an agent can grant itself anything. The touch or the passphrase is what proves a human was there.
- **A leaked passphrase.** In the passphrase zone it's all it takes, from any machine that has the identity file.
- **A fake request window.** A hostile agent can draw its own look-alike window. On a passphrase vault that phishes the passphrase. On a hardware vault there's nothing to type, but if the agent starts its own unlock at the same moment, your touch completes that unlock instead of the one you think you're approving. Whoever gets that touch gets the private tier key, which opens every private secret from then on, not just the ones asked for.
- **Someone holding the phone page's TLS key.** The page's certificate key is a file your user can read. Something running as you that grabs it, and the page's port while broker isn't listening, can serve its own page, and the touch you give it hands over the phone's unlock key. That's the fake window again, on another screen. Other devices on your network can't do this: they don't have the key, and every API call needs the token only your phone holds.
- **A forged requester.** Something running as you can give its processes any name, run another agent's command line, or point broker at a log directory of its own. The window and the log tell you what cooperating agents did. They aren't proof against a hostile one.
- **Agents with a terminal.** Output to a terminal isn't redacted, so an agent harness that gives its commands a pseudo-terminal sees raw values.
- **Public secrets.** They're not redacted, by design. Don't put anything in `public` you'd mind seeing in a transcript.
- **Root, or anything that already owns your user.** It can read process memory, the keyring, and your terminal.
- **An unsigned broker on macOS.** Without the hardened runtime, a debugger running as you can read the approver's or grant agent's memory. Run the `codesign` line from [Install](#install).
- **A weak backup passphrase.** Use the generated one.
- **A lying Signal Box.** The lamp and the panel show what broker writes down: grants, the log, and the open request files. Something running as you can write those too, or answer on the panel's socket, and make the lamp say whatever it likes. It can't grant anything that way, since every grant still takes your touch, but treat the lamp as a view, not as proof.

## Platforms

v2 runs on Linux, macOS, and Windows 10 (1803 or later, for AF_UNIX sockets) and 11. The phone app runs on Android 8 or newer; the phone page needs Chrome on Android (see [Approving from your phone](#approving-from-your-phone)).

On Linux, grants are kernel keyring entries. The user keyring is per uid, so a grant made in your terminal is visible to agents in other sessions. It's also per **user namespace**, though: anything running under bubblewrap or flatpak (and agent sandboxes built on them) gets its own empty user keyring.

That's why every Linux grant also goes to `broker grantd`, the same in-memory agent macOS and Windows use, and why `exec` in a sandbox falls back to it when the keyring there has nothing. Outside a sandbox broker only reads the keyring, so nothing a sandbox puts in the agent reaches a command on the host. Share the directory read-only: connecting to the socket still works. A sandbox sees your grants as long as it shares broker's runtime directory (`$XDG_RUNTIME_DIR/broker`) and lets programs connect to a unix socket:

```console
$ broker grant GITHUB_TOKEN --for 1h
$ bwrap --dev-bind / / broker exec GITHUB_TOKEN -- gh auth status    # works
$ bwrap --dev-bind / / --tmpfs /run/user/1000/broker broker exec GITHUB_TOKEN -- true
{"error":"no_grant","names":["GITHUB_TOKEN"],"ask_human":"broker grant GITHUB_TOKEN --for 1h"}
```

If your sandbox hides that directory or blocks unix sockets, either share it in the sandbox's config or let `broker exec` run unsandboxed. The second one gives up the sandbox for that command: `broker exec` runs whatever it's handed, so allow it command by command, not as a blanket rule. The skill tells agents to recognize this and ask.

On macOS and Windows, grants live only in the grant agent described under [Grants](#grants), and a request window only opens from the desktop login session: an agent running over SSH (or as a Windows service) gets the plain `no_grant` and a terminal command instead. Windows can't show the requesting process's directory, so its window leaves that line out. `exec` on Windows has no signals to forward; Ctrl+C reaches the command directly, as it reaches everything on the console.

## Commands

Grouped as in `broker --help`. Every command takes `--help` for the details.

### Human commands

```sh
broker backup -o FILE                     # Write a passphrase-encrypted copy of the vault
              [--generate-passphrase] [--include-log]
broker bar [--once]                       # Signal Box's lamp for waybar, one JSON line per change
broker board [--tab TAB] [--center]       # Open or close the Signal Box panel at the bar icon
             [--json]
broker forget-copy DEST [NAME...]         # Stop listing a copy that exec --copy-to recorded
broker get NAME                           # Print a secret (private needs a fresh touch)
broker grant NAME... | --all              # Let exec use private secrets for a while (one touch)
             [--for DUR] [--force]
broker import FILE [--public]             # Move NAME=value lines from a shell env file into the vault
             [--overwrite] [--dry-run]
broker init --identity FILE...            # Create the vault, wrapped to one or more unlock identities
            [--insecure-plain-identity]
broker log [--since DUR] [--name NAME]    # Show the audit log
           [--json]
broker phone enroll [--name NAME]         # Approve requests from a phone, with a key plugged into it
             [--origin URL --cert FILE --key FILE] [--listen ADDR]
broker phone fcm KEY GOOGLE_SERVICES     # Set up the Android app's notifications (Firebase)
broker phone ls                           # List enrolled phones
broker phone rm NAME                      # Remove a phone's unlock (one touch)
broker restore FILE [--identity FILE...]  # Rebuild the vault from a backup
               [--insecure-plain-identity] [--force]
broker revoke NAME... | --all             # Drop grants before they expire
broker rm NAME                            # Delete a secret
broker set NAME [--public|--private]      # Store a secret from a hidden prompt or stdin
           [--desc TEXT] [--stdin]
```

### Agent commands (never prompt in the terminal)

```sh
broker exec NAME... -- CMD [ARGS...]      # Run CMD with secrets in its environment, redacting its output
            [--request [--reason TEXT]]   #   asking for missing grants in the request window first
            [--copy-to DEST]...           #   recording that CMD copies them to DEST
broker ls [--json]                        # List secrets, tiers, descriptions, grants, and copies (never values)
broker request NAME... [--for DUR]        # Ask for grants in the request window and wait for an answer
               [--reason TEXT] [--timeout DUR]
```

If an agent runs something that needs a prompt or a touch (`set` without `--stdin`, `grant`, a private `get`, `backup`, `restore`), it fails at once with `needs_human` and the exact command to hand you, instead of waiting on a prompt nobody will answer.

Files live under the XDG directories: `~/.config/broker` (with `board.toml` and `board.css` for Signal Box), `~/.local/share/broker`, and `~/.local/state/broker`. Set `BROKER_HOME` to put all three under one directory instead. How it all fits together (key wrapping, the keyring layout, the redactor, the backup format) is in [DESIGN.md](./DESIGN.md).

## License

[MIT](./LICENSE)
