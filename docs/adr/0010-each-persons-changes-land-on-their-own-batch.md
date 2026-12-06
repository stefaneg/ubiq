# Each Person's Changes land on their own Batch

A Change made through the Server becomes a commit on the Batch of the Person it is made for: one branch
`ubiq/<email>`, the email in their identity lowercased, that lives on and is never numbered. Before every Change
the Server merges the default branch into that Batch, refuses the Change while the merge conflicts, and pushes only
fast-forwards; a missing Batch is created from the default branch. A Maintainer merges a Batch by any merge style, or
rejects it by deleting the branch. A Writer reads the default branch with their own Batch on top once origin has
it; a Reader, or a request with no Person, reads the default branch alone. This supersedes ADR 0005.

ADR 0005 put every Person's Changes on one shared `ubiq/<n>` Batch and turned down a branch per Person because every
read would become a per-Person view. That per-Person view is now the point: with one shared Batch a Maintainer could
reject no one's work without rejecting everyone's, and could attribute no pull request to anyone, and the numbering
and its "holds a Change" test forced merged Batches to stay on origin. Merging the default branch in before each
Change makes a merged Batch's next Change a plain fast-forward whatever the merge style, so no test for "merged" is
needed. The price is that no Person sees another's unmerged Changes through ubiq; the forge shows them.

## Consequences

- The Server serves one View per key: the default branch, and one per Batch origin has or a Change is making. A
  Change holds only its Person's View, so reads of other Views go on.
- A Writer with no email in their identity has no Batch, and their Changes are refused; so has a Writer whose email
  holds a character other than a letter, a digit, or one of `.`, `@`, `+`, `_` and `-`, or makes a name git refuses
  as a branch name.
- The Batch's name keeps the email whole, so two emails never share a Batch, as `a.b@x.com` and `a-b@x.com` would
  under a slug. The email is already public in the Person's commits; hashing it would hide nothing and make the
  branch unreadable.
- Merged and rejected Batches may be deleted: nothing in ubiq depends on old branches. Partial rejection is a revert
  pushed to the Person's Batch.
- Upgrading from ADR 0005: a Maintainer merges or deletes any open `ubiq/<n>` Batch first. The Server ignores branches
  that do not fit the scheme.
- Origin stays the only source of truth, and the Server still never calls a forge API.

The refusal of a Change while the Batch conflicts with the default branch is superseded by ADR 0011.
