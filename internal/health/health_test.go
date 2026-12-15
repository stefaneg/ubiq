package health

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stefaneg/ubiq/internal/glossary"
	"github.com/stefaneg/ubiq/internal/glossarytest"
)

func TestSentencesIgnoresAbbreviationsAndTrailingSpace(t *testing.T) {
	assert.Equal(t, 1, sentences("One sentence."))
	assert.Equal(t, 2, sentences("One. Two"))
	assert.Equal(t, 3, sentences("A mutable label. Second sentence. Third sentence."))
	assert.Equal(t, 1, sentences("Names, e.g. a tag, are mutable."))
	assert.Equal(t, 2, sentences("Is it? It is! "))
	assert.Equal(t, 1, sentences("Reads v1.2.3 as a tag."))
}

func TestCheckAppliesThePageRulesAndSortsByFileAndLine(t *testing.T) {
	findings := Check(glossarytest.Load(t))
	assert.Equal(t, []Finding{
		{Path: "GLOSSARY-MAP.md", Rule: "unresolved", Name: "Spectre", Note: "Workspace: Cross-context vocabulary › Deliberate mirrors › Run"},
		{Path: "GLOSSARY.md", Rule: "unresolved", Name: "Ghost", Note: "Common: Relationships"},
		{Path: "GLOSSARY.md", Rule: "unresolved", Name: "Label", Note: "Common: Repository"},
		{Path: "GLOSSARY.md", Rule: "unresolved", Name: "Phantom", Note: "Common: Flagged ambiguities"},
		{Path: "GLOSSARY.md", Line: 15, Rule: "long", Name: "Tag", Note: "3 sentences", Term: "common/tag"},
		{Path: "GLOSSARY.md", Line: 25, Rule: "unmapped", Name: "Run", Note: "also in Workspace", Term: "common/run"},
		{Path: "internal/workspace/GLOSSARY.md", Line: 17, Rule: "unmapped", Name: "Run", Note: "also in Common", Term: "workspace/run"},
	}, findings, "file-level findings first, then by line; a definition names Repository and a context relationship names Image Ref")
}

func TestCheckReportsAnOrphanThatOnlyAnADRMentions(t *testing.T) {
	model := glossarytest.Load(t)
	for id := range model.Terms {
		model.Terms[id].Refs = nil
	}
	model.Statements = nil
	var orphans []string
	for _, f := range Check(model) {
		if f.Rule == "orphan" {
			orphans = append(orphans, f.Name)
		}
	}
	assert.Contains(t, orphans, "Workspace", "the ADR names Workspace; ADR mentions do not count")
	assert.Len(t, orphans, len(model.Terms))
}

func TestCheckIsSilentWhenClean(t *testing.T) {
	var out bytes.Buffer
	findings := Check(&glossary.Model{Terms: map[string]*glossary.Term{
		"common/run":  {ID: "common/run", Name: "Run", Definition: "One invocation.", Refs: []string{"common/step"}},
		"common/step": {ID: "common/step", Name: "Step", Definition: "One part of a run.", Refs: []string{"common/run"}},
	}})
	assert.Empty(t, findings)
	Write(&out, findings)
	assert.Empty(t, out.String())
	assert.Equal(t, "0 findings over 2 terms: 0 long, 0 orphan, 0 unmapped, 0 unresolved", Summary(findings, 2))
}

func TestCheckNamesContextsByTheirHeading(t *testing.T) {
	root := t.TempDir()
	glossarytest.WriteTree(t, root, map[string]string{
		"GLOSSARY.md": "# Course Video Manager\n\n## Language\n\n**Clip**:\nA cut of a **Take**.\n",
	})
	model, err := glossary.Load(root)
	require.NoError(t, err)
	findings := Check(model)
	require.Len(t, findings, 2)
	assert.Equal(t, "Course Video Manager: Clip", findings[0].Note)
}

