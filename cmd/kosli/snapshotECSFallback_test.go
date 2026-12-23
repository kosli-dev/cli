package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	ecsTypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/kosli-dev/cli/internal/aws"
	"github.com/kosli-dev/cli/internal/filters"
	log "github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
)

const (
	billingECSTaskArn = "arn:aws:ecs:eu-west-1:123456789012:task/prod/4b1e9c7d2a6f4e0b8c3d"
	billingECSImage   = "123456789012.dkr.ecr.eu-west-1.amazonaws.com/billing:2.0.7"
	billingECSSha     = "8e4c1e13057c13e36dc878e29f014fae9957731a554f8694b682a6d57b35acd4"
)

func TestSnapshotECSSendsTheTypedReportWhenTheGenericRouteIsForbidden(t *testing.T) {
	useFakeECSBillingService(t)
	server, fake := newFakeSnapshotServer(t)
	fake.statusByPath = map[string]int{"/api/v2/environments/acme/prod/report": http.StatusForbidden}

	out, err := runSnapshotECS(t, server.URL)

	require.NoError(t, err)
	require.Equal(t, "all ECS clusters in the AWS account will be scanned\n"+
		"all ECS services in cluster [prod] will be scanned\n"+
		"[1] containers were reported to environment prod\n", out)
	require.Len(t, fake.recorded, 2)
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
	require.Equal(t, "1", fake.recorded[0].body["schema_version"])
	require.Equal(t, "/api/v2/environments/acme/prod/report/ECS", fake.recorded[1].path)
	require.Equal(t, map[string]any{"artifacts": []any{map[string]any{
		"taskArn":           billingECSTaskArn,
		"cluster_name":      "prod",
		"service_name":      "billing",
		"digests":           map[string]any{billingECSImage: billingECSSha},
		"creationTimestamp": float64(1764000000),
	}}}, fake.recorded[1].body)
}

func TestSnapshotECSGenericDoesNotFallBackWhenForbidden(t *testing.T) {
	useFakeECSBillingService(t)
	server, fake := newFakeSnapshotServer(t)
	fake.statusByPath = map[string]int{"/api/v2/environments/acme/prod/report": http.StatusForbidden}

	_, err := runSnapshotECS(t, server.URL, "--generic")

	require.ErrorContains(t, err, "HTTP 403 Forbidden")
	require.Len(t, fake.recorded, 1)
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
}

// The generic report of the tasks a typed report has just recorded has the same
// fingerprints, so the server records no second snapshot. --generic never falls
// back, so its success shows that the server takes the generic route.
func (suite *SnapshotECSTestSuite) TestSnapshotECSCmdAfterTypedAddsNoSnapshot() {
	envName := "snapshot-ecs-after-typed-env"
	CreateEnv(global.Org, envName, "ECS", suite.T())
	useFakeECSBillingService(suite.T())
	everything := &filters.ResourceFilterOptions{}
	reports, err := new(aws.AWSStaticCreds).GetEcsReports(context.Background(), everything, everything, log.NewLogger(io.Discard, io.Discard, false))
	suite.Require().NoError(err)
	reporter, _, _ := newTestSnapshotReporter(suite.T(), global.Host, false)
	reporter.org, reporter.token = global.Org, global.ApiToken
	suite.Require().NoError(reporter.report(context.Background(), envName, "ECS", collected(&aws.EcsEnvRequest{Artifacts: reports.TasksData}, "")))

	scanned := "all ECS clusters in the AWS account will be scanned\nall ECS services in cluster [prod] will be scanned\n"
	runTestCmd(suite.T(), []cmdTestCase{
		{
			name:   "snapshot ecs reports the same tasks",
			cmd:    fmt.Sprintf(`snapshot ecs %s %s`, envName, suite.defaultKosliArguments),
			golden: scanned + "[1] containers were reported to environment " + envName + "\n",
		},
		{
			name:   "snapshot ecs --generic reports the same tasks",
			cmd:    fmt.Sprintf(`snapshot ecs %s --generic %s`, envName, suite.defaultKosliArguments),
			golden: scanned + "[1] workloads were reported to environment " + envName + "\n",
		},
		{
			name:       "the typed report's snapshot holds the task",
			cmd:        fmt.Sprintf(`get snapshot %s#1 --output json %s`, envName, suite.defaultKosliArguments),
			goldenJson: []jsonCheck{{"artifacts", "length:1"}},
		},
		{
			wantError: true,
			name:      "the environment has only the typed report's snapshot",
			cmd:       fmt.Sprintf(`get snapshot %s#2 %s`, envName, suite.defaultKosliArguments),
			golden: "Error: Org: 'docs-cmd-test-user'. Snapshot '" + envName + "#2' resolves to '" +
				envName + "#2'. len(snapshots) == 1. Indexes are 1-based\n",
		},
	})
}

// runSnapshotECS runs kosli snapshot ecs for the prod environment of a Kosli
// at host, and returns what it printed.
func runSnapshotECS(t *testing.T, host string, flags ...string) (string, error) {
	t.Helper()
	args := append([]string{"snapshot", "ecs", "prod", "--host", host, "--org", "acme", "--api-token", "secret",
		"--aws-key-id", "key", "--aws-secret-key", "secret", "--aws-region", "eu-west-1"}, flags...)
	var out bytes.Buffer
	cmd, err := newRootCmd(&out, &out, args)
	require.NoError(t, err)
	cmd.SetArgs(args)
	err = cmd.ExecuteContext(context.Background())
	return out.String(), err
}

// useFakeECSBillingService makes ECS clients created during the test find one
// cluster, prod, whose billing service runs one task.
func useFakeECSBillingService(t *testing.T) {
	t.Helper()
	serviceArn := "arn:aws:ecs:eu-west-1:123456789012:service/prod/billing"
	client := &aws.FakeECSClient{
		Clusters:    []ecsTypes.Cluster{{ClusterName: awssdk.String("prod")}},
		ServiceArns: []string{serviceArn},
		Services:    []ecsTypes.Service{{ServiceName: awssdk.String("billing"), ServiceArn: awssdk.String(serviceArn)}},
		TaskPages: [][]ecsTypes.Task{{{
			TaskArn:    awssdk.String(billingECSTaskArn),
			LastStatus: awssdk.String("RUNNING"),
			StartedAt:  awssdk.Time(time.Unix(1764000000, 0)),
			Containers: []ecsTypes.Container{{
				Name:        awssdk.String("billing"),
				Image:       awssdk.String(billingECSImage),
				ImageDigest: awssdk.String("sha256:" + billingECSSha),
			}},
		}}},
	}
	aws.NewECSClientFunc = func(context.Context, *aws.AWSStaticCreds) (aws.ECSReportsAPI, error) {
		return client, nil
	}
	t.Cleanup(aws.ResetECSClientFactory)
}
