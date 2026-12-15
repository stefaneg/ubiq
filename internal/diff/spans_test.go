package diff

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// words is n distinct words, each starting with prefix.
func words(prefix string, n int) string {
	w := make([]string, n)
	for i := range w {
		w[i] = fmt.Sprintf("%s%d", prefix, i)
	}
	return strings.Join(w, " ")
}

// reads is the definition the Spans not op read.
func reads(spans []Span, op Op) string {
	var b strings.Builder
	for _, s := range spans {
		if s.Op != op {
			b.WriteString(s.Text)
		}
	}
	return b.String()
}

func TestOneWordChangedInALongDefinitionIsMarkedAloneWithoutComparingEveryPairOfWords(t *testing.T) {
	head, tail := words("head", 2500), words("tail", 2500)
	before, after := head+" mutable "+tail, head+" fixed "+tail

	var spans []Span
	allocated := allocatedBy(func() { spans = Spans(before, after) })

	assert.Equal(t, []Span{
		{Text: head + " "},
		{Text: "mutable", Op: Deleted},
		{Text: "fixed", Op: Inserted},
		{Text: " " + tail},
	}, spans)
	assert.Less(t, allocated, uint64(64<<20), "bytes allocated")
}

func TestTwoLongDefinitionsWithNoWordInCommonReadAsOneDeletedAndOneInsertedInBoundedMemory(t *testing.T) {
	before, after := words("old", 5000), words("new", 5000)

	var spans []Span
	allocated := allocatedBy(func() { spans = Spans(before, after) })

	assert.Equal(t, before, reads(spans, Inserted), "the Spans not Inserted read the definition before")
	assert.Equal(t, after, reads(spans, Deleted), "the Spans not Deleted read the definition after")
	assert.Less(t, allocated, uint64(64<<20), "bytes allocated")
}

// allocatedBy is how many bytes f allocates.
func allocatedBy(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}
