# ADR 0050 — The portal as an MCP server

**Status: Proposed.** 2026-12-06. Builds on ADR 0002 (extension model), ADR 0022 (OU tree), ADR 0024
(report versions) and ADR 0046 (the OU policy model and its "re-resolve at use" rule). Distinct from
doc 183 section 11, Q10, which declined to relay an installed app's own MCP server; this ADR is about
the portal's own research library.

## Context

The machine API (`/api/v1/*`) is how other systems read the research library. Each client that wants
to use it as a tool needs a hand-written description of it: Dify has its own tool schemas, kept in
step with `openapi.json` by hand. The assistants readers now use (Claude Desktop and Claude Code,
Cursor, Dify's agent nodes, and others) all speak the Model Context Protocol (MCP). An MCP server
describes its own tools, so one endpoint serves every such client without a per-client schema.

Two things about today's API decide most of this design:

1. **A machine token has no reader behind it.** `api_tokens` rows carry a name and a scope
   (`all | ingest | query`), not an account. `v1CanRead` lets a token through without any OU or
   version check (`apiv1.go:458`): a `query` token reads every report, every version. That is right
   for Dify, a trusted system acting for the organization. It is wrong for a reader's personal
   assistant, which must see exactly what that reader sees in the browser, no more.
2. **A reader's access is resolved at each use** (ADR 0046): moving an account to another OU, closing
   a version grant or disabling the account takes effect on the next request, not when a credential
   expires.

So the question is not mainly the protocol, which is small, but whose identity an MCP call carries.

## Decision

### Endpoint and transport

- One endpoint, `POST /mcp`, using MCP's Streamable HTTP transport, at the protocol revision current
  when it is built. It is stateless: no session ID, no server-initiated messages. Every response is
  a single JSON body; the server never opens an SSE stream, so the gzip middleware's SSE exception
  (memory note on the v0.2.19 chat outage) does not come into play. `GET /mcp` answers 405, as the
  specification allows for a server that does not stream.
- The handler is the official Go SDK (`github.com/modelcontextprotocol/go-sdk`), not a hand-written
  JSON-RPC layer. The SDK is pinned like any other module; a protocol revision bump is a dependency
  update with its own PR.
- `/mcp` sits behind the same per-source request ceiling as `/api/v1/*` (`limits.go`).

### Tools (read-only)

| Tool | Answers | Built on |
| --- | --- | --- |
| `search_reports` | Reports matching a symbol, keyword, type, kind or date range, newest first; id, title, date, type, version, never the body | the store query behind `GET /api/v1/reports` |
| `get_report` | One report's Markdown, with title, date, type and version; long bodies are returned in pages (`cursor`) | `GET /api/v1/reports/{id}` |
| `stock_timeline` | The dates and types of reports on one stock | the stock page's timeline query |
| `find_symbol` | Codes and names matching a partial code or name | `GET /api/v1/symbols` |
| `now` | The portal's clock: UTC instant and the panel-timezone date, so "today" means what the portal means | `GET /api/v1/now` |

Tools call the store functions the API handlers call; they never make an HTTP request to the portal
itself. Each tool's input schema is strict (unknown fields are refused), and every result is capped
in size so one call cannot pull the library out in one answer.

Not in this ADR: tools that write (ingest, delete, tracking updates), starting a run, share links,
exports, predictions, MCP resources and prompts. Each can be proposed on its own once the read path
has shipped; starting a run in particular spends a group's run quota and needs its own design.

### Identity: whose call this is

Every call resolves to exactly one of two principals, and the tools apply that principal's rules:

- **A reader.** The call reads what the account reads in the browser: the OU's read scope, its
  version grants (ADR 0024), the enrolment hold and the account's disabled state, all re-resolved on
  every call. A report the reader cannot open is "not found", never "forbidden", so the tool does not
  confirm it exists.
- **A machine token with scope `query` or `all`.** The call reads what the machine API reads today:
  everything. This keeps Dify and other trusted systems working through MCP with the tokens they
  already hold.

How a reader's assistant proves it is that reader is the open decision below (Q1). Whichever is
chosen, the credential is shown once, stored only as a hash, can be listed and revoked by its owner
under "My account", and stops working when the account is disabled.

### Audit and limits

Reads are not audited row by row, as `GET /api/v1/*` reads are not; the credential's
`last_used_at` is updated. Creating and revoking a reader credential are audited. An administrator
can turn the endpoint off as a whole (a DB setting, default **off** until the first release that
ships it is deployed and checked); when off, `/mcp` answers 404 like any unrouted path.

## Owner decisions needed

**Q1. How does a reader's assistant authenticate?**

- **(a) Personal access tokens.** A reader creates a token under "My account" and pastes it into the
  client's configuration as a Bearer header. Small to build and works with every client that lets
  you set a header (Claude Code, Cursor, Dify). It needs storage that ties a token to an account,
  which is a **schema change**: either an `owner` column on `api_tokens` or a new side table.
- **(b) OAuth 2.1 with the portal as authorization server**, as the MCP authorization specification
  describes (protected-resource metadata, authorization code with PKCE, the reader signs in and
  approves in the browser). Clients that add MCP servers by URL alone (Claude Desktop and claude.ai
  connectors) need this. Larger: it adds authorization and token endpoints, client registration and
  a consent page, and it also needs storage for grants and refresh tokens (a schema change).
- **(c) Both, (a) first.** Ship (a), which covers the clients most of the team uses today, then add
  (b) as a second ADR when a URL-only client is needed.

Recommendation: **(c)**. The table layout for (a) is a separate question to settle before any code.

**Q2. Should machine tokens be accepted on `/mcp` at all?** Recommendation: yes, `query` and `all`,
so Dify can move from hand-written tool schemas to MCP without a new credential. The alternative is
readers only, keeping MCP strictly personal.

**Q3. Default state.** Recommendation: off by default, turned on by an administrator, as above.

## Tests (each must fail before the code exists)

1. Without credentials `POST /mcp` answers 401 with the MCP authorization challenge header, never the
   SPA; `GET /mcp` answers 405; with the endpoint turned off both answer 404. Fails open if any of
   these answers 200.
2. `tools/list` returns exactly the five tools above, each with a strict input schema; a write tool
   appearing in the list fails the test.
3. A reader whose OU cannot read a version gets "not found" from `get_report` for a report of that
   version and does not see it in `search_reports`; moving the reader to an OU that can read it makes
   it appear on the next call with the same credential. Fails if the first call returns the report.
4. A disabled account's credential is refused on the next call; a revoked credential likewise.
5. A machine `ingest` token is refused (scope), a `query` token reads every version (today's rule).
6. A result over the size cap is paged, and the pages joined equal the report body.
7. Every tool works on SQLite and Postgres (the `TEST_POSTGRES_DSN` suite).
8. An end-to-end check in `scripts/e2e_check.py`: create a reader credential through the account API,
   call `tools/call` with it, revoke it, and see the next call refused.
