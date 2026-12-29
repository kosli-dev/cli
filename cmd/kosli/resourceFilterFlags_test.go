package main

import (
	"errors"
	"testing"

	"github.com/kosli-dev/cli/internal/filters"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

var probeFilterFlags = resourceFilterFlags{
	include:      filterFlag{name: "things", shorthand: "n", usage: "things to report"},
	includeRegex: filterFlag{name: "things-regex", usage: "patterns to report"},
	exclude:      filterFlag{name: "exclude-things", shorthand: "x", usage: "things to leave out"},
	excludeRegex: filterFlag{name: "exclude-things-regex", usage: "patterns to leave out"},
}

func TestResourceFilterFlagsFillTheFilter(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want filters.ResourceFilterOptions
	}{
		{
			name: "include by name and by pattern",
			args: []string{"--things", "a,b", "--things-regex", "^c"},
			want: filters.ResourceFilterOptions{
				IncludeNames: []string{"a", "b"}, IncludeNamesRegex: []string{"^c"},
				ExcludeNames: []string{}, ExcludeNamesRegex: []string{},
			},
		},
		{
			name: "exclude by name and by pattern, with a shorthand",
			args: []string{"-x", "a", "--exclude-things-regex", "^b,^c"},
			want: filters.ResourceFilterOptions{
				IncludeNames: []string{}, IncludeNamesRegex: []string{},
				ExcludeNames: []string{"a"}, ExcludeNamesRegex: []string{"^b", "^c"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := filters.ResourceFilterOptions{}
			require.NoError(t, preRunFiltered(t, &cobra.Command{Use: "probe"}, &filter, tc.args))
			require.Equal(t, tc.want, filter)
		})
	}
}

func TestResourceFilterFlagsAreChecked(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "include and exclude",
			args:    []string{"--things", "a", "--exclude-things", "b"},
			wantErr: "only one of --things, --exclude-things is allowed",
		},
		{
			name:    "include and exclude by pattern",
			args:    []string{"--things", "a", "--exclude-things-regex", "b"},
			wantErr: "only one of --things, --exclude-things-regex is allowed",
		},
		{
			name:    "include by pattern and exclude",
			args:    []string{"--things-regex", "a", "--exclude-things", "b"},
			wantErr: "only one of --things-regex, --exclude-things is allowed",
		},
		{
			name:    "include by pattern and exclude by pattern",
			args:    []string{"--things-regex", "a", "--exclude-things-regex", "b"},
			wantErr: "only one of --things-regex, --exclude-things-regex is allowed",
		},
		{
			name:    "a broken include pattern after a good one",
			args:    []string{"--things-regex", "^ok,oops["},
			wantErr: "invalid --things-regex pattern 'oops[': error parsing regexp: missing closing ]: `[`",
		},
		{
			name:    "a broken exclude pattern",
			args:    []string{"--exclude-things-regex", "oops["},
			wantErr: "invalid --exclude-things-regex pattern 'oops[': error parsing regexp: missing closing ]: `[`",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ownRan := false
			withOwn := &cobra.Command{Use: "probe", PreRunE: func(*cobra.Command, []string) error {
				ownRan = true
				return nil
			}}
			require.EqualError(t, preRunFiltered(t, withOwn, &filters.ResourceFilterOptions{}, tc.args), tc.wantErr)
			require.True(t, ownRan, "the command's own checks run first")

			withoutOwn := &cobra.Command{Use: "probe"}
			require.EqualError(t, preRunFiltered(t, withoutOwn, &filters.ResourceFilterOptions{}, tc.args), tc.wantErr)
		})
	}
}

func TestResourceFilterFlagsReportTheCommandsOwnErrorFirst(t *testing.T) {
	errOwn := errors.New("own check failed")
	cmd := &cobra.Command{Use: "probe", PreRunE: func(*cobra.Command, []string) error { return errOwn }}
	err := preRunFiltered(t, cmd, &filters.ResourceFilterOptions{}, []string{"--things-regex", "oops["})
	require.ErrorIs(t, err, errOwn)
}

func TestResourceFilterFlagsWithAnOlderIncludeFlag(t *testing.T) {
	flags := probeFilterFlags
	flags.oldInclude = filterFlag{name: "thing", shorthand: "T", usage: "a thing to report"}

	for _, tc := range []struct {
		name    string
		args    []string
		want    []string
		wantErr string
	}{
		{name: "it fills the included names", args: []string{"-T", "a"}, want: []string{"a"}},
		{name: "the newer flag still does", args: []string{"--things", "a"}, want: []string{"a"}},
		{name: "it combines with patterns", args: []string{"--thing", "a", "--things-regex", "^b"}, want: []string{"a"}},
		{
			name:    "with the newer flag",
			args:    []string{"--thing", "a", "--things", "b"},
			wantErr: "only one of --thing, --things, --exclude-things is allowed",
		},
		{
			name:    "with exclude",
			args:    []string{"--thing", "a", "--exclude-things", "b"},
			wantErr: "only one of --thing, --things, --exclude-things is allowed",
		},
		{
			name:    "with exclude by pattern",
			args:    []string{"--thing", "a", "--exclude-things-regex", "b"},
			wantErr: "only one of --thing, --things, --exclude-things-regex is allowed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := filters.ResourceFilterOptions{}
			err := preRunFilteredBy(t, flags, &cobra.Command{Use: "probe"}, &filter, tc.args)
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, filter.IncludeNames)
		})
	}
}

// preRunFiltered adds the filter flags to cmd, parses args and returns what the
// checks before the run say.
func preRunFiltered(t *testing.T, cmd *cobra.Command, filter *filters.ResourceFilterOptions, args []string) error {
	t.Helper()
	return preRunFilteredBy(t, probeFilterFlags, cmd, filter, args)
}

func preRunFilteredBy(t *testing.T, flags resourceFilterFlags, cmd *cobra.Command, filter *filters.ResourceFilterOptions, args []string) error {
	t.Helper()
	addResourceFilterFlags(cmd, filter, flags)
	require.NoError(t, cmd.ParseFlags(args))
	return cmd.PreRunE(cmd, cmd.Flags().Args())
}
