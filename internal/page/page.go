// Package page renders the glossary model as one self-contained HTML page.
package page

import (
	_ "embed"
	"encoding/json"
	"strings"

	"github.com/stefaneg/ubiq/internal/diff"
	"github.com/stefaneg/ubiq/internal/glossary"
	"github.com/stefaneg/ubiq/internal/health"
	"github.com/stefaneg/ubiq/internal/person"
)

//go:embed page.html
var template string

// shown is how the page shows the Person it is served to: by name, or by email without one, role, and their Batch.
type shown struct {
	Name  string      `json:"name"`
	Role  person.Role `json:"role"`
	Batch *Batch      `json:"batch,omitempty"`
}

// Batch is what the page shows of the Batch of the Writer it is served to, who has one: its name, whether the page
// reads the Default Branch alone rather than the Writer's own View, which the page's toggle switches, the hover text
// of the badge's yellow dot while the Batch conflicts, and the Batch's diff, which the badge opens. The Server words
// every sentence the diff shows, as the batch tool does, so the page and the tool say the same.
type Batch struct {
	Name       string     `json:"name"`
	OnDefault  bool       `json:"onDefault"`
	Conflict   string     `json:"conflict,omitempty"`   // empty unless the Batch conflicts with the Default Branch
	Compared   string     `json:"compared"`             // what the diff compares
	Diff       *diff.Diff `json:"diff"`                 // nil when it could not be read
	Note       string     `json:"note,omitempty"`       // in place of the diff: it could not be read, or is empty
	NoFindings string     `json:"noFindings,omitempty"` // shown in place of the diff's Findings when it has none
}

// Render embeds the model and its health findings as JSON in the page template.
func Render(model *glossary.Model) (string, error) { return render(model, nil) }

// RenderFor is Render with the name and role of p, the Person the page is served to, at the top of the page, and
// the toggle between their own View and the Default Branch when b, their Batch, is not nil.
func RenderFor(model *glossary.Model, p person.Person, b *Batch) (string, error) {
	name := p.Name
	if name == "" {
		name = p.Email
	}
	return render(model, &shown{Name: name, Role: p.Role, Batch: b})
}

func render(model *glossary.Model, p *shown) (string, error) {
	data, err := json.Marshal(struct {
		*glossary.Model
		Health []health.Finding `json:"health"`
		Person *shown           `json:"person,omitempty"`
	}{model, health.Check(model), p})
	if err != nil {
		return "", err
	}
	// keep </script> out of the embedded JSON
	js := strings.ReplaceAll(string(data), "</", `<\/`)
	return strings.Replace(template, "/*__DATA__*/null", js, 1), nil
}
