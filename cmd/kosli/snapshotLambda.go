package main

import (
	"context"
	"fmt"
	"io"

	"github.com/kosli-dev/cli/internal/aws"
	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/filters"
	"github.com/spf13/cobra"
)

const snapshotLambdaShortDesc = `Report a snapshot of artifacts deployed as one or more AWS Lambda functions and their digests to Kosli.`

const snapshotLambdaLongDesc = snapshotLambdaShortDesc + `  
Skip ^--function-names^ and ^--function-names-regex^ to report all functions in a given AWS account. Or use ^--exclude^ and/or ^--exclude-regex^ to report all functions excluding some.` + awsAuthDesc

const snapshotLambdaExample = `
# report all Lambda functions running in an AWS account (AWS auth provided in env variables):
export AWS_REGION=yourAWSRegion
export AWS_ACCESS_KEY_ID=yourAWSAccessKeyID
export AWS_SECRET_ACCESS_KEY=yourAWSSecretAccessKey

kosli snapshot lambda yourEnvironmentName \
	--api-token yourAPIToken \
	--org yourOrgName

# report all (excluding some) Lambda functions running in an AWS account (AWS auth provided in env variables):
export AWS_REGION=yourAWSRegion
export AWS_ACCESS_KEY_ID=yourAWSAccessKeyID
export AWS_SECRET_ACCESS_KEY=yourAWSSecretAccessKey

kosli snapshot lambda yourEnvironmentName \
    --exclude function1,function2 \
	--exclude-regex "^not-wanted.*" \
	--api-token yourAPIToken \
	--org yourOrgName

# report what is running in the latest version of an AWS Lambda function (AWS auth provided in env variables):
export AWS_REGION=yourAWSRegion
export AWS_ACCESS_KEY_ID=yourAWSAccessKeyID
export AWS_SECRET_ACCESS_KEY=yourAWSSecretAccessKey

kosli snapshot lambda yourEnvironmentName \
	--function-names yourFunctionName \
	--api-token yourAPIToken \
	--org yourOrgName

# report what is running in the latest version of AWS Lambda functions that match a name regex:
export AWS_REGION=yourAWSRegion
export AWS_ACCESS_KEY_ID=yourAWSAccessKeyID
export AWS_SECRET_ACCESS_KEY=yourAWSSecretAccessKey

kosli snapshot lambda yourEnvironmentName \
	--function-names-regex yourFunctionNameRegexPattern \
	--api-token yourAPIToken \
	--org yourOrgName

# report what is running in the latest version of multiple AWS Lambda functions (AWS auth provided in env variables):
export AWS_REGION=yourAWSRegion
export AWS_ACCESS_KEY_ID=yourAWSAccessKeyID
export AWS_SECRET_ACCESS_KEY=yourAWSSecretAccessKey

kosli snapshot lambda yourEnvironmentName \
	--function-names yourFirstFunctionName,yourSecondFunctionName \
	--api-token yourAPIToken \
	--org yourOrgName

# report what is running in the latest version of an AWS Lambda function (AWS auth provided in flags):
kosli snapshot lambda yourEnvironmentName \
	--function-names yourFunctionName \
	--aws-key-id yourAWSAccessKeyID \
	--aws-secret-key yourAWSSecretAccessKey \
	--aws-region yourAWSRegion \
	--api-token yourAPIToken \
	--org yourOrgName
`

type snapshotLambdaOptions struct {
	functionVersion string
	filter          *filters.ResourceFilterOptions
	awsStaticCreds  *aws.AWSStaticCreds
	generic         bool
}

func newSnapshotLambdaCmd(out io.Writer) *cobra.Command {
	o := new(snapshotLambdaOptions)
	o.awsStaticCreds = new(aws.AWSStaticCreds)
	o.filter = new(filters.ResourceFilterOptions)
	cmd := &cobra.Command{
		Use:     "lambda ENVIRONMENT-NAME",
		Short:   snapshotLambdaShortDesc,
		Long:    snapshotLambdaLongDesc,
		Example: snapshotLambdaExample,
		Args:    cobra.ExactArgs(1),
		PreRunE: func(cmd *cobra.Command, args []string) error {
			err := RequireGlobalFlags(global, []string{"Org", "ApiToken"})
			if err != nil {
				return errorBeforePrintingUsageUnlessLogin(cmd, err)
			}

			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return o.run(cmd.Context(), args)
		},
	}

	addResourceFilterFlags(cmd, o.filter, filterFlags{
		include:      filterFlag{name: "function-names", usage: functionNamesFlag},
		oldInclude:   filterFlag{name: "function-name", usage: functionNameFlag},
		includeRegex: filterFlag{name: "function-names-regex", usage: functionNamesRegexFlag},
		exclude:      filterFlag{name: "exclude", usage: excludeFlag},
		excludeRegex: filterFlag{name: "exclude-regex", usage: excludeRegexFlag},
	})
	cmd.Flags().StringVar(&o.functionVersion, "function-version", "", functionVersionFlag)
	addAWSAuthFlags(cmd, o.awsStaticCreds)
	addGenericFlag(cmd, &o.generic)
	addDryRunFlag(cmd)

	err := DeprecateFlags(cmd, map[string]string{
		"function-name":    "use --function-names instead",
		"function-version": "--function-version is no longer supported. It will be removed in a future release.",
	})
	if err != nil {
		logger.Error("failed to configure deprecated flags: %v", err)
	}

	return cmd
}

func (o *snapshotLambdaOptions) run(ctx context.Context, args []string) error {
	if o.generic {
		return o.runGeneric(ctx, args)
	}
	envName := args[0]
	return newSnapshotReporter().reportGenericOrTyped(ctx, envName, "lambda", func() (snapshotReports, error) {
		reports, err := o.awsStaticCreds.GetLambdaReports(ctx, o.filter, logger)
		if err != nil {
			return snapshotReports{}, err
		}
		return snapshotReports{
			generic:  envreport.FullReport(reports.Workloads),
			typed:    &aws.LambdaEnvRequest{Artifacts: reports.LambdaData},
			reported: fmt.Sprintf("%d lambda functions were reported to environment %s", len(reports.LambdaData), envName),
		}, nil
	})
}
