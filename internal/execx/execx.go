// Package execx is the only place CraftBox runs external programs.
//
// Rules enforced here:
//   - Programs are run directly (exec.CommandContext), never via a shell.
//   - Program paths must be absolute, so $PATH cannot be hijacked.
//   - The environment is minimal and fixed.
//   - Arguments marked secret and stdin are never logged.
//   - Every command has a context deadline.
package execx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Cmd describes one program invocation.
type Cmd struct {
	Path  string   // absolute path to the program
	Args  []string // arguments (not including argv[0])
	Stdin []byte   // optional; never logged
	// Secret lists indexes into Args whose values must be redacted in logs.
	Secret []int
}

// String renders the command for logs with secrets redacted.
func (c Cmd) String() string {
	parts := make([]string, 0, len(c.Args)+1)
	parts = append(parts, c.Path)
	for i, a := range c.Args {
		if c.isSecret(i) {
			a = "<redacted>"
		} else if strings.ContainsAny(a, " \t\"'") {
			a = fmt.Sprintf("%q", a)
		}
		parts = append(parts, a)
	}
	return strings.Join(parts, " ")
}

func (c Cmd) isSecret(i int) bool {
	for _, s := range c.Secret {
		if s == i {
			return true
		}
	}
	return false
}

// Result of a finished command.
type Result struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

// Error wraps a non-zero exit or launch failure with context for the UI.
type Error struct {
	Cmd      string // redacted command line
	ExitCode int
	Stderr   string
	Err      error
}

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if len(msg) > 300 {
		msg = msg[:300] + "…"
	}
	if msg == "" && e.Err != nil {
		msg = e.Err.Error()
	}
	return fmt.Sprintf("%s: exit %d: %s", e.Cmd, e.ExitCode, msg)
}

func (e *Error) Unwrap() error { return e.Err }

// Runner runs commands. Implementations: Real, DryRun, and test fakes.
type Runner interface {
	Run(ctx context.Context, c Cmd) (Result, error)
}

var ErrNotAbsolute = errors.New("execx: program path must be absolute")

// DefaultTimeout applies when the caller's context has no deadline.
const DefaultTimeout = 30 * time.Second

// Real executes commands on the host.
type Real struct {
	Log *slog.Logger
}

var fixedEnv = []string{
	"PATH=/usr/sbin:/usr/bin:/sbin:/bin",
	"LC_ALL=C",
	"LANG=C",
}

func (r Real) Run(ctx context.Context, c Cmd) (Result, error) {
	if !filepath.IsAbs(c.Path) {
		return Result{}, ErrNotAbsolute
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, DefaultTimeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, c.Path, c.Args...)
	cmd.Env = fixedEnv
	cmd.WaitDelay = 2 * time.Second
	if c.Stdin != nil {
		cmd.Stdin = bytes.NewReader(c.Stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	start := time.Now()
	err := cmd.Run()
	res := Result{Stdout: out.Bytes(), Stderr: errb.Bytes(), ExitCode: cmd.ProcessState.ExitCode()}
	log := r.Log
	if log == nil {
		log = slog.Default()
	}
	log.Debug("exec", "cmd", c.String(), "exit", res.ExitCode, "dur", time.Since(start).Round(time.Millisecond))
	if err != nil {
		if ctx.Err() != nil {
			err = fmt.Errorf("%w: %w", ctx.Err(), err)
		}
		return res, &Error{Cmd: c.String(), ExitCode: res.ExitCode, Stderr: errb.String(), Err: err}
	}
	return res, nil
}

// DryRun logs commands instead of running them and reports success.
// Read-only commands can be delegated to Passthrough so dry-run plans are
// based on real current state.
type DryRun struct {
	Log *slog.Logger
	// Passthrough, if set, runs commands for which ReadOnly returns true.
	Passthrough Runner
	ReadOnly    func(Cmd) bool

	mu      sync.Mutex
	planned []string
}

func (d *DryRun) Run(ctx context.Context, c Cmd) (Result, error) {
	if d.Passthrough != nil && d.ReadOnly != nil && d.ReadOnly(c) {
		return d.Passthrough.Run(ctx, c)
	}
	d.mu.Lock()
	d.planned = append(d.planned, c.String())
	d.mu.Unlock()
	if d.Log != nil {
		d.Log.Info("dry-run: would exec", "cmd", c.String())
	}
	return Result{}, nil
}

// Planned returns the redacted commands that would have run.
func (d *DryRun) Planned() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.planned...)
}
