# A Writer Rule of `*` admits every Person, held to a Batch Limit

A Deployment may open writing to every Person the Identity Provider admits: a Writer Rule whose only accepted value is
`*` makes every Person with a verified assertion a Writer, whatever its claim holds and even when the claim is
missing. Since that lets any Person make Changes, every Batch is held to a Batch Limit, the most Terms and ADRs its
diff with the Default Branch may change, set in the Deployment and 100 by default, whatever the Writer Rule. The limit
counts Terms and ADRs, not commits, because a Batch lives on across merges of every kind and a squash or rebase merge
leaves its commits unreachable from the Default Branch, while its diff empties after any of them. This supersedes ADR
0008's rule that a Person whose assertion lacks the claim is a Reader, for a Writer Rule of `*` only; the rule and the
limit still live in the Deployment, not the repository.

## Consequences

- A merge of any kind clears the limit, and a restart does not, since the count comes from origin's refs.
- Revising one Term many times counts once, so the limit bounds what a Maintainer reviews, not how many commits land.
- A Change that raises no count lands even above a limit a Deployment has since lowered.
- `*` mixed with other values is refused at start, so `*` never reads as a literal claim value.
