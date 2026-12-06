<p align="center">
  <img src="assets/logo.png" alt="getme logo" width="112" height="112">
</p>

<h1 align="center">getme</h1>

<p align="center">
  A dead-simple, self-hosted shared list. One small container, one SQLite file.
</p>

<p align="center">
  <a href="https://github.com/tylxr59/getme/actions/workflows/ci.yml"><img alt="CI status" src="https://github.com/tylxr59/getme/actions/workflows/ci.yml/badge.svg"></a>
  <a href="https://github.com/tylxr59/getme/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/tylxr59/getme?display_name=tag&sort=semver"></a>
  <a href="#-quick-start"><img alt="Docker image" src="https://img.shields.io/badge/docker-ghcr.io%2Ftylxr59%2Fgetme-2496ed?logo=docker&logoColor=white"></a>
  <a href="LICENSE"><img alt="MIT license" src="https://img.shields.io/badge/license-MIT-97ca00"></a>
</p>

<p align="center">
  <a href="#-features">Features</a> ·
  <a href="#-quick-start">Quick start</a> ·
  <a href="#-upgrading-from-getme-2">Upgrading</a> ·
  <a href="#-accounts-and-api-tokens">Accounts</a> ·
  <a href="docs/api.md">API</a>
</p>

---

getme is a self-hosted list for groceries, errands, or anything else, shared by
the people you live with. Because sometimes you just need a list that:

- Works on any device with a browser
- Everyone in the house can add to
- Doesn't track you
- Runs anywhere Docker does, including a Raspberry Pi

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/screenshot-dark.png">
    <img src="assets/screenshot-light.png" alt="getme showing a grocery list" width="320">
  </picture>
</p>

