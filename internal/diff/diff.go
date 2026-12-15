// Package diff is the difference between two Domain Models, as a Batch's diff gives it: the Terms defined, revised
// and removed, the ADRs recorded, the Statements changed, and the Findings introduced. It compares the Domain Model,
// never the text of its files, so a line that moves is no change and a Term renamed is one removed and one defined.
package diff

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/stefaneg/ubiq/internal/glossary"
	"github.com/stefaneg/ubiq/internal/health"
)

const (
	// Unchanged is what a Batch's Diff that is Empty is told as.
	Unchanged = "It changes nothing in the Domain Model."
	// NoFindings is what a Batch's Diff with no Findings tells of them.
	NoFindings = "The Batch introduces no Findings."
)

// Diff is what after changes in before. Each list is sorted for reading: Terms by Context and name, ADRs by path,
// Statements as after has them, then those removed.
type Diff struct {
	Defined    []Term           `json:"defined"`
	Revised    []Term           `json:"revised"`
	Removed    []Term           `json:"removed"`
	Recorded   []glossary.ADR   `json:"recorded"`
	Statements []Statement      `json:"statements"`
	Findings   []health.Finding `json:"findings"` // the Findings after has that before does not
}

// Term is one Term as before and after have it: Before is nil for a Term defined, After nil for one removed. Spans
// are how a revised Term's definition reads before and after, word by word.
type Term struct {
	Context string         `json:"context"` // the Context's name
	Before  *glossary.Term `json:"before,omitempty"`
	After   *glossary.Term `json:"after,omitempty"`
	Spans   []Span         `json:"spans,omitempty"`
}

// Name is the Term's name, as after has it when it has it.
func (t Term) Name() string {
	if t.After != nil {
		return t.After.Name
	}
	return t.Before.Name
}

// Statement is one Statement as before and after have it, under the same heading of the same file: Before is nil for
// a Statement added, After nil for one removed.
type Statement struct {
	Before *glossary.Statement `json:"before,omitempty"`
	After  *glossary.Statement `json:"after,omitempty"`
}

// Between is the Diff from before to after.
func Between(before, after *glossary.Model) Diff {
	d := Diff{Findings: health.Introduced(health.Check(before), health.Check(after))}
	for id, a := range after.Terms {
		b, ok := before.Terms[id]
		switch {
		case !ok:
			d.Defined = append(d.Defined, Term{Context: after.ContextName(a.Context), After: a})
		case revised(b, a):
			d.Revised = append(d.Revised, Term{Context: after.ContextName(a.Context), Before: b, After: a,
				Spans: Spans(glossary.PlainText(b.Definition), glossary.PlainText(a.Definition))})
		}
	}
	for id, b := range before.Terms {
		if _, ok := after.Terms[id]; !ok {
			d.Removed = append(d.Removed, Term{Context: before.ContextName(b.Context), Before: b})
		}
	}
	for _, terms := range [][]Term{d.Defined, d.Revised, d.Removed} {
		slices.SortFunc(terms, func(x, y Term) int {
			return cmp.Or(cmp.Compare(x.Context, y.Context), cmp.Compare(x.Name(), y.Name()))
		})
	}
	d.Recorded = recorded(before, after)
	slices.SortFunc(d.Recorded, func(x, y glossary.ADR) int { return cmp.Compare(x.Path, y.Path) })
	d.Statements = statements(before.Statements, after.Statements)
	return d
}

// Empty tells whether d changes nothing in the Domain Model.
func (d Diff) Empty() bool {
	return len(d.Defined)+len(d.Revised)+len(d.Removed)+len(d.Recorded)+len(d.Statements)+len(d.Findings) == 0
}

// Terms is how many Terms d defines, revises or removes.
func (d Diff) Terms() int { return len(d.Defined) + len(d.Revised) + len(d.Removed) }

// Counted is how many Terms and ADRs the Diff from before to after changes, what a Batch Limit holds a Batch to,
// counted without reading how each revised Term's definition is reworded or what Findings and Statements change.
func Counted(before, after *glossary.Model) int {
	n := len(recorded(before, after))
	for id, a := range after.Terms {
		if b, ok := before.Terms[id]; !ok || revised(b, a) {
			n++
		}
	}
	for id := range before.Terms {
		if _, ok := after.Terms[id]; !ok {
			n++
		}
	}
	return n
}

// recorded is the ADRs after has that before does not.
func recorded(before, after *glossary.Model) []glossary.ADR {
	had := map[string]bool{}
	for _, a := range before.ADRs {
		had[a.Path] = true
	}
	var out []glossary.ADR
	for _, a := range after.ADRs {
		if !had[a.Path] {
			out = append(out, a)
		}
	}
	return out
}

