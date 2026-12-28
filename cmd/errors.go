package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"syscall"

	"github.com/spf13/cobra"
)

// explain adds what to do about common errors.
func explain(err error) error {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("%w\nRun this command as the user that owns the files. For the systemd service: cd / && sudo -u gogalaxy gogalaxy <command>", err)
	default:
		return err
	}
}

func explainListen(err error, addr string) error {
	switch {
	case errors.Is(err, syscall.EADDRINUSE):
		return fmt.Errorf("%s is already in use, perhaps by another gogalaxy; stop that program or choose another address with --listen or server.listen", addr)
	case errors.Is(err, syscall.EACCES):
		return fmt.Errorf("no permission to listen on %s; choose a port above 1023 with --listen or server.listen, or see \"Running as a service\" in the README", addr)
	}
	return fmt.Errorf("server: %w", err)
}

// explainUsage makes c and its sub commands refer to --help after wrong
// arguments or flags.
func explainUsage(c *cobra.Command) {
	hint := func(c *cobra.Command, err error) error {
		if err == nil || errors.Is(err, errUsage) {
			return err
		}
		return fmt.Errorf("%w%w\nUsage: %s\nSee \"%s --help\"", err, errUsage, c.UseLine(), c.CommandPath())
	}
	c.SetFlagErrorFunc(hint)
	if check := c.Args; check != nil {
		c.Args = func(c *cobra.Command, args []string) error { return hint(c, check(c, args)) }
	}
	for _, sub := range c.Commands() {
		explainUsage(sub)
	}
}

// errUsage marks errors that show the usage already.
var errUsage = errors.New("")
