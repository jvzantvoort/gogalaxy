package cmd

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/jvzantvoort/gogalaxy/internal/config"
	"github.com/jvzantvoort/gogalaxy/internal/service"
)

// lowDiskSpace is the free space that status reports as a problem.
const lowDiskSpace = 1e9

type statusReport struct {
	Running   bool    `json:"running"`
	URL       string  `json:"url"`
	Config    string  `json:"config,omitempty"`
	Data      string  `json:"data"`
	FreeBytes *uint64 `json:"free_bytes,omitempty"`
	*service.Status
}

func newStatusCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show whether the server, mirrors and backups work, and what is stored",
		Long: `Show whether the server, mirrors and backups work, and what is stored.

The command fails when there is a problem, so that it can be used for
monitoring: the server does not answer, the last check of a mirror or the last
scheduled backup failed, or less than 1 GB of disk space is free.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			defer a.Close()
			st, err := a.svc.Status(cmd.Context())
			if err != nil {
				return err
			}
			r := statusReport{Config: v.ConfigFileUsed(), Data: a.cfg.Storage.Path, Status: st}
			if abs, err := filepath.Abs(r.Data); err == nil {
				r.Data = abs
			}
			if free, err := diskFree(r.Data); err == nil {
				r.FreeBytes = &free
				if free < lowDiskSpace {
					r.Problems = append(r.Problems, "only "+size(free)+" of disk space is free")
				}
			}
			var problem error
			if r.URL, problem = probe(cmd.Context(), a.cfg); problem != nil {
				r.Problems = append([]string{fmt.Sprintf("the server does not work: %v", problem)}, r.Problems...)
			}
			r.Running = problem == nil

			if asJSON {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				err = enc.Encode(r)
			} else {
				err = r.print(os.Stdout)
			}
			if err == nil && len(r.Problems) > 0 {
				err = fmt.Errorf("problems found: %d", len(r.Problems))
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func (r *statusReport) print(w io.Writer) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	line := func(name, format string, args ...any) { fmt.Fprintf(tw, name+"\t"+format+"\n", args...) }
	if r.Running {
		line("Server", "running at %s", r.URL)
	} else {
		line("Server", "NOT running at %s", r.URL)
	}
	if r.Config != "" {
		line("Configuration", "%s", r.Config)
	}
	free := ""
	if r.FreeBytes != nil {
		free = " (" + size(*r.FreeBytes) + " free)"
	}
	line("Data", "%s%s", r.Data, free)
	for _, c := range []struct {
		name string
		service.ContentStatus
	}{{"Collections", r.Collections}, {"Roles", r.Roles}} {
		line(c.name, "%d (versions: %d, size: %s)", c.Count, c.Versions, size(uint64(max(c.Bytes, 0)))) //nolint:gosec // not negative
	}
	line("Namespaces", "%d", r.Namespaces)
	line("Users", "%d", r.Users)
	if r.Mirrors.Count == 0 {
		line("Mirrors", "none")
	} else {
		line("Mirrors", "%d (last success: %s, next check: %s)", r.Mirrors.Count, when(r.Mirrors.LastSuccess), when(r.Mirrors.NextCheck))
	}
	if b := r.Backups; b != nil {
		line("Backups", "every %s, last backup: %s", b.Interval, when(r.LastBackup))
	} else {
		line("Backups", "not scheduled, last backup: %s (see \"gogalaxy maintenance schedule --help\")", when(r.LastBackup))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if len(r.Problems) > 0 {
		fmt.Fprintln(w, "\nProblems:")
		for _, p := range r.Problems {
			fmt.Fprintln(w, "- "+p)
		}
	}
	return nil
}

func when(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.Local().Format(time.DateTime)
}

func size(b uint64) string {
	if b >= 1e9 {
		return fmt.Sprintf("%.1f GB", float64(b)/1e9)
	}
	return fmt.Sprintf("%.1f MB", float64(b)/1e6)
}

// probe asks the server on this computer for its API.
func probe(ctx context.Context, cfg *config.Config) (url string, err error) {
	local := *cfg
	local.Server.PublicURL = "" // may lead to a reverse proxy
	url, _ = clientURL(&local)
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			// No Proxy: this is a direct connection. The certificate is for the
			// public name of the server, and nothing secret is sent.
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // see above
		},
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+cfg.API.Prefix+"/", nil)
	if err != nil {
		return url, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return url, err
	}
	defer resp.Body.Close()
	var doc struct {
		Versions map[string]string `json:"available_versions"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil || len(doc.Versions) == 0 {
		return url, fmt.Errorf("%s answers with status %d, but it is not gogalaxy", url, resp.StatusCode)
	}
	return url, nil
}

func init() { rootCmd.AddCommand(newStatusCmd()) }