> [!NOTE]
> getme 3 is a rewrite that runs in Docker. The original PHP version is archived at
> [getme-legacy](https://github.com/tylxr59/getme-legacy). See
> [Upgrading from getme 2](#-upgrading-from-getme-2) to bring your list along.

> [!TIP]
> Take your list to your wrist with [getme for Pebble](https://github.com/tylxr59/getme-for-pebble), the Pebble Time 2 companion app.

## 🎯 Features

| Feature                 | What it does                                                                                              |
| ----------------------- | --------------------------------------------------------------------------------------------------------- |
| ✏️ **Quick editing**    | Add and edit items. Press Enter while editing to save and start the next one.                             |
| ✅ **Check off items**  | Checked items move to a Done section, and a progress bar shows how far along you are.                     |
| ↕️ **Drag to reorder**  | Drag with a mouse, or press and hold on a phone so a swipe still scrolls.                                 |
| 🗑️ **Quick delete**     | Hover and click the trash can, or swipe left on a phone.                                                  |
| 👥 **Accounts**         | Everyone signs in with their own account, or leave the list open to anyone with the link.                 |
| 🔑 **API tokens**       | Connect apps and scripts with revocable tokens. Their changes are credited to you.                        |
| 🧙 **Setup wizard**     | Name the list and create accounts in the browser. No config files or environment variables.               |
| 🌗 **Dark mode**        | Follows your system theme.                                                                                |
| 🔄 **Always current**   | Refreshes when you return to the tab.                                                                     |
| 📋 **Copy as Markdown** | Paste your list anywhere.                                                                                 |
| ⌚ **Pebble app**       | Check and add items from your wrist with [getme for Pebble](https://github.com/tylxr59/getme-for-pebble). |

## 🚀 Quick start

```bash
docker run -d --name getme --restart unless-stopped \
  -p 8080:8080 -v getme-data:/data \
  ghcr.io/tylxr59/getme:latest
```

Open `http://your-server:8080` and the setup wizard walks you through the rest:

1. **Name your list.**
2. **Choose who can use it:** people with an account (you become the admin),
   or anyone with the link.
3. **Optionally create a token** for getme for Pebble.

Or with Docker Compose, using the [`compose.yaml`](compose.yaml) in this repo:

```yaml
services:
  getme:
    image: ghcr.io/tylxr59/getme:latest
    container_name: getme
    restart: unless-stopped
    ports:
      - "8080:8080"
    volumes:
      - getme-data:/data

volumes:
  getme-data:
```

Images are published for `amd64`, `arm64`, and `arm/v7`. The `latest` tag
follows the newest release. Pin a version like `3` or `3.0.1` if you prefer.

### Configuration

None is required. A few optional environment variables exist:

| Variable          | Default        | Purpose                                                   |
| ----------------- | -------------- | --------------------------------------------------------- |
| `GETME_ADDR`      | `:8080`        | Address and port to listen on                             |
| `GETME_DATA_DIR`  | `/data`        | Where `getme.db` lives (`./data` outside Docker)          |
| `PUID` / `PGID`   | data folder's owner | User and group to run as                             |

getme runs as whoever owns its data folder, so bind mounts work without
`chown`. With a named volume, as above, that's an unprivileged user
(UID 65532). The container starts as root only to check the folder, then
switches users before opening anything. Set `PUID` and `PGID` to pick the user
yourself. Passing `--user` also works.

### Unraid

**From the template.** Download it to Unraid's user templates folder from
the Unraid terminal (**>_** in the top bar):

```bash
wget -O /boot/config/plugins/dockerMan/templates-user/my-getme.xml \
  https://raw.githubusercontent.com/tylxr59/getme/main/unraid/getme.xml
```

Then go to **Docker → Add Container**, choose **getme** under **Template**,
and click **Apply**.

**By hand.** Go to **Docker → Add Container** and fill in:

| Field | Value |
| --- | --- |
| Name | `getme` |
| Repository | `ghcr.io/tylxr59/getme:latest` |
| Network Type | `bridge` |
| WebUI (Advanced View) | `http://[IP]:[PORT:8080]/` |
| Icon URL (Advanced View) | `https://raw.githubusercontent.com/tylxr59/getme/main/web/static/icon.png` |

Then use **Add another Path, Port, Variable, Label or Device** twice:

| Config Type | Name | Container value | Host value |
| --- | --- | --- | --- |
| Port | WebUI port | `8080` | `8080`, or any free port |
| Path | Data | `/data` | `/mnt/user/appdata/getme` |

Click **Apply**, then open the WebUI from the container's menu to run the
setup wizard.

No variables are needed. getme runs as `nobody:users` (99:100), the owner of
its appdata folder, like your other containers. To run it as someone else,
add `PUID` and `PGID` variables.

Your list lives in `/mnt/user/appdata/getme/getme.db`, so Unraid's appdata
backup covers it. To update, use **Check for Updates** on the Docker tab: the
`3` tag follows every 3.x release.

If you forget your password, run this in the Unraid terminal. The container
has no shell, so its **Console** option won't open.

```bash
docker exec getme getme reset-password <username>
```

### Without Docker

Each [release](https://github.com/tylxr59/getme/releases/latest) includes
single-file binaries for Linux (amd64, arm64, arm), macOS, and Windows:

```bash
./getme   # serves on :8080 and stores data in ./data
```

## 🚚 Upgrading from getme 2

getme 3 replaces the PHP app with a container. Your list comes along:

1. Back up `getme.db` from your getme 2 folder, or from your `GETME_DATABASE`
   path.
2. Put it in getme 3's data directory as `getme.db`. With a named volume:

   ```bash
   docker run --rm -v getme-data:/data -v "$PWD":/from alpine \
     sh -c 'cp /from/getme.db /data/getme.db && chown 65532:65532 /data/getme.db'
   ```

3. Start getme 3 and run the setup wizard. Your items, their order, and their
   checked state are kept.

Things to know:

- **The API changed.** getme 3 moves to `/api` endpoints and uses tokens when
  sign-in is on. See [changes from getme 2](docs/api.md#changes-from-getme-2).
- **getme for Pebble** needs [version 3.0.0 or later](https://github.com/tylxr59/getme-for-pebble/releases) and, if sign-in is on, an API token.
- **Still need the PHP version?** It's archived, read-only, at
  [tylxr59/getme-legacy](https://github.com/tylxr59/getme-legacy), with the
  [2.2.0 download](https://github.com/tylxr59/getme-legacy/releases/tag/v2.2.0).
  It's no longer maintained.

## 👥 Accounts and API tokens

**Accounts.** When sign-in is on, everyone shares one list but signs in with
their own username and password. The account created in the setup wizard is an
admin. Admins add people in **Settings → People**, which gives each new person
a temporary password to change after signing in. Admins can also reset
passwords, make other admins, rename the list, and remove people.

**Open list.** If you chose "Anyone with the link", there are no accounts and
anyone who can reach getme can use it, just like getme 2. You can turn on
sign-in later in Settings by creating an admin account. An admin can also turn
it off again, which deletes all accounts and tokens.

**Other pages.** By default, a browser can only change the list from getme's
own pages, so a page you wrote yourself, such as one opened from your computer,
gets `403 forbidden` when it adds items. On an open list you can allow this in
the setup wizard or in **Settings → Other pages**. It's off by default and has
no effect while sign-in is on. Turning on sign-in turns it off. While it's on,
**any website opened in a browser that can reach getme can change your list**,
so only allow it if getme is reachable from your home network alone, never from
the internet. On a list with sign-in, use an API token instead.

**API tokens.** Each person can create tokens in **Settings → API tokens** for
getme for Pebble, iOS Shortcuts, Home Assistant, or their own scripts. A token
acts as the person who created it. Items it adds show who added them, like
"alice via Pebble". Tokens are shown once, and revoking one cuts off that app
immediately. Admins can see and revoke anyone's tokens.

```bash
curl -X POST https://your-server/api/items \
  -H "Authorization: Bearer getme_..." \
  -d '{"name": "Milk"}'
```

See the [API documentation](docs/api.md) for every endpoint, plus the sync
endpoint that offline-capable apps should use.

### Forgot your password?

Ask an admin to reset it in Settings. If you're the only admin, reset it from
the server:

```bash
docker exec getme getme users                     # list accounts
docker exec getme getme reset-password <username> # prints a temporary password
```

## 🔐 Security

- Passwords are hashed with bcrypt. Session cookies and API tokens are random
  256-bit secrets, and only their hashes are stored.
- Repeated failed sign-ins from one address are locked out for increasing
  periods.
- Requests from other websites can't change your list, even an open one,
  through a visitor's browser. On an open list you can turn this off in
  **Settings → Other pages** (see [Accounts and API tokens](#-accounts-and-api-tokens)).
  Only do that if getme is reachable from your home network alone.
- Serve getme over HTTPS if it's reachable from the internet. Put it behind a
  reverse proxy such as Caddy, Traefik, or nginx. getme marks its cookie
  `Secure` when the proxy sends `X-Forwarded-Proto: https`. Subpaths like
  `https://example.com/getme/` work if the proxy strips the prefix.
- An open list is open to anyone who can reach it. Keep open lists on your
  home network or VPN.

## 🩺 Troubleshooting

| Symptom                                    | Fix                                                                                                                                                       |
| ------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `unable to open database file (14)`        | getme can't write to its data folder. Update to 3.0.1 or later, which runs as the folder's owner. On a read-only or network share, set `PUID`/`PGID` to a user who can write there. |
| Signed out after every restart or change   | Sessions are stored in `getme.db`, so check that `/data` is a persistent volume.                                                                          |
| Locked out of the only admin account       | `docker exec getme getme reset-password <username>`                                                                                                       |
| An app gets `401 unauthorized`             | Its token was revoked or its owner was removed. Create a new token in Settings.                                                                           |
| getme for Pebble can't connect             | Check the URL loads from your phone's browser, then see the [Pebble app's troubleshooting](https://github.com/tylxr59/getme-for-pebble#-troubleshooting). |

## 👋 Development

getme is a Go module with no CGO. The browser code is plain JavaScript with no
build step. See [architecture](docs/architecture.md) and the
[API](docs/api.md).

```bash
go run ./cmd/getme                 # http://localhost:8080, data in ./data
go test -race ./...                # server tests
node --test tests/web.test.js      # browser client tests
docker build -t getme .            # container image
```

CI runs these checks and a multi-arch image build for every push and pull
request. Bug reports and contributions are welcome through
[GitHub Issues](https://github.com/tylxr59/getme/issues).

## 📦 Releases

Push a `v<version>` tag. The [release workflow](.github/workflows/release.yml)
runs the tests, then:

- Publishes multi-arch images to `ghcr.io/tylxr59/getme` with tags for the
  version, the minor version, the major version, and `latest`.
- Attaches standalone binaries to a GitHub release with generated notes.

## 📃 License

getme is available under the [MIT License](LICENSE).
