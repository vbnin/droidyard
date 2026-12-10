# DroidYard

DroidYard is a local web console and command line tool for creating and managing Android virtual devices on one Apple Silicon Mac. It downloads Google's emulator and system images, creates devices, starts and stops them, runs commands and apps on them, enrolls them in Manager for Android and hands disposable devices to AI agents. You do not need Android Studio or a JDK.

DroidYard runs on macOS and manages Android emulators.

Current release: **1.0.2** · [Changelog](CHANGELOG.md)

<p align="center">
  <img src="assets/screenshots/dashboard.png" alt="DroidYard dashboard" width="900">
</p>

## Prerequisites

You need:

- An Apple Silicon Mac. Intel Macs are not supported.
- An administrator account for package installation.
- About 0.4 GB of free disk space for the emulator and about 1.9 GB for each system image. The Setup Wizard recommends 10 GB or more free.
- An internet connection to download the emulator, platform tools and system images from Google.

You do not need Android Studio, a JDK or an existing Android SDK. DroidYard can use an SDK you already have (see **Android SDK Settings** under [Configuration](#configuration)).

DroidYard manages devices on one Mac. There is no multi-host mode.

## Quick start

### 1. Install DroidYard

Download `DroidYard-1.0.2.pkg` from the [release page](https://github.com/vbnin/droidyard/releases).

Open the package in Finder or install it from Terminal:

```sh
cd "$HOME/Downloads"
sudo installer -pkg "./DroidYard-1.0.2.pkg" -target /
```

The package installs:

- `/Library/Application Support/DroidYard/droidyard`, the program
- `/usr/local/bin/droidyard`, a link to the program
- `~/Library/LaunchAgents/com.droidyard.agent.plist`, a launch agent that starts DroidYard at login and keeps it running

When the installer finishes, it starts DroidYard for the logged-in user and opens the dashboard in a new browser tab. If port 9001 is used by another program, DroidYard uses the next free port (9002, 9003 and so on) and remembers it. The package is signed with a Developer ID certificate.

Your devices, settings and downloaded SDK live in `~/Library/Application Support/DroidYard`. The installer never touches that folder.

**Upgrading.** Install the new package over an older one. The installer asks the running server to stop (including one you started by hand), loads the new launch agent and opens the dashboard once the new version answers. If you switched off Launch at login, the installer starts the server for this session only and leaves that setting alone. If the old server cannot be stopped, the installer cannot show a message on screen: it writes one to `/var/log/install.log`. Then run `droidyard stop`, followed by `droidyard open`.

### 2. Open the dashboard

```sh
droidyard open
```

This opens the dashboard (http://127.0.0.1:9001 unless the port changed) in your browser. If DroidYard is stopped, `droidyard open` starts it first. The installer already did this once for you.

### 3. Install the SDK tools and a system image

On a fresh install with no devices, the **Setup Wizard** opens by itself. Its five steps are Storage, Environment, Download images, First device and Review. Storage comes first so you can choose the Android SDK folder and the Virtual devices folder (and restart the server if you changed them) before anything is installed. In Environment, click **Install Android SDK** to download the emulator and platform tools into that folder, then pick a system image and click **Download**.

To do it by hand, open the **Configuration** tab and click **Install Android SDK** in Android SDK Settings. Then open **Image Management**, pick a system image and click **Download**. Choose a **Google Play** image if you want to enroll the device in Manager for Android.

### 4. Create a device

On the **Dashboard**, click **+ Create Device**. Pick **Create from image**, choose the system image and the device profile, set the memory and disk size, and click **Create Device**.

<p align="center">
  <img src="assets/screenshots/create-device.png" alt="DroidYard Create Device window" width="900">
</p>

From the terminal: `droidyard create pixel-1 --image 36`.

### 5. Run it

Click the blue Play button on the device row. The emulator opens in its own window. To start without a window, open the three-dot menu and click **Run headless**. From the terminal: `droidyard run pixel-1`.

## Basic usage

### The dashboard at a glance

The page has six tabs:

- **Dashboard** lists your devices with their state, port, internet and MDM status, image, profile, serial number and actions.
- **Performance** shows the Mac's CPU, memory, memory pressure, disk and uptime now and for the last 24 hours (one sample a minute, kept until the server stops).
- **Image Management** lists Google's system images, holds your enrollment profiles and the Create Device form.
- **Configuration** holds the Setup Wizard, SDK settings, the Device Scheduler, Server Settings, access tokens and agentic AI access.
- **Logs** shows the Run history (each device run with its start time, name, duration and trigger) and the Activity list (what DroidYard did).
- **Helper Guide** is this document.

The toggle at the top right switches between light and dark.

### Starting and stopping DroidYard

The launch agent keeps the server running. These commands control it:

```sh
droidyard status     # shows whether the server runs (exit 3 when it does not)
droidyard open       # starts the server if needed, then opens the dashboard
droidyard restart    # stops the server and starts it again
droidyard stop       # stops the server
droidyard start      # starts the server in the background
```

Stopping or restarting the server leaves running devices running. A restarted server finds them again. `droidyard help` lists every command.

### Device actions

On the Dashboard, the Play button starts a device in an emulator window. To start without a window, use Run headless in the three-dot menu (a running device has Restart with window and Restart headless). Each row also has a `>_` button (Terminal) and a three-dot button (More actions). The More actions menu holds the actions below. Most of them need a running device. Enrollment, Run with arguments and Wipe also work on a stopped device, and Wipe starts it.

To make several devices at once, open Create Device. Clone from template copies a stopped device (tag it `template` to list it first); Create from image makes new ones. Both take a name template (`$AUTONUM` for the next free number, `$RAND8` for eight random characters) and a count from 1 to 20, and every new device gets its own random serial number (the CLI's `clone --keep-serial` keeps the template's instead). A clone gets a new Android ID at its first start. Android can hold recent writes in memory, so before you stop a template, run `sync` in its terminal if you just changed something. Otherwise the clones may miss your last changes.

The table also shows each running device's Internet (Android's own connectivity check) and MDM (whether a device or profile owner is set) status, refreshed about every minute. The MDM column reads **Enrolled** in green (with the name of the enrollment profile below it when DroidYard enrolled the device), **Enrolling** in orange while an enrollment runs, and **Not enrolled** in red. An enrollment that fails shows Not enrolled even if Android already lists an owner, until the device is stopped, restarted or wiped. After a device stops, the last known values stay in grey. Edit device holds Tags and Notes, which you can change at any time; the search box finds them. `droidyard notes <name>` does the same from the terminal.

| Action | What it does |
| --- | --- |
| Terminal (`>_` button) | Runs a shell command on the device and shows the output. Running devices only. |
| Run script | Picks a script file and runs it on the device in the Terminal. |
| Details | Shows the model, Android version, boot state, Play services, owners and enrollment status, and lists the apps. You can uninstall an app there. |
| Settings | Changes Wi-Fi, mobile data, airplane mode, proxy, time zone and device name. Sets battery, GPS location, network speed and delay, calls, SMS and rotation. Saves, loads and deletes snapshots. |
| Enrollment | Shows the enrollment status and the BYOD steps for Manager for Android. Enrolls with a saved profile or opens an enrollment link (the IPv4 relay turns on for you), sets a QR image for the device camera and types an enrollment token. Also has Wipe. See [Enroll in Manager for Android](#enroll-in-manager-for-android). |
| Run with arguments | Sets emulator flags for the next start. A running device keeps the flags it started with. See [Launch arguments](#launch-arguments). |
| Install APK | Installs an APK file you pick. It replaces the app if it is already installed and grants its runtime permissions. |
| Screenshot | Saves the screen as a PNG file. |
| Push file | Copies a file from this Mac to the device. The device path must be under `/sdcard/`, `/storage/emulated/0/` or `/data/local/tmp/`. |
| Open URL | Opens a web, mail, phone, map or market link on the device. DroidYard reports success when the device accepts the command. It does not check the screen. |
| Screen off | Turns the screen off. |
| Wake | Turns the screen on. |
| Home | Presses Home. |
| Back | Presses Back. |
| Reboot | Restarts the device. |
| Wipe | Erases all data on the device: apps, accounts, files and settings. The device then starts again, which takes about 40 seconds. Type the device name to confirm. |

Each device has its own serial number. Details shows it. To change it, open Run with arguments, type a value in the Serial number field and click Save serial, or click Random. The new serial applies at the next start. On the command line, `droidyard serial <device>` prints the serial and `droidyard serial <device> [value|random]` sets a new one.

Every emulator of one version reports the same default serial. The serial makes each emulator unique, so DroidYard gives each device its own. The model name cannot be changed. A BYOD device shows a Google device id in Manager for Android instead of its serial.

### Command line

The command line works on the same devices. Use a device name or id. Add `--json` for machine-readable output.

- `droidyard info Pixel` shows the model, Android version, ABI, boot state, Play services and owners.
- `droidyard packages Pixel` lists third-party apps. Add `--all` to list every package.
- `droidyard install Pixel ~/Downloads/app.apk` installs an APK.
- `droidyard uninstall Pixel com.example.app` removes an app.
- `droidyard start-app Pixel com.example.app` opens an app.
- `droidyard open-url Pixel https://example.com` opens a link.
- `droidyard exec Pixel -- "df -h /data | tail -1"` runs a shell command and prints its output. One quoted argument is sent as a whole shell command. Several words are each quoted, so they reach the device as separate arguments. Add `--timeout SEC` to change the default of 120 seconds.
- `droidyard push Pixel ./notes.txt /sdcard/Download/notes.txt` copies a file to the device.
- `droidyard pull Pixel /sdcard/Download/notes.txt -o ./notes.txt` copies a file off the device.
- `droidyard screenshot Pixel -o screen.png` saves the screen as a PNG file.
- `droidyard power Pixel wake` does one of: `screen-off`, `wake`, `home`, `back`, `recents` or `reboot`.
- `droidyard wipe Pixel --yes` erases all data on the device and starts it again.
- `droidyard args Pixel -gpu host` sets a flag for the next start. `--clear` removes all flags.
- `droidyard notes Pixel --tags lab,QA --set "bench 2"` sets the tags and notes. Without flags it prints them. `--clear-tags` and `--clear-notes` remove them.
- `droidyard clone Pixel --name 'Pixel-$AUTONUM' --count 3` makes up to 20 copies of a stopped device. Single-quote the name so the shell does not expand `$AUTONUM` or `$RAND8`. A blank name uses `$RAND8`.

### Launch arguments

Run with arguments and `droidyard args` accept only the flags below. Each value is checked. A list holds at most 24 tokens, and each token is at most 200 bytes.

| Flag | Value | What it does |
| --- | --- | --- |
| `-gpu` | `auto`, `host`, `swiftshader_indirect`, `angle_indirect`, `guest` or `off` | Graphics rendering mode. |
| `-netspeed` | A speed name (`gsm`, `hscsd`, `gprs`, `edge`, `umts`, `hsdpa`, `lte`, `evdo` or `full`), or two numbers as `UP:DOWN` | Network speed. |
| `-netdelay` | `gprs`, `edge`, `umts` or `none` | Network delay. |
| `-http-proxy` | An http or https URL with a host and an optional port, no user name or password | HTTP proxy. |
| `-dns-server` | Up to 4 IPv4 addresses or host names, comma separated | DNS servers. |
| `-timezone` | A zone name such as `Europe/Paris` | Time zone. |
| `-change-locale` | A locale such as `en` or `en-US` | Locale. |
| `-change-language` | A two or three letter lower case code | Language. |
| `-change-country` | Two upper case letters | Country. |
| `-camera-back`, `-camera-front` | `none`, `emulated`, `virtualscene` or `webcam0` to `webcam9` | Camera source. |
| `-prop` | `name=value`, name up to 61 characters, value up to 80. At most 8 | System property. |
| `-cores` | A whole number from 1 to 16 | CPU cores. |
| `-phone-number` | 3 to 20 digits, with an optional leading `+` | Phone number. |
| `-selinux` | `disabled` or `permissive` | SELinux mode. |
| `-feature` | 1 to 40 letters, digits or underscores, with an optional leading `-` | Emulator feature. |
| `-no-boot-anim` | No value | Skips the boot animation. |
| `-no-snapshot-load`, `-no-snapshot-save` | No value | Does not load or save a snapshot at start or exit. |
| `-netfast` | No value | Turns off network shaping. |
| `-no-audio`, `-no-sim`, `-lowram`, `-writable-system`, `-no-passive-gps`, `-delay-adb` | No value | Audio off, no SIM, low RAM, writable system, no passive GPS, delayed adb. |

DroidYard refuses flags that it sets itself, and flags that reach the emulator's ports, files or shell. Examples are `-port`, `-avd`, `-datadir`, `-wipe-data`, `-no-window` and `-virtualscene-poster`, and any `-grpc` or `-net-tap` flag. Wipe restarts the emulator with its wipe option, so it erases all data on the device.

### Limits

- Most actions need a running device. Enrollment, Run with arguments and Wipe also work on a stopped device.
- Play Store images cannot be rooted.
- Airplane mode and time zone are not confirmed on the emulator. DroidYard sends the command but does not check its effect.
- Pushing a file to `/data/local/tmp/` is not confirmed.

## Configuration

The Configuration tab has these panels. Click Save configuration to keep changes; a bar shows "Unsaved changes" until you do.

- **Setup Wizard.** At the top. Click Launch Setup Wizard for a five-step guide: Storage (the Android SDK folder and the Virtual devices folder, both editable and defaulting to the DroidYard data folder, and the free disk space, 10 GB or more is recommended; a changed folder shows a Restart server now button, which saves the folders, restarts without asking and brings you back to this step; clicking Next without restarting shows a warning first), Environment (your Mac, the emulator and platform tools with Install Android SDK, which installs into the folder from the Storage step, and the agentic AI switch), Download images (pick a system image from the list and click Download), First device (pick an installed system image and a name, then Create Device, or click Download an image first to go back to the download step) and Review. Click Complete setup to save your choices. It opens by itself once per browser session on a fresh install with no devices; Escape or Skip closes it without completing. Tab stays inside the wizard while it is open.
- **Android SDK Settings.** Shows the emulator and platform tools, with Install Android SDK and a progress bar. The SDK folder field points DroidYard at an existing SDK, for example `/Library/Android/SDK`; click Restart server to use a new folder. The Virtual devices folder field sets where devices are stored (the DroidYard data folder by default, for example change it to `/Users/Shared/Android_VMs`). It applies after Restart server, and until then DroidYard refuses to create or clone devices so none lands in the old folder. It can only change while there are no devices. Max running devices sets how many devices can run at once (4 on a new server). Sections on this tab fold and unfold when you click their title.
- **Device Scheduler.** Keeps devices busy on its own. Set the Run interval (the shortest wait between starts), the Run window (how long each device runs), Max concurrent, the Selection mode (Sequential goes through your devices in the order you created them, Random picks any), Excluded names (one per line or comma separated), and optionally Daily hours (a window such as 22:00 to 06:00 that crosses midnight works). Click Pause scheduler or Resume scheduler to switch it at once; it starts paused. The status line shows the next start. Switch on Headless mode to start scheduled devices without an emulator window (off by default, like Tart Oven). The scheduler stops only the devices it started, and never touches one you started yourself. Max running devices under Android SDK Settings always applies. Devices it starts show as "scheduler" in the Run history.
- **Server Settings.** Server label (shown in the header instead of the Mac's name), Listen host:port, History retention (days), and under Advanced the Log file path. A new listen address applies after you click Restart server. A network address (anything but 127.0.0.1, ::1 or localhost) needs an access token first, see [Security](#security). The page says "Restart to apply" until then. A saved listen address is used by `droidyard serve`; `droidyard start` and `droidyard open` bind the address given by `--addr` (default 127.0.0.1:9001). The Log file path is saved but not used yet; the server log stays in the data folder as server.log. Launch at login starts DroidYard when you log in: switching it on writes `~/Library/LaunchAgents/com.droidyard.agent.plist` and takes effect at your next login (it is refused when the running copy of DroidYard sits in a temporary folder). Restart server and Stop server leave running devices running. A restarted server finds them again.
- **Update check.** DroidYard looks for a newer release once at start and then every 24 hours, with one request to the GitHub releases feed of this project (`api.github.com/repos/vbnin/droidyard/releases/latest`). The request carries only the app name and version (`droidyard/1.0.2`). When a newer release exists, a banner appears with a View release link; the cross on it hides that version until a newer one comes out. Under Server Settings, switch off Check for DroidYard updates to stop the check and remove the banner. Nothing is downloaded or installed for you.
- **adb port.** DroidYard's adb server uses port 5038 unless you set `DROIDYARD_ADB_PORT` to another port from 1024 to 65535 (not 5037) before `droidyard serve`, `start` or `restart`; `GET /api/info` shows the port in use.
- **Add-Ons.** The switch "Display agentic AI features" shows or hides the Agentic AI access panel (see [AI agents](#ai-agents)).

## Image Management

The Image Management tab lists Google's arm64 system images, newest Android version first. Google Play images are listed next to Google APIs images. Each row shows its variant:

- **Google Play**: has the Play Store and Google Play services. These images show a **BYOD enrollment supported** pill. Manager for Android enrollment needs one of these (its image name contains `playstore`).
- **Google APIs**: has no Play Store.
- **Google Play (16 KB pages)** and **Google APIs (16 KB pages)**: images with a 16 KB page size. You can create a device from one, but booting one is not tested.

To create a device from the command line, give an API level: `droidyard create <name> --image 35`. It picks the installed image of that level. If the level has both a Google Play and a Google APIs image installed, it picks Google Play and prints which one it used. A full image id, such as `system-images;android-35;google_apis;arm64-v8a`, always wins.

## Enroll in Manager for Android

Manager for Android uses Google's Android Device Policy app (ADP). It needs Android 13 or later on a Google Play image, with Google Play services. Open a device's three-dot menu and click Enrollment. The window lists the BYOD steps and shows the enrollment status.

### Emulator limits

On a Google Play image, Android reports the device as already set up. Wipe gives a clean device only.

### Automatic enrollment with enrollment profiles

Save your BYOD enrollment tokens once, then enroll a device with two clicks.

1. On the Image Management tab, in BYOD Enrollment Tokens for EMM, click **+ Add Token**. Type a Server Name and paste the token, or the whole enrollment link from the profile's Enrollment tab in the Manager for Android console. DroidYard keeps the token on this Mac (file `enroll-profiles.json` in the data folder, readable only by you) and never shows it again. The table shows `(saved)`. Edit with an empty token field keeps the saved one.
2. Start a Google Play device, open its three-dot menu, click Enrollment, pick the profile and click **Enroll**. DroidYard first turns on the IPv4 relay for the device if it is off (and leaves it on), then opens the link. The relay also turns on by itself when you open an enrollment link with Open on device and taps through the panes: Next, Accept and continue, then Skip on the account sign-in. After that it finishes the work checklist on the device (install the work apps, set up Jamf Companion, grant its permissions). The window shows each step. It ends on Jamf Companion's status page. It knows where the buttons are for these hardware profiles: Pixel 4, Pixel 6, Pixel 7, Pixel 8, Medium Phone, Small Phone, Tablet and Pixel Tablet. Another screen size is refused before anything is tapped; then finish the setup on the device.
3. A tenant that requires a managed Google account sign-in cannot finish this way. The run stops with "needs a managed Google account sign-in" and leaves the device for you to finish by hand (see the manual steps below).

From the terminal: `droidyard enroll-profile add <name>` (reads the token or link from standard input, or from `DROIDYARD_ENROLL_TOKEN`), `droidyard enroll-profile list`, `droidyard enroll-profile delete <name>`, and `droidyard enroll <device> --profile <name>`. AI agents (MCP) cannot enroll and never see tokens.

### Work profile by hand (BYOD, no factory reset)

Use a Google Play image. On a Google APIs image the link does nothing, because that image has no Play Store.

1. Nothing to set up for the network: the IPv4 relay (see IPv4 relay below) turns on by itself when you click Open on device.
2. In the Manager for Android console, open the profile's Enrollment tab and copy the enrollment link.
3. In the Enrollment window, paste the link and click Open on device. DroidYard sends the link to Google Play services first, so "Set up your work profile" opens on the device.
4. Follow the steps on the device: Next, then Accept and continue.
5. When Google shows "Sign in with your work account", sign in with a managed Google account from your Manager for Android tenant. Type it in the emulator window. DroidYard never sees or stores it. Whether Skip works depends on the tenant: a tenant that limits accounts to its own domain fails with "No account in an allow-listed domain" after Skip, and the device never appears in Manager for Android. A tenant that does not require an account accepts Skip.
6. The relay stays on after enrollment, because the device keeps using it.

If a step fails, click Wipe and start again. Wipe also removes a half-created work profile left by a failed attempt.

What was verified: on 2026-11-24 a device enrolled through this route (with the sign-in) and appeared in Manager for Android. On 2026-11-25 a tenant that does not require an account enrolled with Skip.

### IPv4 relay

An emulator has an IPv6 address but no IPv6 route. Without the relay, ADP fails with "No connection" during enrollment. The IPv4 relay is a small HTTP CONNECT relay on this Mac that uses IPv4 only. Turn on IPv4 relay in the Enrollment window (the device must be running). DroidYard starts the relay on 127.0.0.1:18899 and sets the device's proxy to 10.0.2.2:18899, which is this Mac as the emulator sees it. A device with the relay on shows a `relay` tag in its row.

- The relay turns on when Enroll runs or an enrollment link is opened, and stays on. The window has no switch for it any more. To turn it off for a device, send `POST /api/device/relay` with `{"id":"<device id>","enabled":false}`; that clears the device's proxy and stops the relay when no other device uses it.
- While the relay is on and DroidYard is stopped, the device has no internet, because its proxy points at a port that nothing listens on.
- To use another port, set `DROIDYARD_RELAY_PORT` (1024 to 65535) before you start DroidYard. Any other value stops the server at startup.

### QR image for the device camera

This is not tested on an emulator. Download the QR image from the profile's Enrollment tab. In the Enrollment window, under QR image for the device camera, choose it. It must be PNG or JPEG, up to 2 MiB. The image applies at the next start, and Wipe starts the device, so choose the image before you click Wipe. Use it where a screen asks you to scan a QR code, for example Settings > Google > Set up & restore > Set up your work profile on a Play image.

### Enrollment token

A screen that asks for an enrollment token or code can take one typed in. Tap the field on the device first. Then paste the token in the Enrollment window and click Type on device. DroidYard does not store or log the token. Which screen accepts it on the emulator is not confirmed.

### Status line

The status line in the Enrollment and Details windows comes from `dpm list-owners`. It reads one of these:

- `Not managed`
- `Work profile managed by <app> (user N)`

### Not confirmed

- Whether a screen on the emulator accepts a typed enrollment token.
- Whether the emulator camera reads the QR image.

## AI agents

DroidYard can hand disposable Android emulators to an AI agent such as Claude Code. The agent clones a template you prepared, runs commands in the clone, looks at its screen, and destroys it. Every device an agent creates is deleted when its lease ends, so a forgotten device never holds one of your running slots.

### Set it up
1. Make a template: create a device, start it once, set it up the way you want (apps, settings), then stop it. Run `sync` in its terminal before stopping so recent changes reach the disk. Do not sign in with a personal account or enroll it: every clone gets a copy of everything inside the template.
2. Switch on **Display agentic AI features** under **Configuration, Add-Ons**. In **Agentic AI access**, switch on **Allow AI agents to lease devices**, set **Longest lease (min)**, pick the **Agent templates**, and click **Save configuration**.
3. Generate a dashboard access token under **Server Settings**. Without one, any program on this Mac can use the whole dashboard, an agent included; with one, an agent token reaches only the agent API.
4. Click **Create agent token** and give it a name such as `claude`. The token is shown once. **How to connect an AI client** shows a ready-to-paste command for Claude Code, the config block for Claude Desktop and other MCP clients, and a `curl` test. From a terminal: `droidyard token agent create claude`, `droidyard token agent list` and `droidyard token agent revoke claude`.

### Connect an agent
```
claude mcp add droidyard --scope user -e DROIDYARD_TOKEN=<agent token> -- /usr/local/bin/droidyard mcp
```
`droidyard mcp` reads `DROIDYARD_TOKEN` (required), `DROIDYARD_URL` (default: the local server) and `DROIDYARD_INSECURE=1` (accept a self-signed certificate on a custom https address). To check the token: `curl -s -H "Authorization: Bearer <agent token>" http://127.0.0.1:9001/api/agent/info`. `401` means a wrong token, `403 agent_api_disabled` means agent access is off.

### What an agent can do
`droidyard_info` (templates and limits, call first), `create_device` (clone a template, wait until it is ready), `device_status`, `list_devices`, `exec` (an `adb shell` command, with `cwd` and `env`; each call is a fresh shell), `extend_device`, `destroy_device`, `screenshot` and `logcat`. The server enforces the longest lease and Max running devices. An agent sees only the devices its own token created. A lease that ends stops and deletes the device. `/api/agent/guide` and `/api/agent/openapi.json` describe the API for agents.

## Security

By default DroidYard answers only on this Mac and asks for no login. Anyone who can use this Mac's loopback address can use it. To open it to the network, first make an access token.

- **Access token.** Configuration, Server Settings, Access token: click Generate token. The token appears once. Click Copy and keep it: only a hash is stored, so it cannot be shown again. From then on the page asks for it (Sign in) and a Sign out button appears in the header. Click Rotate token to replace it (every other browser is signed out) or Remove token to switch the login off. Scripts send `Authorization: Bearer <token>`. After 5 wrong tries in a minute an address is locked out for a minute (a browser on this Mac itself is never locked out). On the command line: `droidyard token generate`, `droidyard token status`, `droidyard token revoke`. The command line tool keeps working without your token: it uses a key file in the data folder that only your own programs on this Mac can use, and it sends that key only to a server that first proves it holds it.
- **Agent tokens.** Each AI agent gets its own token: `droidyard token agent create <name>` prints it once, `droidyard token agent list` shows the names with when each was made and last used, and `droidyard token agent revoke <name>` removes one. Revoking does not delete the devices the agent leased; they go when their lease runs out. The server must be running for these commands.
- **Network access.** Type an address such as `0.0.0.0:9001` in Listen, click Save configuration, then Restart server. This is refused until a token exists. While it is on, Remove token is refused: set Listen back to `127.0.0.1:9001`, save and restart first. Open the dashboard with this Mac's IP address or name (for example `http://my-mac.local:9001`).
- **HTTPS.** Configuration, Server Settings, HTTPS: click Generate self-signed certificate, click Save configuration if the page says there are unsaved changes, then click Restart server. The browser will warn once about the self-signed certificate. To use your own certificate, switch on Serve over HTTPS and enter the full paths of the certificate and key files (PEM, each under 1 MB), then save and restart. If those files cannot be loaded at start, DroidYard logs a warning and uses its own self-signed certificate; it never falls back to plain HTTP. Self-signed certificates last a year and are renewed at start when they are within 30 days of expiry. `droidyard tls status` shows the state and `droidyard tls self-signed` makes a certificate. A new certificate applies after a restart; until then the server keeps serving the old one, and the command line tool still reaches it.
- **What this does not cover.** The emulator and adb ports stay on this Mac, without a login, as Google built them. Use HTTPS when the network address is on, or the token travels unencrypted (the page warns you).


## Troubleshooting

### The dashboard does not open

Run:

```sh
droidyard status
droidyard open
```

Then read the logs. The launch agent writes to `~/Library/Logs/DroidYard.log`, and the server keeps `server.log` in the data folder (`~/Library/Application Support/DroidYard`). The Logs tab shows what DroidYard did.

### Port 9001 is already in use

When DroidYard starts without an address you gave and another program holds the port, it moves to the next free port by itself (up to 50 higher), saves it and logs `port 9001 is used by another program; using port 9002`; `droidyard open` and the other commands find it through the saved address. It never moves off a port that another DroidYard holds. If you gave the address yourself (`-listen` or `--addr`), the start fails instead. Start DroidYard on a different address, for example `droidyard start -listen 127.0.0.1:9002`, and point the other commands at it with `--addr http://127.0.0.1:9002` or the `DROIDYARD_ADDR` variable.

### adb does not see a device, or another adb server gets in the way

DroidYard runs its own adb server on port 5038 so it never fights the one Android Studio uses. If another program already uses 5038, set `DROIDYARD_ADB_PORT` to a free port from 1024 to 65535 (not 5037) before `droidyard serve`, `start` or `restart`. `GET /api/info` shows the port in use.

### The Image Management list is slow or empty

The list comes from Google and needs an internet connection. Offline, the page waits for a timeout each time it loads. Reconnect and click Refresh.

### A clone is missing the template's latest changes

Android keeps recent writes in memory. Before you stop a template, run `sync` in its Terminal, then stop it and clone it.

### Enrollment fails with "No connection"

An emulator has no IPv6 route. DroidYard turns on its IPv4 relay when you click Enroll or open an enrollment link. If it still fails, see [IPv4 relay](#ipv4-relay).

### Enrollment stops with "needs a managed Google account sign-in"

Your tenant requires a managed Google account, so DroidYard cannot finish alone. Finish the sign-in in the emulator window (see [Work profile by hand](#work-profile-by-hand-byod-no-factory-reset)).

### An enrollment link does nothing

The device uses a Google APIs image, which has no Play Store. Create the device from a Google Play image.

### An AI agent gets 401 or 403

`401` means a wrong token. `403 agent_api_disabled` means agent access is off: switch on **Allow AI agents to lease devices** under Agentic AI access and save.

## Uninstall DroidYard

Run `sudo droidyard uninstall`. It lists what it will remove, asks `Continue? [y/N]` (add `--yes` to skip the question), stops the launch agent and the server, then removes the launch agent, the `/usr/local/bin/droidyard` link, the app folder, the server log, the installer receipt and the downloaded Android SDK in the data folder. Your virtual devices, settings and the device files stay, so a later install picks them up again. It refuses to run while devices are running.

```sh
sudo droidyard uninstall          # keeps your virtual devices and settings
sudo droidyard uninstall --all    # also stops devices, then deletes the whole data folder
```

`--all` also deletes the virtual devices in a custom Virtual devices folder (only the device files; the folder stays if it holds other files). `droidyard uninstall <device> <package>` still removes an app from a device.

From a clone of the repository, `scripts/uninstall-droidyard.sh` does the same without the program:

```sh
sudo ./scripts/uninstall-droidyard.sh
```

It stops the launch agent and the server, then removes the launch agent, the `/usr/local/bin/droidyard` link (only if it points at the app), the app folder, the server log and the installer receipt. It asks before each step. Add `--yes` to skip the question about the app, and `--delete-data` to also remove the data folder (settings, devices, the Android SDK and system images). Without `--delete-data` the data folder stays.

## Build from source

Building requires Go 1.24.3 or later.

```sh
git clone https://github.com/vbnin/droidyard.git
cd droidyard
go build -o output/droidyard ./cmd/droidyard
./output/droidyard serve
```

Run the build, vet and tests with:

```sh
./scripts/check.sh
```

To build the installer package (unsigned for development):

```sh
./packaging/build-pkg.sh
```

The package is written to `output/DroidYard-<version>.pkg`. For a signed and notarized package, run `SIGN_PKG=true NOTARIZE=true ./packaging/build-pkg.sh`. It needs a Developer ID Application and a Developer ID Installer certificate in your keychain and a stored notarytool profile (see the header of `packaging/build-pkg.sh`).

## Support and license

Report bugs through the [GitHub issue tracker](https://github.com/vbnin/droidyard/issues).

DroidYard is released under the [MIT License](LICENSE).

The Android SDK, emulator and system images are Google's, under Google's own license terms. DroidYard downloads them from Google when you ask it to and does not include them.

## Screenshots

<p align="center">
  <img src="assets/screenshots/create-device.png" alt="DroidYard Create Device window" width="900">
</p>
