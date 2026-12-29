package repomap

import "testing"

// TestEveryTaggerCompiles fails if any language's tag query stops compiling
// against the pinned tree-sitter grammars.
func TestEveryTaggerCompiles(t *testing.T) {
	for i := range langSpecs {
		if newLangBox(i).tagger == nil {
			t.Errorf("%s: tagger failed to build", langSpecs[i].id)
		}
	}
}
