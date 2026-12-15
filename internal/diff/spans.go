package diff

import (
	"regexp"
	"strings"
)

// Op is what a Span of a revised definition is: kept, or only in the definition before or only in the one after.
type Op string

const (
	Kept     Op = ""
	Deleted  Op = "deleted"  // only before
	Inserted Op = "inserted" // only after
)

// Span is a run of words of a definition, kept, deleted or inserted when the Term was revised. The Spans not Inserted
// read the definition before; those not Deleted read it after.
type Span struct {
	Text string `json:"text"`
	Op   Op     `json:"op,omitempty"`
}

// token is a word or a punctuation mark with the whitespace before it.
var token = regexp.MustCompile(`\s*([\pL\pN_]+|[^\pL\pN_\s])|\s+$`)

// mostCompared is the most pairs of words Spans compares for the longest run two definitions share, which bounds
// the memory it takes: past it, the words between those the definitions start and end with alike read as deleted and
// inserted whole.
const mostCompared = 1 << 20

// Spans is how after rewords before, word by word: the longest run of words both share kept, the rest deleted and
// inserted.
func Spans(before, after string) []Span {
	b, a := token.FindAllString(before, -1), token.FindAllString(after, -1)
	var out []Span
	add := func(text string, op Op) {
		if text == "" {
			return
		}
		if n := len(out); n > 0 && out[n-1].Op == op {
			out[n-1].Text += text
			return
		}
		out = append(out, Span{Text: text, Op: op})
	}
	start := 0
	for start < len(b) && start < len(a) && b[start] == a[start] {
		start++
	}
	end := 0
	for end < len(b)-start && end < len(a)-start && b[len(b)-1-end] == a[len(a)-1-end] {
		end++
	}
	add(strings.Join(b[:start], ""), Kept)
	b, a, tail := b[start:len(b)-end], a[start:len(a)-end], b[len(b)-end:]
	if len(b)*len(a) > mostCompared {
		add(strings.Join(b, ""), Deleted)
		add(strings.Join(a, ""), Inserted)
	} else {
		reword(b, a, add)
	}
	add(strings.Join(tail, ""), Kept)
	return tidy(out)
}

// reword adds how the words a reword the words b, the longest run of words both share kept.
func reword(b, a []string, add func(string, Op)) {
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
	i, j := 0, 0
	for i < len(b) || j < len(a) {
		switch {
		case i < len(b) && j < len(a) && b[i] == a[j]:
			add(b[i], Kept)
			i, j = i+1, j+1
		case j == len(a) || i < len(b) && common[i+1][j] >= common[i][j+1]:
			add(b[i], Deleted)
			i++
		default:
			add(a[j], Inserted)
			j++
		}
	}
}

// tidy keeps the whitespace a rewording's deleted and inserted words both start with in the Span kept before it, and
// puts a rewording's deleted words before its inserted ones.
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
		var deleted, inserted Span
		deleted.Op, inserted.Op = Deleted, Inserted
		for ; k < len(spans) && spans[k].Op != Kept; k++ {
			if spans[k].Op == Deleted {
				deleted.Text += spans[k].Text
			} else {
				inserted.Text += spans[k].Text
			}
		}
		rewording := []*Span{&deleted, &inserted}
		if deleted.Text == "" || inserted.Text == "" {
			rewording = []*Span{&deleted}
			if deleted.Text == "" {
				rewording = []*Span{&inserted}
			}
		}
		if n := len(out); n > 0 && len(rewording) == 2 {
			if ws := shared(leading(deleted.Text), leading(inserted.Text)); ws != "" {
				out[n-1].Text += ws
				deleted.Text, inserted.Text = deleted.Text[len(ws):], inserted.Text[len(ws):]
			}
		}
		for _, s := range rewording {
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
