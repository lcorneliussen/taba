# Authenticated status observations

Status response caches belong to a selected local credential context. The
partition includes the forge host, credential-store selection and credential
material, compared through an HMAC using a random private key in the disposable
OS-user response cache. Rotating a token held in a file or the environment,
switching accounts, changing stores or logging out prevents reuse of the
previous context's observations. Credential values and store paths do not
appear in cache names. Losing the cache key invalidates cached observations.

GitHub environment tokens, locally stored selected tokens and keychain logins
establish a context without an identity API call. A keychain login is keyed by
the gh configuration that selects it: the config directory, the host and user
in `hosts.yml`, and `config.yml`. A token replaced in the keychain for the same
account keeps the context, even one with narrower permission scopes (a
fine-grained token, or one without SSO authorization): it is then served lists
cached under the earlier token. Both belong to the same account and OS user. A
hosts file that names another host, or `GH_HOST` naming another host, leaves
the context unknown. A Bitbucket read through a `twg` profile login (the
`twg` client without `TWG_BBC_TOKEN` in the environment) is keyed by the
identity `twg auth profile list` reports for the profile `twg` selects,
including the `twg` configuration directory and home, the profile's id and
name, its account and user id, site, environment, auth method and storage,
and `TWG_SITE` and `TWG_BBC_USER` (#610). `TWG_PROFILE` decides which
profile that is but is not itself part of the key, so the default profile
and the same profile named explicitly share a context. A profile status
cannot identify that way is refused rather than read into an unknown
context; see [forges.md](forges.md). Bitbucket includes the local
candidates used by direct HTTP reads and the external CLI; OAuth refresh
credentials are not treated as an established stable context. Unknown
contexts cannot reuse known or legacy observations. Unknown credentials can still supply live status. Their
observations and inflight work live only in the current collection operation's
memory, allowing one live list to enrich several PRs without refetching the
list. They are never saved as active fallback or shared with a later operation
or another pane.
A status pane keeps the PR rows it has shown. All passes of one pane share its
credential inputs, so a pass that defers a PR leaves its row with the earlier
observation and age. A newer observation replaces the row, changed credential
inputs remove it, and a kept row grants no actions.
Because unknown observations are not kept, a pass in an unknown context reads
its own open lists. It also reads a PR that left its list in every pass, unless
a recorded merge or decline covers the PR. The same aggregate request limits
apply; a deferred refresh stays visibly deferred.
This does not add an authentication probe on a frame, cache hit or status pane.
The one exception is a `twg` profile login: the first Bitbucket entry of a
status operation runs `twg auth profile list`, a local command that discloses
no credential, under a 5-second limit. A process reuses its answer for up to
a minute while the environment, the `twg` executable and the files `twg`
keeps its profiles in are unchanged.

Detail, lists, checks, builds, terminal observations, ordering receipts and
inflight record locks use the same partition. An observation operation pins its
context and revalidates local selection before publication. Shared request
budgets and cooldowns remain conservative across contexts,
including consumers from 0.2.7; changing accounts does not grant a new burst.

Legacy unscoped response files are neither renamed nor promoted. Canonical
snapshot files remain available through the explicit offline `status --cached`
preview. The interactive view starts only from a separately scoped snapshot;
offline snapshots do not establish current permission or action authority.
The public snapshot JSON schema is unchanged.

This boundary prevents accidental reuse under the same OS user. It is not an
OS sandbox. A remote permission change without any local credential change is
not immediately detectable: existing observation age limits still apply.
