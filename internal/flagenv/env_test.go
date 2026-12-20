package flagenv

import (
	"flag"
	"testing"
	"time"
)

func TestApply(t *testing.T) {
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
	if err := Apply(fs); err != nil {
		t.Fatal(err)
	}
	if *age != 30*time.Second || *interval != 0 || *listen != ":9000" {
		t.Fatal(*age, *interval, *listen)
	}
	t.Setenv("UNCHAINED_MIN_AGE", "invalid")
	if Apply(fs) == nil {
		t.Fatal("accepted invalid duration")
	}
}
