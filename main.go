// Command ubiq renders the GLOSSARY.md glossaries, GLOSSARY-MAP.md and docs/adr as one self-contained HTML
// page, and checks free text against the glossary's vocabulary.
//
//	ubiq html [-out glossary.html]
//	ubiq check [file ...]
//	ubiq lookup word ...
//	ubiq health
//	ubiq mcp
//	ubiq serve -origin url -writers v,... (-assertion-keys url | -person "Name <email>")
//
// check reads stdin when no file is given. It lists the terms it recognised, the Capitalised Phrases
// that have no entry, and the Avoided Words it used with the terms to use instead. lookup tells, for each word,
// the Terms it names or the Terms to use instead of it, and failing both, the Terms that mention it. health
// prints the glossary health report as one "path:line: rule: name: note" line per finding and exits 1 when
// there is any. mcp serves lookup, check, health and whoami as Model Context Protocol tools on stdin and stdout,
// reading the glossary afresh on every call; whoami is the working tree's git identity with role Maintainer. serve
// runs the Server: the page at / and the same tools over HTTP at /mcp, with the write tools beside them, every
// request on behalf of a Person, every Change a commit on the Writer's own Batch in a clone of origin; see
// docs/server.md. Every command exits 2 on a usage or read error.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stefaneg/ubiq/internal/check"
	"github.com/stefaneg/ubiq/internal/glossary"
	"github.com/stefaneg/ubiq/internal/health"
	"github.com/stefaneg/ubiq/internal/lookup"
	"github.com/stefaneg/ubiq/internal/mcpserver"
	"github.com/stefaneg/ubiq/internal/page"
	"github.com/stefaneg/ubiq/internal/person"
)

const usage = "usage: ubiq html [-root dir] [-out file] | ubiq check [-root dir] [file ...] | " +
	"ubiq lookup [-root dir] word ... | ubiq health [-root dir] | ubiq mcp [-root dir] | " +
	"ubiq serve [-root dir] -origin url -writers v,... (-assertion-keys url | -person \"Name <email>\") [flags]"

// errHealthFindings reports that the health command found something; main exits 1 for it.
var errHealthFindings = errors.New("ubiq health: findings")

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, errHealthFindings) {
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "html":
		return runHTML(args[1:], stderr)
	case "check":
		return runCheck(args[1:], stdin, stdout)
	case "lookup":
		return runLookup(args[1:], stdout)
	case "health":
		return runHealth(args[1:], stdout, stderr)
	case "mcp":
		return runMCP(args[1:], stdin, stdout, stderr)
	case "serve":
		return runServe(args[1:], stderr)
	}
	return fmt.Errorf("unknown command %q\n%s", args[0], usage)
}

func runHTML(args []string, status io.Writer) error {
	fs := flag.NewFlagSet("html", flag.ContinueOnError)
	fs.SetOutput(status)
	root := fs.String("root", ".", "repository root holding GLOSSARY.md, GLOSSARY-MAP.md and docs/adr")
	out := fs.String("out", "glossary.html", "output html path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	model, err := glossary.Load(*root)
	if err != nil {
		return err
	}
	html, err := page.Render(model)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, []byte(html), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(status, "wrote %s: %d terms, %d ADRs, %d unresolved phrases\n",
		*out, len(model.Terms), len(model.ADRs), len(model.Unresolved))
	return nil
}

func runCheck(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(stdout)
	root := fs.String("root", ".", "repository root holding GLOSSARY.md, GLOSSARY-MAP.md and docs/adr")
	if err := fs.Parse(args); err != nil {
		return err
	}
	model, err := glossary.Load(*root)
	if err != nil {
		return err
	}
	text, err := readInput(fs.Args(), stdin)
	if err != nil {
		return err
	}
	check.New(model).Check(text).Write(stdout)
	return nil
}

// runLookup writes the answer for each word, a blank line between them.
func runLookup(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("lookup", flag.ContinueOnError)
	fs.SetOutput(stdout)
	root := fs.String("root", ".", "repository root holding GLOSSARY.md, GLOSSARY-MAP.md and docs/adr")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("ubiq lookup: name a word to look up\n" + usage)
	}
	model, err := glossary.Load(*root)
	if err != nil {
		return err
	}
	l := lookup.New(model)
	for i, word := range fs.Args() {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		l.Find(word).Write(stdout)
	}
	return nil
}

// runMCP serves the Model Context Protocol tools on stdin and stdout until the client closes them.
func runMCP(args []string, stdin io.Reader, stdout, status io.Writer) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(status)
	root := fs.String("root", ".", "repository root holding GLOSSARY.md, GLOSSARY-MAP.md and docs/adr")
	if err := fs.Parse(args); err != nil {
		return err
	}
	abs, err := filepath.Abs(*root)
	if err != nil {
		return err
	}
	t := &mcp.IOTransport{Reader: io.NopCloser(stdin), Writer: nopWriteCloser{stdout}}
	return mcpserver.New(abs, version(), person.Git(abs), "", "").Run(context.Background(), t)
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

// version is the module version ubiq was built at, such as v0.3.0 for go install, or "dev".
func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

// readInput concatenates the named files, or reads stdin when none are named.
func readInput(paths []string, stdin io.Reader) (string, error) {
	if len(paths) == 0 {
		b, err := io.ReadAll(stdin)
		return string(b), err
	}
	var sb strings.Builder
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return "", err
		}
		sb.Write(b)
		if !strings.HasSuffix(string(b), "\n") {
			sb.WriteByte('\n')
		}
	}
	return sb.String(), nil
}

// runHealth writes the findings to stdout and a per-rule summary to status.
func runHealth(args []string, stdout, status io.Writer) error {
	fs := flag.NewFlagSet("health", flag.ContinueOnError)
	fs.SetOutput(status)
	root := fs.String("root", ".", "repository root holding GLOSSARY.md, GLOSSARY-MAP.md and docs/adr")
	if err := fs.Parse(args); err != nil {
		return err
	}
	model, err := glossary.Load(*root)
	if err != nil {
		return err
	}
	findings := health.Check(model)
	health.Write(stdout, findings)
	fmt.Fprintln(status, health.Summary(findings, len(model.Terms)))
	if len(findings) > 0 {
		return errHealthFindings
	}
	return nil
}
