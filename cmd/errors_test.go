package cmd

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestErrorsSayWhatToDo(t *testing.T) {
	c := newCLI(t)
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(c.dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("broken.yaml", "a: [")
	write("typo.yaml", "storage: {path: d}\nserver: {lisen: ':1'}\nauth: {options: {ldap: {any: thing}}}\n")

	c.fails("broken.yaml: ", "-c", "broken.yaml", "user", "list")
	if out := c.ok("-c", "typo.yaml", "user", "list"); !contains(out, "unknown setting") || !contains(out, "setting=server.lisen file=typo.yaml") || contains(out, "ldap") {
		t.Errorf("misspelled setting:\n%s", out)
	}
	c.fails("Usage: gogalaxy user add <username>", "user", "add")
	c.fails(`See "gogalaxy serve --help"`, "serve", "--bogus")
	c.fails(`invalid server.listen "8000"`, "--data-dir", "d", "serve", "--listen", "8000")

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c.fails("already in use", "--data-dir", "d", "serve", "--listen", l.Addr().String())

	if os.Geteuid() != 0 {
		if err := os.Mkdir(filepath.Join(c.dir, "ro"), 0o500); err != nil {
			t.Fatal(err)
		}
		c.fails("sudo -u gogalaxy", "--data-dir", "ro/d", "user", "list")
	}
}
