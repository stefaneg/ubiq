package server

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stefaneg/ubiq/internal/batch"
	"github.com/stefaneg/ubiq/internal/diff"
	"github.com/stefaneg/ubiq/internal/glossary"
	"github.com/stefaneg/ubiq/internal/mcpserver"
	"github.com/stefaneg/ubiq/internal/person"
)

const batchDescription = `Show how your Batch, your Changes a Maintainer has not yet merged, differs from the ` +
	`Default Branch: the Terms defined, revised and removed, a revised Term's definition and avoid list before and ` +
	`after, the ADRs recorded, the Statements changed, and the Findings the Batch introduces that the Default Branch ` +
	`does not have. It compares the Default Branch with the Batch merged into it, as origin had them at the last ` +
	`fetch; while the Batch conflicts with the Default Branch, it compares the Batch with the point it last took in ` +
	`the Default Branch, so it shows only your own Changes. A Reader, and a Writer with no Batch, are told so.`

// batchDiff is a Writer's Batch, its state, and how it differs from the Default Branch.
type batchDiff struct {
	Key   batch.Key
	State batch.State
	Diff  diff.Diff
}

// diffOf is p's Batch with its diff, read from the refs the clone last fetched or pushed, or nil when p has no Batch:
// p is a Reader, p's email names no Batch, or the Batch would change nothing if merged.
func (o Options) diffOf(p person.Person) (*batchDiff, error) {
	if o.Batches == nil {
		return nil, nil
	}
	k, err := o.batchOf(p)
	if err != nil {
		return nil, nil
	}
	state, err := o.Batches.State(k)
	if err != nil || state.Standing == batch.NoBatch {
		return nil, err
	}
	before, err := glossary.LoadTree(o.Batches.Root(), state.Base)
	if err != nil {
		return nil, err
	}
	after, err := glossary.LoadTree(o.Batches.Root(), state.Head)
	if err != nil {
		return nil, err
	}
	return &batchDiff{Key: k, State: state, Diff: diff.Between(before, after)}, nil
}

// changing is how whoami counts the Terms and ADRs a Batch changes.
func changing(d diff.Diff) string {
	return fmt.Sprintf("changing %s and %s", count(d.Terms(), "Term"), count(len(d.Recorded), "ADR"))
}

// count is n of what name names, plural unless n is one.
func count(n int, name string) string {
	if n == 1 {
		return "1 " + name
	}
	return fmt.Sprintf("%d %ss", n, name)
}

// addBatchTool adds the read-only tool batch to s, which answers the caller's Batch's diff.
func (o Options) addBatchTool(s *mcp.Server) {
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: new(bool)}
	mcp.AddTool(s, &mcp.Tool{Name: "batch", Description: batchDescription, Annotations: readOnly},
		func(_ context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			p, err := o.People.Resolve(mcpserver.Header(req))
			if err != nil {
				return nil, nil, err
			}
			b, err := o.diffOf(p)
			if err != nil {
				return nil, nil, err
			}
			var out strings.Builder
			switch {
			case p.Role != person.Writer:
				fmt.Fprintf(&out, "No Batch: %s is a Reader, who makes no Changes.\n", called(p))
			case b == nil:
				fmt.Fprintf(&out, "No Batch: %s has no Changes that the Default Branch lacks.\n", called(p))
			case b.State.Standing == batch.ConflictingBatch:
				fmt.Fprintf(&out, "The Batch %s, %s. This is how it differs from the point it last took in the "+
					"Default Branch, so it holds only your own Changes.\n", string(b.Key), standing(b.State))
			default:
				fmt.Fprintf(&out, "The Batch %s, open. This is how merging it would change the Default Branch.\n",
					string(b.Key))
			}
			if b != nil {
				if b.Diff.Empty() {
					out.WriteString("\nIt changes nothing in the Domain Model.\n")
				} else {
					diff.Write(&out, b.Diff)
				}
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: out.String()}}}, nil, nil
		})
}
