package web

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/adover06/mineport/internal/minecraft"
)

// ---------------------------------------------------------------- guide

func (s *Server) guide(w http.ResponseWriter, r *http.Request) error {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	st := s.MC.Status(ctx)
	world := st.World
	if world == "" {
		world = s.MC.CurrentWorld()
	}
	g, err := s.MC.Guide(world)
	if err != nil {
		return userErr(err)
	}
	players := st.Players
	if players == nil {
		players = []string{}
	}
	return ok(w, map[string]any{"guide": g, "players": players, "ready": st.Ready, "kit": minecraft.RoadtripKit})
}

func (s *Server) guideStep(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Done bool `json:"done"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	return okOr(w, userErr(s.MC.SetGuideStep(s.MC.CurrentWorld(), r.PathValue("id"), req.Done)))
}

func (s *Server) guideLocate(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Target string `json:"target"`
		Player string `json:"player"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res, err := s.MC.Locate(ctx, req.Target, req.Player)
	if err != nil {
		return userErr(err)
	}
	return ok(w, res)
}

// ---------------------------------------------------------------- client files

// Players download these without logging in, so names are strictly limited
// and only .mrpack/.zip files in ClientDir are ever served.
var clientFileRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,99}\.(mrpack|zip)$`)

const maxClientFile = 512 << 20

type clientFile struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

func (s *Server) listClientFiles() []clientFile {
	out := []clientFile{}
	if s.ClientDir == "" {
		return out
	}
	ents, err := os.ReadDir(s.ClientDir)
	if err != nil {
		return out
	}
	for _, e := range ents {
		if !e.Type().IsRegular() || !clientFileRe.MatchString(e.Name()) {
			continue
		}
		if info, err := e.Info(); err == nil {
			out = append(out, clientFile{e.Name(), info.Size(), info.ModTime()})
		}
	}
	return out
}

func (s *Server) clientFiles(w http.ResponseWriter, r *http.Request) error {
	return ok(w, map[string]any{"files": s.listClientFiles()})
}

func (s *Server) clientPath(r *http.Request) (string, error) {
	name := r.PathValue("file")
	if s.ClientDir == "" || !clientFileRe.MatchString(name) {
		return "", httpErr(http.StatusNotFound, "no such file")
	}
	return filepath.Join(s.ClientDir, name), nil
}

func (s *Server) downloadClientFile(w http.ResponseWriter, r *http.Request) error {
	p, err := s.clientPath(r)
	if err != nil {
		return err
	}
	f, err := os.Open(p)
	if err != nil {
		return httpErr(http.StatusNotFound, "no such file")
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return httpErr(http.StatusNotFound, "no such file")
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fi.Name()))
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
	return nil
}

func (s *Server) uploadClientFile(w http.ResponseWriter, r *http.Request) error {
	p, err := s.clientPath(r)
	if err != nil {
		return badRequest(fmt.Errorf("file name must end in .mrpack or .zip and use letters, numbers, . _ + -"))
	}
	if r.ContentLength > maxClientFile {
		return httpErr(http.StatusRequestEntityTooLarge, "file too large")
	}
	tmp, err := os.CreateTemp(s.ClientDir, ".upload-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.ReadFrom(http.MaxBytesReader(w, r.Body, maxClientFile)); err != nil {
		tmp.Close()
		return badRequest(fmt.Errorf("upload failed: %w", err))
	}
	tmp.Chmod(0o644)
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return err
	}
	s.Log.Info("client file uploaded", "file", filepath.Base(p))
	return ok(w, nil)
}

func (s *Server) deleteClientFile(w http.ResponseWriter, r *http.Request) error {
	p, err := s.clientPath(r)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil {
		return httpErr(http.StatusNotFound, "no such file")
	}
	return ok(w, nil)
}

// publicJoin is everything a player needs, without logging in.
func (s *Server) publicJoin(w http.ResponseWriter, r *http.Request) error {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	st := s.MC.Status(ctx)
	return ok(w, map[string]any{
		"hostname": s.Info.Hostname,
		"port":     s.Info.MCPort,
		"version":  st.Version,
		"ready":    st.Ready,
		"files":    s.listClientFiles(),
	})
}
