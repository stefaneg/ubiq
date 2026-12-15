package server

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stefaneg/ubiq/internal/person"
)

// conflictNotice ends every tool result while the caller's Batch conflicts with the Default Branch.
const conflictNotice = "Your Batch conflicts with the Default Branch; you read it without the latest Default Branch."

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
			b := o.loggedOwnBatchOf(p)
			if b == nil {
				return res, err
			}
			var add strings.Builder
			if call.Params.Name == "whoami" {
				line := b.State.String()
				if b.State.Open() {
					if d := o.loggedDiffOf(p, b); d != nil {
						line += ", " + counted(*d)
					}
				}
				fmt.Fprintf(&add, "batch: %s, %s\n", string(b.Key), line)
			}
			if b.State.Conflicting() {
				fmt.Fprintf(&add, "\n%s\n", conflictNotice)
			}
			if add.Len() > 0 {
				appendText(result, add.String())
			}
			return res, err
		}
	}
}

// loggedOwnBatchOf is ownBatchOf, with a state git cannot read logged and told as no Batch.
func (o Options) loggedOwnBatchOf(p person.Person) *ownBatch {
	b, err := o.ownBatchOf(p)
	if err != nil {
		fmt.Fprintln(o.Log, err)
	}
	return b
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
