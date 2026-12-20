package flagenv

import (
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestApply(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("UNCHAINED_MIN_AGE", "30s")
	t.Setenv("UNCHAINED_INTERVAL", "invalid")
	t.Setenv("UNCHAINED_LISTEN", ":9000")
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	age := fs.Duration("min-age", 0, "")
	interval := fs.Duration("interval", time.Minute, "")
	listen := fs.String("listen", "", "")
	if err := fs.Parse([]string{"-interval=0"}); err != nil {
		t.Fatal(err)
	}
	if err := Apply(fs, "client"); err != nil {
		t.Fatal(err)
	}
	if *age != 30*time.Second || *interval != 0 || *listen != ":9000" {
		t.Fatal(*age, *interval, *listen)
	}
	t.Setenv("UNCHAINED_MIN_AGE", "invalid")
	if Apply(fs, "client") == nil {
		t.Fatal("accepted invalid duration")
	}
}

func configWriter(t *testing.T) func(string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	path := filepath.Join(root, "unchained", "client.conf")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	return func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFileDefaults(t *testing.T) {
	t.Setenv("UNCHAINED_MIN_AGE", "30s")
	write := configWriter(t)
	write("# defaults\n\nmin-age=invalid\nenabled=true\nslots = 3\nendpoint=a=b\noptional=\n")
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	age := fs.Duration("min-age", 0, "")
	enabled := fs.Bool("enabled", true, "")
	slots := fs.Int("slots", 1, "")
	endpoint := fs.String("endpoint", "", "")
	optional := fs.String("optional", "default", "")
	if err := fs.Parse([]string{"-enabled=false"}); err != nil {
		t.Fatal(err)
	}
	if err := Apply(fs, "client"); err != nil {
		t.Fatal(err)
	}
	if *age != 30*time.Second || *enabled || *slots != 3 || *endpoint != "a=b" || *optional != "" {
		t.Fatal(*age, *enabled, *slots, *endpoint, *optional)
	}
	for _, invalid := range []string{"unknown=1", "slots", "slots=bad"} {
		write(invalid)
		if Apply(fs, "client") == nil {
			t.Fatalf("accepted %q", invalid)
		}
	}
}
