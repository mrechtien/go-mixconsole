package config

import (
	"path/filepath"
	"testing"
)

// The example configurations in config/ must stay valid.
func TestShippedConfigsAreValid(t *testing.T) {
	files, err := filepath.Glob("../../config/config-*.yml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no shipped configurations found: %v", err)
	}
	for _, file := range files {
		if _, err := Load(file); err != nil {
			t.Errorf("%s: %v", filepath.Base(file), err)
		}
	}
	if _, err := LoadBootstrap("../../config/bootstrap.yml"); err != nil {
		t.Errorf("bootstrap.yml: %v", err)
	}
}
