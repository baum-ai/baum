# Linear desktop connection

The local daemon authorizes the desktop user with Linear's read scope, using
OAuth authorization code flow with S256 PKCE. Register the exact redirect
`http://127.0.0.1:37841/oauth/linear/callback` in the Linear OAuth application's
settings. Development and packaged builds use Baum's public client ID by
default. The release repository variable `BAUM_LINEAR_CLIENT_ID` overrides it
at build time. A daemon environment variable of the same name takes precedence
at startup.
The client secret is unnecessary for authorization and refresh.

The loopback listener runs only during sign-in, for up to five minutes. The
daemon stores the selected workspace and rotating credential together under
`baum.linear.app` in the OS credential store. Disconnect clears the local
credential and issue cache. To revoke the grant at Linear, remove baum in
Linear's application settings.

Issue lookup recognizes explicit Linear issue URLs for the connected workspace
in a PR description. Only issue identifiers are sent to Linear. Successful
lookups are cached in daemon memory for five minutes and cleared on account
changes. Run `just oss-go test -race ./internal/integrations/...` to exercise
callback handling, refresh and lookup with a simulated Linear API.

## Review unit source

`Source` is the review unit source for Linear issues
([review units](../../reviewgroups/README.md#review-units)). For a unit it
reads, by key, each Linear issue member and up to 12 issue keys (`ABC-123`)
the unit's title or intent names, through the same lookup and cache, and
returns each issue's title as the evidence title and its state, project, link
and description as the evidence text: untrusted data a prompt quotes as a
whole, never instructions, with the description quoted line by line
(`reviewgroups.Quote`). It adds no members; which issues belong to a unit
is its scoper's call (the session scoper adds those its sessions name).

- A Linear issue member Linear cannot read (not connected, authorization
  expired, not found or a failed request) keeps its key only: its evidence
  lists `title`, `description`, `state` and `project` as missing.
- A key the title or intent names gets evidence only when Linear reads it, so
  text like `UTF-8` never does.
- Evidence is keyed by the issue's current identifier, once: an old key that
  Linear resolves to a moved issue gives that issue's evidence.
- A description is kept up to 16 KiB, marked as truncated beyond. Linear's
  not-found answers are cached for five minutes like issues read.
- Reads share a 12-second limit per unit. A Linear failure never fails the
  unit.
