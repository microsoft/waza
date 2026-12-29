package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

func configureCommandHelp(root *cobra.Command) func() error {
	root.InitDefaultHelpCmd()
	help, _, _ := root.Find([]string{"help"})
	resolveTopic := func(args []string) (*cobra.Command, error) {
		target, remaining, lookupErr := root.Find(args)
		if lookupErr != nil || len(remaining) != 0 {
			return nil, fmt.Errorf("unknown help topic %q; see %s --help", args, target.CommandPath())
		}
		return target, nil
	}
	help.SilenceErrors = true
	help.Args = func(_ *cobra.Command, args []string) error {
		_, err := resolveTopic(args)
		return err
	}
	help.Run = nil
	help.RunE = func(_ *cobra.Command, args []string) error {
		target, err := resolveTopic(args)
		if err != nil {
			return err
		}
		target.InitDefaultHelpFlag()
		target.InitDefaultVersionFlag()
		return target.Help()
	}

	showHelp := root.HelpFunc()
	var dispatchErr error
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		// Cobra requests help for non-runnable commands before it validates
		// positional arguments. A leftover operand is an unresolved subcommand.
		remaining := cmd.Flags().Args()
		if !cmd.Runnable() && len(remaining) != 0 {
			dispatchErr = fmt.Errorf("unknown command %q for %q; see %s --help", remaining[0], cmd.CommandPath(), cmd.CommandPath())
			return
		}
		if cmd == help {
			if _, dispatchErr = resolveTopic(remaining); dispatchErr != nil {
				return
			}
		}
		showHelp(cmd, args)
	})
	return func() error { return dispatchErr }
}

func leadingFlagError(root *cobra.Command, args []string) error {
	if _, _, err := root.Find(args); err == nil {
		return nil
	}
	// Cobra's discovery treats a bare unknown flag as consuming the next
	// token. Check leading flags before accepting the resulting root miss.
	root.InitDefaultHelpFlag()
	root.InitDefaultVersionFlag()
	flags := root.Flags()
	flags.SetInterspersed(false)
	defer flags.SetInterspersed(true)
	return root.ParseFlags(args)
}
