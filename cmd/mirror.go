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
				return addMirror(cmd, a, kind, ns, name, in)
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

// addMirror creates or changes a mirror and checks it.
func addMirror(cmd *cobra.Command, a *app, kind, ns, name string, in service.MirrorSettings) error {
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
}

func newMirrorRequirementsCmd() *cobra.Command {
	var in service.MirrorSettings
	var deps bool
	cmd := &cobra.Command{
		Use:   "requirements <requirements.yml>",
		Short: "Mirror the collections and roles in a requirements.yml",
		Long: `Mirror the collections and roles in a requirements.yml of ansible-galaxy.

For an entry with a version (range), the highest version in the range is
mirrored, also when newer ones appear. For other entries that is the latest
versions, as with "mirror collection" and "mirror role". Mirrors that exist
already are extended, never reduced. Git repositories, URLs and files are skipped.`,
		Example: "  gogalaxy mirror requirements requirements.yml --with-dependencies",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			reqs, skipped, err := service.ParseRequirements(data)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("with-dependencies") {
				in.Dependencies = &deps
			}
			a, err := openApp()
			if err != nil {
				return err
			}
			defer a.Close()
			failed := 0
			for _, r := range reqs {
				if cmd.Context().Err() != nil {
					return cmd.Context().Err()
				}
				set := in
				set.Range = r.Version
				if r.Source != "" {
					set.Source = r.Source
				}
				if err := addMirror(cmd, a, r.Kind, r.Namespace, r.Name, set); err != nil {
					fmt.Fprintf(os.Stderr, "%s %s.%s: %v\n", r.Kind, r.Namespace, r.Name, err)
					failed++
				}
			}
			for _, s := range skipped {
				fmt.Printf("%s: skipped, it is not on a Galaxy server\n", s)
			}
			if failed > 0 {
				return fmt.Errorf("%d of %d failed", failed, len(reqs))
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&in.Source, "source", "", "URL of the Galaxy server for entries without a source (default: mirror.source, https://galaxy.ansible.com)")
	f.StringVar(&in.Interval, "interval", "", "time between checks, e.g. 12h, 1d or 2w (default: mirror.interval, 1w)")
	f.BoolVar(&deps, "with-dependencies", false, "also mirror what the collections and roles depend on")
	return cmd
}

// mirrorVersions describes which versions m follows.
func mirrorVersions(m, effective *model.Mirror) string {
	var out []string
	if !m.RangesOnly {
		out = append(out, fmt.Sprintf("latest %d", effective.Versions))
	}
	return strings.Join(append(out, m.Ranges...), " and ")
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
				fmt.Fprintf(tw, "%s\t%s.%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", m.Kind, m.Namespace, m.Name, e.Source,
					mirrorVersions(m, e), deps, e.Interval, last, a.svc.MirrorDue(m).Local().Format(time.DateTime), status)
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
	mirrorCmd.AddCommand(newMirrorSetCmd(model.MirrorCollection), newMirrorSetCmd(model.MirrorRole), newMirrorRequirementsCmd(),
		newMirrorListCmd(), newMirrorSyncCmd(), newMirrorRemoveCmd())
	rootCmd.AddCommand(mirrorCmd)
}
