// Package flagenv supplies environment and file defaults for command flags.
package flagenv

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Apply fills flags omitted from the command line after parsing.
func Apply(fs *flag.FlagSet, command string) error {
	path := configPath(command)
	defaults, err := readDefaults(fs, path)
	if err != nil {
		return err
	}
	explicit := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	fs.VisitAll(func(f *flag.Flag) {
		if err != nil || explicit[f.Name] {
			return
		}
		key := "UNCHAINED_" + strings.ToUpper(strings.ReplaceAll(f.Name, "-", "_"))
		value, ok := os.LookupEnv(key)
		if !ok {
			value, ok = defaults[f.Name]
			if !ok {
				return
			}
			key = path + ": " + f.Name
		}
		if e := f.Value.Set(value); e != nil {
			err = fmt.Errorf("invalid %s: %w", key, e)
		}
	})
	return err
}

func configPath(command string) string {
	root := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(root) {
		home, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(home) {
			return ""
		}
		root = filepath.Join(home, ".config")
	}
	return filepath.Join(root, "unchained", command+".conf")
}

func readDefaults(fs *flag.FlagSet, path string) (map[string]string, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	values := make(map[string]string)
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		name = strings.TrimSpace(name)
		if !ok || fs.Lookup(name) == nil {
			return nil, fmt.Errorf("%s:%d: expected a known flag name followed by =value", path, i+1)
		}
		values[name] = strings.TrimSpace(value)
	}
	return values, nil
}
