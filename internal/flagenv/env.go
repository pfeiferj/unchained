// Package flagenv supplies environment defaults for command flags.
package flagenv

import (
	"flag"
	"fmt"
	"os"
	"strings"
)

// Apply fills flags omitted from the command line after parsing.
func Apply(fs *flag.FlagSet) error {
	explicit := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	var err error
	fs.VisitAll(func(f *flag.Flag) {
		if err != nil || explicit[f.Name] {
			return
		}
		key := "UNCHAINED_" + strings.ToUpper(strings.ReplaceAll(f.Name, "-", "_"))
		if value, ok := os.LookupEnv(key); ok {
			if e := f.Value.Set(value); e != nil {
				err = fmt.Errorf("invalid %s: %w", key, e)
			}
		}
	})
	return err
}
