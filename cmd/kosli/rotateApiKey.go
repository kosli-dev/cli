package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/kosli-dev/cli/internal/docgen"
	"github.com/kosli-dev/cli/internal/output"
	"github.com/kosli-dev/cli/internal/requests"
	"github.com/spf13/cobra"
)

const rotateApiKeyShortDesc = `Rotate one or more API keys for a service account, or your own personal API keys.`

const rotateApiKeyLongDesc = rotateApiKeyShortDesc + `

A new API key is generated immediately. The old key remains valid for a grace period to
allow time to update dependent systems; that grace period has a standard length unless
overridden with ^--grace-period-hours^. The new key value is only returned once, so make
sure to store it securely.

With ^--personal^ and an API key as ^--api-token^, you can rotate only that key and keys
created with it, and the rotated key expires no later than that key. To get a key that
outlives it, create one from your profile page in the Kosli app.`

const rotateApiKeyExample = `
# rotate an API key for a service account:
kosli rotate api-key yourApiKeyID \
	--service-account yourServiceAccountName \
	--api-token yourAPIToken \
	--org yourOrgName

# rotate multiple API keys at once:
kosli rotate api-key keyID1 keyID2 \
	--service-account yourServiceAccountName \
	--api-token yourAPIToken \
	--org yourOrgName

# rotate an API key, keeping the old key valid for 48 hours:
kosli rotate api-key yourApiKeyID \
	--grace-period-hours 48 \
	--service-account yourServiceAccountName \
	--api-token yourAPIToken \
	--org yourOrgName

# rotate one of your own personal API keys:
kosli rotate api-key yourApiKeyID \
	--personal \
	--api-token yourAPIToken
`

type rotateApiKeyOptions struct {
	owner               apiKeyOwner
	expiresAt           string
	gracePeriodHours    int
	gracePeriodHoursSet bool
	output              string
	payload             rotateApiKeyPayload
}

type rotateApiKeyPayload struct {
	GracePeriodHours *int   `json:"grace_period_hours,omitempty"`
	ExpiresAt        *int64 `json:"expires_at,omitempty"`
}

func newRotateApiKeyCmd(out io.Writer) *cobra.Command {
	o := new(rotateApiKeyOptions)
	cmd := &cobra.Command{
		Annotations: map[string]string{
			docgen.JSONOutputAPIAnnotation:    "service-accounts/rotate-an-api-key-for-a-service-account,user/rotate-a-personal-api-key",
			docgen.JSONOutputSourceAnnotation: docgen.JSONOutputSourceDerived,
		},
		Use:     "api-key KEY-ID [KEY-ID...]",
		Aliases: []string{"ak"},
		Short:   rotateApiKeyShortDesc,
		Long:    rotateApiKeyLongDesc,
		Example: rotateApiKeyExample,
		Args:    cobra.MinimumNArgs(1),
		PreRunE: func(cmd *cobra.Command, args []string) error {
			if err := o.owner.validate(); err != nil {
				return ErrorBeforePrintingUsage(cmd, err.Error())
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			o.gracePeriodHoursSet = cmd.Flags().Changed("grace-period-hours")
			return o.run(cmd.Context(), out, args)
		},
	}

	o.owner.addFlags(cmd)
	cmd.Flags().StringVarP(&o.expiresAt, "expires-at", "e", "", rotateApiKeyExpiresAtFlag)
	cmd.Flags().IntVarP(&o.gracePeriodHours, "grace-period-hours", "g", 0, apiKeyGracePeriodHoursFlag)
	cmd.Flags().StringVarP(&o.output, "output", "o", "table", outputFlag)
	addDryRunFlag(cmd)

	return cmd
}

func (o *rotateApiKeyOptions) run(ctx context.Context, out io.Writer, args []string) error {
	// Only send grace_period_hours when the user explicitly set it; otherwise
	// let the server apply its own default.
	if o.gracePeriodHoursSet {
		o.payload.GracePeriodHours = &o.gracePeriodHours
	}
	if o.expiresAt != "" {
		expiresAt, err := parseExpiresAt(o.expiresAt)
		if err != nil {
			return err
		}
		o.payload.ExpiresAt = &expiresAt
	}

	// Rotated key values are only returned once, so collect each successful
	// response and print what we have even if a later key fails (rather than
	// losing the new keys that were already rotated).
	keys := make([]json.RawMessage, 0, len(args))
	var runErr error
	for _, keyID := range args {
		url, err := o.owner.url(keyID, "rotate")
		if err != nil {
			runErr = err
			break
		}

		reqParams := &requests.RequestParams{
			Context: ctx,
			Method:  http.MethodPost,
			URL:     url,
			Payload: o.payload,
			DryRun:  global.DryRun,
			Token:   global.ApiToken,
		}
		response, err := kosliClient.Do(reqParams)
		if err != nil {
			runErr = fmt.Errorf("failed to rotate API key: %w", err)
			break
		}
		if !global.DryRun {
			keys = append(keys, json.RawMessage(response.Body))
		}
	}

	if !global.DryRun && len(keys) > 0 {
		raw, err := json.Marshal(keys)
		if err != nil {
			return err
		}
		if err := output.FormattedPrint(string(raw), o.output, out, 0,
			map[string]output.FormatOutputFunc{
				"table": printApiKeysAsTable,
				"json":  output.PrintJson,
			}); err != nil {
			return err
		}
	}

	return runErr
}
