# getme API

The JSON API lives under `/api` on your getme address. If getme is served at
`https://list.example.com/`, the list is at `https://list.example.com/api/list`.
A reverse proxy subpath works too, as in `https://example.com/getme/api/list`.

POST and PATCH requests take one UTF-8 JSON object, up to 1 MiB including whitespace.

- [Authentication](#authentication)
- [Errors](#errors)
- [Items](#items)
- [Endpoints](#endpoints)
- [Syncing apps: the operations endpoint](#syncing-apps-the-operations-endpoint)
- [Changes from getme 2](#changes-from-getme-2)

## Authentication

When sign-in is on, every request needs an API token:

```http
Authorization: Bearer getme_...
```

Each person creates tokens in **Settings → API tokens**. A token acts as the
person who made it, and items it adds are credited to them, as in
`"added_by": "alice via Pebble"`. Tokens are shown once when created and stored
only as a hash. Revoke one in Settings at any time. Admins can see and revoke
everyone's tokens, and removing a person revokes all of theirs.

When sign-in is off (an open list), no token is needed and any token is
ignored.

To check a token, call [`GET /api/me`](#get-apime).

CORS allows any origin, so browser-based tools can call the API with a token.
Requests without a valid token that come from another website's pages are
refused (`403 forbidden`), which stops other sites from changing an open list
through a visitor's browser. Apps, scripts, and `curl` don't send those
browser headers and aren't affected.

### Allowing other pages on an open list

A page served from somewhere else, including an HTML file opened from disk
(`Origin: null`, `Sec-Fetch-Site: cross-site`), gets `403 forbidden` when it
writes, for example with `POST /api/list/operations`. On an open list you can
allow these writes with **Let other pages change the list** in the setup wizard,
or **Settings → Other pages** later. Reads (`GET`) are never blocked.

- It's off by default.
- It only applies while sign-in is off. Turning on sign-in turns it off, and a
  signed-in browser session can never be used from another page. With sign-in
  on, send an [API token](#authentication) instead; tokens work from any origin.
- It only affects the API. The setup, sign-in, and Settings forms still only
  accept requests from getme's own pages, so another page can't turn on sign-in
  or change this setting.

**Risk:** while it's on, any website opened in a browser that can reach getme
can add, change, or delete items on your list. That's the same access anyone on
the network already has, but now it also reaches web pages the people on your
network visit. Only allow it if getme is reachable from your home network
alone, never from the internet.

## Errors

Failed requests return a non-2xx status and:

```json
{ "error": { "code": "conflict", "message": "The list changed. Refresh before saving again." } }
```

`message` is written to be shown to people. Branch on `code`:

| Status | `code` | Meaning |
| --- | --- | --- |
| 400 | `bad_request` | Expected one UTF-8 JSON object |
| 401 | `unauthorized` | Missing, wrong, or revoked token |
| 403 | `forbidden` | Cross-site browser request; see [allowing other pages](#allowing-other-pages-on-an-open-list) |
| 404 | `not_found` | No such item or endpoint |
| 409 | `conflict` | `revision` is stale; see [conflicts](#conflicts) |
| 409 | `operation_mismatch` | An operation ID was reused with different content |
| 413 | `bad_request` | Request body exceeds 1 MiB |
| 422 | `validation` | A field is missing or invalid |
| 500 | `server_error` | Something went wrong on the server; check its logs |
| 503 | `setup_required` | getme hasn't been set up in a browser yet |

## Items

```json
{ "id": 7, "name": "Milk", "checked": false, "position": 3, "added_by": "alice via Pebble" }
```

| Field | Notes |
| --- | --- |
| `id` | Stable integer ID |
| `name` | 1–160 bytes of UTF-8 after trimming, without control characters. Display as plain text. |
| `checked` | Boolean |
| `position` | Sort key among items with the same checked state |
| `added_by` | Who added it: a username, `"username via token name"`, or omitted on an open list or for items from getme 2 |

Lists are returned in display order: unchecked items first, then by
`position`, then by `id`.

Every change advances the list's `revision`, an integer that only goes up.

## Endpoints

| Method | Path | Does |
| --- | --- | --- |
| `GET` | [`/api/me`](#get-apime) | Who the credentials belong to |
| `GET` | [`/api/list`](#get-apilist) | The whole list |
| `POST` | [`/api/items`](#post-apiitems) | Add an item |
| `PATCH` | [`/api/items/{id}`](#patch-apiitemsid) | Rename and/or check an item |
| `DELETE` | [`/api/items/{id}`](#delete-apiitemsid) | Delete an item |
| `DELETE` | [`/api/items?checked=true`](#delete-apiitems) | Clear checked items (`?all=true` clears everything) |
| `POST` | [`/api/list/operations`](#syncing-apps-the-operations-endpoint) | Apply a batch of changes atomically, with conflict detection |
| `GET` | `/healthz` | `{"status":"ok","version":"3.0.0"}`; no auth needed |

The examples below set these first:

```bash
GETME=https://list.example.com
TOKEN=getme_...
```

### GET /api/me

```bash
curl -H "Authorization: Bearer $TOKEN" $GETME/api/me
```

```json
{
  "list": "Groceries",
  "sign_in_required": true,
  "user": { "username": "alice", "admin": true },
  "token": { "name": "Pebble" }
}
```

On an open list, `user` and `token` are `null`. This is a good "Test
connection" call for app settings screens.

### GET /api/list

```bash
curl -H "Authorization: Bearer $TOKEN" $GETME/api/list
```

```json
{ "name": "Groceries", "revision": 12, "items": [ { "id": 7, "name": "Milk", "checked": false, "position": 3 } ] }
```

Responses include `ETag: "rev-<revision>"`. Send `If-None-Match: "rev-<revision>"` to get `304 Not Modified` with an empty body when the list's revision has not changed.

### POST /api/items

```bash
curl -X POST -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: 5d1c9b0e-milk" \
  -d '{"name": "Milk"}' $GETME/api/items
```

Returns `201` with `{ "item": {...}, "revision": 13 }`.

`Idempotency-Key` is optional. It accepts 1–96 letters, digits, and `. _ : -`.
Send a fresh key per item and reuse it only when retrying that request. A retry
returns the original item instead of adding a duplicate. Reusing a key with a
different name returns `409 operation_mismatch`.

### PATCH /api/items/{id}

Send `name`, `checked`, or both. They're applied together.

```bash
curl -X PATCH -H "Authorization: Bearer $TOKEN" \
  -d '{"checked": true}' $GETME/api/items/7
```

Returns `{ "item": {...}, "revision": 14 }`.

### DELETE /api/items/{id}

```bash
curl -X DELETE -H "Authorization: Bearer $TOKEN" $GETME/api/items/7
```

Returns `{ "revision": 15 }`.

### DELETE /api/items

Clears checked items with `?checked=true`, or every item with `?all=true`. A
bare `DELETE /api/items` is refused so a typo can't wipe the list.

```bash
curl -X DELETE -H "Authorization: Bearer $TOKEN" "$GETME/api/items?checked=true"
```

Returns `{ "revision": 16, "deleted": 4 }`.

These simple endpoints apply changes immediately, last write wins. For apps
that edit offline or show a cached list, use the operations endpoint.

## Syncing apps: the operations endpoint

`POST /api/list/operations` applies up to 100 operations as one atomic batch.
The web app and getme for Pebble use it.

```json
{
  "revision": 12,
  "operations": [
    { "id": "pebble-abc:41", "type": "set_checked", "item_id": 7, "checked": true },
    { "id": "pebble-abc:42", "type": "add", "name": "Eggs" }
  ]
}
```

```json
{
  "revision": 13,
  "items": [ ... ],
  "results": [
    { "id": "pebble-abc:41", "status": "applied" },
    { "id": "pebble-abc:42", "status": "applied", "item_id": 9 }
  ]
}
```

| Operation | Fields |
| --- | --- |
| `add` | `name` |
| `edit` | `item_id`, `name` |
| `set_checked` | `item_id`, `checked` (boolean; `0`/`1` also accepted) |
| `delete` | `item_id` |
| `delete_items` | `item_ids`: explicit targets; IDs already gone are ignored |
| `reorder` | `item_ids` in their new order |

The batch commits together or not at all, and advances `revision` once.

### Retries

Give each operation a unique `id` (1–100 letters, digits, `. _ : -`). If a
response is lost, for example to a timeout, 5xx, or 429, retry the identical
request. Operations that already committed aren't applied again. They return
their original results along with the current list, even if the `revision` you
sent is now stale. Reusing an ID with different content returns
`409 operation_mismatch`. Never mint new IDs for a retry.

Results are kept for 30 days. `id` is optional. Without one, the operation
can't be safely retried.

### Conflicts

`revision` is optional. When you send it, a batch with new operations is
refused with `409 conflict` if anyone else changed the list since that
revision. Fetch the list, show the person the current state, and let them redo
the change. Don't replay it automatically. Omit `revision` to apply
unconditionally.

To clear checked items safely from a cached view, send `delete_items` with the
IDs you displayed. Items checked elsewhere in the meantime won't be deleted.

## Changes from getme 2

getme 3 replaces the single-URL `POST` API.

| getme 2 | getme 3 |
| --- | --- |
| `POST /` with `{"action": "fetch"}` or `{"version":1,"action":"read"}` | `GET /api/list` |
| `{"version":1,"action":"apply",...}` | `POST /api/list/operations` with the same `revision` and `operations` |
| `{"action":"add","name":...,"request_id":...}` | `POST /api/items` with an `Idempotency-Key` header |
| `{"action":"toggle"}`, `edit`, `delete` | `PATCH` / `DELETE /api/items/{id}` |
| `{"action":"clear_checked"}`, `clear_all` | `DELETE /api/items?checked=true` / `?all=true` |
| `"checked": 0` / `1` | `"checked": false` / `true` (`0`/`1` still accepted on input) |
| `{"success": false, "error": "...", "code": "..."}` | HTTP status plus `{"error": {"code", "message"}}` |
| `success` and `version` fields | Removed: check the HTTP status |
| No authentication | Bearer tokens when sign-in is on |