func TestCheckReportsANameTwoContextsDefineThatNoRelationshipBetweenThemMentions(t *testing.T) {
	unmapped := func(relationships string) []Finding {
		root := t.TempDir()
		glossarytest.WriteTree(t, root, map[string]string{
			"GLOSSARY-MAP.md": "# Map\n\n## Contexts\n\n- [Ordering](o/GLOSSARY.md)\n- [Billing](b/GLOSSARY.md)\n- [Shipping](s/GLOSSARY.md)\n\n## Relationships\n\n" + relationships,
			"o/GLOSSARY.md":   "# Ordering\n\n## Language\n\n**Customer**:\nA buyer.\n",
			"b/GLOSSARY.md":   "# Billing\n\n## Language\n\n**Customer**:\nA payer.\n",
			"s/GLOSSARY.md":   "# Shipping\n\n## Language\n\n**Parcel**:\nA box for a Customer.\n",
		})
		model, err := glossary.Load(root)
		require.NoError(t, err)
		var out []Finding
		for _, f := range Check(model) {
			if f.Rule == "unmapped" {
				out = append(out, f)
			}
		}
		return out
	}
	assert.Len(t, unmapped("- **Ordering → Billing**: orders become invoices.\n"), 2, "the relationship does not mention Customer")
	assert.Len(t, unmapped("- **Shipping → Billing**: a Customer pays for a parcel.\n"), 2, "the relationship is not between Ordering and Billing")
	assert.Empty(t, unmapped("- **Ordering → Billing**: the Ordering Customer becomes the Billing Customer.\n"))
	assert.Empty(t, unmapped("\n## Cross-context vocabulary\n\n#### Customer\n\n- Ordering: a buyer.\n- Billing: a payer.\n"),
		"the Statements under one heading together mention the name and name both Contexts")
	assert.Len(t, unmapped("\n#### Customer\n\n- Ordering: a buyer.\n\n#### Invoice\n\n- Billing: a Customer pays.\n"), 2,
		"each heading names only one of the Contexts")
}

func TestCheckCountsAnyMentionInAStatementAsAReference(t *testing.T) {
	root := t.TempDir()
	glossarytest.WriteTree(t, root, map[string]string{
		"GLOSSARY.md": "# Ordering\n\n## Language\n\n**Order**:\nA request.\n\n**Customer**:\nA buyer.\n\n## Notes\n\n- Each **Order** is final.\n",
	})
	model, err := glossary.Load(root)
	require.NoError(t, err)
	assert.Equal(t, []Finding{
		{Path: "GLOSSARY.md", Line: 8, Rule: "orphan", Name: "Customer", Note: "no references in or out", Term: "ordering/customer"},
	}, Check(model), "a Statement that mentions Order alone still refers to it")
}

func TestCheckReportsARelationshipLabelNamingNoContext(t *testing.T) {
	root := t.TempDir()
	glossarytest.WriteTree(t, root, map[string]string{
		"GLOSSARY-MAP.md": "# Map\n\n## Contexts\n\n- [Ordering](o/GLOSSARY.md)\n\n## Relationships\n\n- **Integrations → Ordering**: adapters use the Ordering language.\n",
		"o/GLOSSARY.md":   "# Ordering\n\n## Language\n\n**Order**:\nA request.\n",
	})
	model, err := glossary.Load(root)
	require.NoError(t, err)
	assert.Contains(t, Check(model), Finding{Path: "GLOSSARY-MAP.md", Rule: "unresolved", Name: "Integrations", Note: "Relationships"})
}

func TestIntroducedTellsTermsOfTheSameNameInTwoContextsApart(t *testing.T) {
	before := []Finding{
		{Path: "GLOSSARY.md", Line: 5, Rule: "long", Name: "Order", Note: "3 sentences", Term: "shop/order"},
	}
	after := []Finding{
		{Path: "GLOSSARY.md", Line: 7, Rule: "long", Name: "Order", Note: "3 sentences", Term: "shop/order"},
		{Path: "billing/GLOSSARY.md", Line: 3, Rule: "long", Name: "Order", Note: "3 sentences", Term: "billing/order"},
	}
	assert.Equal(t, after[1:], Introduced(before, after))
}

func TestIntroducedTellsUnresolvedPhrasesApartByFileAndWhere(t *testing.T) {
	before := []Finding{
		{Path: "GLOSSARY.md", Rule: "unresolved", Name: "Ghost", Note: "Shop: Relationships"},
	}
	after := []Finding{
		{Path: "GLOSSARY.md", Rule: "unresolved", Name: "Ghost", Note: "Shop: Relationships"},
		{Path: "GLOSSARY.md", Rule: "unresolved", Name: "Ghost", Note: "Shop: Language › Order"},
		{Path: "billing/GLOSSARY.md", Rule: "unresolved", Name: "Ghost", Note: "Shop: Relationships"},
	}
	assert.Equal(t, after[1:], Introduced(before, after))
}
