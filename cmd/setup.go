package cmd

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/jvzantvoort/gogalaxy/internal/config"
	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/service"
)

// oldDataDir was the default storage directory up to version 0.4.
const oldDataDir = "data"

// loadConfig loads the configuration and makes sure that it tells where the
// data is, instead of starting with an empty directory somewhere.
func loadConfig() (*config.Config, error) {
	cfg, err := config.Load(v)
	if err != nil {
		return nil, err
	}
	if cfg.Storage.Path != "" || cfg.Storage.Driver != "file" {
		return cfg, nil
	}
	if hasData(oldDataDir) {
		cfg.Storage.Path = oldDataDir
		return cfg, nil
	}
	if f := v.ConfigFileUsed(); f != "" {
		return nil, fmt.Errorf("storage.path is not set in %s", f)
	}
	return nil, errors.New(`no configuration found; run "gogalaxy setup" first, or use --config or --data-dir`)
}

// hasData reports whether dir is a storage directory.
func hasData(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, "users"))
	return err == nil && st.IsDir()
}

func newSetupCmd() *cobra.Command {
	var admin, listen, publicURL string
	var pw passwordInput
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Create the configuration file and the first administrator",
		Long: `Prepare a new server: create the configuration file and an administrator with
an API token, and print the matching ansible.cfg.

The file is ~/.config/gogalaxy/gogalaxy.yaml and the data goes to
~/.local/share/gogalaxy, unless --config and --data-dir say otherwise.

Existing configuration files, data and administrators are never changed, so
the command can safely be repeated.`,
		Example: "  gogalaxy setup\n  gogalaxy setup --admin alice --data-dir /srv/galaxy --listen :8080",
		Args:    cobra.NoArgs,
		// The file given with --config does not have to exist yet.
		PersistentPreRunE: func(_ *cobra.Command, _ []string) error {
			err := config.Init(v, cfgFile)
			if cfgFile != "" && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := prepareConfig(cmd, listen, publicURL); err != nil {
				return err
			}
			a, err := openMaintenance()
			if err != nil {
				return err
			}
			defer a.Close()
			token, err := createAdmin(cmd, a, admin, &pw)
			if err != nil {
				return err
			}
			printNextSteps(a.cfg, token)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&admin, "admin", "admin", "name of the administrator")
	f.StringVar(&listen, "listen", ":8000", "listen address for the new configuration file")
	f.StringVar(&publicURL, "url", "", "URL that clients use, for the new configuration file (e.g. https://galaxy.example.com)")
	pw.register(cmd)
	return cmd
}

// prepareConfig creates the configuration file when there is none.
func prepareConfig(cmd *cobra.Command, listen, publicURL string) error {
	file := v.ConfigFileUsed()
	if file != "" {
		if _, err := os.Stat(file); err == nil {
			for _, name := range []string{"listen", "url", "data-dir"} {
				if cmd.Flags().Changed(name) {
					return fmt.Errorf("--%s is only for a new configuration file; edit %s instead", name, file)
				}
			}
			fmt.Printf("Using the configuration in %s\n", file)
			return nil
		}
	} else if os.Getenv(config.EnvPrefix+"_STORAGE_PATH") != "" && !cmd.Flags().Changed("data-dir") {
		for _, name := range []string{"listen", "url"} {
			if cmd.Flags().Changed(name) {
				return fmt.Errorf("--%s has no effect with a configuration in environment variables; set those or use --config", name)
			}
		}
		fmt.Println("Using the configuration in the environment variables")
		return nil
	}

	if _, _, err := net.SplitHostPort(listen); err != nil {
		return fmt.Errorf("invalid --listen %q, expected e.g. :8000 or 127.0.0.1:8000", listen)
	}
	if u, err := url.Parse(publicURL); publicURL != "" && (err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https")) {
		return fmt.Errorf("invalid --url %q, expected e.g. https://galaxy.example.com", publicURL)
	}
	if file == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return fmt.Errorf("%w; use --config to choose a file", err)
		}
		file = filepath.Join(dir, "gogalaxy", "gogalaxy.yaml")
	}
	data := v.GetString("storage.path")
	switch {
	case data != "":
	case hasData(oldDataDir):
		data = oldDataDir
	default:
		var err error
		if data, err = userDataDir(); err != nil {
			return fmt.Errorf("%w; use --data-dir to choose a directory", err)
		}
	}
	data, err := filepath.Abs(data)
	if err != nil {
		return err
	}
	if err := writeConfig(file, data, listen, publicURL); err != nil {
		return err
	}
	fmt.Printf("Created %s\nData directory: %s\n", file, data)
	return config.Init(v, file)
}

