# A Batch in conflict still takes Changes

When the Default Branch no longer merges cleanly into a Person's Batch, the Server lands each Change on the Batch as
origin has it, without the Default Branch merged in, instead of refusing it. The Writer's View is then the Batch
alone, behind the Default Branch, and the page and every MCP tool say so. A stale View is better than a blocked
Writer: the conflict is the Maintainer's to resolve when merging, and refusing every Change until then stops the
Writer's work for a reason they cannot act on through ubiq. This supersedes the refusal on conflict in ADR 0010 and
ADR 0009.

## Consequences

- While the Batch conflicts, a Lookup and a write's refusals see the Batch as it was when it last took in the
  Default Branch, not what others have merged since.
- The difference the page shows between a conflicting Batch and the Default Branch is taken from the point the Batch
  last took in the Default Branch, so it holds only the Writer's own Changes.
- ubiq offers no way to resolve the conflict. Once a Maintainer resolves it on the forge, the next Refresh merges
  cleanly and the View catches up.
