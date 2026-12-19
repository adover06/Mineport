package execx

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestCmdStringRedactsSecrets(t *testing.T) {
	c := Cmd{Path: "/usr/bin/nmcli", Args: []string{"dev", "wifi", "connect", "My Net", "password", "s3cret!!"}, Secret: []int{5}}
	s := c.String()
	if strings.Contains(s, "s3cret") {
		t.Fatalf("secret leaked: %s", s)
	}
	if !strings.Contains(s, `"My Net"`) || !strings.Contains(s, "<redacted>") {
		t.Fatalf("unexpected rendering: %s", s)
	}
}

func TestRealRejectsRelativePath(t *testing.T) {
	_, err := Real{}.Run(context.Background(), Cmd{Path: "sh", Args: []string{"-c", "true"}})
	if !errors.Is(err, ErrNotAbsolute) {
		t.Fatalf("got %v", err)
	}
}

func TestRealRunsWithoutShell(t *testing.T) {
	// If a shell were involved, ";" would start a second command.
	res, err := Real{}.Run(context.Background(), Cmd{Path: "/bin/echo", Args: []string{"a; echo injected"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(res.Stdout)); got != "a; echo injected" {
		t.Fatalf("got %q", got)
	}
}

func TestRealStdin(t *testing.T) {
	res, err := Real{}.Run(context.Background(), Cmd{Path: "/bin/cat", Stdin: []byte("pw")})
	if err != nil || string(res.Stdout) != "pw" {
		t.Fatalf("%q %v", res.Stdout, err)
	}
}

func TestRealNonZeroExit(t *testing.T) {
	_, err := Real{}.Run(context.Background(), Cmd{Path: "/usr/bin/false"})
	var e *Error
	if !errors.As(err, &e) || e.ExitCode != 1 {
		t.Fatalf("got %v", err)
	}
}

func TestRealTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Real{}.Run(ctx, Cmd{Path: "/bin/sleep", Args: []string{"5"}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("timeout not enforced")
	}
}

func TestDryRunRecordsAndPassesThroughReads(t *testing.T) {
	d := &DryRun{
		Passthrough: Real{},
		ReadOnly:    func(c Cmd) bool { return c.Path == "/bin/echo" },
	}
	res, err := d.Run(context.Background(), Cmd{Path: "/bin/echo", Args: []string{"hi"}})
	if err != nil || strings.TrimSpace(string(res.Stdout)) != "hi" {
		t.Fatalf("passthrough failed: %q %v", res.Stdout, err)
	}
	d.Run(context.Background(), Cmd{Path: "/usr/bin/nmcli", Args: []string{"con", "up", "x", "pw"}, Secret: []int{3}})
	p := d.Planned()
	if len(p) != 1 || strings.Contains(p[0], "pw") {
		t.Fatalf("planned = %v", p)
	}
}
