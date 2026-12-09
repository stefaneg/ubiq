// Package server is the Server as an HTTP handler: the glossary page at the root path and the MCP tools at /mcp, for
// one repository, every request on behalf of a Person. It knows nothing of its public URL, TLS or the proxy in front;
// see docs/server.md.
package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stefaneg/ubiq/internal/batch"
	"github.com/stefaneg/ubiq/internal/diff"
	"github.com/stefaneg/ubiq/internal/glossary"
	"github.com/stefaneg/ubiq/internal/mcpserver"
	"github.com/stefaneg/ubiq/internal/page"
	"github.com/stefaneg/ubiq/internal/person"
)

// Options build the Server.
type Options struct {
	Root    string          // the repository the Server reads when it has no Batch repository
	Version string          // ubiq's version, told to MCP clients
	People  person.Resolver // who each request is on behalf of
	Writers person.WriterRule
	// BatchLimit is the most Terms and ADRs one Batch may change; a Change that would take a Batch past it is
	// refused. Zero is no limit.
	BatchLimit int
	Batches    *batch.Repository // the views reads and Changes go through; a Server without one refuses every Change
	Log        io.Writer         // one line per request and per Change
}

// New returns the Server's handler. A request whose Person cannot be resolved is answered 401, never as somebody
// else.
func New(o Options) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", o.servePage)
	mux.Handle("/mcp", o.viewing(mcp.NewStreamableHTTPHandler(
		func(r *http.Request) *mcp.Server {
			q := r.Context().Value(requestKey{}).(request)
			release := q.reading()
			b := branch(q.root)
			release()
			s := mcpserver.New(q.root, o.Version, o.People, b, string(q.unmade))
			writes := o.addWriteTools(s)
			o.addBatchTool(s)
			s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
				return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
					if call, ok := req.(*mcp.CallToolRequest); ok && !writes[call.Params.Name] {
						defer q.reading()()
					}
					return next(ctx, method, req)
				}
			}, o.reportingBatch(r.Context().Value(personKey{}).(person.Person)))
			return s
		},
		// The proxy reaches the loopback listener with the upstream's Host, which the SDK's DNS-rebinding guard
		// would refuse.
		&mcp.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true})))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &recorder{ResponseWriter: w, status: http.StatusOK}
		p, err := o.People.Resolve(r.Header)
		if err != nil {
			http.Error(rec, "unauthorised", http.StatusUnauthorized)
			fmt.Fprintf(o.Log, "%s %s %d unauthorised: %s\n", r.Method, r.URL.Path, rec.status, err)
			return
		}
		mux.ServeHTTP(rec, r.WithContext(context.WithValue(r.Context(), personKey{}, p)))
		fmt.Fprintf(o.Log, "%s %s %d %s\n", r.Method, r.URL.Path, rec.status, label(p))
	})
}

type personKey struct{}

type requestKey struct{}

// request is what one request on behalf of a Person reads: the directory, and the view it is.
type request struct {
	root   string
	view   *batch.View // nil without a Batch repository
	unmade batch.Key   // the Writer's Batch, when origin does not have it yet; DefaultBranch otherwise
}

// viewing serves next with the request the request's Person makes, opening the view their key picks, in the
// request's context.
func (o Options) viewing(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.Context().Value(personKey{}).(person.Person)
		k, unmade := o.viewKey(p)
		q, ok := o.opening(w, p, k)
		if !ok {
			return
		}
		q.unmade = unmade
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestKey{}, q)))
	})
}

// opening is the request that reads the view k keys on behalf of p. A view that cannot be opened refuses the request
// with 503 and a sentence that names it, and logs git's reason, which names the clone's paths.
func (o Options) opening(w http.ResponseWriter, p person.Person, k batch.Key) (request, bool) {
	q, err := o.open(k)
	if err != nil {
		fmt.Fprintf(o.Log, "open %s for %s: %s\n", k, label(p), err)
		http.Error(w, "The Server could not open "+k.String()+" to read, so it refuses the request; its log "+
			"holds git's reason.", http.StatusServiceUnavailable)
		return request{}, false
	}
	return q, true
}

