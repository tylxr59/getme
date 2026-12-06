# getme architecture

getme is one Go binary. The web assets are compiled in, so it needs nothing
but a data directory for its SQLite database.

## Server

- `cmd/getme`: entry point and command-line tools (`serve`, `users`,
  `reset-password`, `healthcheck`, `version`). Reads `GETME_ADDR` and
  `GETME_DATA_DIR`. Everything else is configured in the browser.
- `internal/store`: SQLite through the pure-Go `modernc.org/sqlite` driver, so
  no CGO is needed.
  - `store.go`: opening, `PRAGMA user_version` migrations, and pruning.
  - `list.go`: items, revisions, and the atomic operation batches.
  - `auth.go`: accounts, sessions, and API tokens.
- `internal/server`: HTTP handlers.
  - `auth.go`: who's asking (nobody, a session, or a token), cross-site
    checks, sign-in, and the lockout after repeated failed sign-ins.
  - `api.go`: the JSON API (see [api.md](api.md)).
  - `pages.go`: the list page, the setup wizard, and settings.
- `web/`: templates and static assets, embedded with `go:embed`.

The store uses a single database connection, so transactions never contend.
For a list this size, that's simpler and faster than a pool. The database runs
in WAL mode, so the command-line tools can open it while the server runs.

### Data

| Table | Holds |
| --- | --- |
| `items` | The list, plus `added_by` attribution |
| `list_state` | The list revision |
| `operations` | Receipts for applied operations, pruned after 30 days |
| `settings` | List name and whether setup is finished |
| `users` | Accounts: bcrypt password hash and admin flag |
| `sessions` | Browser sessions: SHA-256 of the cookie secret; 180-day lifetime |
| `api_tokens` | SHA-256 of each token, its owner, and when it was last used |

Migration 1 matches the getme 2 schema, so a getme 2 `getme.db` opens directly.
Its items, IDs, and revision are kept. Its operation receipts are pruned on
the first start.

### Auth model

- **Open list:** no accounts exist. Anyone with the address can use the list
  and its settings, as in getme 2.
- **Sign-in on:** at least one account exists. Pages need a session cookie
  (`HttpOnly`, `SameSite=Lax`, and `Secure` behind HTTPS). The API takes a
  session or an `Authorization: Bearer` token. Tokens act as their owner.
- Admins manage people, the list name, and everyone's tokens. Admins can't
  remove or demote themselves, so an admin always remains.
- Unsafe requests not authenticated by a token must come from getme's own
  pages, checked with `Sec-Fetch-Site`, then `Origin`, then `Referer`.
  Requests without these headers (non-browser clients) pass. On an open list
  the `allow_cross_site` setting (wizard, or Settings → Other pages) skips this
  check for API requests only. Turning on sign-in clears it.
- Failed sign-ins and password checks from one address get an increasing
  lockout after five tries.

## Browser

- `web/static/api-client.js`: confirmed snapshot, API calls, bounded retries
  with identical operation IDs, and conflict baseline refresh.
- `web/static/list-state.js`: serialized writes and refresh guards.
- `web/static/app.js`: DOM rendering, editing, dragging, and optimistic
  feedback. It redirects to sign-in on `401`.
- `web/static/pages.js`: wizard steps, copy buttons, and confirmations.

The list page renders the items on the server and embeds the snapshot as a
JSON data block, so it loads without a spinner under a strict
`script-src 'self'` CSP.

## Pebble companion

[getme for Pebble](https://github.com/tylxr59/getme-for-pebble) keeps a durable
outbox on the watch and immutable HTTP envelopes on the phone, and syncs
through `POST /api/list/operations` with operation IDs and base revisions. See
that repository for its design. getme 3 needs getme for Pebble 3.0.0 or later,
which uses the `/api` endpoints and sends an API token.