// userDataDir returns the directory for data of the user.
func userDataDir() (string, error) {
	if dir := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "gogalaxy"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "gogalaxy"), nil
}

func writeConfig(file, data, listen, publicURL string) error {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	// A quoted Go string is a valid YAML string.
	content := fmt.Sprintf(`# gogalaxy configuration, created by "gogalaxy setup". All settings:
# https://github.com/jvzantvoort/gogalaxy/blob/main/gogalaxy.example.yaml

server:
  listen: %q
  # URL that clients use. When empty it is derived from the request.
  public_url: %q
  # Signs download links; keep it private.
  secret_key: %q

storage:
  path: %q
`, listen, publicURL, hex.EncodeToString(key), data)

	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		return err
	}
	// O_EXCL: never replace a file, whatever happened since the check.
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(content)
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(file)
	}
	return err
}

// createAdmin creates an administrator and returns their token, or "" when
// there is an administrator already.
func createAdmin(cmd *cobra.Command, a *app, name string, pw *passwordInput) (string, error) {
	users, err := a.svc.ListUsers(cmd.Context())
	if err != nil {
		return "", err
	}
	if i := slices.IndexFunc(users, func(u *model.User) bool { return u.IsSuperuser && u.IsActive }); i >= 0 {
		fmt.Printf("There is an administrator already: %s\n", users[i].Username)
		return "", nil
	}
	if pw.value == "" && !pw.stdin && term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprintf(os.Stderr, "Choose a password for %s, or press Enter twice to use only an API token.\n", name)
	}
	in := service.NewUser{Username: name, Superuser: true}
	if in.Password, err = pw.read(true); err != nil {
		return "", err
	}
	if _, err := a.svc.CreateUser(cmd.Context(), in); err != nil {
		return "", err
	}
	token, _, err := a.svc.IssueToken(cmd.Context(), name, "")
	if err != nil {
		return "", err
	}
	fmt.Printf("Created administrator %s", name)
	if in.Password == "" {
		fmt.Print(" without a password")
	}
	fmt.Println()
	return token, nil
}

func printNextSteps(cfg *config.Config, token string) {
	self := os.Args[0]
	if cfgFile != "" {
		self += " --config " + cfgFile
	}
	base, local := clientURL(cfg)
	if token != "" {
		fmt.Printf(`
Put this in ansible.cfg. The token is shown only once:

[galaxy]
server_list = gogalaxy

[galaxy_server.gogalaxy]
url = %s%s/
token = %s
`, base, cfg.API.Prefix, token)
		if local {
			fmt.Println("\nOn other computers, replace localhost by the name of this one.")
		}
	} else {
		fmt.Printf("\nFor another token, run: %s user token <username> --name <name>\n", self)
	}
	fmt.Printf("\nIf the server is not running yet, start it with: %s serve\n", self)
}

// clientURL returns the URL of the server; local when it only works on this
// computer.
func clientURL(cfg *config.Config) (base string, local bool) {
	if cfg.Server.PublicURL != "" {
		return cfg.Server.PublicURL, false
	}
	scheme, defaultPort := "http", "80"
	if cfg.Server.TLSCert != "" {
		scheme, defaultPort = "https", "443"
	}
	host, port, err := net.SplitHostPort(cfg.Server.Listen)
	if err != nil {
		port = strings.TrimPrefix(cfg.Server.Listen, ":")
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host, local = "localhost", true
	}
	if port == defaultPort {
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		return scheme + "://" + host, local
	}
	return scheme + "://" + net.JoinHostPort(host, port), local
}

func init() { rootCmd.AddCommand(newSetupCmd()) }
