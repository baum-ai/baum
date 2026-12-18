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
credential and issue cache, and then calls `Disconnected`, which the daemon
uses to remove the issue scopers' units (Linear is the issue tracker
they read, through the daemon's adapter to `decisionlog.IssueTracker`); an authorization that only needs
reconnecting, or a locked credential store, does not. To revoke the grant at Linear, remove baum in
Linear's application settings.

Issue lookup on the PR page recognizes explicit Linear issue URLs for the
connected workspace in a PR description. Review generation also reads issue
identifiers (`TEAM-123`) in the PR title, description and commit subjects, and
in the branch name in any case, but only those whose team key is one of the
workspace's teams, so another tracker's keys and version strings are never
looked up. The team keys are read at most hourly; if they can't be read,
linked URLs are still looked up and the review notes the rest as unavailable.
Each identifier is its own request, six at a time, because one that names no
issue fails its whole request. Up to 30 identifiers are looked up and the
first twelve issues found are kept, with their descriptions and up to 50
comments. A long discussion keeps its newest comments and drops the earliest.
Only issue identifiers are sent to Linear. Successful page lookups are cached
in daemon memory for five minutes and cleared on account changes. Opening one
linked issue in the app also reads that issue's description, state, labels
and first 50 comments by its identifier (`Issue`, served as
`GET /api/prs/issue?id=linear:DEMO-12`). That read is not cached, and it needs
the identifier to look like one and the returned URL to be on linear.app. An
unknown issue answers 404 and a failed read, such as during an outage, 502.
Both reads share one query and hold the provider's lock only while they get the
token, so a slow Linear never holds up another read.

The feature log links many pull requests at once (`LinkPulls`) with the same
linking and team-key check, minus commit subjects, which the feature log does
not keep. It reads their identifiers together with an `issues` filter by team
and number, archived issues included, up to 50 a request, so an identifier
that names no issue costs nothing extra, and an issue that moved to another
identifier is not found.
Identifiers are written as Linear writes them, without leading zeros. It
reads each issue's key, title, description, state, URL and project (name,
description, status, URL), where the pull request names it (`NamedIn`: its
branch, else its title, else only its description), and keeps at most twelve
issues per pull request. `Disconnect` also calls `Forget`, set by the daemon
to drop what the feature log read with the connection.
Without the team keys it reads nothing. Without a connection, or with one
Linear refuses, it answers `ErrNotConnected`. A store found without a
credential is not read again until the person connects, and one that failed
to read is read again for `LinkPulls` only hourly, so a disconnected daemon
does not read the OS keyring on every feature log pass.

Run
`just oss-go test -race ./internal/integrations/...` to exercise callback
handling, refresh and lookup with a simulated Linear API.

`LookupIssues` reads many issues at once for the [Linear
scopers](../../decisionlog/README.md#linear-scopers): keys read in the last
five minutes come from the same cache, and the rest are asked for 25 to a
request, by team key and number, within 45 seconds in all. Keys Linear does
not answer (no such team or issue, an archived issue, a moved issue's old
key) are left out and remembered as not found for five minutes, as a single
read's are. A lookup holds the provider only to take a token and to read
or fill the cache, not while its own requests are out, so the connection's
status and other reads do not wait on it (a token refresh still holds it
for that request). It fails with `ErrNotConnected` when Linear is not
connected or needs reconnecting, and with `ErrUnavailable` (which
`ErrNotConnected` also is) when the credential store cannot be read or a
request fails. An issue read either way carries its
project's ID, name and description, its parent issue's key when it is
a sub-issue, and the names of its first 10 labels (in the same request).

`Cycles` reads a team's cycles (sprints) overlapping a time span, by team
key, for the [time-window scoper](../../decisionlog/README.md#time-window-scoper):
each cycle's number, name, description and dates. It is not cached, and fails
as `LookupIssues` does.

When Linear refuses the refresh token, the provider reads the credential
store again before asking the person to reconnect: another process sharing
it (`baum internal units --run`, a second daemon) may have rotated the
credential and saved the new one there. A credential of another workspace
clears the cache. `Connected`, when set, is called
after a sign-in completes; the daemon runs the Linear unit scopers then.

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
