<p align="center">
  <img src="assets/logo.png" alt="getme logo" width="96" height="96">
</p>

<h1 align="center">getme</h1>

<p align="center">
  A dead-simple self-hosted shopping list for your household, with accounts and a JSON API.
</p>

<p align="center">
  <a href="https://github.com/tylxr59/getme/releases/latest">Latest release</a> ·
  <a href="https://github.com/tylxr59/getme/pkgs/container/getme">Docker image</a> ·
  <a href="docs/api.md">API</a> ·
  <a href="LICENSE">MIT License</a>
</p>

---

getme is a fast, shared list for groceries, errands, or whatever everyone in the house needs to track. It runs in any browser, stores everything in one SQLite file, and pairs with [getme for Pebble](https://github.com/tylxr59/getme-for-pebble) on your wrist and [CookMe](https://github.com/tylxr59/CookMe) in the kitchen.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/screenshot-dark.png">
    <img src="assets/screenshot-light.png" alt="getme showing a grocery list" width="320">
  </picture>
</p>

## Highlights

- **Fast editing.** Add and edit inline, drag to reorder (press and hold on phones), swipe left to delete, and copy the list as Markdown.
- **Check-off flow.** Checked items drop into a Done section with a progress bar, and the list refreshes automatically when you return to the tab.
- **Accounts or open access.** Create household accounts in the setup wizard, or leave the list open on your home network.
- **API tokens and JSON API.** Generate revocable tokens for [getme for Pebble](https://github.com/tylxr59/getme-for-pebble), [CookMe](https://github.com/tylxr59/CookMe), iOS Shortcuts, or Home Assistant. See [docs/api.md](docs/api.md).

## Quick start

Open `http://your-server:8080` after starting to walk through the setup wizard (name your list, choose accounts or open access, and optionally create an API token). Standalone binaries for Linux, macOS, and Windows are also on the [releases page](https://github.com/tylxr59/getme/releases/latest).

### Docker

```sh
docker run -d --name getme --restart unless-stopped \
  -p 8080:8080 -v getme-data:/data \
  ghcr.io/tylxr59/getme:latest
```

### Docker Compose

Uses the [`compose.yaml`](compose.yaml) in this repo:

```sh
curl -O https://raw.githubusercontent.com/tylxr59/getme/main/compose.yaml
docker compose up -d
```

### Unraid

Download the template from the Unraid terminal:

```sh
wget -O /boot/config/plugins/dockerMan/templates-user/my-getme.xml \
  https://raw.githubusercontent.com/tylxr59/getme/main/unraid/getme.xml
```

Then go to **Docker → Add Container**, choose **getme** from the **Template** dropdown, and click **Apply**.

Upgrading from the older PHP version (getme 2)? See [docs/upgrading.md](docs/upgrading.md).

## Configuration

All environment variables are optional:

| Variable | Default | Purpose |
| --- | --- | --- |
| `GETME_ADDR` | `:8080` | Listen address and port |
| `GETME_DATA_DIR` | `/data` | Where `getme.db` lives (`./data` outside Docker) |
| `PUID` / `PGID` | data dir owner | User and group to run as |

When exposing getme to the internet, put it behind an HTTPS reverse proxy that sends `X-Forwarded-Proto: https` and turn sign-in on. Keep open lists on your LAN or VPN.

## Troubleshooting

- **Locked out of the only admin account:** Run `docker exec getme getme reset-password <username>` (the container has no shell, so run `getme` directly via `docker exec`).
- **`unable to open database file (14)`:** Update to 3.0.1+ (which matches your data folder's owner automatically) or set `PUID`/`PGID` for read-only/network shares.
- **Signed out after every restart:** Make sure `/data` is backed by a persistent volume.
- **App gets `401 unauthorized`:** Its API token was revoked or its account was removed; create a new token under **Settings → API tokens**.

## License

MIT. See [LICENSE](LICENSE).
