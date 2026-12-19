package minecraft

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// ManifestURL is Mojang's version manifest.
const ManifestURL = "https://piston-meta.mojang.com/mc/game/version_manifest_v2.json"

var mojangVersionRe = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]{0,31}$`)

// JarName is the file the pinned server runs (CUSTOM_SERVER in minecraft.env).
func JarName(version string) string { return "minecraft_server." + version + ".jar" }

// FetchServer downloads the official server jar for version into dir and
// verifies its SHA-1 against Mojang's metadata. It returns the jar path.
// Used once, online, by the installer; the server itself never downloads.
func FetchServer(ctx context.Context, client *http.Client, manifestURL, version, dir string) (string, error) {
	if !mojangVersionRe.MatchString(version) {
		return "", fmt.Errorf("invalid version %q", version)
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Minute}
	}
	var manifest struct {
		Latest   struct{ Release string }
		Versions []struct{ ID, URL string }
	}
	if err := getJSON(ctx, client, manifestURL, &manifest); err != nil {
		return "", fmt.Errorf("version manifest: %w", err)
	}
	if version == "latest" {
		version = manifest.Latest.Release
	}
	var vurl string
	for _, v := range manifest.Versions {
		if v.ID == version {
			vurl = v.URL
		}
	}
	if vurl == "" {
		return "", fmt.Errorf("Mojang has no version %q", version)
	}
	var meta struct {
		Downloads struct {
			Server struct {
				SHA1 string
				Size int64
				URL  string
			}
		}
	}
	if err := getJSON(ctx, client, vurl, &meta); err != nil {
		return "", fmt.Errorf("version metadata: %w", err)
	}
	srv := meta.Downloads.Server
	if srv.URL == "" || srv.SHA1 == "" {
		return "", fmt.Errorf("version %s has no server download", version)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download: HTTP %d", resp.StatusCode)
	}
	tmp, err := os.CreateTemp(dir, ".server-*.jar")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	h := sha1.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, 512<<20)); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != srv.SHA1 {
		return "", errors.New("download is corrupt (SHA-1 mismatch)")
	}
	dst := filepath.Join(dir, JarName(version))
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return "", err
	}
	return dst, os.Rename(tmp.Name(), dst)
}

func getJSON(ctx context.Context, c *http.Client, url string, v any) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(v)
}
