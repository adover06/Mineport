// clientpack builds the players' Prism Launcher pack (a Modrinth .mrpack)
// for a Minecraft version: Fabric + Sodium + Iris + a shader pack + a
// minimap, with CraftBox already in the multiplayer list.
//
//	go run ./tools/clientpack -mc 26.4.1 -out dist/CraftBox-26.4.1.mrpack
//
// Mods are referenced by their official Modrinth download URLs and hashes
// (not bundled), so Prism downloads them when the pack is imported. Import
// it at home, with Internet, before the trip.
package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type project struct {
	slug   string
	loader string // modrinth loader filter: fabric (mods) or iris (shaders)
	dir    string // folder inside the instance
}

var projects = []project{
	{"fabric-api", "fabric", "mods"},
	{"sodium", "fabric", "mods"},
	{"iris", "fabric", "mods"},
	{"xaeros-minimap", "fabric", "mods"},
	{"complementary-reimagined", "iris", "shaderpacks"},
}

type mrFile struct {
	Path      string            `json:"path"`
	Hashes    map[string]string `json:"hashes"`
	Env       map[string]string `json:"env"`
	Downloads []string          `json:"downloads"`
	FileSize  int64             `json:"fileSize"`
}

var client = &http.Client{Timeout: 30 * time.Second}

func get(u string, v any) error {
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("User-Agent", "craftbox-clientpack/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s: HTTP %d", u, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

func latest(p project, mc string) (mrFile, string, error) {
	q := url.Values{}
	q.Set("game_versions", fmt.Sprintf(`["%s"]`, mc))
	q.Set("loaders", fmt.Sprintf(`["%s"]`, p.loader))
	var vs []struct {
		VersionNumber string `json:"version_number"`
		VersionType   string `json:"version_type"`
		Files         []struct {
			URL      string            `json:"url"`
			Filename string            `json:"filename"`
			Primary  bool              `json:"primary"`
			Size     int64             `json:"size"`
			Hashes   map[string]string `json:"hashes"`
		} `json:"files"`
	}
	if err := get("https://api.modrinth.com/v2/project/"+p.slug+"/version?"+q.Encode(), &vs); err != nil {
		return mrFile{}, "", err
	}
	for _, v := range vs {
		if v.VersionType != "release" {
			continue
		}
		for _, f := range v.Files {
			if f.Primary || len(v.Files) == 1 {
				return mrFile{
					Path:      p.dir + "/" + f.Filename,
					Hashes:    map[string]string{"sha1": f.Hashes["sha1"], "sha512": f.Hashes["sha512"]},
					Env:       map[string]string{"client": "required", "server": "unsupported"},
					Downloads: []string{f.URL},
					FileSize:  f.Size,
				}, v.VersionNumber, nil
			}
		}
	}
	return mrFile{}, "", fmt.Errorf("%s has no release for Minecraft %s", p.slug, mc)
}

func fabricLoader(mc string) (string, error) {
	var ls []struct {
		Loader struct {
			Version string `json:"version"`
			Stable  bool   `json:"stable"`
		} `json:"loader"`
	}
	if err := get("https://meta.fabricmc.net/v2/versions/loader/"+mc, &ls); err != nil {
		return "", err
	}
	for _, l := range ls {
		if l.Loader.Stable {
			return l.Loader.Version, nil
		}
	}
	if len(ls) > 0 {
		return ls[0].Loader.Version, nil
	}
	return "", fmt.Errorf("no Fabric loader for %s", mc)
}

// serversDat writes Minecraft's servers.dat (uncompressed NBT) so the
// multiplayer list already contains CraftBox.
func serversDat(servers [][2]string) []byte {
	var b bytes.Buffer
	str := func(s string) { binary.Write(&b, binary.BigEndian, uint16(len(s))); b.WriteString(s) }
	b.WriteByte(10) // TAG_Compound (root)
	str("")
	b.WriteByte(9) // TAG_List "servers"
	str("servers")
	b.WriteByte(10) // of compounds
	binary.Write(&b, binary.BigEndian, int32(len(servers)))
	for _, s := range servers {
		b.WriteByte(8) // TAG_String name
		str("name")
		str(s[0])
		b.WriteByte(8) // TAG_String ip
		str("ip")
		str(s[1])
		b.WriteByte(0) // end of server compound
	}
	b.WriteByte(0) // end of root
	return b.Bytes()
}

func main() {
	mc := flag.String("mc", "26.4.1", "Minecraft version")
	out := flag.String("out", "", "output .mrpack (default dist/CraftBox-<mc>.mrpack)")
	host := flag.String("host", "craftbox", "CraftBox host name")
	flag.Parse()
	if *out == "" {
		*out = "dist/CraftBox-" + *mc + ".mrpack"
	}
	loader, err := fabricLoader(*mc)
	if err != nil {
		log.Fatal(err)
	}
	var files []mrFile
	var shader string
	var summary []string
	for _, p := range projects {
		f, ver, err := latest(p, *mc)
		if err != nil {
			log.Fatal(err)
		}
		files = append(files, f)
		summary = append(summary, p.slug+" "+ver)
		if p.dir == "shaderpacks" {
			shader = strings.TrimPrefix(f.Path, "shaderpacks/")
		}
		fmt.Printf("  %-26s %s\n", p.slug, ver)
	}
	index := map[string]any{
		"formatVersion": 1,
		"game":          "minecraft",
		"versionId":     *mc + "-" + time.Now().UTC().Format("20060102"),
		"name":          "CraftBox Road Trip (" + *mc + ")",
		"summary":       "Shaders, performance and a minimap for playing on CraftBox. " + strings.Join(summary, ", "),
		"files":         files,
		"dependencies":  map[string]string{"minecraft": *mc, "fabric-loader": loader},
	}
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	add := func(name string, data []byte) {
		w, _ := zw.Create(name)
		w.Write(data)
	}
	ib, _ := json.MarshalIndent(index, "", "  ")
	add("modrinth.index.json", ib)
	add("overrides/servers.dat", serversDat([][2]string{
		{"CraftBox", *host + ".local"},
		{"CraftBox (road trip Wi-Fi)", "10.42.1.1"},
		{"CraftBox (Ethernet cable)", "10.42.0.1"},
	}))
	add("overrides/config/iris.properties", []byte("enableShaders=true\nshaderPack="+shader+"\n"))
	if err := zw.Close(); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*out, zb.Bytes(), 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("wrote %s (Fabric loader %s)\n", *out, loader)

}
