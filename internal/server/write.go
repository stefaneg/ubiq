package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stefaneg/ubiq/internal/batch"
	"github.com/stefaneg/ubiq/internal/diff"
	"github.com/stefaneg/ubiq/internal/glossary"
	"github.com/stefaneg/ubiq/internal/health"
	"github.com/stefaneg/ubiq/internal/layout"
	"github.com/stefaneg/ubiq/internal/lookup"
	"github.com/stefaneg/ubiq/internal/mcpserver"
	"github.com/stefaneg/ubiq/internal/person"
	"github.com/stefaneg/ubiq/internal/prose"
)

const defineDescription = `Define a new Term in this repository's glossary. Write the definition as plain text: ` +
	`every mention of an existing Term, or its plural, becomes a Reference, and everything else stays as typed. The ` +
	`Term goes at the end of the Cluster you name, a Cluster that does not exist yet is created, and with no Cluster ` +
	`it goes after the last Term. Name the Context when the repository has more than one. The Term lands at once as ` +
	`a commit authored by you on your own Batch, the branch ubiq/<your email> a Maintainer merges, and the next ` +
	`lookup sees it. The answer is the Term as it now reads, the commit, the Batch, and the Findings the Change ` +
	`introduced, which warn and never refuse. Refused when you are a Reader or your email cannot name a Batch, when ` +
	`the Term exists in that Context, even written with other case, spacing or punctuation, when the Context does ` +
	`not exist, or when the name or definition is empty. Look the words up first so the definition reuses existing ` +
	`Terms.`

const reviseDescription = `Revise a Term in this repository's glossary. Look it up first: the definition, as plain ` +
	`text, and the avoid list replace the Term's in full, and existing Term names in the definition become ` +
	`References. Name a Cluster to move the Term to the end of it, creating it when it does not exist; give new_name ` +
	`to rename the Term and rewrite every Reference to it in every glossary. Name the Context when the repository ` +
	`has more than one. The Change lands at once as a commit authored by you on your own Batch, the branch ` +
	`ubiq/<your email> a Maintainer merges. The answer is the Term as it now reads, the commit, the Batch, and the ` +
	`Findings the Change introduced. Refused when you are a Reader or your email cannot name a Batch, when the Term ` +
	`does not exist in that Context or new_name names another that does, even written with other case, spacing or ` +
	`punctuation, when the Context does not exist, or when the name or definition is empty.`

const removeDescription = `Remove a Term from this repository's glossary. Name the Context when the repository has ` +
	`more than one. The Change lands at once as a commit authored by you on your own Batch, the branch ubiq/<your ` +
	`email> a Maintainer merges. The answer is the commit, the Batch, and the Findings the Change introduced, among ` +
	`them each Unresolved Phrase where the Term was referenced, to repair with revise_term next. Refused when you ` +
	`are a Reader or your email cannot name a Batch, when the Term does not exist in that Context, when the Context ` +
	`does not exist, or when the name is empty.`

const recordDescription = `Record an ADR, a decision that is hard to reverse, in this repository's docs/adr. Give a ` +
	`short title and the text as plain paragraphs: what the context was, what was decided, and why. The Server ` +
	`numbers the file after the highest existing ADR, slugs the title, and puts the title above the text as its ` +
	`heading. The ADR lands at once as a commit authored by you on your own Batch, the branch ubiq/<your email> a ` +
	`Maintainer merges, and the next lookup names it beside the Terms it mentions. The answer is the ADR's path and ` +
	`text, the commit, the Batch, and the Findings the Change introduced. Refused when you are a Reader or your ` +
	`email cannot name a Batch, when the title or text is empty, or when an ADR with the same slug exists.`

type defineInput struct {
	Name       string   `json:"name" jsonschema:"the Term's name, as it should be written"`
	Definition string   `json:"definition" jsonschema:"plain text, one or two sentences; existing Term names in it become References"`
	Avoid      []string `json:"avoid,omitempty" jsonschema:"words the Term rules out in favour of itself"`
	Cluster    string   `json:"cluster,omitempty" jsonschema:"the Cluster to put the Term under; an unknown one is created"`
	Context    string   `json:"context,omitempty" jsonschema:"the Context whose Glossary gets the Term; required when the repository has more than one"`
}

