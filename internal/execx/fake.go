package execx

import (
	"context"
	"strings"
	"sync"
)

// Fake is a scriptable Runner for tests. Responses are matched by the
// longest registered prefix of "path arg1 arg2 ...".
type Fake struct {
	mu        sync.Mutex
	Calls     []Cmd
	responses map[string]fakeResp
	// Fallback handles commands that match no registered prefix.
	Fallback func(c Cmd) (stdout string, err error)
}

type fakeResp struct {
	out string
	err error
}

// On registers stdout/err for commands whose rendered form starts with prefix.
func (f *Fake) On(prefix, stdout string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.responses == nil {
		f.responses = map[string]fakeResp{}
	}
	f.responses[prefix] = fakeResp{stdout, err}
}

func (f *Fake) Run(_ context.Context, c Cmd) (Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, c)
	line := c.Path + " " + strings.Join(c.Args, " ")
	best, bestLen := fakeResp{}, -1
	for p, r := range f.responses {
		if strings.HasPrefix(line, p) && len(p) > bestLen {
			best, bestLen = r, len(p)
		}
	}
	if bestLen < 0 && f.Fallback != nil {
		out, err := f.Fallback(c)
		return Result{Stdout: []byte(out)}, err
	}
	return Result{Stdout: []byte(best.out)}, best.err
}

// Lines returns the rendered calls (without stdin).
func (f *Fake) Lines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.Calls))
	for i, c := range f.Calls {
		out[i] = c.Path + " " + strings.Join(c.Args, " ")
	}
	return out
}
