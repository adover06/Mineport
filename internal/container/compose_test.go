package container

import (
	"context"
	"strings"
	"testing"

	"github.com/adover06/mineport/internal/execx"
	"time"
)

func TestCommands(t *testing.T) {
	f := &execx.Fake{}
	c := Compose{Run: f, ComposeFile: "/srv/craftbox/compose.yaml"}
	c.Start(context.Background())
	c.Stop(context.Background())
	got := strings.Join(f.Lines(), "\n")
	for _, want := range []string{
		"/usr/bin/docker compose -f /srv/craftbox/compose.yaml -p craftbox up -d --no-build --pull never minecraft",
		"/usr/bin/docker compose -f /srv/craftbox/compose.yaml -p craftbox stop -t 90 minecraft",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

func TestParsePS(t *testing.T) {
	nd := `{"Service":"minecraft","State":"running","Status":"Up 2 minutes (healthy)","Health":"healthy","Image":"itzg/minecraft-server"}`
	s, err := parsePS([]byte(nd))
	if err != nil || !s.Running || s.Health != "healthy" {
		t.Fatalf("%+v %v", s, err)
	}
	s, err = parsePS([]byte(`[{"Service":"minecraft","State":"exited","Status":"Exited (0) 5 seconds ago"}]`))
	if err != nil || s.Running || !s.Exists {
		t.Fatalf("%+v %v", s, err)
	}
	s, err = parsePS(nil)
	if err != nil || s.Exists {
		t.Fatalf("%+v %v", s, err)
	}
}

type deadlineRunner struct{ left []time.Duration }

func (d *deadlineRunner) Run(ctx context.Context, c execx.Cmd) (execx.Result, error) {
	dl, ok := ctx.Deadline()
	if !ok {
		d.left = append(d.left, 0)
	} else {
		d.left = append(d.left, time.Until(dl))
	}
	return execx.Result{}, nil
}

// Regression: without an explicit deadline the runner's 30 s default killed
// `compose stop -t 90` while the server was still saving.
func TestStopGetsFullGracePeriod(t *testing.T) {
	r := &deadlineRunner{}
	c := Compose{Run: r, ComposeFile: "/srv/craftbox/compose.yaml"}
	c.Stop(context.Background())
	c.Start(context.Background())
	if r.left[0] < 115*time.Second {
		t.Fatalf("stop deadline %v, want >= 90s grace + margin", r.left[0])
	}
	if r.left[1] < 100*time.Second {
		t.Fatalf("start deadline %v", r.left[1])
	}
}
