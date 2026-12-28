package main

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"
)

type CustomAttestationPayload struct {
	*CommonAttestationPayload
	TypeName        string `json:"type_name"`
	AttestationData any    `json:"attestation_data"`
}

type attestCustomOptions struct {
	*CommonAttestationOptions
	attestationDataFile   string
	attestationDataAsList bool
	payload               CustomAttestationPayload
}

const attestCustomShortDesc = `Report a custom attestation to an artifact or a trail in a Kosli flow. `

const attestCustomLongDesc = attestCustomShortDesc + `
The name of the custom attestation type is specified using the ^--type^ flag.
The path to the JSON or YAML file the custom type will evaluate is specified using the ^--attestation-data^ flag.
A ^.yaml^ or ^.yml^ file is converted to JSON before it is sent: dates and timestamps stay strings exactly as written,
^yes^, ^no^, ^on^ and ^off^ stay strings, and aliases and merge keys are resolved. Duplicate keys are an error.
A YAML file with several documents needs ^--attestation-data-as-list^, which sends the documents as a JSON list.
` + attestationBindingDesc + `

` + kosliIgnoreDesc + `

` + commitDescription

const attestCustomExample = `
# report a custom attestation about a pre-built container image artifact (kosli finds the fingerprint):
kosli attest custom yourDockerImageName \
	--artifact-type oci \
	--type customTypeName \
	--name yourAttestationName \
	--attestation-data yourJsonFilePath \
	--flow yourFlowName \
	--trail yourTrailName \
	--api-token yourAPIToken \
	--org yourOrgName

# report a custom attestation about a pre-built docker artifact (you provide the fingerprint):
kosli attest custom \
	--fingerprint yourDockerImageFingerprint \
	--type customTypeName \
	--name yourAttestationName \
	--attestation-data yourJsonFilePath \
	--flow yourFlowName \
	--trail yourTrailName \
	--api-token yourAPIToken \
	--org yourOrgName

# report a custom attestation about a trail:
kosli attest custom \
	--type customTypeName \
	--name yourAttestationName \
	--attestation-data yourJsonFilePath \
	--flow yourFlowName \
	--trail yourTrailName \
	--api-token yourAPIToken \
	--org yourOrgName

# report a custom attestation about an artifact which has not been reported yet in a trail:
kosli attest custom \
	--type customTypeName \
	--name yourTemplateArtifactName.yourAttestationName \
	--attestation-data yourJsonFilePath \
	--flow yourFlowName \
	--trail yourTrailName \
	--commit yourArtifactGitCommit \
	--api-token yourAPIToken \
	--org yourOrgName

# report a custom attestation about a trail with an attachment:
kosli attest custom \
    --type customTypeName \
	--name yourAttestationName \
	--attestation-data yourJsonFilePath \
	--flow yourFlowName \
	--trail yourTrailName \
	--attachments yourAttachmentPathName \
	--api-token yourAPIToken \
	--org yourOrgName

# report a custom attestation about a trail from a multi-document YAML file (sent as a JSON list, one item per document):
kosli attest custom \
	--type customTypeName \
	--name yourAttestationName \
	--attestation-data yourYamlFilePath \
	--attestation-data-as-list \
	--flow yourFlowName \
	--trail yourTrailName \
	--api-token yourAPIToken \
	--org yourOrgName
`

func newAttestCustomCmd(out io.Writer) *cobra.Command {
	o := &attestCustomOptions{
		CommonAttestationOptions: &CommonAttestationOptions{
			fingerprintOptions: &fingerprintOptions{},
		},
		payload: CustomAttestationPayload{
			CommonAttestationPayload: &CommonAttestationPayload{},
		},
	}
	cmd := &cobra.Command{
		// Args:    cobra.MaximumNArgs(1),  // See CustomMaximumNArgs() below
		Use:     "custom [IMAGE-NAME | FILE-PATH | DIR-PATH]",
		Short:   attestCustomShortDesc,
		Long:    attestCustomLongDesc,
		Example: attestCustomExample,
		PreRunE: func(cmd *cobra.Command, args []string) error {

			err := CustomMaximumNArgs(1, args)
			if err != nil {
				return err
			}

			err = RequireGlobalFlags(global, []string{"Org", "ApiToken"})
			if err != nil {
				return errorBeforePrintingUsageUnlessLogin(cmd, err)
			}

			err = MuXRequiredFlags(cmd, []string{"fingerprint", "artifact-type"}, false)
			if err != nil {
				return err
			}

			err = ValidateSliceValues(o.redactedCommitInfo, allowedCommitRedactionValues)
			if err != nil {
				return fmt.Errorf("%s for --redact-commit-info", err.Error())
			}

			err = ValidateAttestationArtifactArg(args, o.fingerprintOptions.artifactType, o.payload.ArtifactFingerprint)
			if err != nil {
				return ErrorBeforePrintingUsage(cmd, err.Error())
			}

			return ValidateRegistryFlags(cmd, o.fingerprintOptions)

		},

		RunE: func(cmd *cobra.Command, args []string) error {
			return o.run(cmd.Context(), args)
		},
	}

	ci := WhichCI()
	addAttestationFlags(cmd, o.CommonAttestationOptions, o.payload.CommonAttestationPayload, ci)
	cmd.Flags().StringVar(&o.payload.TypeName, "type", "", attestationCustomTypeNameFlag)
	cmd.Flags().StringVar(&o.attestationDataFile, "attestation-data", "", attestationCustomDataFileFlag)
	cmd.Flags().BoolVar(&o.attestationDataAsList, "attestation-data-as-list", false, attestationCustomDataAsListFlag)

	err := RequireFlags(cmd, []string{"type", "attestation-data", "flow", "trail", "name"})
	if err != nil {
		logger.Error("failed to configure required flags: %v", err)
	}

	return cmd
}

func (o *attestCustomOptions) run(ctx context.Context, args []string) error {
	err := o.CommonAttestationOptions.run(ctx, args, o.payload.CommonAttestationPayload)
	if err != nil {
		return err
	}

	o.payload.AttestationData, err = LoadAttestationData(o.attestationDataFile, o.attestationDataAsList)
	if err != nil {
		return fmt.Errorf("failed to load attestation data. %s", err)
	}

	return newAttestationSubmitter().submit(ctx, attestationSubmission{
		flow:        o.flowName,
		trail:       o.trailName,
		slug:        "custom",
		label:       "custom:" + o.payload.TypeName,
		payload:     o.payload,
		attachments: o.attachments,
	})
}
