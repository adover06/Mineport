// seedscout tries random world seeds in a throwaway Minecraft server and
// ranks them for a quick "beat the game" run: village, stronghold, Nether
// fortress and bastion close to spawn, and no ocean spawn.
//
// Runs on the CraftBox as root (it starts Docker containers):
//
//	sudo seedscout -n 15
//
// Each seed gets its own temporary directory and a container with no
// network; the real server, its worlds and its port are never touched.
package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type result struct {
	Seed       string `json:"seed"`
	Village    int    `json:"village"`
	Stronghold int    `json:"stronghold"`
	Fortress   int    `json:"fortress"` // Nether blocks from the Nether centre
	Bastion    int    `json:"bastion"`
	OceanSpawn bool   `json:"ocean_spawn"`
	Score      int    `json:"score"`
	Err        string `json:"error,omitempty"`
}

var distRe = regexp.MustCompile(`\((\d+) blocks away\)`)

func randomSeed() string {
	var b [8]byte
	rand.Read(b[:])
	return strconv.FormatInt(int64(binary.BigEndian.Uint64(b[:])), 10)
}

// craftboxIDs returns the craftbox user's uid/gid (the server runs as it).
func craftboxIDs() (int, int) {
	u, err := user.Lookup("craftbox")
	if err != nil {
		return 1000, 1000
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	return uid, gid
}

func run(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

func scout(ctx context.Context, image, jar, seed string, mem string) result {
	r := result{Seed: seed}
	dir, err := os.MkdirTemp("", "seedscout-")
	if err != nil {
		r.Err = err.Error()
		return r
	}
	defer os.RemoveAll(dir)
	b, err := os.ReadFile(jar)
	if err != nil {
		r.Err = err.Error()
		return r
	}
	os.WriteFile(filepath.Join(dir, filepath.Base(jar)), b, 0o644)
	uid, gid := craftboxIDs()
	os.Chown(dir, uid, gid)
	os.Chown(filepath.Join(dir, filepath.Base(jar)), uid, gid)
	name := "craftbox-seedscout"
	run(ctx, "docker", "rm", "-f", name)
	defer run(context.Background(), "docker", "rm", "-f", name)
	if out, err := run(ctx, "docker", "run", "-d", "--name", name, "--network", "none",
		"-e", "EULA=TRUE", "-e", "TYPE=CUSTOM", "-e", "CUSTOM_SERVER=/data/"+filepath.Base(jar),
		"-e", "MEMORY="+mem, "-e", fmt.Sprintf("UID=%d", uid), "-e", fmt.Sprintf("GID=%d", gid),
		"-e", "SEED="+seed, "-e", "ENABLE_RCON=true", "-e", "RCON_PASSWORD=seedscout",
		"-v", dir+":/data", image); err != nil {
		r.Err = "start: " + strings.TrimSpace(out)
		return r
	}
	deadline := time.Now().Add(3 * time.Minute)
	for {
		b, _ := os.ReadFile(filepath.Join(dir, "logs", "latest.log"))
		if strings.Contains(string(b), "Done (") {
			break
		}
		if time.Now().After(deadline) {
			r.Err = "server did not start in 3 minutes"
			return r
		}
		time.Sleep(2 * time.Second)
	}
	rcon := func(cmd string) string {
		c, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		out, _ := run(c, "docker", "exec", name, "rcon-cli", cmd)
		return out
	}
	dist := func(cmd string) int {
		m := distRe.FindStringSubmatch(rcon(cmd))
		if m == nil {
			return 99999
		}
		n, _ := strconv.Atoi(m[1])
		return n
	}
	r.Village = dist("execute positioned 0 64 0 run locate structure #minecraft:village")
	r.Stronghold = dist("execute positioned 0 64 0 run locate structure minecraft:stronghold")
	r.Fortress = dist("execute in minecraft:the_nether positioned 0 64 0 run locate structure minecraft:fortress")
	r.Bastion = dist("execute in minecraft:the_nether positioned 0 64 0 run locate structure minecraft:bastion_remnant")
	r.OceanSpawn = strings.Contains(rcon("execute if biome 0 63 0 #minecraft:is_ocean"), "passed")
	// Lower is better. Fortress walking is in Nether blocks (each worth 8
	// Overworld blocks of travel time saved), stronghold is the longest trip.
	r.Score = r.Village + r.Stronghold/2 + r.Fortress*3 + r.Bastion
	if r.OceanSpawn {
		r.Score += 2000
	}
	return r
}

func main() {
	n := flag.Int("n", 12, "number of seeds to try")
	image := flag.String("image", "", "Docker image (default: MC_IMAGE from /srv/craftbox/.env)")
	jar := flag.String("jar", "", "server jar (default: newest minecraft_server.*.jar in /srv/craftbox/minecraft)")
	mem := flag.String("mem", "2G", "server memory")
	out := flag.String("json", "", "also write results as JSON here")
	flag.Parse()
	if *image == "" {
		b, err := os.ReadFile("/srv/craftbox/.env")
		if err == nil {
			for _, l := range strings.Split(string(b), "\n") {
				if v, ok := strings.CutPrefix(l, "MC_IMAGE="); ok {
					*image = strings.TrimSpace(v)
				}
			}
		}
		if *image == "" {
			*image = "itzg/minecraft-server:latest"
		}
	}
	if *jar == "" {
		ms, _ := filepath.Glob("/srv/craftbox/minecraft/minecraft_server.*.jar")
		sort.Strings(ms)
		if len(ms) == 0 {
			fmt.Fprintln(os.Stderr, "no server jar found; pass -jar")
			os.Exit(1)
		}
		*jar = ms[len(ms)-1]
	}
	ctx := context.Background()
	var rs []result
	for i := 0; i < *n; i++ {
		seed := randomSeed()
		start := time.Now()
		r := scout(ctx, *image, *jar, seed, *mem)
		rs = append(rs, r)
		if r.Err != "" {
			fmt.Printf("[%2d/%d] %-21s error: %s\n", i+1, *n, seed, r.Err)
			continue
		}
		fmt.Printf("[%2d/%d] %-21s village %5d  stronghold %5d  fortress %4d  bastion %4d  ocean %-5v score %6d  (%s)\n",
			i+1, *n, seed, r.Village, r.Stronghold, r.Fortress, r.Bastion, r.OceanSpawn, r.Score, time.Since(start).Round(time.Second))
	}
	sort.Slice(rs, func(i, j int) bool {
		if (rs[i].Err == "") != (rs[j].Err == "") {
			return rs[i].Err == ""
		}
		return rs[i].Score < rs[j].Score
	})
	fmt.Println("\nBest seeds:")
	for i, r := range rs {
		if i == 3 || r.Err != "" {
			break
		}
		fmt.Printf("  %d. %s  (village %d, stronghold %d, fortress %d Nether blocks, bastion %d)\n",
			i+1, r.Seed, r.Village, r.Stronghold, r.Fortress, r.Bastion)
	}
	if *out != "" {
		b, _ := json.MarshalIndent(rs, "", "  ")
		os.WriteFile(*out, b, 0o644)
	}
}