// servePage serves the glossary page, as ubiq html renders it, with the Person's name and role. It reads the
// Person's own View, or, for a Writer with a Batch whose request asks for it with ?on=default, the Default Branch
// alone; the choice lives in the URL only. A Writer with a Batch gets the toggle between the two, and the badge and
// its yellow dot from the Batch's state, even when its diff cannot be read.
func (o Options) servePage(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(personKey{}).(person.Person)
	k, _ := o.viewKey(p)
	var shown *page.Batch
	if b := o.loggedOwnBatchOf(p); b != nil {
		shown = &page.Batch{Name: string(b.Key), OnDefault: r.URL.Query().Get("on") == "default",
			Conflict: b.State.ConflictNote(), Compared: compared(b.State), Diff: o.loggedDiffOf(p, b)}
		switch {
		case shown.Diff == nil:
			shown.Note = unreadDiff
		case shown.Diff.Empty():
			shown.Note = diff.Unchanged
		default:
			shown.NoFindings = diff.NoFindings
		}
		if shown.OnDefault {
			k = batch.DefaultBranch
		}
	}
	q, ok := o.opening(w, p, k)
	if !ok {
		return
	}
	release := q.reading()
	model, err := glossary.Load(q.root)
	release()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	html, err := page.RenderFor(model, p, shown)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, html)
}

// viewKey is the key of the view a request on behalf of p reads, one rule for the page and every MCP tool: a Writer's
// own Batch, the Default Branch with their unmerged Changes on top, once origin has it; otherwise the Default Branch
// alone, and unmade is the Writer's Batch, which their first Change makes.
func (o Options) viewKey(p person.Person) (k, unmade batch.Key) {
	k, err := o.batchOf(p)
	switch {
	case err != nil || o.Batches == nil:
		return batch.DefaultBranch, batch.DefaultBranch
	case !o.Batches.OnOrigin(k):
		return batch.DefaultBranch, k
	}
	return k, batch.DefaultBranch
}

// batchOf is the Batch p's Changes land on, or why p has none: p is a Reader, or p's email names no Batch.
func (o Options) batchOf(p person.Person) (batch.Key, error) {
	if p.Role != person.Writer {
		values := strings.Join(o.Writers.Values, ", ")
		if len(o.Writers.Values) > 1 {
			values = "one of " + values
		}
		return batch.DefaultBranch, fmt.Errorf("%s is a Reader here, and only a Person whose %s claim holds %s may "+
			"make Changes.", called(p), o.Writers.Claim, values)
	}
	k, err := batch.KeyFor(p.Email)
	if err != nil {
		return batch.DefaultBranch, fmt.Errorf("%s's %s, so there is no Batch for their Changes to land on.", called(p),
			err)
	}
	return k, nil
}

// open is the request that reads the view k keys. Without a Batch repository it reads Root.
func (o Options) open(k batch.Key) (request, error) {
	if o.Batches == nil {
		return request{root: o.Root}, nil
	}
	v, err := o.Batches.View(k)
	if err != nil {
		return request{}, err
	}
	return request{root: v.Root(), view: v}, nil
}

// reading holds off every Change and Refresh of the view until release is called, so a read never sees it
// mid-change; without a Batch repository nothing changes the clone and it holds nothing off.
func (q request) reading() (release func()) {
	if q.view == nil {
		return func() {}
	}
	return q.view.Reading()
}

// branch is the branch checked out at root, read afresh on each call, or empty when root has none.
func branch(root string) string {
	out, err := exec.Command("git", "-C", root, "symbolic-ref", "--short", "-q", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// label names a Person in the log.
func label(p person.Person) string {
	return fmt.Sprintf("%s <%s> %s", p.Name, p.Email, p.Role)
}

// recorder remembers the status a handler answered with.
type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// Flush lets the MCP transport stream through the recorder.
func (r *recorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