// revised tells whether the Term a reads otherwise than b: its definition, Avoided Words or Cluster.
func revised(b, a *glossary.Term) bool {
	return glossary.PlainText(b.Definition) != glossary.PlainText(a.Definition) || b.Avoid != a.Avoid ||
		b.Cluster != a.Cluster || b.Name != a.Name
}

// statements is the Statements after changes in before. A Statement is the same when its file, heading and text
// are; one removed and one added under the same heading of the same file are one Statement changed.
func statements(before, after []glossary.Statement) []Statement {
	key := func(s glossary.Statement) string {
		return s.Path + "\x00" + s.Label + "\x00" + glossary.PlainText(s.HTML)
	}
	place := func(s glossary.Statement) string { return s.Path + "\x00" + s.Label }
	kept := map[string]int{}
	for _, s := range before {
		kept[key(s)]++
	}
	var added []glossary.Statement
	for _, s := range after {
		if kept[key(s)] > 0 {
			kept[key(s)]--
			continue
		}
		added = append(added, s)
	}
	gone := map[string][]*glossary.Statement{}
	var removed []*glossary.Statement
	for _, s := range before {
		if kept[key(s)] > 0 {
			kept[key(s)]--
			gone[place(s)] = append(gone[place(s)], &s)
			removed = append(removed, &s)
		}
	}
	var out []Statement
	paired := map[*glossary.Statement]bool{}
	for _, s := range added {
		c := Statement{After: &s}
		if g := gone[place(s)]; len(g) > 0 {
			c.Before, gone[place(s)] = g[0], g[1:]
			paired[c.Before] = true
		}
		out = append(out, c)
	}
	for _, s := range removed {
		if !paired[s] {
			out = append(out, Statement{Before: s})
		}
	}
	return out
}

// Write writes d as text, under one heading per kind of change it holds, and the Findings it introduces.
func Write(w io.Writer, d Diff) {
	heading := func(title string, n int) {
		if n > 0 {
			fmt.Fprintf(w, "\n%s:\n", title)
		}
	}
	heading("Terms defined", len(d.Defined))
	for _, t := range d.Defined {
		fmt.Fprintf(w, "- %s (%s): %s\n", t.After.Name, t.Context, glossary.PlainText(t.After.Definition))
		writeSet(w, "avoid", t.After.Avoid)
	}
	heading("Terms revised", len(d.Revised))
	for _, t := range d.Revised {
		fmt.Fprintf(w, "- %s (%s)\n", t.After.Name, t.Context)
		if t.Before.Name != t.After.Name {
			fmt.Fprintf(w, "  name before: %s\n", t.Before.Name)
		}
		fmt.Fprintf(w, "  definition before: %s\n  definition after: %s\n", glossary.PlainText(t.Before.Definition),
			glossary.PlainText(t.After.Definition))
		fmt.Fprintf(w, "  avoid before: %s\n  avoid after: %s\n", orNone(t.Before.Avoid), orNone(t.After.Avoid))
		if t.Before.Cluster != t.After.Cluster {
			fmt.Fprintf(w, "  cluster before: %s\n  cluster after: %s\n", orNone(t.Before.Cluster),
				orNone(t.After.Cluster))
		}
	}
	heading("Terms removed", len(d.Removed))
	for _, t := range d.Removed {
		fmt.Fprintf(w, "- %s (%s): %s\n", t.Before.Name, t.Context, glossary.PlainText(t.Before.Definition))
	}
	heading("ADRs recorded", len(d.Recorded))
	for _, a := range d.Recorded {
		fmt.Fprintf(w, "- %s (%s)\n", a.Title, a.Path)
	}
	heading("Statements changed", len(d.Statements))
	for _, s := range d.Statements {
		at := s.After
		if at == nil {
			at = s.Before
		}
		fmt.Fprintf(w, "- %s, %s\n", at.Path, at.Label)
		if s.Before != nil {
			fmt.Fprintf(w, "  before: %s\n", glossary.PlainText(s.Before.HTML))
		}
		if s.After != nil {
			fmt.Fprintf(w, "  after: %s\n", glossary.PlainText(s.After.HTML))
		}
	}
	if len(d.Findings) == 0 {
		fmt.Fprintf(w, "\n%s\n", NoFindings)
		return
	}
	fmt.Fprintf(w, "\nFindings the Batch introduces:\n")
	health.Write(w, d.Findings)
}

// writeSet writes a line of a Term's, label and value, when value is not empty.
func writeSet(w io.Writer, label, value string) {
	if value = strings.TrimSpace(value); value != "" {
		fmt.Fprintf(w, "  %s: %s\n", label, value)
	}
}

// orNone is s, or "none" when it is empty.
func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
