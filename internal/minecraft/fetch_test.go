package minecraft

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestFetchServer(t *testing.T) {
	jar := []byte("pretend this is a server jar")
	sum := sha1.Sum(jar)
	good := hex.EncodeToString(sum[:])
	sha := good
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest":
			fmt.Fprintf(w, `{"latest":{"release":"26.4.1"},"versions":[{"id":"26.4.1","url":"%s/v"}]}`, srv.URL)
		case "/v":
			fmt.Fprintf(w, `{"downloads":{"server":{"sha1":%q,"url":"%s/jar"}}}`, sha, srv.URL)
		case "/jar":
			w.Write(jar)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	p, err := FetchServer(context.Background(), srv.Client(), srv.URL+"/manifest", "latest", dir)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != string(jar) || p != dir+"/"+JarName("26.4.1") {
		t.Fatal(p)
	}
	if _, err := FetchServer(context.Background(), srv.Client(), srv.URL+"/manifest", "9.9.9", dir); err == nil {
		t.Fatal("unknown version accepted")
	}
	if _, err := FetchServer(context.Background(), srv.Client(), srv.URL+"/manifest", "../x", dir); err == nil {
		t.Fatal("bad version accepted")
	}
	sha = "0000"
	os.Remove(p)
	if _, err := FetchServer(context.Background(), srv.Client(), srv.URL+"/manifest", "26.4.1", dir); err == nil {
		t.Fatal("bad checksum accepted")
	}
	if _, err := os.Stat(p); err == nil {
		t.Fatal("corrupt jar left behind")
	}
}
