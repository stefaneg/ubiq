package server

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stefaneg/ubiq/internal/batch"
	"github.com/stefaneg/ubiq/internal/person"
	"github.com/stefaneg/ubiq/internal/prose"
)

// conflictNotice ends every tool result while the caller's Batch conflicts with the Default Branch.
const conflictNotice = "Your Batch conflicts with the Default Branch; you read it without the latest Default Branch."

// conflictHover is the hover text of the yellow dot on the page's Batch badge while the Batch conflicts with the
// Default Branch in files.
func conflictHover(files []string) string {
	return "Your Batch conflicts with the Default Branch in " + prose.List(files) + "; you're reading it without " +
		"the latest Default Branch. A Maintainer resolves the conflict when merging."
}

// reportingBatch is the middleware that tells p of their Batch's state in every tool result: whoami gains a line
// with the Batch's state, and every result ends with conflictNotice while the Batch conflicts. A Reader, and a Writer
// with no Batch, are told nothing. The state is read after the tool ran, so a Change's result tells the state it
// left.
func (o Options) reportingBatch(p person.Person) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			call, ok := req.(*mcp.CallToolRequest)
			result, isResult := res.(*mcp.CallToolResult)
			if !ok || !isResult || err != nil {
				return res, err
			}
			k, state, known := o.stateOf(p)
			if !known || state.Standing == batch.NoBatch {
				return res, err
			}
			var add strings.Builder
			if call.Params.Name == "whoami" {
				line := standing(state)
				if state.Standing == batch.OpenBatch {
					line += o.changingOf(p)
				}
				fmt.Fprintf(&add, "batch: %s, %s\n", string(k), line)
			}
			if state.Standing == batch.ConflictingBatch {
				fmt.Fprintf(&add, "\n%s\n", conflictNotice)
			}
			if add.Len() > 0 {
				appendText(result, add.String())
			}
			return res, err
		}
	}
}

// stateOf is p's Batch and its state, and whether p has a Batch to tell of. A state git cannot read is logged and
// told as none.
func (o Options) stateOf(p person.Person) (batch.Key, batch.State, bool) {
	if o.Batches == nil {
		return batch.DefaultBranch, batch.State{}, false
	}
	k, err := o.batchOf(p)
	if err != nil {
		return batch.DefaultBranch, batch.State{}, false
	}
	state, err := o.Batches.State(k)
	if err != nil {
		fmt.Fprintf(o.Log, "read the state of %s: %s\n", k, err)
		return batch.DefaultBranch, batch.State{}, false
	}
	return k, state, true
}

// changingOf is how whoami counts the Terms and ADRs p's Batch changes, after a comma, or nothing when it cannot be
// read, which is logged.
func (o Options) changingOf(p person.Person) string {
	b, err := o.diffOf(p)
	if err != nil {
		fmt.Fprintf(o.Log, "read the diff of the Batch of %s: %s\n", label(p), err)
	}
	if b == nil {
		return ""
	}
	return ", " + changing(b.Diff)
}

// standing is how whoami words a Batch's state.
func standing(s batch.State) string {
	if s.Standing == batch.ConflictingBatch {
		return "in conflict with the Default Branch in " + prose.List(s.Files)
	}
	return "open"
}

// appendText adds text to the end of the result's last text, on a line of its own.
func appendText(result *mcp.CallToolResult, text string) {
	for i := len(result.Content) - 1; i >= 0; i-- {
		if c, ok := result.Content[i].(*mcp.TextContent); ok {
			if c.Text != "" && !strings.HasSuffix(c.Text, "\n") {
				c.Text += "\n"
			}
			c.Text += text
			return
		}
	}
	result.Content = append(result.Content, &mcp.TextContent{Text: text})
}
