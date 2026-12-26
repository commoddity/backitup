package backup

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/commoddity/backitup/internal/docker"
)

func TestRunCleansUpAfterAFailedDump(t *testing.T) {
	cfg := testConfig(t)
	fr := &fakeRunner{dumps: map[string]string{"appdb": ""}}
	client := docker.New(fr, cfg)
	if _, err := Run(context.Background(), cfg, client, Options{}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected an empty dump to fail")
	}
	entries, err := os.ReadDir(cfg.Storage.SnapshotsDir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != ".lock" {
			t.Errorf("leftover snapshot entry %s", e.Name())
		}
	}
}

func TestRunRefusesBundleSymlink(t *testing.T) {
	cfg := testConfig(t)
	target := filepath.Join(cfg.Compose.Dir, "real.env")
	if err := os.WriteFile(target, []byte("SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(cfg.Compose.Dir, "link.env")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	cfg.Bundle.Secrets = []string{"link.env"}
	fr := &fakeRunner{dumps: map[string]string{"appdb": "dump"}}
	client := docker.New(fr, cfg)
	if _, err := Run(context.Background(), cfg, client, Options{}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected a bundle symlink to be refused")
	}
}

func TestRunRejectsEscapingDumpName(t *testing.T) {
	cfg := testConfig(t)
	cfg.Targets[0].File = "../../outside.dump"
	fr := &fakeRunner{dumps: map[string]string{"appdb": "dump"}}
	client := docker.New(fr, cfg)
	if _, err := Run(context.Background(), cfg, client, Options{}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected an escaping dump name to be refused")
	}
}
