# Upgrading from getme 2

getme 3 replaces the older PHP app with a single Go binary / Docker container. Your existing list migrates straight over:

1. Back up `getme.db` from your getme 2 folder (or `GETME_DATABASE` path).
2. Copy it into getme 3's data directory as `getme.db`. With a named Docker volume:

   ```sh
   docker run --rm -v getme-data:/data -v "$PWD":/from alpine \
     sh -c 'cp /from/getme.db /data/getme.db && chown 65532:65532 /data/getme.db'
   ```

3. Start getme 3 and finish the setup wizard. Your items, order, and checked state are preserved.

## Breaking changes from getme 2

- **API endpoints changed.** getme 3 uses `/api` routes and Bearer tokens when sign-in is enabled. See [changes from getme 2](api.md#changes-from-getme-2).
- **getme for Pebble** requires [version 3.0.0 or later](https://github.com/tylxr59/getme-for-pebble/releases) (plus an API token if sign-in is on).
- **Open-list cross-origin writes:** By default, external browser pages get `403 forbidden` even on open lists. On a LAN-only open list, you can opt in under **Settings → Other pages** (off automatically when sign-in is enabled).
- **Legacy PHP version:** Archived read-only at [tylxr59/getme-legacy](https://github.com/tylxr59/getme-legacy) (`v2.2.0`).