type reviseInput struct {
	Name       string   `json:"name" jsonschema:"the Term's name as it is now"`
	NewName    string   `json:"new_name,omitempty" jsonschema:"the Term's new name, to rename it"`
	Definition string   `json:"definition" jsonschema:"the whole new definition, as plain text"`
	Avoid      []string `json:"avoid,omitempty" jsonschema:"the whole new list of words the Term rules out"`
	Cluster    string   `json:"cluster,omitempty" jsonschema:"the Cluster to move the Term to"`
	Context    string   `json:"context,omitempty" jsonschema:"the Term's Context; required when the repository has more than one"`
}

type removeInput struct {
	Name    string `json:"name" jsonschema:"the Term's name"`
	Context string `json:"context,omitempty" jsonschema:"the Term's Context; required when the repository has more than one"`
}

type recordInput struct {
	Title string `json:"title" jsonschema:"the decision's title"`
	Text  string `json:"text" jsonschema:"the ADR's paragraphs, as plain text"`
}

// term is the Term an input names, written as the Agent wrote it.
func (in defineInput) term() layout.Term {
	return layout.Term{Name: in.Name, Definition: in.Definition, Avoid: in.Avoid, Cluster: in.Cluster}
}

func (in reviseInput) term() layout.Term {
	return layout.Term{Name: in.Name, Definition: in.Definition, Avoid: in.Avoid, Cluster: in.Cluster}
}

// addWriteTools adds the four write tools to s and answers their names. They are listed for every Person; a Reader's
// call is refused.
func (o Options) addWriteTools(s *mcp.Server) map[string]bool {
	write := &mcp.ToolAnnotations{DestructiveHint: new(bool), OpenWorldHint: new(bool)}
	destructive := &mcp.ToolAnnotations{OpenWorldHint: new(bool)}
	return map[string]bool{
		addWriteTool(o, s, &mcp.Tool{Name: "define_term", Description: defineDescription, Annotations: write}, o.define):       true,
		addWriteTool(o, s, &mcp.Tool{Name: "revise_term", Description: reviseDescription, Annotations: destructive}, o.revise): true,
		addWriteTool(o, s, &mcp.Tool{Name: "remove_term", Description: removeDescription, Annotations: destructive}, o.remove): true,
		addWriteTool(o, s, &mcp.Tool{Name: "record_adr", Description: recordDescription, Annotations: write}, o.record):        true,
	}
}

// addWriteTool adds tool to s, answering a Writer's call with what run answers and refusing anyone else's, and
// answers the tool's name.
func addWriteTool[In any](o Options, s *mcp.Server, tool *mcp.Tool, run func(author, In) (string, error)) string {
	mcp.AddTool(s, tool, func(_ context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		a, err := o.author(req)
		if err != nil {
			return nil, nil, err
		}
		out, err := run(a, in)
		if err != nil {
			return nil, nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: out}}}, nil, nil
	})
	return tool.Name
}

// author is a Writer making a Change, and the Batch it lands on.
type author struct {
	person.Person
	batch batch.Key
}

// author is the Person calling as the author of a Change, refused unless they have a Batch.
func (o Options) author(req *mcp.CallToolRequest) (author, error) {
	p, err := o.People.Resolve(mcpserver.Header(req))
	if err != nil {
		return author{}, err
	}
	k, err := o.batchOf(p)
	if err != nil {
		return author{}, err
	}
	return author{Person: p, batch: k}, nil
}

// change is what one write tool changes: the new text of each file, by path relative to the root, the commit's
// subject, and what the log line names, a Term or an ADR's path.
type change struct {
	files   map[string]string
	subject string
	named   string
}

// landed is a Change as it landed: its Batch and commit, the Domain Model after it, and the Findings it introduced.
type landed struct {
	batch.Landed
	after      *glossary.Model
	introduced []health.Finding
}

