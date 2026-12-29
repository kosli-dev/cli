package main

import (
	"fmt"
	"regexp"

	"github.com/kosli-dev/cli/internal/filters"
	"github.com/spf13/cobra"
)

type filterFlag struct {
	name      string
	shorthand string
	usage     string
}

// resourceFilterFlags names the four flags that fill a ResourceFilterOptions.
type resourceFilterFlags struct {
	include      filterFlag
	oldInclude   filterFlag // optional: an older flag that fills the same names
	includeRegex filterFlag
	exclude      filterFlag
	excludeRegex filterFlag
}

// addResourceFilterFlags adds the flags that fill o, and has cmd check them after
// its own PreRunE. Set cmd.PreRunE before the call: assigning it afterwards drops
// the filter checks.
func addResourceFilterFlags(cmd *cobra.Command, o *filters.ResourceFilterOptions, flags resourceFilterFlags) {
	add := func(target *[]string, flag filterFlag) {
		cmd.Flags().StringSliceVarP(target, flag.name, flag.shorthand, []string{}, flag.usage)
	}
	if flags.oldInclude.name != "" {
		add(&o.IncludeNames, flags.oldInclude)
	}
	add(&o.IncludeNames, flags.include)
	add(&o.IncludeNamesRegex, flags.includeRegex)
	add(&o.ExcludeNames, flags.exclude)
	add(&o.ExcludeNamesRegex, flags.excludeRegex)

	ownChecks := cmd.PreRunE
	cmd.PreRunE = func(cmd *cobra.Command, args []string) error {
		if ownChecks != nil {
			if err := ownChecks(cmd, args); err != nil {
				return err
			}
		}
		return flags.check(cmd, o)
	}
}

// check refuses an include flag used with an exclude flag or with its older name,
// and invalid patterns.
// Patterns are checked up front because a filter reports an invalid one only when
// a listed name reaches it.
func (flags resourceFilterFlags) check(cmd *cobra.Command, o *filters.ResourceFilterOptions) error {
	includes := []string{flags.include.name, flags.includeRegex.name}
	if flags.oldInclude.name != "" {
		if err := MuXRequiredFlags(cmd, []string{flags.oldInclude.name, flags.include.name}, false); err != nil {
			return err
		}
		includes = append(includes, flags.oldInclude.name)
	}
	for _, include := range includes {
		for _, exclude := range []string{flags.exclude.name, flags.excludeRegex.name} {
			if err := MuXRequiredFlags(cmd, []string{include, exclude}, false); err != nil {
				return err
			}
		}
	}
	if err := validateRegexFlag(flags.includeRegex.name, o.IncludeNamesRegex); err != nil {
		return err
	}
	return validateRegexFlag(flags.excludeRegex.name, o.ExcludeNamesRegex)
}

func validateRegexFlag(name string, patterns []string) error {
	for _, pattern := range patterns {
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("invalid --%s pattern '%s': %w", name, pattern, err)
		}
	}
	return nil
}
