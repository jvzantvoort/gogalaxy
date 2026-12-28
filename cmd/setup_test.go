package cmd

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// TestMain lets the tests run the test binary as gogalaxy, as commands share
// global state.
func TestMain(m *testing.M) {
	if os.Getenv("TEST_RUN_GOGALAXY") != "" {
		Execute()
		return
	}
	os.Exit(m.Run())
}

type cli struct {
	t   *testing.T
	dir string // home and working directory
	env []string
}

func newCLI(t *testing.T) *cli {
	t.Helper()
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		t.Skip("other default directories")
	}
	return &cli{t: t, dir: t.TempDir()}
}

func (c *cli) run(args ...string) (string, error) {
	cmd := exec.Command(os.Args[0], args...) //nolint:gosec // the test binary
	cmd.Dir = c.dir
	cmd.Env = append([]string{"TEST_RUN_GOGALAXY=1", "HOME=" + c.dir}, c.env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr, cmd.Stdin = &out, &out, strings.NewReader("s3cret\n")
	err := cmd.Run()
	return out.String(), err
}

func (c *cli) ok(args ...string) string {
	c.t.Helper()
	out, err := c.run(args...)
	if err != nil {
		c.t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return out
}

func (c *cli) fails(want string, args ...string) {
	c.t.Helper()
	if out, err := c.run(args...); err == nil || !strings.Contains(out, want) {
		c.t.Errorf("%v: %v, want an error with %q\n%s", args, err, want, out)
	}
}

func (c *cli) exists(path string) bool {
	_, err := os.Stat(filepath.Join(c.dir, path))
	return err == nil
}

func TestSetup(t *testing.T) {
	c := newCLI(t)
	out := c.ok("setup", "--password-stdin")
	if !regexp.MustCompile(`url = http://localhost:8000/api/galaxy/\ntoken = [0-9a-f]{40}\n`).MatchString(out) {
		t.Errorf("no ansible.cfg in\n%s", out)
	}
	const file = ".config/gogalaxy/gogalaxy.yaml"
	st, err := os.Stat(filepath.Join(c.dir, file))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("configuration file: %v, %v", st, err)
	}
	if !c.exists(".local/share/gogalaxy/users/admin.json") || c.exists("data") {
		t.Error("data in the wrong place")
	}
	if users := c.ok("user", "list"); !regexp.MustCompile(`admin\s+true\s+true\s+true`).MatchString(users) {
		t.Errorf("other commands do not find the administrator:\n%s", users)
	}

	before, _ := os.ReadFile(filepath.Join(c.dir, file))
	if out := c.ok("setup", "--admin", "other"); strings.Contains(out, "token = ") || !strings.Contains(out, "already: admin") {
		t.Errorf("repeated setup:\n%s", out)
	}
	if after, _ := os.ReadFile(filepath.Join(c.dir, file)); !bytes.Equal(before, after) {
		t.Error("the configuration file was changed")
	}
	c.fails("only for a new configuration file", "setup", "--listen", ":9000")
}

func TestSetupOptions(t *testing.T) {
	c := newCLI(t)
	c.fails("invalid --listen", "setup", "--listen", "8000")
	c.fails("invalid --url", "setup", "--url", "galaxy.example.com")
	if c.exists(".config") {
		t.Error("a failed setup left something behind")
	}
	out := c.ok("setup", "--config", "my.yaml", "--data-dir", `my "data"`, "--admin", "alice",
		"--listen", "127.0.0.1:9000", "--url", "https://galaxy.example.com/")
	if !strings.Contains(out, "url = https://galaxy.example.com/api/galaxy/\n") || !strings.Contains(out, "--config my.yaml serve") ||
		!strings.Contains(out, "without a password") {
		t.Errorf("output:\n%s", out)
	}
	if !c.exists(`my "data"/users/alice.json`) || c.exists(".config") {
		t.Error("files in the wrong place")
	}
	if show := c.ok("config", "show", "-c", "my.yaml"); !strings.Contains(show, "listen: 127.0.0.1:9000") {
		t.Errorf("configuration:\n%s", show)
	}
}

func TestSetupInContainer(t *testing.T) {
	c := newCLI(t)
	c.env = []string{"GOGALAXY_STORAGE_PATH=" + filepath.Join(c.dir, "vol")}
	if out := c.ok("setup"); !strings.Contains(out, "token = ") {
		t.Errorf("output:\n%s", out)
	}
	if !c.exists("vol/users/admin.json") || c.exists(".config") {
		t.Error("the environment variables were not used")
	}
}

func TestNoStrayData(t *testing.T) {
	c := newCLI(t)
	for _, args := range [][]string{{"user", "list"}, {"serve"}, {"maintenance", "check"}} {
		c.fails(`run "gogalaxy setup" first`, args...)
	}
	if left, _ := os.ReadDir(c.dir); len(left) != 0 {
		t.Errorf("created %v", left)
	}

	// Data of older versions, in the former default directory, stays in use.
	c.ok("--data-dir", "data", "user", "add", "old")
	if out := c.ok("user", "list"); !strings.Contains(out, "old") {
		t.Errorf("./data not used:\n%s", out)
	}
	if out := c.ok("setup"); !strings.Contains(out, filepath.Join(c.dir, "data")+"\n") || !c.exists("data/users/admin.json") {
		t.Errorf("setup does not use ./data:\n%s", out)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