// land lands one Change on a's Batch, the one flow every write tool shares. valid is why the input is refused, before
// the repository is locked or the Batch prepared, or nil. run gets the root of the Batch's view and the Domain Model as
// read there, and answers what to change; an error it answers is refused as a sentence. The Change is refused, and
// nothing lands, when the Domain Model no longer reads after it.
func (o Options) land(a author, tool string, valid error, run func(root string, before *glossary.Model) (change, error),
) (landed, error) {
	if valid != nil {
		return landed{}, errors.New(prose.Sentence(valid.Error()))
	}
	if o.Batches == nil {
		return landed{}, errors.New("This Server has no origin to land Changes in.")
	}
	v, err := o.Batches.View(a.batch)
	if err != nil {
		return landed{}, err
	}
	root := v.Root()
	var l landed
	var c change
	at, err := v.Change(batch.Identity{Name: a.Name, Email: a.Email}, func() (batch.Commit, error) {
		before, err := glossary.Load(root)
		if err != nil {
			return batch.Commit{}, err
		}
		if c, err = run(root, before); err != nil {
			return batch.Commit{}, errors.New(prose.Sentence(err.Error()))
		}
		var paths []string
		for path, text := range c.files {
			file := filepath.Join(root, filepath.FromSlash(path))
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				return batch.Commit{}, err
			}
			if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
				return batch.Commit{}, err
			}
			paths = append(paths, path)
		}
		slices.Sort(paths)
		if l.after, err = glossary.Load(root); err != nil {
			return batch.Commit{}, fmt.Errorf("The Domain Model would no longer read after the Change %q: %s.", c.subject, err)
		}
		l.introduced = health.Introduced(health.Check(before), health.Check(l.after))
		if err := o.withinLimit(v, a.batch, l.after); err != nil {
			return batch.Commit{}, err
		}
		return batch.Commit{Subject: c.subject, Paths: paths}, nil
	})
	if err != nil {
		return landed{}, err
	}
	l.Landed = at
	fmt.Fprintf(o.Log, "Change %s %s by %s: %s on %s\n", tool, c.named, label(a.Person), at.Commit, string(at.Batch))
	return l, nil
}

// withinLimit refuses a Change that would take the Batch k past the Batch Limit, counting the Terms and ADRs its diff
// would hold with after as its Domain Model, from the commit of the Default Branch the view v last took in.
func (o Options) withinLimit(v *batch.View, k batch.Key, after *glossary.Model) error {
	if o.BatchLimit == 0 {
		return nil
	}
	base, err := v.TookIn()
	if err != nil {
		return err
	}
	before, err := glossary.LoadTree(o.Batches.Root(), string(base))
	if err != nil {
		return err
	}
	if d := diff.Between(before, after); d.Terms()+len(d.Recorded) > o.BatchLimit {
		return errors.New(prose.Sentence(fmt.Sprintf("%s would change more than %d Terms and ADRs, this Server's "+
			"Batch Limit, so the Change did not land; the Batch takes Changes again once a Maintainer merges it", k,
			o.BatchLimit)))
	}
	return nil
}

// answer is a write tool's answer: what it did, with the commit and the Batch, then body, the Term or ADR as it now
// reads, when not empty, then the Findings the Change introduced.
func (l landed) answer(did, body string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s in commit %s on %s.\n", did, l.Commit, l.Batch)
	if body != "" {
		b.WriteString("\n" + body)
	}
	if len(l.introduced) == 0 {
		b.WriteString("\nThe Change introduced no Findings.\n")
	} else {
		b.WriteString("\nFindings the Change introduced:\n")
		health.Write(&b, l.introduced)
	}
	return b.String()
}

// lookedUp is the Term of the Context with key named named as lookup writes it, or empty when there is none.
func (l landed) lookedUp(key, named string) string {
	t := l.after.TermNamed(key, named)
	if t == nil {
		return ""
	}
	var b strings.Builder
	lookup.New(l.after).WriteTerm(&b, t.ID)
	return b.String()
}

// contextNamed is the Context named by key or name, regardless of case, or the only Context when named is empty.
func contextNamed(model *glossary.Model, named string) (glossary.Context, error) {
	named = strings.TrimSpace(named)
	var names []string
	for _, c := range model.Contexts {
		if named != "" && (strings.EqualFold(c.Name, named) || strings.EqualFold(c.Key, named)) {
			return c, nil
		}
		names = append(names, c.Name)
	}
	if named == "" {
		if len(model.Contexts) == 1 {
			return model.Contexts[0], nil
		}
		return glossary.Context{}, fmt.Errorf("name the Context, since this repository has %s", prose.List(names))
	}
	return glossary.Context{}, fmt.Errorf("no Context %s; this repository has %s", named, prose.List(names))
}

// called is how a refusal names a Person.
func called(p person.Person) string {
	if p.Name != "" {
		return p.Name
	}
	if p.Email != "" {
		return p.Email
	}
	return "This Person"
}

// read is the text of the file at path relative to root.
func read(root, path string) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
	return string(b), err
}
