package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stefaneg/ubiq/internal/batch"
	"github.com/stefaneg/ubiq/internal/diff"
	"github.com/stefaneg/ubiq/internal/glossary"
	"github.com/stefaneg/ubiq/internal/mcpserver"
	"github.com/stefaneg/ubiq/internal/person"
	"github.com/stefaneg/ubiq/internal/prose"
)

const batchDescription = `Show how your Batch, your Changes a Maintainer has not yet merged, differs from the ` +
	`Default Branch: the Terms defined, revised and removed, a revised Term's definition and avoid list before and ` +
	`after, the ADRs recorded, the Statements changed, and the Findings the Batch introduces that the Default Branch ` +
	`does not have. It compares the Default Branch with the Batch merged into it, as origin had them at the last ` +
	`fetch; while the Batch conflicts with the Default Branch, it compares the Batch with the point it last took in ` +
	`the Default Branch, so it shows only your own Changes. A Reader, and a Writer with no Batch, are told so.`

// unreadDiff is what a Writer is told in place of their Batch's diff when the Server cannot read it.
const unreadDiff = "The Server could not read how your Batch differs from the Default Branch; its log holds the reason."

// compared is what a Batch's diff compares, given its state, as the batch tool and the page tell it.
func compared(s batch.State) string {
	if s.Conflicting() {
		return "This is how the Batch differs from the point it last took in the Default Branch, so it holds only " +
			"your own Changes."
	}
	return "This is how merging it would change the Default Branch."
}

// ownBatch is a Writer's Batch and its state.
type ownBatch struct {
	Key   batch.Key
	State batch.State
}

// ownBatchOf is p's Batch and its state, read once from the refs the clone last fetched or pushed, or nil when p has
// no Batch: p is a Reader, p's email names no Batch, or the Batch would change nothing if merged.
func (o Options) ownBatchOf(p person.Person) (*ownBatch, error) {
	if o.Batches == nil {
		return nil, nil
	}
	k, err := o.batchOf(p)
	if err != nil {
		return nil, nil
	}
	state, err := o.Batches.State(k)
	if err != nil {
		return nil, fmt.Errorf("read the state of %s: %w", k, err)
	}
	if state.None() {
		return nil, nil
	}
	return &ownBatch{Key: k, State: state}, nil
}

// diffOf is how b differs from the Default Branch, read from the trees its state names.
func (o Options) diffOf(b *ownBatch) (diff.Diff, error) {
	before, err := glossary.LoadTree(o.Batches.Root(), string(b.State.Base))
	if err != nil {
		return diff.Diff{}, err
	}
	after, err := glossary.LoadTree(o.Batches.Root(), string(b.State.Head))
	if err != nil {
		return diff.Diff{}, err
	}
	return diff.Between(before, after), nil
}

// loggedDiffOf is diffOf for p, or nil when it cannot be read, which is logged.
func (o Options) loggedDiffOf(p person.Person, b *ownBatch) *diff.Diff {
	d, err := o.diffOf(b)
	if err != nil {
		fmt.Fprintf(o.Log, "read the diff of the Batch of %s: %s\n", label(p), err)
		return nil
	}
	return &d
}

// withinLimit refuses a Change that would take the Batch k past the Batch Limit: one after which its diff would count
// more Terms and ADRs than the limit, and more than before it, so that a Change that raises no count lands even above
// a lowered limit. The diff is read from the commit of the Default Branch the view v last took in, as whoami's is,
// to before and after, the Domain Model on either side of the Change.
func (o Options) withinLimit(v *batch.View, k batch.Key, before, after *glossary.Model) error {
	if o.BatchLimit == 0 {
		return nil
	}
	base, err := v.TookIn()
	if err != nil {
		return err
	}
	took, err := glossary.LoadTree(o.Batches.Root(), string(base))
	if err != nil {
		return err
	}
	n := diff.Between(took, after).Counted()
	if n <= o.BatchLimit || n <= diff.Between(took, before).Counted() {
		return nil
	}
	return errors.New(prose.Sentence(fmt.Sprintf("%s would change more Terms and ADRs than this Server's Batch "+
		"Limit of %d, so the Change did not land; the Batch takes Changes again once a Maintainer merges it", k,
		o.BatchLimit)))
}

// counted is how whoami counts the Terms and ADRs a Batch changes.
func counted(d diff.Diff) string {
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
			b, err := o.ownBatchOf(p)
			if err != nil {
				return nil, nil, err
			}
			var d diff.Diff
			if b != nil {
				if d, err = o.diffOf(b); err != nil {
					return nil, nil, err
				}
			}
			var out strings.Builder
			switch {
			case p.Role != person.Writer:
				fmt.Fprintf(&out, "No Batch: %s is a Reader, who makes no Changes.\n", called(p))
			case b == nil:
				fmt.Fprintf(&out, "No Batch: %s has no Changes that the Default Branch lacks.\n", called(p))
			default:
				fmt.Fprintf(&out, "The Batch %s, %s. %s\n", string(b.Key), b.State, compared(b.State))
			}
			if b != nil {
				if d.Empty() {
					fmt.Fprintf(&out, "\n%s\n", diff.Unchanged)
				} else {
					diff.Write(&out, d)
				}
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: out.String()}}}, nil, nil
		})
}
