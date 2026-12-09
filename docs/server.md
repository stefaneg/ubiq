# The Server

`ubiq serve` runs the Server: one long-running process that serves the glossary page and the MCP tools over HTTP for one
repository, with reads and writes. Every caller is a Person an external OpenID Connect provider has identified, and
every write is a Change: one commit, authored as that Person, in a clone the Server owns. This document is the design
as decided; the hard-to-reverse choices are ADRs 0006 to 0012 in [adr](adr), and the words are Terms in
[GLOSSARY.md](../GLOSSARY.md). Where the three disagree, the ADR wins over this document, and the Glossary wins on
what a word means.

Decisions are indexed on the map
[Served Ubiq: one process for the page and remote MCP, with writes, behind OpenID Connect](https://github.com/stefaneg/ubiq/issues/4);
each line there links the ticket that holds the reasoning.

## Scope

In: the Server, its transports and login, the Reader and Writer roles, the read and write tools, how a Change lands
and reaches the Default Branch, the Server's flags, what the Deployment configures around it, and how the first AWS
instance is produced from code.

Out, deliberately: hosting several organisations on one instance; public unauthenticated read (the static page from
`ubiq html` covers a public glossary); provider-specific login code, including a direct "log in with GitHub" (GitHub
offers no OpenID Connect login for users, so it needs a provider in front); write tools in the local stdio `ubiq mcp`,
which stays read-only because a write there would be an uncommitted working-tree edit, not a Change; write tools for
Context Relationships and new Contexts, which are structural work a Maintainer does by hand; authoring from the web
page, since the Agent is the write client and the page stays a rendering; marking on the page which Terms sit in a
Batch not yet merged, so an unmerged Term looks like any other; and production readiness: high availability,
monitoring, backups, rate limits, and a pipeline that runs the provisioning. Infrastructure as code is in, the
pipeline is not.

## Shape

One Deployment is one small EC2 instance running two systemd units: Pomerium, an identity-aware proxy, holding ports
80 and 443, and the Server listening on loopback only
([ADR 0007](adr/0007-the-server-runs-beside-its-proxy-on-one-instance.md)). The proxy owns three hostnames under one
domain: its own authenticate service, the page route and the MCP route. The Server has no notion of its public URL,
no TLS, and no authentication code of its own
([ADR 0006](adr/0006-an-identity-aware-proxy-authenticates-served-ubiq.md)).

```
browser ──┐                 ┌──────────── Pomerium ────────────┐        ┌──── ubiq serve ────┐
          ├─ https ────────▶│ authenticate.  ubiq.   mcp.      │─ http ▶│ /       the page   │
Agent ────┘                 │ (login, OAuth 2.1 for Agents)    │ + JWT  │ /mcp    the tools  │
                            └──────────────────────────────────┘        └──────┬─────────────┘
                                                                               │ git fetch / push
                                     Identity Provider              origin, Batches ubiq/<email>
```

The local stdio `ubiq mcp` is unchanged: a second transport for the same read tools, unauthenticated, reading the
working tree it is started in. Served mode is an addition, not a replacement.

## Who is calling

Every request to either route is behind login; there are no local accounts and no anonymous path. Pomerium logs the
Person in at the Deployment's Identity Provider, found by standard OpenID Connect discovery, so any provider works and
none gets provider-specific code.

**A browser** asking for the page is redirected to the Identity Provider's own login form and back; the page then
shows the Person. **An Agent** connecting to the MCP route gets `401` with a pointer to the route's protected-resource
metadata, discovers Pomerium as the OAuth 2.1 authorization server, registers (by a client ID metadata document, as
Claude Code does, or by dynamic registration when the Deployment turns it on), and runs the authorization-code flow
with PKCE; the browser that opens shows the same login form. Access tokens last fourteen hours and come with a refresh
token. Browser and Agent therefore arrive as the same Person through the same login, and an Agent's Change is
attributable to the Person driving it.

On both routes Pomerium forwards the Person to the Server as a signed assertion JWT in the `X-Pomerium-Jwt-Assertion`
header. The Server verifies it against the keys the proxy publishes (the `-assertion-keys` URL) and reads from it the
Person's subject, name, email and the claim the Writer Rule names. A request without a valid assertion is answered
`401`: the Server never guesses a Person. Swapping proxies later means swapping this one verifier.

**Roles.** The Server itself tells a Writer from a Reader by the Writer Rule, one claim name and its accepted values
from the Deployment's configuration, `groups` by default
([ADR 0008](adr/0008-the-server-enforces-the-writer-rule-itself.md)). A Person whose assertion carries the claim with
an accepted value is a Writer; everyone else the Identity Provider admitted is a Reader. A Writer Rule whose only
value is `*` makes every Person with a valid assertion a Writer, whatever the claim holds or whether it is there, for
a Deployment open to anyone the Identity Provider admits, held back by the Batch Limit
([ADR 0012](adr/0012-a-writer-rule-of-star-admits-every-person-held-to-a-batch-limit.md)). The proxy may add its own
policy as a second gate, but nothing relies on it. The Server never answers Maintainer: it cannot tell who may merge,
so a Maintainer who logs in is a Writer or a Reader like anyone. The rule lives in the Deployment and not in the
repository because the Server reads the Domain Model from Batches, and content must not govern its own
authorisation.

## What the Server reads

The Server owns a clone of the repository at `-root`, cloned from `-origin` on first start when the directory holds
no `.git`, and never reads any developer's working tree. What a request reads depends on the Person it resolves to
([ADR 0010](adr/0010-each-persons-changes-land-on-their-own-batch.md)):

- **A Writer** reads their own **Batch**, the branch `ubiq/<email>`: the Default Branch with their unmerged Changes
  on top. An Agent sees its own Change on its next Lookup, and the page shows that Writer the same. Until origin has
  their Batch, before their first Change or after a Maintainer deleted it, a Writer reads the Default Branch. While
  their Batch conflicts with the Default Branch, they read the Batch alone (see Batches).
- **A Reader**, or a request with no Person, reads the **Default Branch** alone: the reviewed language.
- **No one** sees another Person's unmerged Changes through the Server; the forge shows them.

What a Person reads is their **View**. The same rule picks the View for the page and for every MCP tool, and a Change
lands on the Writer's Batch. A View exists nowhere else: an Agent that compares the Server's answers with the branches
on its own machine will find differences. The MCP server's instructions therefore name the branch the caller reads,
never one origin lacks; a Writer reading the Default Branch is also told that their first Change makes their Batch.
Every Change's result names the Batch it landed on.

Every call reads the Domain Model afresh from the clone; nothing is cached
([ADR 0003](adr/0003-read-the-domain-model-on-every-call.md)). The clone serves one View per key: one for the
Default Branch, and one per Batch that origin has or that a Change is making, each its own git worktree created on
first use, with its own lock. A read waits while a Change or Refresh brings its View up to date, so it never sees a
merge in conflict, a Change not yet pushed, or a checkout half switched. Reads do not wait for one another, and a
Change to one Person's Batch never stalls reads of another View: every git operation that changes the clone's shared
refs or worktree list (fetch, push, adding a worktree) holds one clone-wide lock, and a Change or Refresh fetches
before it takes its View's lock.

**The page** at `/` is the `ubiq html` page, Health Check included, with the Person's name and role at the top. No
separate routes. A Writer with a Batch also gets a toggle there between "with my Batch", their own View and the
default, and "Default Branch", which reads the Default Branch alone, exactly what a Reader sees. The choice lives in
the URL as `?on=default`, so it can be bookmarked, and nothing is stored on the Server. The switch is the page's only:
every MCP tool reads the Writer's own View whatever the page chose. Beside their name sits a **Batch** badge that
opens the Batch's diff at the `#batch` route, the same diff the `batch` tool returns, told alike, with each
revised Term's definition before and after and the text that changed marked, and each Term and ADR the page shows
linked to its place. While the Batch conflicts, a yellow dot on the badge names the conflicting files when hovered.
The badge and the diff stay while the Writer reads the Default Branch. The Server reads the Batch's state once per
page load and the diff from the trees it names; the toggle, the badge and its dot come from the state alone, so a
diff that cannot be read is logged and `#batch` says so, and the rest of the page is unchanged. A Reader, and a
Writer with no Batch (see Batch state), get no toggle, no badge and no `#batch` route, and `?on=default` changes
nothing for them.

**The read tools** take the same input and give the same output in stdio `ubiq mcp` and on the Server, except
`batch`, which only the Server lists, since only the Server keeps Batches:

| Tool | Input | Answer |
|---|---|---|
| `lookup` | `words`, a list | For each word, what `ubiq lookup` prints. The Term header line is `Name (Context › Cluster), path:line`; the Cluster is left out when the Term sits under none. |
| `check` | `text` | What `ubiq check` prints: the Terms and Avoided Words the text uses and its Candidate Phrases. |
| `health` | none | The whole Health Check as `ubiq health` prints it, one `path:line: rule: name: note` line per Finding and the summary line. |
| `whoami` | none | On the Server: the Person's name, email and role, Reader or Writer, nothing about claims or the proxy, and for a Writer with a Batch a line `batch: ubiq/<email>, open, changing <n> Terms and <n> ADRs` or `batch: ubiq/<email>, in conflict with the Default Branch in <files>`. In stdio: the git identity of the working tree (`user.name`, `user.email`, or "unset") with role Maintainer. |
| `batch` | none | On the Server only: how the Writer's Batch differs from the Default Branch, see The Batch's diff below; a Reader, and a Writer with no Batch, are told "No Batch". |

## Writes

The Server offers four write tools, one per domain operation. The Agent never sees Markdown: it writes plain text and
the Server lays the Markdown out. Writes are refused for a closed list of reasons and otherwise land, Findings included
([ADR 0009](adr/0009-a-change-lands-with-its-findings.md)).

| Tool | Input | Effect |
|---|---|---|
| `define_term` | `name`, `definition` (plain text), `avoid` (list, optional), `cluster` (optional), `context` (optional; required when the repository has more than one Context) | A new Term in the Glossary. |
| `revise_term` | the same fields, plus `new_name` (optional) | Full replacement of the definition and the avoid list; the Agent looked the Term up first, there are no patch operations. `cluster` moves the Term. `new_name` renames it and rewrites every Reference to it in the same Change. |
| `remove_term` | `name`, `context` as above | Removes the Term. |
| `record_adr` | `title`, `text` (free paragraphs) | A new file in the repository's `docs/adr`; the Server picks the next number and the slug and returns the path. No status or supersedes fields. Per-Context ADR directories are not written in this spec. |

**Layout the Server applies.** In a definition, every exact match of an existing Term's name, or its plural, is
bolded, longest name first; everything else stays as typed, so a proper noun such as "OpenID Connect" is possible and
never refused. This happens at define and revise time only: a later Term never rewrites earlier definitions. A Term
goes at the end of its Cluster; with no Cluster named, after the last Term of the Glossary; an unknown Cluster is
created after the last Term and before the next `##` section. Names are matched without regard to case.

**Findings warn, never refuse.** A Change that introduces an Orphan, Unresolved Phrase, Long Definition or Unmapped
Name lands, and the result lists the Findings the Change introduced, not the whole Health Check. Removing a referenced
Term lands and reports each Unresolved Phrase it left behind. Pre-existing Findings never matter to a write; an Agent
cleaning up calls `health`.

**The closed refusal list.** A write is refused when, and only when:

- the Person is a Reader, in which case the refusal names the Writer Rule's claim and accepted values;
- `define_term` names a Term that exists in that Context, or `revise_term` or `remove_term` names one that does not;
- `revise_term`'s `new_name` names another Term of that Context;
- in both, a name counts as naming a Term when it differs from it only in case, spacing or punctuation, as
  `Order-ID` and `Order ID` do, since the two would share one id;
- `context` names no Context, or is left out where the repository has more than one;
- `name`, `definition`, `title` or `text` is empty;
- `record_adr`'s `title` has no letters or digits to name the file by, or names it as an existing ADR's file is
  named;
- the Domain Model would no longer read after the Change;
- the Writer has no Batch: their identity carries no email, or the email holds a character other than a letter, a
  digit, or one of `.`, `@`, `+`, `_` and `-`, or makes a name git refuses as a branch name;
- the Batch would change more Terms and ADRs than the Batch Limit after the Change (see below);
- origin refuses the Change's push twice (see below).

Input alone decides the empty fields and the ADR title, so those are refused before the repository is locked or the
Batch prepared. A Batch in conflict with the Default Branch refuses nothing (see below). A refusal is one sentence that
names only tools the Server lists, so an Agent can act on it. The write tools stay listed for a Reader; only the call
is refused.

**The result of a write** is the Term or ADR as it now reads, the commit id, the Batch name, and the Findings
introduced.

**The commit.** One Change is one commit with subject `Define Term <name>`, `Revise Term <name>`,
`Remove Term <name>` or `Record ADR <title>` and no body. Its author is the Person, name and email from the assertion;
its committer is the Server's own identity from `-committer`. Changes to one Batch are serialised in the one Server
process, so a stale revise simply wins last; history keeps the overwritten text. There is no precondition field.

## Batches

Origin is the only source of truth and the clone is a cache; the Server keeps no state that exists only in the clone.
Each Writer's Changes land on their own **Batch**, the branch `ubiq/<email>`: the email in the Writer's identity,
lowercased and otherwise kept whole, so that `a.b@x.com` and `a-b@x.com` never share a Batch. One Person has one
Batch, which lives on across merges and is never numbered. The Default Branch is
the one origin's `HEAD` points to; the prefix `ubiq/` is fixed, and the Server ignores branches under it that do not
fit the scheme.

Before every Change the Server fetches origin and prepares the Writer's Batch:

- When the Batch is **missing** on origin, it is created from the Default Branch: the Writer's first Change, or the
  first after a Maintainer deleted it.
- Otherwise the Default Branch is **merged into** the Batch, so the Writer builds on the reviewed language, developers'
  commits on the Default Branch included.
- When that merge **conflicts**, the merge is abandoned and the Change lands on the Batch as origin has it, without
  the Default Branch merged in ([ADR 0011](adr/0011-a-batch-in-conflict-still-takes-changes.md)). While the conflict
  lasts, the Writer's View is the Batch alone, as it was when it last took in the Default Branch: Lookups and
  refusals see that state, so a Term others have since merged into the Default Branch is not there, and defining it
  is not refused. ubiq offers no way to resolve the conflict; a Maintainer resolves it on the branch, and the next
  Refresh or Change merges the Default Branch in cleanly again. Only that Writer's View is behind; every other
  Writer carries on.
- Otherwise the Change is committed on the Batch and pushed straight after, as a **fast-forward only**: the Server
  never force-pushes. A push rejected because the branch moved is retried after a fetch. When origin refuses the retry
  too, the Change is refused, the reason is logged, and the clone drops the commit, so reads never show a Change
  origin does not have.

A Refresh fetches origin once, however many Views are open, then brings every open View up to date: the Default
Branch's, and each Writer's Batch with the Default Branch merged in. The Server refreshes at startup and every half
minute, so what reaches origin shows in every read within one Refresh, with no Change: a developer's commit on the
Default Branch, a Batch a Maintainer merged, or one they deleted, after which the Writer reads the Default Branch
alone. A Writer's View is also brought up to date on first use and before each of their Changes. A View that cannot
be brought up to date, a conflict included, is logged once until the reason changes, and is not fatal: the View
serves as it stands.

**Batch state.** The Server knows a Writer's Batch state from refs, never from comparing worktrees, so it is as fresh
as the last fetch or push. It merges the Default Branch and the Writer's Batch as the clone last fetched them, with
`git merge-tree --write-tree` and nothing checked out, and compares the result with the Default Branch: the same
tree is no Batch, even while the branch is still on origin, as after a squash merge or once every Change is reverted;
a different tree is an open Batch; a merge that conflicts is a Batch in conflict, with the files that conflict.
`whoami` gives the state, and while the Batch conflicts every tool's result, read or write, ends with the line "Your
Batch conflicts with the Default Branch; you read it without the latest Default Branch." A Reader, and a Writer with
no Batch, get neither. Each request reads the state once: `whoami` counts an open Batch's Terms and ADRs from the
trees that one reading names.

**The Batch's diff.** The Server-only read tool `batch` gives a Writer how their Batch differs from the Default
Branch, as a diff of the Domain Model, not of text: the Terms defined, revised and removed, a revised Term's
definition and Avoided Words before and after, the ADRs recorded, the Statements changed, and the Findings the Batch
introduces that the Default Branch does not have. Both sides are read from refs with `glossary.LoadTree`: an open
Batch compares the Default Branch with the tree `git merge-tree` makes of it and the Batch, so a squash-merged
Batch is no Batch and never the reverse of others' Changes since; a Batch in conflict compares its merge-base with
the Default Branch with the Batch itself, so the diff holds only the Writer's own Changes. A Reader, and a Writer with
no Batch, are told "No Batch".

**Merging.** A Maintainer merges a Batch into the Default Branch by hand, opening a pull request or merge request if
the repository wants one, by fast-forward, merge commit, squash or rebase: the repository's merge policy decides, not
ubiq. Because the Default Branch is merged in before each Change, the Writer's next Change after any of the four is a
plain fast-forward on the same branch, and a new pull request shows only what is new. The Server never calls a forge
API, so a protected Default Branch is no concern of its. Against a local origin the whole fetch, merge, commit and
push takes about a quarter of a second.

**The Batch Limit.** A Deployment opened to every Person by `*` lets any Person make Changes, so the Server holds each
Batch to `-batch-limit` Terms and ADRs, 100 by default, whatever the Writer Rule. It counts them as `whoami` does, from
the Batch's diff with the Default Branch after the Change: the Terms defined, revised and removed and the ADRs recorded,
from the commit of the Default Branch the Batch last took in, so while the Batch conflicts only its own Changes count. A
Change that would take the count past the limit, and raise it, is refused, naming the limit and the merge that clears
it, and nothing lands; a Change that raises no count, such as revising a Term the Batch already changes, lands even
above a limit lowered since. Commits are not counted, so a merge of any of the four kinds empties the diff and the Batch
takes Changes again, and since the count comes from origin's refs a restart does not reset it. Reads are never limited.

**Rejecting.** A Maintainer rejects a Batch by deleting its branch on origin. The Writer's next Change recreates it
from the Default Branch, and the rejected Changes do not come back. To keep some of a Batch's Changes, the Maintainer
pushes a revert of the others to the Writer's Batch instead.

**Deleting merged Batches.** Nothing in ubiq depends on old branches, so the forge may delete a merged Batch, by hand
or automatically; the Writer's next Change recreates it.

**Upgrading from numbered Batches.** A Server from before ADR 0010 landed Changes on one shared `ubiq/<n>` Batch.
Before deploying a Server that lands Changes on per-Person Batches, a Maintainer merges or deletes every open
`ubiq/<n>` Batch; the new Server ignores those branches, so a Change still on one would otherwise be lost to its
Readers.

## Configuring the Server

Every setting is a flag on `ubiq serve`, like every other ubiq command: no configuration file, no environment
variables. The Deployment's configuration is the systemd unit's `ExecStart` line. No secret lives on the Server's
side; the push credential is git's (next section).

| Flag | Default | Meaning |
|---|---|---|
| `-root <dir>` | `.` | The clone the Server owns. Cloned from `-origin` when it holds no `.git`, reused otherwise. |
| `-origin <https url>` | required | The repository. HTTPS only; the push token cannot serve SSH. |
| `-listen <addr>` | `127.0.0.1:8766` | Loopback; the proxy sits in front. |
| `-assertion-keys <url>` | required unless `-person` | Where the proxy publishes the keys that sign its assertion. |
| `-ca <file>` | empty, system roots | Extra CA to trust when fetching the keys. Dev passes `dev/certs/ca.pem`. |
| `-writer-claim <name>` | `groups` | The Writer Rule's claim. |
| `-writers <v,v,...>` | required | The Writer Rule's accepted values, or `*` alone, which makes every Person a Writer. |
| `-batch-limit <n>` | `100` | The Batch Limit: the most Terms and ADRs one Batch may change. |
| `-committer "Name <email>"` | `ubiq serve <ubiq@localhost>` | The Server's git identity, committer of every Change. Set to the push account. |
| `-person "Name <email>"` | off | Dev direct mode: a fixed Person who is a Writer, no assertion verification. |

A worked example, the unit's line in production:

```
ExecStart=/usr/local/bin/ubiq serve \
  -root /var/lib/ubiq/repo \
  -origin https://github.com/example/handbook.git \
  -assertion-keys https://authenticate.glossary.example.com/.well-known/pomerium/jwks.json \
  -writer-claim groups -writers glossary-writers \
  -committer "ubiq-bot <ubiq-bot@example.com>"
```

The Server **refuses to start** when `-writers` is missing (missing means nobody may write, not that everyone may), when
it mixes `*` with other values, when `-batch-limit` is below 1, when neither or both of `-assertion-keys` and `-person`
are given, when `-person` is given and `-listen` is not a loopback address, or when `-origin` is an SSH URL. Logging is
one line per request and per Change to stderr, with no flags; journald keeps it under systemd, Docker in development.

**Dev direct mode.** With `-person` the Server runs alone, without a proxy, and every request is that Person, a
Writer; `-origin` is still required and points at a local bare repository. It exists so a developer can exercise reads
and writes in one command. Reader behaviour, and the login flows, are exercised only behind the development proxy.

## What the Deployment owns

**The proxy's settings.** Pomerium's configuration belongs to the Deployment, not to ubiq. The reference file is
produced with provisioning ([deploy/packer](../deploy/packer)); this is what it must say and why. Development values
are those of the stack in [dev](../dev).

| Setting | Why | Development value |
|---|---|---|
| `authenticate_service_url` | The Deployment's own authenticate service, not Pomerium's hosted default. | `https://authenticate.localhost.pomerium.io` |
| `certificate_file`, `certificate_key_file`, or `autocert` | TLS is the proxy's. | A throwaway wildcard certificate; production uses `autocert`. |
| `shared_secret`, `cookie_secret` | Pomerium's own; generated at first boot in production. | Fixed in the dev file, never reused. |
| `databroker_storage_type`, `databroker_storage_connection_string` | Sessions and registered clients; a file on the instance, lost when it is replaced. | `file`, under the container's data directory. |
| `idp_provider: oidc`, `idp_provider_url`, `idp_client_id`, `idp_client_secret` | The Identity Provider by discovery. | Keycloak realm `ubiq`; the test Deployment uses `idp_provider: github` instead. |
| Route `ubiq.<domain>` → the Server, `pass_identity_headers: true` | The page; the assertion must reach the Server. | `http://ubiq:8766`, the Server's container |
| Route `mcp.<domain>` → the Server, `pass_identity_headers: true`, `mcp: server` | The MCP endpoint; `mcp: server` makes the route an OAuth 2.1 protected resource with Pomerium as its authorization server. Bearer tokens only; a browser cookie does not open it. | the same upstream |
| Policy on both routes: `authenticated_user: true` | A Reader is anyone the Identity Provider admits; the Writer Rule does the rest. | The same. |
| `mcp_allowed_client_id_domains` | Clients registering by a client ID metadata document must come from a listed host. | `[claude.ai]` |
| Runtime flag `mcp_dynamic_client_registration` | For clients without a metadata document; off by default, and the metadata then shows no registration endpoint. | `true` |

Two facts the Server accommodates: Pomerium forwards the upstream's `Host`, so the Server turns off the MCP SDK's
DNS-rebinding guard on its loopback listener; and Pomerium probes the Server for OAuth metadata on every authorize and
logs a warning about plain `http`, which is harmless.

**The push credential.** The Server runs the host's `git` and nothing else; it knows no git host and holds no token.
The service user, `ubiq`, has `credential.helper store` and one line in `~/.git-credentials`,
`https://<account>:<token>@<host>`, mode `0600`, written by provisioning. git reads it on every push, so rotating the
token is replacing that line with no restart. The token is scoped to the one repository: on GitHub, a fine-grained
personal access token on a dedicated machine account that is a collaborator with contents read and write; on GitLab, a
project access token with `write_repository`, whose bot user GitLab creates. Any HTTPS git host with a token works.
`-committer` names that account or bot, so the push and the committer agree.

## Going to AWS

Packer bakes and Terraform places, both run from a Maintainer's machine; there is no pipeline
([ADR 0007](adr/0007-the-server-runs-beside-its-proxy-on-one-instance.md)). The code lives in
[deploy/packer](../deploy/packer) and [deploy/terraform](../deploy/terraform) and is not reproduced here;
[deploy/README.md](../deploy/README.md) holds the steps below with their commands.

**Packer** bakes an Amazon Linux 2023 arm64 image for a `t4g.micro`: Pomerium from its rpm repository, which brings
its own unit and user; the ubiq binary cross-compiled on the Maintainer's machine (`GOOS=linux GOARCH=arm64`) until
the repository has releases; the Server's unit, the Pomerium configuration template and a first-boot script. ubiq is
never built on the instance.

**Terraform** places one instance: an Elastic IP, a security group with ports 80 and 443 in and nothing else, an
instance role with SSM Session Manager (no SSH, no key pair, port 22 closed), and user-data rendered from variables that
lands as `/etc/ubiq/provision.env`: domain, Identity Provider issuer and client id and secret, Writer claim and values,
Batch Limit, origin URL, push account and token, committer. First boot renders Pomerium's configuration from it,
generates the shared and cookie secrets, writes the `ubiq` user's credentials, and starts both units. The clone is at
`/var/lib/ubiq/repo`. Terraform state is local and gitignored.

**The `domain` variable** has two modes. Empty, Terraform derives `<eip-with-dashes>.sslip.io`, free public DNS under
which `authenticate.`, `ubiq.` and `mcp.` all resolve to the Elastic IP, so testing needs no domain. Set, it is the
real domain, and Terraform writes the wildcard record only when a Route53 zone is also given; otherwise the record is a
manual step. Pomerium's `autocert` fetches Let's Encrypt certificates for the three names either way. The instance's
default `amazonaws.com` name was rejected: Let's Encrypt refuses those names by policy, and one hostname cannot carry
the authenticate service and two routes.

**The instance is disposable.** An upgrade and a credential rotation are the same act: change the input,
`packer build` if the binary changed, `terraform apply`, and the instance is replaced. The Server re-clones from
origin on first start and every Batch lives on origin, so nothing is lost but Pomerium's sessions: everyone logs in
again. Secrets ride in user-data, readable by anyone with EC2 describe rights on the account; that is accepted for
this scope, and SSM Parameter Store is the hardening step.

**The test Deployment** uses GitHub as the Identity Provider, through Pomerium's `github` provider and an OAuth App.
GitHub sends no `groups`, so the Writer Rule there is `-writer-claim email -writers <address>`, the claim being the
account's primary verified email: the worked example that the rule is not tied to groups. Production uses the
organisation's provider.

**By hand, in this order:**

1. Create the Identity Provider's OAuth client (for GitHub, an OAuth App) with the authenticate service's
   callback URL.
2. Create the push credential: a GitHub machine account as collaborator with write on the one repository and a
   fine-grained token with contents read and write, or a GitLab project access token with `write_repository`; the
   longest lifetime the host allows, and a calendar reminder for its expiry.
3. When upgrading a Server that wrote numbered Batches, merge or delete every open `ubiq/<n>` Batch first.
4. Optionally, the DNS record, when a domain is used without a Route53 zone.
5. `packer build`, then `terraform apply` with the variables above.
6. Log in to the page; connect Claude Code to the MCP route; `whoami`; then `define_term` as the smoke test, once
   against GitHub and once against GitLab.

## Development

The stack in [dev](../dev) runs Pomerium, Keycloak and the Server under Docker Compose with everything on loopback,
two test people (`writer` in group `ubiq-writers`, `reader` in none), curl scripts that play a browser and an MCP
client, and a README of facts observed. The Server there takes the flags above and the routes admit
`authenticated_user: true`, as in a Deployment; it listens inside its container rather than on loopback, and its
origin is a local bare repository seeded from the developer's checkout.

## Decisions

| ADR | Decides |
|---|---|
| [0003 Read the Domain Model on every call](adr/0003-read-the-domain-model-on-every-call.md) | No cache; every call reads the files. |
| [0005 Changes land in a numbered Batch branch](adr/0005-changes-land-in-a-numbered-batch-branch.md) | Superseded by ADR 0010. |
| [0006 An identity-aware proxy authenticates served ubiq](adr/0006-an-identity-aware-proxy-authenticates-served-ubiq.md) | No auth code in ubiq; Pomerium first. |
| [0007 The Server runs beside its proxy on one instance](adr/0007-the-server-runs-beside-its-proxy-on-one-instance.md) | One EC2 instance, two units, Packer and Terraform. |
| [0008 The Server enforces the Writer Rule itself](adr/0008-the-server-enforces-the-writer-rule-itself.md) | Roles from one claim, decided in ubiq. |
| [0009 A Change lands with its Findings](adr/0009-a-change-lands-with-its-findings.md) | Findings warn; a closed refusal list. |
| [0010 Each Person's Changes land on their own Batch](adr/0010-each-persons-changes-land-on-their-own-batch.md) | A Batch per Person, merged or rejected by a Maintainer by hand. |
| [0011 A Batch in conflict still takes Changes](adr/0011-a-batch-in-conflict-still-takes-changes.md) | A Change lands on a conflicting Batch without the Default Branch; no refusal. |
| [0012 A Writer Rule of `*` admits every Person, held to a Batch Limit](adr/0012-a-writer-rule-of-star-admits-every-person-held-to-a-batch-limit.md) | An open Deployment; each Batch held to a number of Terms and ADRs, not commits. |

The Terms Server, Deployment, Identity Provider, Person, Agent, Reader, Writer, Writer Rule, Change, Batch and
Maintainer are in [GLOSSARY.md](../GLOSSARY.md) under Serving, People and Changes. The proxy, its assertion, the
service user, the token and the image are implementation, not Terms.
