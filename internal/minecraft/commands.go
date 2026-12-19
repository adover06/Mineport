package minecraft

import (
	"context"
	"regexp"
	"sort"
	"strings"
)

// CommandUsage is one console command as the server describes it.
type CommandUsage struct {
	Name  string   `json:"name"`
	Usage []string `json:"usage"`
}

var helpSplitRe = regexp.MustCompile(`/([a-z][a-z0-9_-]*)`)

// Commands asks the running server for its command list ("help") so the
// reference always matches the installed Minecraft version.
func (m *Manager) Commands(ctx context.Context) ([]CommandUsage, error) {
	c, err := m.Console(ctx)
	if err != nil {
		return nil, ErrNotRunning
	}
	out, err := c.Exec(ctx, "help")
	if err != nil {
		return nil, err
	}
	return parseHelp(out), nil
}

// parseHelp splits "/advancement (grant|revoke)/attribute <target> ..."
// into commands. Usage text never contains "/<lowercase>", so a slash
// followed by a lowercase letter starts a new command.
func parseHelp(out string) []CommandUsage {
	idx := helpSplitRe.FindAllStringSubmatchIndex(out, -1)
	byName := map[string]*CommandUsage{}
	for i, m := range idx {
		end := len(out)
		if i+1 < len(idx) {
			end = idx[i+1][0]
		}
		name := out[m[2]:m[3]]
		rest := strings.TrimSpace(out[m[3]:end])
		cu := byName[name]
		if cu == nil {
			cu = &CommandUsage{Name: name}
			byName[name] = cu
		}
		line := strings.TrimSpace(name + " " + rest)
		cu.Usage = append(cu.Usage, line)
	}
	cmds := make([]CommandUsage, 0, len(byName))
	for _, c := range byName {
		cmds = append(cmds, *c)
	}
	sort.Slice(cmds, func(i, j int) bool { return cmds[i].Name < cmds[j].Name })
	return cmds
}
