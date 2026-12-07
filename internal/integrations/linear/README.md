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
token, so a slow Linear never holds up another read. Run
`just oss-go test -race ./internal/integrations/...` to exercise callback
handling, refresh and lookup with a simulated Linear API.
