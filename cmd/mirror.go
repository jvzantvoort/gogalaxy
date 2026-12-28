package cmd

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/service"
)

var mirrorCmd = &cobra.Command{
	Use:   "mirror",
	Short: "Mirror collections and roles from another Galaxy server",
	Long: `Mirror selected collections and roles from another Galaxy server.

"mirror collection" and "mirror role" import the latest versions right away
and register the mirror. The server ("gogalaxy serve") then checks the source
periodically and imports new versions. Versions that were imported earlier
are never removed. Defaults come from the "mirror" section of the
configuration.`,
}

func newMirrorSetCmd(kind string) *cobra.Command {
	var in service.MirrorSettings
	var deps bool
	cmd := &cobra.Command{
		Use:   kind + " <namespace.name>...",
		Short: "Mirror " + kind + "s, or change the settings of existing mirrors",
		Example: fmt.Sprintf("  gogalaxy mirror %[1]s %[2]s\n  gogalaxy mirror %[1]s %[2]s --with-dependencies --interval 1d --versions 5",
			kind, map[string]string{model.MirrorCollection: "netbox.netbox", model.MirrorRole: "geerlingguy.docker"}[kind]),
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("versions") && in.Versions < 1 {
				return errors.New("--versions must be at least 1")
			}
			if cmd.Flags().Changed("with-dependencies") {
				in.Dependencies = &deps
			}
			return eachMirror(args, func(a *app, ns, name string) error {
				m, created, err := a.svc.SetMirror(cmd.Context(), kind, ns, name, in)
				if err != nil {
					return err
				}
				err = syncMirror(cmd, a, m)
				if created && service.KindOf(err) == service.KindNotFound {
					// Most likely a typing error: do not keep checking for it.
					return errors.Join(err, a.svc.DeleteMirror(cmd.Context(), kind, ns, name))
				}
				if err != nil {
					return fmt.Errorf("%w\nThe mirror is registered; the server will try again", err)
				}
				return nil
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&in.Source, "source", "", "URL of the Galaxy server (default: mirror.source, https://galaxy.ansible.com)")
	f.StringVar(&in.Interval, "interval", "", "time between checks, e.g. 12h, 1d or 2w (default: mirror.interval, 1w)")
	f.IntVar(&in.Versions, "versions", 0, "number of latest versions to mirror (default: mirror.versions, 3)")
	f.BoolVar(&deps, "with-dependencies", false, "also mirror the "+kind+"s that these depend on (--with-dependencies=false to stop)")
	if kind == model.MirrorCollection {
		repoFlag(cmd, &in.Repository)
	}
	return cmd
}

// eachMirror runs fn for every namespace.name in args.
func eachMirror(args []string, fn func(a *app, ns, name string) error) error {
	a, err := openApp()
	if err != nil {
		return err
	}
	defer a.Close()
	failed := 0
	for _, arg := range args {
		ns, name, err := splitFQCN(arg)
		if err == nil {
			err = fn(a, ns, name)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", arg, err)
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d failed", failed, len(args))
	}
	return nil
}

func syncMirror(cmd *cobra.Command, a *app, m *model.Mirror) error {
	res, err := a.svc.SyncMirror(cmd.Context(), m)
	if len(res.Added) > 0 {
		fmt.Printf("%s %s.%s: imported %s\n", m.Kind, m.Namespace, m.Name, strings.Join(res.Added, ", "))
	} else if err == nil {
		fmt.Printf("%s %s.%s: up to date (%s)\n", m.Kind, m.Namespace, m.Name, strings.Join(res.Present, ", "))
	}
	for _, d := range res.Dependencies {
		fmt.Printf("  dependency %s: imported\n", d)
	}
	for _, d := range res.Skipped {
		fmt.Printf("  dependency %s: skipped, it is not on a Galaxy server\n", d)
	}
	return err
}

func newMirrorListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List mirrors and the result of their last check",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			defer a.Close()
			all, err := a.svc.ListMirrors(cmd.Context())
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "KIND\tNAME\tSOURCE\tVERSIONS\tDEPENDENCIES\tINTERVAL\tLAST SUCCESS\tNEXT CHECK\tLAST ERROR")
			for _, m := range all {
				e := a.svc.EffectiveMirror(m)
				last, status, deps := "never", "-", "no"
				if m.Dependencies {
					deps = "yes"
				}
				if !m.LastSuccess.IsZero() {
					last = m.LastSuccess.Local().Format(time.DateTime)
				}
				if m.LastError != "" {
					status = strings.ReplaceAll(m.LastError, "\n", "; ")
				}
				fmt.Fprintf(tw, "%s\t%s.%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\n", m.Kind, m.Namespace, m.Name, e.Source,
					e.Versions, deps, e.Interval, last, a.svc.MirrorDue(m).Local().Format(time.DateTime), status)
			}
			return tw.Flush()
		},
	}
}

func newMirrorSyncCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "sync",
		Short: "Check all mirrors now",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			defer a.Close()
			all, err := a.svc.ListMirrors(cmd.Context())
			if err != nil {
				return err
			}
			failed := 0
			for _, m := range all {
				if err := syncMirror(cmd, a, m); err != nil {
					fmt.Fprintf(os.Stderr, "%s %s.%s: %v\n", m.Kind, m.Namespace, m.Name, err)
					failed++
				}
			}
			if failed > 0 {
				return fmt.Errorf("%d of %d failed", failed, len(all))
			}
			return nil
		},
	}
}

func newMirrorRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:       "remove collection|role <namespace.name>...",
		Aliases:   []string{"rm"},
		Short:     "Stop mirroring; content that was imported is kept",
		Args:      cobra.MinimumNArgs(2),
		ValidArgs: []string{model.MirrorCollection, model.MirrorRole},
		RunE: func(cmd *cobra.Command, args []string) error {
			kind := args[0]
			if kind != model.MirrorCollection && kind != model.MirrorRole {
				return fmt.Errorf("expected collection or role, got %q", kind)
			}
			return eachMirror(args[1:], func(a *app, ns, name string) error {
				if err := a.svc.DeleteMirror(cmd.Context(), kind, ns, name); err != nil {
					return err
				}
				fmt.Printf("Stopped mirroring %s %s.%s\n", kind, ns, name)
				return nil
			})
		},
	}
}

func init() {
	mirrorCmd.AddCommand(newMirrorSetCmd(model.MirrorCollection), newMirrorSetCmd(model.MirrorRole),
		newMirrorListCmd(), newMirrorSyncCmd(), newMirrorRemoveCmd())
	rootCmd.AddCommand(mirrorCmd)
}
