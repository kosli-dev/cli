package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"

	"github.com/kosli-dev/cli/internal/docgen"
	"github.com/kosli-dev/cli/internal/output"
	"github.com/kosli-dev/cli/internal/requests"
	"github.com/spf13/cobra"
)

const getAttestationShortDesc = `Get an attestation using its name or id.  `

const getAttestationLongDesc = getAttestationShortDesc + `

You can get an attestation from a trail or artifact using its name. The attestation name should be given
WITHOUT dot-notation.  
To get an attestation from a trail, specify the trail name using the ^--trail^ flag.  
To get an attestation from an artifact, specify the artifact fingerprint using the ^--fingerprint^ flag.  
These flags cannot be used together. In both cases the flow must also be specified using the ^--flow^ flag.  
If there are multiple attestations with the same name on the trail or artifact, a list of all will be returned.

You can also get an attestation by its id using the ^--attestation-id^ flag. This cannot be used with the attestation name,
or any of the ^--flow^, ^--trail^ or ^--fingerprint^ flags.
`

const getAttestationExample = `
# get an attestation by name from a trail (requires the --trail flag)
kosli get attestation attestationName \
	--flow flowName \
	--trail trailName 

# get an attestation by name from an artifact 
kosli get attestation attestationName \
	--flow flowName \
	--fingerprint fingerprint 

# get an attestation by its id
kosli get attestation --attestation-id attestationID
`

type getAttestationOptions struct {
	output        string
	flow          string
	trail         string
	fingerprint   string
	attestationID string
}

type Attestation struct {
	Name                string         `json:"attestation_name"`
	Type                string         `json:"attestation_type"`
	Compliance          bool           `json:"is_compliant"`
	ArtifactFingerprint string         `json:"artifact_fingerprint,omitempty"`
	CreatedAt           float64        `json:"created_at"`
	GitCommitInfo       *GitCommitInfo `json:"git_commit_info,omitempty"`
	HtmlUrl             string         `json:"html_url"`
}

type GitCommitInfo struct {
	Sha1      string  `json:"sha1"`
	Author    string  `json:"author"`
	Message   string  `json:"message"`
	Branch    string  `json:"branch"`
	Url       string  `json:"url,omitempty"`
	Timestamp float64 `json:"timestamp"`
}

type listAttestationsResponse struct {
	Data []Attestation `json:"data"`
}

