package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"strconv"
	"strings"

	"github.com/kosli-dev/cli/internal/docgen"
	"github.com/kosli-dev/cli/internal/output"
	"github.com/kosli-dev/cli/internal/requests"
	"github.com/spf13/cobra"
)

const listTrailsShortDesc = `List Trails of an org.`

const listTrailsLongDesc = listTrailsShortDesc +
	`The list can be filtered by flow, flow tag and artifact fingerprint. ` +
	`When multiple filters are provided, only trails matching all specified criteria are returned. ` +
	`The results are paginated and ordered from latest to oldest.`

const listTrailsExample = `
# get a paginated list of trails for a flow:
kosli list trails \
	--flow yourFlowName \
	--api-token yourAPIToken \
	--org yourOrgName

# list the most recent 30 trails for a flow:
kosli list trails \
	--flow yourFlowName \
	--page-limit 30 \
	--api-token yourAPIToken \
	--org yourOrgName

# show the second page of trails for a flow:
kosli list trails \
	--flow yourFlowName \
	--page-limit 30 \
	--page 2 \
	--api-token yourAPIToken \
	--org yourOrgName

# get a paginated list of trails for a flow (in JSON):
kosli list trails \
	--flow yourFlowName \
	--api-token yourAPIToken \
	--org yourOrgName \
	--output json

# get a paginated list of trails across all flows that contain an artifact with the provided fingerprint (in JSON):
kosli list trails \
	--fingerprint yourArtifactFingerprint \
	--api-token yourAPIToken \
	--org yourOrgName \
	--output json 

	# get a paginated list of trails across all flows tagged with the provided key-value pair:
kosli list trails \
	--flow-tag team=backend \
	--api-token yourAPIToken \
	--org yourOrgName
`

type listTrailsOptions struct {
	listOptions
	flowName    string
	fingerprint string
	flowTag     string
}

func (o *listTrailsOptions) validate(cmd *cobra.Command) error {
	if err := o.listOptions.validate(cmd); err != nil {
		return err
	}
	if o.flowTag != "" && !strings.Contains(o.flowTag, "=") {
		return ErrorBeforePrintingUsage(cmd, "flag '--flow-tag' must be in the format of key=value")
	}
	return nil
}

type Trail struct {
	Name            string `json:"name"`
	Description     string `json:"description"`
	ComplianceState string `json:"compliance_state"`
}

type Pagination struct {
	Page      float64 `json:"page"`
	PageCount float64 `json:"page_count"`
	Total     float64 `json:"total"`
}

type listTrailsResponse struct {
	Data       []Trail    `json:"data"`
	Pagination Pagination `json:"pagination"`
}

func newListTrailsCmd(out io.Writer) *cobra.Command {
	o := new(listTrailsOptions)
	cmd := &cobra.Command{
		Annotations: map[string]string{
			docgen.JSONOutputAPIAnnotation: "trails/list-trails-for-organization",
		},
		Use:     "trails",
		Short:   listTrailsShortDesc,
		Long:    listTrailsLongDesc,
		Example: listTrailsExample,
		Args:    cobra.NoArgs,
		PreRunE: func(cmd *cobra.Command, args []string) error {
			err := RequireGlobalFlags(global, []string{"Org", "ApiToken"})
			if err != nil {
				return errorBeforePrintingUsageUnlessLogin(cmd, err)
			}
			return o.validate(cmd)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return o.run(cmd.Context(), out)
		},
	}

	cmd.Flags().StringVarP(&o.flowName, "flow", "f", "", flowNameFlagOptional)
	cmd.Flags().StringVarP(&o.fingerprint, "fingerprint", "F", "", fingerprintInTrailsFlag)
	cmd.Flags().StringVarP(&o.flowTag, "flow-tag", "t", "", flowTagFlag)
	addListFlags(cmd, &o.listOptions, 20)

	return cmd
}

func (o *listTrailsOptions) run(ctx context.Context, out io.Writer) error {
	base, err := neturl.JoinPath(global.Host, "api/v2/trails", global.Org)
	if err != nil {
		return err
	}
	q := neturl.Values{}
	q.Set("per_page", strconv.Itoa(o.pageLimit))
	q.Set("page", strconv.Itoa(o.pageNumber))
	if o.flowName != "" {
		q.Set("flow", o.flowName)
	}
	if o.fingerprint != "" {
		q.Set("fingerprint", o.fingerprint)
	}
	if o.flowTag != "" {
		q.Set("flow_tag", o.flowTag)
	}
	url := base + "?" + q.Encode()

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

	return output.FormattedPrint(response.Body, o.output, out, o.pageNumber,
		map[string]output.FormatOutputFunc{
			"table": printTrailsListAsTable,
			"json":  output.PrintJson,
		})
}

func printTrailsListAsTable(raw string, out io.Writer, page int) error {
	response := &listTrailsResponse{}
	err := json.Unmarshal([]byte(raw), response)
	if err != nil {
		return err
	}
	trails := response.Data

	if len(trails) == 0 {
		msg := "No trails were found"
		if page != 1 {
			msg = fmt.Sprintf("%s at page number %d", msg, page)
		}
		logger.Info("%s.", msg)
		return nil
	}

	header := []string{"NAME", "DESCRIPTION", "COMPLIANCE"}
	rows := []string{}
	for _, trail := range trails {
		row := fmt.Sprintf("%s\t%s\t%s", trail.Name, trail.Description, trail.ComplianceState)
		rows = append(rows, row)
	}
	pagination := response.Pagination
	paginationInfo := fmt.Sprintf("\nShowing page %.0f of %.0f, total %.0f items", pagination.Page, pagination.PageCount, pagination.Total)
	rows = append(rows, paginationInfo)

	tabFormattedPrint(out, header, rows)

	return nil
}
