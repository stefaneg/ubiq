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
	Batches *batch.Repository // the views reads and Changes go through; a Server without one refuses every write
	Log     io.Writer         // one line per request and per Change

	view *batch.View // the view one request reads and changes, nil without a Batch repository
}

// New returns the Server's handler. A request whose Person cannot be resolved is answered 401, never as somebody
// else.
func New(o Options) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /{$}", o.viewing(http.HandlerFunc(servePage)))
	mux.Handle("/mcp", o.viewing(mcp.NewStreamableHTTPHandler(
		func(r *http.Request) *mcp.Server {
			o := r.Context().Value(optionsKey{}).(Options)
			release := o.reading()
			b := branch(o.Root)
			release()
			s := mcpserver.New(o.Root, o.Version, o.People, b)
			writes := o.addWriteTools(s)
			s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
				return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
					if call, ok := req.(*mcp.CallToolRequest); ok && !writes[call.Params.Name] {
						defer o.reading()()
					}
					return next(ctx, method, req)
				}
			})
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

type optionsKey struct{}

// viewing serves next with o as it serves the request's Person, opening the view their key picks, in the request's
// context. A view that cannot be opened refuses the request with 503 and a sentence that names it, and logs git's
// reason, which names the clone's paths.
func (o Options) viewing(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.Context().Value(personKey{}).(person.Person)
		on, err := o.on(p)
		if err != nil {
			fmt.Fprintf(o.Log, "open %s for %s: %s\n", viewName(key(p)), label(p), err)
			http.Error(w, "The Server could not open "+viewName(key(p))+" to read, so it refuses the request; its log "+
				"holds git's reason.", http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), optionsKey{}, on)))
	})
}

// viewName names the view k keys in a sentence.
func viewName(k batch.Key) string {
	if k == batch.DefaultBranch {
		return "the default branch"
	}
	return "the Batch " + string(k)
}

// servePage serves the glossary page, as ubiq html renders it, with the Person's name and role, from the view the
// request's Person reads.
func servePage(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(personKey{}).(person.Person)
	o := r.Context().Value(optionsKey{}).(Options)
	release := o.reading()
	model, err := glossary.Load(o.Root)
	release()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	html, err := page.RenderFor(model, p)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, html)
}

// key is the key of the view a request on behalf of p reads and changes, one rule for the page and every MCP tool: a
// Writer's own Batch, the default branch with their unmerged Changes on top, or the default branch alone for a Reader
// and for a Writer whose identity carries no email.
func key(p person.Person) batch.Key {
	if p.Role != person.Writer {
		return batch.DefaultBranch
	}
	k, _ := batch.For(p.Email)
	return k
}

// on is o as it serves one request on behalf of p: reading and changing the view p's key picks, its Root that view's
// directory. Without a Batch repository it is o, reading Root.
func (o Options) on(p person.Person) (Options, error) {
	if o.Batches == nil {
		return o, nil
	}
	v, err := o.Batches.View(key(p))
	if err != nil {
		return o, err
	}
	o.Root, o.view = v.Root(), v
	return o, nil
}

// reading holds off every Change and Refresh of the view until release is called, so a read never sees it
// mid-change; without a Batch repository nothing changes the clone and it holds nothing off.
func (o Options) reading() (release func()) {
	if o.view == nil {
		return func() {}
	}
	return o.view.Reading()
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
