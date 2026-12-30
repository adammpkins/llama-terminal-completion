package config

import (
	"os"
	"slices"

	"github.com/go-viper/mapstructure/v2"
	"github.com/spf13/viper"
)

// envNames are the variables that win over the config file for the settings
// that say which server and model lt talks to, the first one set counting.
var envNames = []struct {
	key  string
	vars []string
}{
	{"base_url", []string{"LT_BASE_URL", "OPENAI_BASE_URL"}},
	{"model", []string{"LT_MODEL", "OPENAI_MODEL"}},
	{"api_key", []string{"LT_API_KEY", "OPENAI_API_KEY"}},
}

// CheckFile finds what lt passes over without a word in the config file at
// path: keys it does not know, and settings an environment variable replaces.
// It returns names only, never values.
func CheckFile(path string) (unknown, replacedBy []string, err error) {
	v := viper.New()
	v.SetConfigFile(path)
	v.SetConfigType("yaml")
	if err := v.ReadInConfig(); err != nil {
		return nil, nil, err
	}
	var md mapstructure.Metadata
	if err := v.Unmarshal(&Config{}, func(c *mapstructure.DecoderConfig) { c.Metadata = &md }); err != nil {
		return nil, nil, err
	}
	slices.Sort(md.Unused)
	for _, e := range envNames {
		for _, name := range e.vars {
			if value := os.Getenv(name); value != "" {
				if v.IsSet(e.key) && v.GetString(e.key) != value {
					replacedBy = append(replacedBy, name)
				}
				break
			}
		}
	}
	return md.Unused, replacedBy, nil
}
