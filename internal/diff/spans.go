package diff

import (
	"regexp"
	"strings"
)

// Op is what a Span of a revised definition is: kept, or only before or only after the revision.
type Op string

const (
	Kept    Op = ""
	Removed Op = "removed" // only before
	Added   Op = "added"   // only after
)

// Span is a run of words of a definition, kept, removed or added by a revision. The Spans not Added read the
// definition before; those not Removed read it after.
type Span struct {
	Text string `json:"text"`
	Op   Op     `json:"op,omitempty"`
}

// token is a word or a punctuation mark with the whitespace before it.
var token = regexp.MustCompile(`\s*([\pL\pN_]+|[^\pL\pN_\s])|\s+$`)

// Spans is how after rewords before, word by word: the longest run of words both share kept, the rest removed and
// added.
func Spans(before, after string) []Span {
	b, a := token.FindAllString(before, -1), token.FindAllString(after, -1)
	// common[i][j] is how many tokens b[i:] and a[j:] share, in order
	common := make([][]int, len(b)+1)
	for i := range common {
		common[i] = make([]int, len(a)+1)
	}
	for i := len(b) - 1; i >= 0; i-- {
		for j := len(a) - 1; j >= 0; j-- {
			if b[i] == a[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}
	var out []Span
	add := func(text string, op Op) {
		if n := len(out); n > 0 && out[n-1].Op == op {
			out[n-1].Text += text
			return
		}
		out = append(out, Span{Text: text, Op: op})
	}
	i, j := 0, 0
	for i < len(b) || j < len(a) {
		switch {
		case i < len(b) && j < len(a) && b[i] == a[j]:
			add(b[i], Kept)
			i, j = i+1, j+1
		case j == len(a) || i < len(b) && common[i+1][j] >= common[i][j+1]:
			add(b[i], Removed)
			i++
		default:
			add(a[j], Added)
			j++
		}
	}
	return tidy(out)
}

// tidy keeps the whitespace a change's removed and added words both start with in the Span kept before it, and puts
// a change's removed words before its added ones.
func tidy(spans []Span) []Span {
	var out []Span
	for k := 0; k < len(spans); {
		if spans[k].Op == Kept {
			if n := len(out); n > 0 && out[n-1].Op == Kept {
				out[n-1].Text += spans[k].Text
			} else {
				out = append(out, spans[k])
			}
			k++
			continue
		}
		var removed, added Span
		removed.Op, added.Op = Removed, Added
		for ; k < len(spans) && spans[k].Op != Kept; k++ {
			if spans[k].Op == Removed {
				removed.Text += spans[k].Text
			} else {
				added.Text += spans[k].Text
			}
		}
		change := []*Span{&removed, &added}
		if removed.Text == "" || added.Text == "" {
			change = []*Span{&removed}
			if removed.Text == "" {
				change = []*Span{&added}
			}
		}
		if n := len(out); n > 0 && len(change) == 2 {
			if ws := shared(leading(removed.Text), leading(added.Text)); ws != "" {
				out[n-1].Text += ws
				removed.Text, added.Text = removed.Text[len(ws):], added.Text[len(ws):]
			}
		}
		for _, s := range change {
			if s.Text != "" {
				out = append(out, *s)
			}
		}
	}
	return out
}

// leading is the whitespace s starts with.
func leading(s string) string { return s[:len(s)-len(strings.TrimLeft(s, " \t\n"))] }

// shared is the longest prefix x and y share.
func shared(x, y string) string {
	n := 0
	for n < len(x) && n < len(y) && x[n] == y[n] {
		n++
	}
	return x[:n]
}
