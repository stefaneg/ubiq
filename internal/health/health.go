package health

import (
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"github.com/stefaneg/ubiq/internal/glossary"
)

// Finding is one glossary entry or phrase that breaks a health rule.
type Finding struct {
	Path string `json:"path"` // glossary file
	Line int    `json:"line"` // term line; 0 for an unresolved phrase
	Rule string `json:"rule"` // long | orphan | unmapped | unresolved
	Name string `json:"name"` // term name or bold phrase
	Note string `json:"note"`
	Term string `json:"term,omitempty"` // term id; empty for an unresolved phrase
}

// Check applies the page's health rules to the model and returns the findings sorted by file, line and rule.
//
//	long       definition longer than two sentences
//	orphan     no other term's definition and no statement mentions the term (ADRs do not count)
//	unmapped   a term name defined in two contexts that the statements under no one heading both mention and
//	           name those contexts in
//	unresolved a bold phrase with no entry, or a part of a context label naming no context
func Check(model *glossary.Model) []Finding {
	paths := map[string]string{}
	for _, c := range model.Contexts {
		paths[c.Key] = c.Path
	}
	inbound := map[string]int{}
	byName := map[string][]string{}
	for _, s := range model.Statements {
		for _, id := range s.TermIDs {
			inbound[id]++
		}
	}
	sections := sections(model.Statements)
	for id, t := range model.Terms {
		for _, r := range t.Refs {
			inbound[r]++
		}
		key := strings.ToLower(t.Name)
		byName[key] = append(byName[key], id)
	}
	var out []Finding
	add := func(t *glossary.Term, rule, note string) {
		out = append(out, Finding{Path: paths[t.Context], Line: t.Line, Rule: rule, Name: t.Name, Note: note, Term: t.ID})
	}
	for id, t := range model.Terms {
		if n := sentences(glossary.PlainText(t.Definition)); n > 2 {
			add(t, "long", fmt.Sprintf("%d sentences", n))
		}
		if inbound[id] == 0 {
			note := "no references in or out"
			if len(t.Refs) > 0 {
				note = fmt.Sprintf("refers to %d, referenced by none", len(t.Refs))
			}
			add(t, "orphan", note)
		}
		var unmapped []string
		for _, other := range byName[strings.ToLower(t.Name)] {
			if other != id && !related(sections, t.Context, model.Terms[other].Context, byName[strings.ToLower(t.Name)]) {
				unmapped = append(unmapped, model.ContextName(model.Terms[other].Context))
			}
		}
		if len(unmapped) > 0 {
			sort.Strings(unmapped)
			add(t, "unmapped", "also in "+strings.Join(unmapped, ", "))
		}
	}
	for _, u := range model.Unresolved {
		note := u.Where
		if u.Context != "" {
			note = model.ContextName(u.Context) + ": " + note
		}
		out = append(out, Finding{Path: u.Path, Rule: "unresolved", Name: u.Phrase, Note: note})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.Rule != b.Rule {
			return a.Rule < b.Rule
		}
		return a.Name < b.Name
	})
	return out
}

// section is what the Statements directly under one heading mention and name, together.
type section struct {
	terms, contexts []string
}

// sections joins the Statements that share a file and a label.
func sections(statements []glossary.Statement) []*section {
	byKey := map[[2]string]*section{}
	var out []*section
	for _, s := range statements {
		k := [2]string{s.Path, s.Label}
		sec, ok := byKey[k]
		if !ok {
			sec = &section{}
			byKey[k] = sec
			out = append(out, sec)
		}
		sec.terms = append(sec.terms, s.TermIDs...)
		sec.contexts = append(sec.contexts, s.Contexts...)
	}
	return out
}

// related reports whether the Statements under one heading name both contexts and mention one of the terms ids.
func related(sections []*section, a, b string, ids []string) bool {
	for _, sec := range sections {
		if !slices.Contains(sec.contexts, a) || !slices.Contains(sec.contexts, b) {
			continue
		}
		for _, id := range ids {
			if slices.Contains(sec.terms, id) {
				return true
			}
		}
	}
	return false
}

// sentences counts sentence ends: ".", "!" or "?" followed by whitespace or the end of the text, except inside an
// abbreviation such as "e.g." where a letter, a dot and a lowercase letter precede the terminator.
func sentences(s string) int {
	n := 0
	seen := false // text since the last terminator
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '.' || c == '!' || c == '?' {
			atEnd := i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\n' || s[i+1] == '\t'
			abbrev := i >= 3 && isLetter(s[i-3]) && s[i-2] == '.' && s[i-1] >= 'a' && s[i-1] <= 'z'
			if atEnd && !abbrev {
				if seen {
					n++
				}
				seen = false
				continue
			}
		}
		if !isSpace(c) {
			seen = true
		}
	}
	if seen {
		n++
	}
	return n
}

func isLetter(c byte) bool { return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' }
func isSpace(c byte) bool  { return c == ' ' || c == '\n' || c == '\t' || c == '\r' }

// Write prints one finding per line as "path:line: rule: name: note"; the line number is omitted when the
// finding has none.
func Write(w io.Writer, findings []Finding) {
	for _, f := range findings {
		if f.Line > 0 {
			fmt.Fprintf(w, "%s:%d: %s: %s: %s\n", f.Path, f.Line, f.Rule, f.Name, f.Note)
		} else {
			fmt.Fprintf(w, "%s: %s: %s: %s\n", f.Path, f.Rule, f.Name, f.Note)
		}
	}
}

// Introduced is the Findings in after that before did not have. Lines move, so a Term's Finding is matched by rule
// and Term id, and an Unresolved Phrase by phrase, file and where it is.
func Introduced(before, after []Finding) []Finding {
	seen := map[string]bool{}
	for _, f := range before {
		seen[findingKey(f)] = true
	}
	var out []Finding
	for _, f := range after {
		if !seen[findingKey(f)] {
			out = append(out, f)
		}
	}
	return out
}

// findingKey is what tells f apart from the Findings of other Terms and phrases, whatever line it is on.
func findingKey(f Finding) string {
	if f.Term != "" {
		return f.Rule + "|" + f.Term
	}
	return f.Rule + "|" + f.Path + "|" + f.Note + "|" + f.Name
}

// Summary counts findings per rule in the page's rule order.
func Summary(findings []Finding, terms int) string {
	counts := map[string]int{}
	for _, f := range findings {
		counts[f.Rule]++
	}
	parts := make([]string, 0, 4)
	for _, r := range []string{"long", "orphan", "unmapped", "unresolved"} {
		parts = append(parts, fmt.Sprintf("%d %s", counts[r], r))
	}
	return fmt.Sprintf("%d findings over %d terms: %s", len(findings), terms, strings.Join(parts, ", "))
}
