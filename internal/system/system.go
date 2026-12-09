// Package system runs host commands triggered by bindings, such as shutting
// the Raspberry Pi down.
package system

import (
	"context"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
)

// Runner is the port for host commands.
type Runner interface {
	// Run executes the named command.
	Run(ctx context.Context, name string) error
}

// commands maps command names to their command lines. They run without a
// shell. "sudo -n" fails instead of waiting for a password.
var commands = map[string][]string{
	// -P powers off (explicitly; systemd's -h would too, unless --halt).
	"shutdown": {"sudo", "-n", "shutdown", "-P", "now"},
}

// Exec runs commands on the host.
type Exec struct {
	log *slog.Logger
	run func(ctx context.Context, name string, args ...string) ([]byte, error)
}

var _ Runner = (*Exec)(nil)

// NewExec creates a runner that executes host commands.
func NewExec(log *slog.Logger) *Exec {
	if log == nil {
		log = slog.Default()
	}
	return &Exec{log: log.With("component", "system"), run: execCommand}
}

// Run executes the named command and returns its output on failure.
func (e *Exec) Run(ctx context.Context, name string) error {
	argv, ok := commands[name]
	if !ok {
		return fmt.Errorf("unknown command %q", name)
	}
	e.log.Warn("running host command", "command", name, "exec", strings.Join(argv, " "))
	if out, err := e.run(ctx, argv[0], argv[1:]...); err != nil {
		return fmt.Errorf("command %s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func execCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}
