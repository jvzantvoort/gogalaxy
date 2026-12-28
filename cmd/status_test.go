package cmd

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestStatusCommand(t *testing.T) {
	c := newCLI(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	// Neither a proxy nor the public URL may be used to reach the server.
	c.env = []string{"HTTP_PROXY=http://127.0.0.1:1", "GOGALAXY_SERVER_PUBLIC_URL=http://127.0.0.1:1",
		"GOGALAXY_STORAGE_PATH=" + c.dir + "/d", "GOGALAXY_SERVER_LISTEN=" + addr}
	c.fails("NOT running at http://"+addr, "status")

	srv := exec.Command(os.Args[0], "serve") //nolint:gosec // the test binary
	srv.Dir, srv.Env = c.dir, append([]string{"TEST_RUN_GOGALAXY=1", "HOME=" + c.dir}, c.env...)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = srv.Process.Kill()
		_ = srv.Wait()
	}()
	var out string
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if out, err = c.run("status"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	if !strings.Contains(out, "running at http://"+addr) || strings.Contains(out, "Problems") {
		t.Errorf("output:\n%s", out)
	}
	var doc struct {
		Running  bool
		Problems []string
		Users    *int
	}
	cmd := exec.Command(os.Args[0], "status", "--json") //nolint:gosec // the test binary
	cmd.Dir, cmd.Env = srv.Dir, srv.Env
	raw, err := cmd.Output() // without stderr, which has a warning when coverage is measured
	if err != nil {
		t.Fatalf("%v\n%s", err, raw)
	}
	if err := json.Unmarshal(raw, &doc); err != nil || !doc.Running || doc.Problems == nil || doc.Users == nil {
		t.Errorf("JSON: %+v, %v", doc, err)
	}

	other := httptest.NewServer(http.NotFoundHandler())
	defer other.Close()
	c.env = append(c.env, "GOGALAXY_SERVER_LISTEN="+other.Listener.Addr().String())
	c.fails("it is not gogalaxy", "status")
}
