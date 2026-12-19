// Package container manages the Minecraft container with a fixed set of
// `docker compose` invocations. It runs inside the privileged helper; no
// caller-supplied strings ever reach the command line.
package container

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/adover06/mineport/internal/execx"
)

const (
	DockerPath = "/usr/bin/docker"
	Project    = "craftbox"
	Service    = "minecraft"
)

type State struct {
	Exists  bool   `json:"exists"`
	Running bool   `json:"running"`
	Status  string `json:"status"` // docker's description, e.g. "Up 3 minutes (healthy)"
	Health  string `json:"health,omitempty"`
	Image   string `json:"image,omitempty"`
}

type Compose struct {
	Run         execx.Runner
	ComposeFile string
	StopTimeout time.Duration
}

func (c Compose) cmd(args ...string) execx.Cmd {
	base := []string{"compose", "-f", c.ComposeFile, "-p", Project}
	return execx.Cmd{Path: DockerPath, Args: append(base, args...)}
}

func (c Compose) stopTimeout() time.Duration {
	if c.StopTimeout == 0 {
		return 90 * time.Second
	}
	return c.StopTimeout
}

func (c Compose) stopSecs() string { return fmt.Sprint(int(c.stopTimeout().Seconds())) }

// StartTimeout bounds `docker compose up -d` (creating/starting the container,
// not Minecraft finishing its world load).
const StartTimeout = 2 * time.Minute

func (c Compose) Start(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, StartTimeout)
	defer cancel()
	_, err := c.Run.Run(ctx, c.cmd("up", "-d", "--no-build", "--pull", "never", Service))
	return err
}

// Stop asks the server to shut down gracefully; the image traps SIGTERM
// and runs the Minecraft "stop" command, which saves all worlds.
// The command gets the full grace period plus a margin; without an explicit
// deadline the runner's 30 s default would kill it mid-save.
func (c Compose) Stop(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, c.stopTimeout()+30*time.Second)
	defer cancel()
	_, err := c.Run.Run(ctx, c.cmd("stop", "-t", c.stopSecs(), Service))
	return err
}

func (c Compose) Restart(ctx context.Context) error {
	if err := c.Stop(ctx); err != nil {
		return err
	}
	return c.Start(ctx)
}

type psEntry struct {
	Service string
	State   string
	Status  string
	Health  string
	Image   string
}

func (c Compose) State(ctx context.Context) (State, error) {
	res, err := c.Run.Run(ctx, c.cmd("ps", "-a", "--format", "json", Service))
	if err != nil {
		return State{}, err
	}
	return parsePS(res.Stdout)
}

// parsePS accepts both a JSON array and newline-delimited JSON objects
// (compose has emitted both over the years).
func parsePS(out []byte) (State, error) {
	s := strings.TrimSpace(string(out))
	if s == "" || s == "[]" {
		return State{Status: "not created"}, nil
	}
	var entries []psEntry
	if strings.HasPrefix(s, "[") {
		if err := json.Unmarshal([]byte(s), &entries); err != nil {
			return State{}, err
		}
	} else {
		for _, line := range strings.Split(s, "\n") {
			var e psEntry
			if err := json.Unmarshal([]byte(line), &e); err != nil {
				return State{}, err
			}
			entries = append(entries, e)
		}
	}
	for _, e := range entries {
		if e.Service == Service {
			return State{Exists: true, Running: e.State == "running", Status: e.Status, Health: e.Health, Image: e.Image}, nil
		}
	}
	return State{}, errors.New("minecraft service missing from compose ps output")
}
