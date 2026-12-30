package conjure

// Recipe describes one command. It is what people share: the code is built from
// it on each computer and never travels with it.
type Recipe struct {
	Name     string    `yaml:"name"`
	Usage    string    `yaml:"usage"` // e.g. "csvsum <column>"
	About    string    `yaml:"about"` // what it does, for people and for the model
	Examples []Example `yaml:"examples"`
}

// Example is one use of the command with the result that a person approved.
type Example struct {
	Args  []string          `yaml:"args,omitempty" json:"args"`
	Stdin string            `yaml:"stdin,omitempty" json:"stdin"`
	Files map[string]string `yaml:"files,omitempty" json:"files"` // name to text
	Gives string            `yaml:"gives" json:"-"`
}
