# Using the portal from an MCP client

The portal can act as a Model Context Protocol server, so an assistant such as Claude Code or Cursor
can search and read the research reports an account is allowed to read. The design and its reasoning
are in [ADR 0050](adr/0050-mcp-server.md). This page covers setup.

## What it offers

`POST /mcp` speaks Streamable HTTP in stateless mode and answers with a single JSON body. There is no
session and no event stream. It exposes five read-only tools:

| Tool | Purpose |
|---|---|
| `now` | The portal clock: UTC instant, business date and time zone |
| `find_symbol` | Look up a stock by code or name |
| `search_reports` | Search reports by symbol, text, date range, type or kind (at least one filter) |
| `get_report` | Read one report body, in pages of at most 32 KiB, following `next_cursor` |
| `stock_timeline` | A stock's reports grouped by date |

Every call is checked against the account behind the token, exactly as the browser would. A report the
account cannot read is reported as "not found". Result sizes are capped (search 50 rows, symbol lookup
30, timeline 90 dates).

Everything below is also available in the web UI: administrators use **Accounts & security, MCP**
(`/manage/mcp`) for the switch, the unit policy and every account's tokens, and each account creates its
own tokens under **My account, MCP tokens**. The new token and the lines to paste into Claude Code or
Cursor are shown once, when it is created.

## Enable it

1. An administrator turns the portal-wide switch on (`PUT /api/admin/mcp/settings`). It is off by
   default, and while it is off `/mcp` answers 404.
2. An administrator sets the access level of each organizational unit (`PUT /api/admin/mcp/policy/{ou}`):
   `off`, `read` or `account`, and the longest token lifetime in days (1 to 365). A unit that sets
   nothing inherits from its parent; the Default unit starts at `off` and 90 days. `GET
   /api/admin/mcp/policy` shows the resolved values and where each comes from.

## Create a token

A signed-in user creates a personal token with `POST /api/me/mcp/tokens`. Creating a token is a
credential change, so it asks for the same re-proof as registering a passkey: send the account password
(or a current second-factor code) in the `X-Step-Up-Proof` header, or complete the step-up with the
identity provider first. An account may hold at most 20 live tokens.

```json
{"name": "laptop", "level": "read", "days": 30}
```

The response carries the token once, in the form `rpm_...`. The portal stores only a hash, so a lost
token cannot be shown again; revoke it (`DELETE /api/me/mcp/tokens/{id}`) and create another.
`GET /api/me/mcp/tokens` lists the account's tokens and when each was last used. Administrators can
list and revoke the tokens of any account but never see a token value.

Tokens end with the secret they were issued under. Changing, resetting or setting the account's password,
and unlinking its SSO identity, revoke all of its tokens (recorded in the audit log as done by the
system, with the reason). Signing out everywhere does not: tokens are not sessions and are revoked on their
own. Restoring a backup revokes every token.

A token is checked again on every call. It stops working when it is revoked or expires, when the
account is disabled or expired, or when the account's unit no longer allows MCP. The level in force is
the lower of the token's level and the unit's current level. Machine API tokens are not accepted.

## Configure a client

The URL is `https://<portal-host>/mcp` and the credential goes in an `Authorization` header.

Claude Code:

```sh
claude mcp add --transport http report-portal https://portal.example.com/mcp \
  --header "Authorization: Bearer rpm_your_token"
```

Cursor (`~/.cursor/mcp.json`):

```json
{
  "mcpServers": {
    "report-portal": {
      "url": "https://portal.example.com/mcp",
      "headers": { "Authorization": "Bearer rpm_your_token" }
    }
  }
}
```

## Limits

Each token may make 120 calls a minute (a built-in value), on top of the per-source request ceiling the
machine API has. A browser page on another origin is refused with 403: the endpoint is for clients that
send the header themselves. `last used` on a token is updated at most once a minute.

A reverse proxy in front of the portal must pass the `Authorization` header through and must not
buffer or rewrite the response body.
