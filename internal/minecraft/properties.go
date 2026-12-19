package minecraft

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/adover06/mineport/internal/config"
)

// Properties is server.properties with line order and comments preserved.
type Properties struct {
	lines []string
	index map[string]int // key -> line
}

func ParseProperties(b []byte) *Properties {
	p := &Properties{index: map[string]int{}}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := sc.Text()
		p.lines = append(p.lines, line)
		t := strings.TrimSpace(line)
		if t == "" || t[0] == '#' || t[0] == '!' {
			continue
		}
		if k, _, ok := strings.Cut(t, "="); ok {
			p.index[strings.TrimSpace(k)] = len(p.lines) - 1
		}
	}
	return p
}

func LoadProperties(path string) (*Properties, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return ParseProperties(nil), nil
	}
	if err != nil {
		return nil, err
	}
	return ParseProperties(b), nil
}

func (p *Properties) Get(k string) string {
	i, ok := p.index[k]
	if !ok {
		return ""
	}
	_, v, _ := strings.Cut(p.lines[i], "=")
	return unescapeProp(v)
}

func (p *Properties) Set(k, v string) {
	line := k + "=" + escapeProp(v)
	if i, ok := p.index[k]; ok {
		p.lines[i] = line
		return
	}
	p.lines = append(p.lines, line)
	p.index[k] = len(p.lines) - 1
}

func (p *Properties) Bytes() []byte {
	return []byte(strings.Join(p.lines, "\n") + "\n")
}

func (p *Properties) Save(path string) error {
	return config.WriteFileAtomic(path, p.Bytes(), 0o640)
}

func escapeProp(v string) string {
	var b strings.Builder
	for _, r := range v {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r > 0x7e:
			// Java properties are Latin-1; Minecraft reads \u escapes.
			for _, u := range utf16(r) {
				fmt.Fprintf(&b, `\u%04x`, u)
			}
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func utf16(r rune) []uint16 {
	if r < 0x10000 {
		return []uint16{uint16(r)}
	}
	r -= 0x10000
	return []uint16{uint16(0xd800 + (r >> 10)), uint16(0xdc00 + (r & 0x3ff))}
}

func unescapeProp(v string) string {
	if !strings.Contains(v, `\`) {
		return v
	}
	var out []uint16
	var b strings.Builder
	flush := func() {
		for i := 0; i < len(out); i++ {
			r := rune(out[i])
			if r >= 0xd800 && r < 0xdc00 && i+1 < len(out) {
				r = 0x10000 + (r-0xd800)<<10 + (rune(out[i+1]) - 0xdc00)
				i++
			}
			b.WriteRune(r)
		}
		out = out[:0]
	}
	for i := 0; i < len(v); i++ {
		if v[i] == '\\' && i+1 < len(v) {
			switch v[i+1] {
			case 'u':
				if i+6 <= len(v) {
					if n, err := strconv.ParseUint(v[i+2:i+6], 16, 16); err == nil {
						out = append(out, uint16(n))
						i += 5
						continue
					}
				}
			case 'n':
				flush()
				b.WriteByte('\n')
				i++
				continue
			default:
				flush()
				b.WriteByte(v[i+1])
				i++
				continue
			}
		}
		flush()
		b.WriteByte(v[i])
	}
	flush()
	return b.String()
}

// Setting describes a user-editable property.
type Setting struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Kind    string   `json:"kind"` // enum, bool, int, text
	Options []string `json:"options,omitempty"`
	Min     int      `json:"min,omitempty"`
	Max     int      `json:"max,omitempty"`
}

// Editable lists the properties the UI may change. Anything else is
// refused, so the API can't be used to e.g. point RCON elsewhere.
var Editable = []Setting{
	{Key: "motd", Label: "Message of the day", Kind: "text", Max: 120},
	{Key: "gamemode", Label: "Game mode", Kind: "enum", Options: []string{"survival", "creative", "adventure", "spectator"}},
	{Key: "difficulty", Label: "Difficulty", Kind: "enum", Options: []string{"peaceful", "easy", "normal", "hard"}},
	{Key: "hardcore", Label: "Hardcore", Kind: "bool"},
	{Key: "pvp", Label: "PvP", Kind: "bool"},
	{Key: "white-list", Label: "Whitelist", Kind: "bool"},
	{Key: "enforce-whitelist", Label: "Kick non-whitelisted players", Kind: "bool"},
	{Key: "max-players", Label: "Max players", Kind: "int", Min: 1, Max: 100},
	{Key: "view-distance", Label: "View distance", Kind: "int", Min: 3, Max: 32},
	{Key: "simulation-distance", Label: "Simulation distance", Kind: "int", Min: 3, Max: 32},
	{Key: "spawn-protection", Label: "Spawn protection radius", Kind: "int", Min: 0, Max: 64},
	{Key: "allow-flight", Label: "Allow flight", Kind: "bool"},
	{Key: "online-mode", Label: "Online mode (verify Mojang accounts)", Kind: "bool"},
}

func ValidateSetting(key, val string) error {
	i := slices.IndexFunc(Editable, func(s Setting) bool { return s.Key == key })
	if i < 0 {
		return fmt.Errorf("setting %q cannot be changed from CraftBox", key)
	}
	s := Editable[i]
	switch s.Kind {
	case "enum":
		if !slices.Contains(s.Options, val) {
			return fmt.Errorf("%s must be one of %s", key, strings.Join(s.Options, ", "))
		}
	case "bool":
		if val != "true" && val != "false" {
			return fmt.Errorf("%s must be true or false", key)
		}
	case "int":
		n, err := strconv.Atoi(val)
		if err != nil || n < s.Min || n > s.Max {
			return fmt.Errorf("%s must be a number from %d to %d", key, s.Min, s.Max)
		}
	case "text":
		if !utf8.ValidString(val) || utf8.RuneCountInString(val) > s.Max {
			return fmt.Errorf("%s must be at most %d characters", key, s.Max)
		}
		for _, r := range val {
			if r < 0x20 && r != '\n' {
				return fmt.Errorf("%s must not contain control characters", key)
			}
		}
	}
	return nil
}