func newGetAttestationCmd(out io.Writer) *cobra.Command {
	o := new(getAttestationOptions)
	cmd := &cobra.Command{
		Annotations: map[string]string{
			docgen.JSONOutputAPIAnnotation: "attestation/get-trail-attestation,attestation/get-artifact-attestation,attestation/list-attestations",
		},
		Use:     "attestation [ATTESTATION-NAME]",
		Short:   getAttestationShortDesc,
		Long:    getAttestationLongDesc,
		Example: getAttestationExample,
		Args:    cobra.MaximumNArgs(1),
		PreRunE: func(cmd *cobra.Command, args []string) error {
			err := RequireGlobalFlags(global, []string{"Org", "ApiToken"})
			if err != nil {
				return errorBeforePrintingUsageUnlessLogin(cmd, err)
			}
			if len(args) == 0 && o.attestationID == "" {
				return fmt.Errorf("one of ATTESTATION-NAME argument or --attestation-id flag is required")
			}
			if o.attestationID != "" {
				if len(args) > 0 {
					return fmt.Errorf("--attestation-id cannot be used when ATTESTATION-NAME is provided")
				}
				if o.flow != "" || o.trail != "" || o.fingerprint != "" {
					return fmt.Errorf("--flow, --trail, and --fingerprint flags cannot be used with --attestation-id")
				}
			} else {
				if o.flow == "" {
					return fmt.Errorf("--flow is required when using ATTESTATION-NAME")
				}
				err = MuXRequiredFlags(cmd, []string{"trail", "fingerprint"}, true)
				if err != nil {
					return fmt.Errorf("%s when using ATTESTATION-NAME", err)
				}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return o.run(cmd.Context(), out, args)
		},
	}

	cmd.Flags().StringVarP(&o.output, "output", "o", "table", outputFlag)
	cmd.Flags().StringVarP(&o.flow, "flow", "f", "", getAttestationFlowNameFlag)
	cmd.Flags().StringVarP(&o.trail, "trail", "t", "", getAttestationTrailNameFlag)
	cmd.Flags().StringVarP(&o.fingerprint, "fingerprint", "F", "", getAttestationFingerprintFlag)
	cmd.Flags().StringVar(&o.attestationID, "attestation-id", "", attestationIDFlag)

	return cmd
}

func (o *getAttestationOptions) run(ctx context.Context, out io.Writer, args []string) error {
	var url string

	base, err := neturl.JoinPath(global.Host, "api/v2/attestations", global.Org)
	if err != nil {
		return err
	}
	if o.attestationID != "" {
		q := neturl.Values{}
		q.Set("attestation_id", o.attestationID)
		url = base + "?" + q.Encode()
	} else {
		flowBase, err := neturl.JoinPath(base, o.flow)
		if err != nil {
			return err
		}
		if o.trail != "" {
			url, err = neturl.JoinPath(flowBase, "trail", o.trail, args[0])
			if err != nil {
				return err
			}
		} else if o.fingerprint != "" {
			url, err = neturl.JoinPath(flowBase, "artifact", o.fingerprint, args[0])
			if err != nil {
				return err
			}
		}
	}

	reqParams := &requests.RequestParams{
		Context: ctx,
		Method:  http.MethodGet,
		URL:     url,
		Token:   global.ApiToken,
	}

	response, err := kosliClient.Do(reqParams)
	if err != nil {
		return err
	}

	return output.FormattedPrint(response.Body, o.output, out, 0,
		map[string]output.FormatOutputFunc{
			"table": printAttestationsAsTable,
			"json":  output.PrintJson,
		})
}

func printAttestationsAsTable(raw string, out io.Writer, pageNumber int) error {
	response := &listAttestationsResponse{}
	var attestations []Attestation

	err := json.Unmarshal([]byte(raw), &attestations)
	if err != nil {
		err = json.Unmarshal([]byte(raw), &response)
		if err != nil {
			return err
		}
		attestations = response.Data
	}

	if len(attestations) == 0 {
		logger.Info("No attestations found.")
		return nil
	}

	separator := ""
	for _, attestation := range attestations {
		rows := []string{}
		rows = append(rows, fmt.Sprintf("Name:\t%s", attestation.Name))
		rows = append(rows, fmt.Sprintf("Type:\t%s", attestation.Type))
		rows = append(rows, fmt.Sprintf("Compliance:\t%t", attestation.Compliance))

		createdAt, err := formattedTimestamp(attestation.CreatedAt, false)
		if err != nil {
			return err
		}
		rows = append(rows, fmt.Sprintf("Created at:\t%s", createdAt))

		if attestation.ArtifactFingerprint != "" {
			rows = append(rows, fmt.Sprintf("Artifact fingerprint:\t%s", attestation.ArtifactFingerprint))
		}
		if attestation.GitCommitInfo != nil {
			rows = append(rows, "Git Commit Info:")
			rows = append(rows, fmt.Sprintf("    Sha1:\t%s", attestation.GitCommitInfo.Sha1))
			rows = append(rows, fmt.Sprintf("    Author:\t%s", attestation.GitCommitInfo.Author))
			rows = append(rows, fmt.Sprintf("    Branch:\t%s", attestation.GitCommitInfo.Branch))
			rows = append(rows, fmt.Sprintf("    Commit URL:\t%s", attestation.GitCommitInfo.Url))
			timestamp, err := formattedTimestamp(attestation.GitCommitInfo.Timestamp, false)
			if err != nil {
				return err
			}
			rows = append(rows, fmt.Sprintf("    Timestamp:\t%s", timestamp))
		}

		if attestation.HtmlUrl != "" {
			rows = append(rows, fmt.Sprintf("Attestation URL:\t%s", attestation.HtmlUrl))
		}

		fmt.Print(separator)
		separator = "\n"
		tabFormattedPrint(out, []string{}, rows)
	}
	return nil
}
