// SPDX-FileCopyrightText: Copyright (C) 2019  Dinko Korunic
// SPDX-License-Identifier: GPL-3.0-only

//go:build darwin

package cmd

import (
	"fmt"
	"os"
	"time"

	"github.com/dkorunic/iSMC/internal/output"
	"github.com/spf13/cobra"
)

var (
	OutputFlag string
	// WatchFlag, when positive, keeps re-reading sensors at this interval.
	WatchFlag time.Duration
)

// rootCmd represents the base command when called without any subcommands.
var rootCmd = &cobra.Command{
	Use:   "iSMC",
	Short: "Apple SMC information tool",
	Long: `Apple SMC CLI tool that can decode and display temperature, fans, battery, power, voltage and current
information for various hardware in your Apple Mac hardware.`,
	// An explicit --watch 0 turns off the table view's default refresh.
	PersistentPreRun: func(cmd *cobra.Command, _ []string) {
		if WatchFlag == 0 && cmd.Flags().Changed("watch") {
			WatchFlag = output.NoRefresh
		}
	},
	Run: func(cmd *cobra.Command, args []string) {
		allCmd.Run(cmd, args)
	},
}

// Execute runs the root Cobra command and exits with a non-zero status on error.
func Execute() {
	err := rootCmd.Execute()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// init registers the persistent --output, --watch and --nochart flags on the root command.
func init() {
	rootCmd.PersistentFlags().StringVarP(&OutputFlag, "output", "o", "table", "Output format (ascii, table, json, influx)")
	rootCmd.PersistentFlags().DurationVarP(&WatchFlag, "watch", "w", 0,
		"Re-read sensors every interval (e.g. 5s); the table view refreshes in place (default 2s, 0 turns it off), other outputs re-print")
	rootCmd.PersistentFlags().BoolVarP(&output.NoChart, "nochart", "n", false,
		"Start the table view with the history chart hidden (c shows it)")
}
