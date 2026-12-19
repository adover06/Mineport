package container

import (
	"context"
	"strings"
	"testing"

	"github.com/adover06/mineport/internal/execx"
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
