package conjure

import (
	"fmt"
	"maps"
	"slices"
)

// Recipe describes one command. It is what people share: the code is built from
// it on each computer and never travels with it.
type Recipe struct {
	Name  string `yaml:"name"`
	Usage string `yaml:"usage"` // e.g. "csvsum <column>"
	About string `yaml:"about"` // what it does, for people and for the model
	// Writes says that the command changes files. An lt that does not know this
	// field refuses the recipe.
	Writes bool `yaml:"writes,omitempty"`
	// Needs is what it looks at besides text. An lt that does not know this
	// field refuses the recipe.
	Needs    Needs     `yaml:"needs,omitempty"`
	Examples []Example `yaml:"examples"`
}

// Example is one use of the command with the result that a person approved.
type Example struct {
	Args  []string          `yaml:"args,omitempty" json:"args"`
	Stdin string            `yaml:"stdin,omitempty" json:"stdin"`
	Files map[string]string `yaml:"files,omitempty" json:"files"` // name to text
	// Found and Outputs are made-up answers for what Needs allows.
	Found   []Found  `yaml:"found,omitempty" json:"found"`
	Outputs []string `yaml:"outputs,omitempty" json:"outputs"`
	Gives   string   `yaml:"gives" json:"-"`
	// Changes holds the whole new text of every file that the command changes or makes.
	Changes map[string]string `yaml:"changes,omitempty" json:"-"`
	// Real marks a use with the user's own text. It is never saved.
	Real bool `yaml:"-" json:"-"`
	// Live is set when that text is what the command finds on this computer.
	Live *Live `yaml:"-" json:"-"`
}

// SameUse reports whether two examples are the same input.
func (e Example) SameUse(o Example) bool {
	return slices.Equal(e.Args, o.Args) && e.Stdin == o.Stdin && maps.Equal(e.Files, o.Files) && e.Live == o.Live &&
		slices.Equal(e.Found, o.Found) && slices.Equal(e.Outputs, o.Outputs)
}

// reach returns what the example lets the code of r look at, or nil.
func (r Recipe) reach(e Example) reach {
	switch {
	case e.Live != nil:
		return e.Live
	case !r.Needs.Empty():
		return made{r.Needs, e}
	}
	return nil
}

// checkNeeds checks the parts of a recipe that are about looking around.
func (r Recipe) checkNeeds() error {
	if err := r.Needs.Check(); err != nil {
		return fmt.Errorf("recipe %q: %w", r.Name, err)
	}
	if r.Writes && !r.Needs.Empty() {
		return fmt.Errorf("recipe %q wants to write files and to look around; a command may do one of them", r.Name)
	}
	for i, e := range r.Examples {
		if err := r.Needs.checkReach(e); err != nil {
			return fmt.Errorf("example %d of recipe %q: %w", i+1, r.Name, err)
		}
	}
	return nil
}
