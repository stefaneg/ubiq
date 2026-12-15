package glossary

import (
	"errors"
	"fmt"
	"io/fs"
)

const (
	// MapFile is the Context Map's path relative to the root.
	MapFile      = "GLOSSARY-MAP.md"
	glossaryFile = "GLOSSARY.md"
	// ADRDir is where the ADRs are, relative to the root or to a Context's Glossary.
	ADRDir = "docs/adr"
)

// Load parses the glossaries, the context map and the ADRs found under root, laid out as the domain-modeling
// skill describes. With a GLOSSARY-MAP.md, the contexts are the glossaries its Contexts section links; without one,
// the root GLOSSARY.md is the only context.
func Load(root string) (*Model, error) {
	return load(dirSource(root))
}

// LoadTree is Load on a tree in the git repository at repo, read without a checkout. rev is any tree-ish git
// knows there: a commit or tree object id, a branch, a ref such as origin/main, or "<rev>^{tree}".
func LoadTree(repo, rev string) (*Model, error) {
	src, err := newGitTree(repo, rev)
	if err != nil {
		return nil, err
	}
	return load(src)
}

func load(src source) (*Model, error) {
	links, mapLines, err := contextLinks(src)
	if err != nil {
		return nil, err
	}
	var contexts []*rawContext
	byKey := map[string]*rawContext{}
	for _, l := range links {
		rc, err := parseContext(src, l.rel)
		if err != nil {
			return nil, err
		}
		rc.mapName = l.name
		if rc.name == "" {
			rc.name = l.name
		}
		if rc.name == "" {
			rc.name = "Glossary"
		}
		rc.key = slug(rc.name)
		if prev, ok := byKey[rc.key]; ok {
			return nil, fmt.Errorf("%s: context key %q is already used by %s", rc.path, rc.key, prev.path)
		}
		byKey[rc.key] = rc
		contexts = append(contexts, rc)
	}
	adrs, err := parseADRs(src, contexts)
	if err != nil {
		return nil, err
	}
	statements, headings := parseStatements(mapLines)
	return build(contexts, statements, headings, adrs), nil
}

// contextLinks lists the context glossaries in src and returns the context map's lines, nil without a map.
func contextLinks(src source) ([]contextLink, []string, error) {
	lines, err := readLines(src, MapFile)
	if errors.Is(err, fs.ErrNotExist) {
		if _, err := src.read(glossaryFile); errors.Is(err, fs.ErrNotExist) {
			return nil, nil, fmt.Errorf("no %s or %s under %s", MapFile, glossaryFile, src)
		}
		return []contextLink{{rel: glossaryFile}}, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read context map: %w", err)
	}
	links := parseMapContexts(lines)
	if len(links) == 0 {
		return nil, nil, fmt.Errorf("%s links no context glossary under ## Contexts", MapFile)
	}
	return links, lines, nil
}
