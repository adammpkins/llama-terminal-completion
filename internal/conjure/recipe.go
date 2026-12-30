package conjure

// Recipe describes one command. It is what people share: the code is built from
// it on each computer and never travels with it.
type Recipe struct {
	Name  string `yaml:"name"`
	Usage string `yaml:"usage"` // e.g. "csvsum <column>"
	About string `yaml:"about"` // what it does, for people and for the model
	// Writes says that the command changes files. An lt that does not know this
	// field refuses the recipe.
	Writes   bool      `yaml:"writes,omitempty"`
	Examples []Example `yaml:"examples"`
}

// Example is one use of the command with the result that a person approved.
type Example struct {
	Args  []string          `yaml:"args,omitempty" json:"args"`
	Stdin string            `yaml:"stdin,omitempty" json:"stdin"`
	Files map[string]string `yaml:"files,omitempty" json:"files"` // name to text
	Gives string            `yaml:"gives" json:"-"`
	// Changes holds the whole new text of every file that the command changes or makes.
	Changes map[string]string `yaml:"changes,omitempty" json:"-"`
	// Real marks a use with the user's own text. It is never saved.
	Real bool `yaml:"-" json:"-"`
}
