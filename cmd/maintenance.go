package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/jvzantvoort/gogalaxy/internal/config"
	"github.com/jvzantvoort/gogalaxy/internal/service"
	"github.com/jvzantvoort/gogalaxy/internal/storage"
)

var maintenanceCmd = &cobra.Command{
	Use:   "maintenance",
	Short: "Create, schedule and restore backups, and check the data",
	Long: `Create, schedule and restore backups, and check the data.

A backup contains everything in the storage directory: users, tokens,
namespaces, collections, roles and mirrors. It does not contain the
configuration file. Backups are stored in backup.path, by default the
directory "backups" in the storage directory.`,
}

func openMaintenance() (*app, error) {
	cfg, err := config.Load(v)
	if err != nil {
		return nil, err
	}
	if err := checkOwner(cfg.Storage.Path); err != nil {
		return nil, err
	}
	return openApp()
}

func newBackupCmd() *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "backup",
		Short: "Create a backup; the server can keep running",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openMaintenance()
			if err != nil {
				return err
			}
			defer a.Close()
			path := output
			if path == "" {
				path, err = a.svc.CreateBackup(cmd.Context(), service.BackupManual)
			} else {
				err = a.svc.WriteBackup(cmd.Context(), path)
			}
			if err != nil {
				return err
			}
			fmt.Printf("Created %s\n", path)
			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "file to create (default: a new file in the backup directory)")
	return cmd
}

func newBackupListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the backups in the backup directory",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			a, err := openMaintenance()
			if err != nil {
				return err
			}
			defer a.Close()
			all, err := a.svc.ListBackups()
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tKIND\tCREATED\tSIZE")
			for _, b := range all {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%.1f MB\n", b.Name, b.Kind, b.Created.Local().Format(time.DateTime), float64(b.Size)/1e6)
			}
			return tw.Flush()
		},
	}
}

func newBackupScheduleCmd() *cobra.Command {
	var interval string
	var keep int
	var disable bool
	cmd := &cobra.Command{
		Use:   "schedule",
		Short: "Show, set or disable the backup schedule",
		Long: `Show, set or disable the backup schedule. Without flags the current schedule
is shown. Scheduled backups are made by the server ("gogalaxy serve"), the
first one right away. Only the newest scheduled backups are kept; other
backups are never removed.`,
		Example: "  gogalaxy maintenance schedule --interval 1d --keep 7\n  gogalaxy maintenance schedule --disable",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			f := cmd.Flags()
			if f.Changed("keep") && keep < 1 {
				return errors.New("--keep must be at least 1")
			}
			a, err := openMaintenance()
			if err != nil {
				return err
			}
			defer a.Close()
			if disable {
				if err := a.svc.DeleteBackupSchedule(cmd.Context()); err != nil {
					return err
				}
				fmt.Println("Scheduled backups are disabled; existing backups are kept")
				return nil
			}
			var b *service.BackupSchedule
			if f.Changed("interval") || f.Changed("keep") {
				b, err = a.svc.SetBackupSchedule(cmd.Context(), interval, keep)
			} else {
				b, err = a.svc.GetBackupSchedule()
			}
			if err != nil {
				return err
			}
			if b == nil {
				fmt.Println("No backups are scheduled")
				return nil
			}
			last := "never"
			if !b.LastSuccess.IsZero() {
				last = b.LastSuccess.Local().Format(time.DateTime)
			}
			next := "within a minute, when the server is running"
			if due := b.Due(); due.After(time.Now()) {
				next = due.Local().Format(time.DateTime)
			}
			fmt.Printf("Interval:     %s\nKeep:         %d\nDirectory:    %s\nLast success: %s\nNext backup:  %s\n",
				b.Interval, b.Keep, a.svc.BackupDir(), last, next)
			if b.LastError != "" {
				fmt.Printf("Last error:   %s\n", b.LastError)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&interval, "interval", "", "time between backups, e.g. 12h, 1d or 1w (default 1d)")
	f.IntVar(&keep, "keep", 0, "number of scheduled backups to keep (default 7)")
	f.BoolVar(&disable, "disable", false, "stop making scheduled backups")
	cmd.MarkFlagsMutuallyExclusive("disable", "interval")
	cmd.MarkFlagsMutuallyExclusive("disable", "keep")
	return cmd
}

func newRestoreCmd() *cobra.Command {
	var yes, noBackup bool
	cmd := &cobra.Command{
		Use:   "restore <name|file>",
		Short: "Replace all data with a backup; the server must be stopped",
		Long: `Replace all data with a backup. The argument is a name shown by "maintenance
list" or the path of a file. The server must be stopped. The backup is
verified before anything is changed, and the current data is backed up first.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openMaintenance()
			if err != nil {
				return err
			}
			defer a.Close()
			path, err := a.svc.FindBackup(args[0])
			if err != nil {
				return err
			}
			if !yes {
				if !term.IsTerminal(int(os.Stdin.Fd())) {
					return errors.New("not running interactively; use --yes to confirm")
				}
				fmt.Fprintf(os.Stderr, "Replace all data in %s with %s? [y/N] ", a.cfg.Storage.Path, path)
				line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
				if s := strings.ToLower(strings.TrimSpace(line)); s != "y" && s != "yes" {
					return errors.New("cancelled")
				}
			}
			saved, err := a.svc.Restore(cmd.Context(), path, !noBackup)
			if saved != "" {
				fmt.Printf("Saved the previous data as %s\n", saved)
			}
			if errors.Is(err, storage.ErrInUse) {
				return fmt.Errorf("%w; stop the server first (systemctl stop gogalaxy)", err)
			}
			if err != nil {
				return err
			}
			fmt.Printf("Restored %s\n", path)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	cmd.Flags().BoolVar(&noBackup, "no-backup", false, "do not back up the current data first")
	return cmd
}

func newCheckCmd() *cobra.Command {
	var repair bool
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Check that users, namespaces and roles have unique IDs",
		Long: `Check that users, namespaces and roles have unique IDs. Up to version 0.4.0
IDs could be used twice when a command ran while the server was writing. With
a duplicate role ID, "ansible-galaxy role install" can install the wrong role.
The server repairs this when it starts.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openMaintenance()
			if err != nil {
				return err
			}
			defer a.Close()
			problems, err := a.svc.CheckIDs(cmd.Context(), repair)
			for _, p := range problems {
				fmt.Println(p)
			}
			switch {
			case err != nil:
				return err
			case len(problems) == 0:
				fmt.Println("No problems found")
			case repair:
				fmt.Printf("Problems repaired: %d\n", len(problems))
			default:
				return fmt.Errorf("problems found: %d; use --repair to fix them", len(problems))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&repair, "repair", false, "give objects without a unique ID a new one")
	return cmd
}

func init() {
	maintenanceCmd.AddCommand(newBackupCmd(), newBackupListCmd(), newBackupScheduleCmd(), newRestoreCmd(),
		newCheckCmd())
	rootCmd.AddCommand(maintenanceCmd)
}
