package system

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mrechtien/mixgo/internal/config"
)

func TestRunShutdown(t *testing.T) {
	var got []string
	e := NewExec(nil)
	e.run = func(_ context.Context, name string, args ...string) ([]byte, error) {
		got = append([]string{name}, args...)
		return nil, nil
	}
	if err := e.Run(context.Background(), "shutdown"); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if want := "sudo -n shutdown -P now"; strings.Join(got, " ") != want {
		t.Fatalf("command = %q, want %q", strings.Join(got, " "), want)
	}
}

func TestRunErrors(t *testing.T) {
	e := NewExec(nil)
	e.run = func(context.Context, string, ...string) ([]byte, error) {
		return []byte("sudo: a password is required\n"), errors.New("exit status 1")
	}
	err := e.Run(context.Background(), "shutdown")
	if err == nil || !strings.Contains(err.Error(), "password is required") {
		t.Fatalf("error = %v, want command output", err)
	}
	if err := e.Run(context.Background(), "rm -rf /"); err == nil {
		t.Fatal("unknown command was accepted")
	}
}

// Every command the configuration accepts must be runnable.
func TestConfigCommandsAreKnown(t *testing.T) {
	for _, c := range []config.Command{config.CommandShutdown} {
		if !c.Valid() {
			t.Fatalf("%q is not valid in config", c)
		}
		if _, ok := commands[string(c)]; !ok {
			t.Errorf("config command %q has no command line", c)
		}
	}
}
