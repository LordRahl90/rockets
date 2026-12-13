package env_test

import (
	"os"
	"path/filepath"
	"testing"

	"rockets/internal/env"
)

func TestLoadIgnoresMissingFile(t *testing.T) {
	if err := env.Load(filepath.Join(t.TempDir(), ".env")); err != nil {
		t.Fatalf("Load = %v, want nil", err)
	}
}

func TestLoadSetsVariablesWithoutOverridingExistingOnes(t *testing.T) {
	file := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(file, []byte("ROCKETS_ENV_TEST_NEW=from-file\nROCKETS_ENV_TEST_SET=from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROCKETS_ENV_TEST_SET", "from-env")
	t.Setenv("ROCKETS_ENV_TEST_NEW", "")
	if err := os.Unsetenv("ROCKETS_ENV_TEST_NEW"); err != nil {
		t.Fatal(err)
	}

	if err := env.Load(file); err != nil {
		t.Fatal(err)
	}

	if got := os.Getenv("ROCKETS_ENV_TEST_NEW"); got != "from-file" {
		t.Errorf("ROCKETS_ENV_TEST_NEW = %q, want from-file", got)
	}
	if got := os.Getenv("ROCKETS_ENV_TEST_SET"); got != "from-env" {
		t.Errorf("ROCKETS_ENV_TEST_SET = %q, want from-env", got)
	}
}

func TestLoadReportsMalformedFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(file, []byte("NOT A VALID LINE\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := env.Load(file); err == nil {
		t.Fatal("Load = nil, want error")
	}
}
