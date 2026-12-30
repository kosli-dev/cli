package main

import (
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kosli-dev/cli/internal/docgen"
	"github.com/spf13/cobra"
)

func TestLifecycleEvaluatePolicyIsNotBeta(t *testing.T) {
	global = &GlobalOpts{}
	root := newEvaluateCmd(io.Discard)
	cmd, _, err := root.Find([]string{"policy"})
	if err != nil {
		t.Fatal(err)
	}
	if isBeta(cmd) {
		t.Error("expected evaluate policy to no longer be beta")
	}
}

func TestLifecycleEvaluateInputTrailAndTrailsStayBeta(t *testing.T) {
	global = &GlobalOpts{}
	root := newEvaluateCmd(io.Discard)
	for _, name := range []string{"input", "trail", "trails"} {
		cmd, _, err := root.Find([]string{name})
		if err != nil {
			t.Fatal(err)
		}
		if !isBeta(cmd) {
			t.Errorf("expected evaluate %s to be beta", name)
		}
	}
}

func TestEvaluateInputIsDeprecatedInFavourOfOpaEval(t *testing.T) {
	global = &GlobalOpts{}
	cmd := newEvaluateInputCmd(io.Discard)
	if !strings.Contains(deprecationHint(cmd), "opa eval") {
		t.Errorf("expected evaluate input to be deprecated with a hint naming 'opa eval', got %q", cmd.Deprecated)
	}
}

func TestLifecycleAttestSbomIsNotBeta(t *testing.T) {
	global = &GlobalOpts{}
	cmd := newAttestSbomCmd(io.Discard)
	if isBeta(cmd) {
		t.Error("expected attest sbom to no longer be beta")
	}
	if cmd.Hidden {
		t.Error("expected attest sbom to be visible (not Hidden)")
	}
}

func TestLifecycleAttestInTotoIsBetaAndVisible(t *testing.T) {
	global = &GlobalOpts{}
	cmd := newAttestInTotoCmd(io.Discard)
	if cmd.Hidden {
		t.Error("expected attest in-toto to be visible (not Hidden)")
	}
	if !isBeta(cmd) {
		t.Error("expected attest in-toto to be beta")
	}
}

func TestLifecycleAttestDecisionIsVisibleAndNotBeta(t *testing.T) {
	global = &GlobalOpts{}
	cmd := newAttestDecisionCmd(io.Discard)
	if cmd.Hidden {
		t.Error("expected attest decision to be visible (not Hidden)")
	}
	if isBeta(cmd) {
		t.Error("expected attest decision to no longer be beta")
	}
	if _, ok := cmd.Annotations[docgen.DocHiddenAnnotation]; ok {
		t.Error("expected attest decision to no longer carry the docHidden annotation")
	}
	if isDocHidden(cmd) {
		t.Error("expected isDocHidden to be false for attest decision")
	}
}

func TestLifecycleAttestOverrideIsVisibleAndNotBeta(t *testing.T) {
	global = &GlobalOpts{}
	cmd := newAttestOverrideCmd(io.Discard)
	if cmd.Hidden {
		t.Error("expected attest override to be visible (not Hidden)")
	}
	if isBeta(cmd) {
		t.Error("expected attest override to not be beta")
	}
}

func TestLifecyclePublishRegoPolicyIsVisibleAndNotBeta(t *testing.T) {
	global = &GlobalOpts{}
	cmd := newPublishRegoPolicyCmd(io.Discard)
	if cmd.Hidden {
		t.Error("expected publish rego-policy to be visible (not Hidden)")
	}
	if isBeta(cmd) {
		t.Error("expected publish rego-policy to no longer be beta")
	}

	dir := t.TempDir()
	if _, _, _, _, err := executeCommandC("docs --dir " + dir); err != nil {
		t.Fatalf("docs generation failed: %v", err)
	}
	pages, err := filepath.Glob(filepath.Join(dir, "*rego-policy*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) == 0 {
		t.Error("expected a docs page for the rego-policy commands")
	}
}

func TestLifecycleSnapshotGKEIsBetaAndVisible(t *testing.T) {
	global = &GlobalOpts{}
	cmd := newSnapshotGKECmd(io.Discard)
	if cmd.Hidden {
		t.Error("expected snapshot gke to be visible (not Hidden)")
	}
	if !isBeta(cmd) {
		t.Error("expected snapshot gke to be beta")
	}
}

func TestLifecycleControlCommandsAreNotBeta(t *testing.T) {
	global = &GlobalOpts{}
	cmds := map[string]*cobra.Command{
		"create control":    newCreateControlCmd(io.Discard),
		"list controls":     newListControlsCmd(io.Discard),
		"get control":       newGetControlCmd(io.Discard),
		"update control":    newUpdateControlCmd(io.Discard),
		"archive control":   newArchiveControlCmd(io.Discard),
		"unarchive control": newUnarchiveControlCmd(io.Discard),
	}
	for name, cmd := range cmds {
		if isBeta(cmd) {
			t.Errorf("expected %q to no longer be marked beta", name)
		}
	}
}

func TestDeprecationHint(t *testing.T) {
	generic := &cobra.Command{Use: "x", Deprecated: deprecatedCommandMsg}
	if got := deprecationHint(generic); got != "" {
		t.Errorf("expected generic deprecation message suppressed, got %q", got)
	}
	custom := &cobra.Command{Use: "y", Deprecated: "use 'kosli snapshot paths' instead"}
	if got := deprecationHint(custom); got != "use 'kosli snapshot paths' instead" {
		t.Errorf("expected custom hint preserved, got %q", got)
	}
	none := &cobra.Command{Use: "z"}
	if got := deprecationHint(none); got != "" {
		t.Errorf("expected empty for non-deprecated command, got %q", got)
	}
}

func TestLifecycleNoBetaTextPrefix(t *testing.T) {
	global = &GlobalOpts{}
	cmds := []*cobra.Command{
		newEvaluateCmd(io.Discard),
		newAttestDecisionCmd(io.Discard),
	}
	for _, c := range cmds {
		if strings.Contains(c.Short, "[BETA]") {
			t.Errorf("command %q still has [BETA] text prefix in Short", c.Name())
		}
	}
}

func TestEvaluateTrailCommandsAreDeprecatedInFavourOfEvaluatePolicy(t *testing.T) {
	global = &GlobalOpts{}
	cmds := map[string]*cobra.Command{
		"evaluate trail":  newEvaluateTrailCmd(io.Discard),
		"evaluate trails": newEvaluateTrailsCmd(io.Discard),
	}
	for name, cmd := range cmds {
		if !strings.Contains(deprecationHint(cmd), "kosli evaluate policy") {
			t.Errorf("expected %q to be deprecated with a hint naming 'kosli evaluate policy', got %q", name, cmd.Deprecated)
		}
	}
}

func TestEvaluateHelpPointsAtEvaluatePolicyForTrailsInKosli(t *testing.T) {
	global = &GlobalOpts{}
	long := newEvaluateCmd(io.Discard).Long
	if !strings.Contains(long, "Use `evaluate policy` to evaluate a policy against trails in Kosli.") {
		t.Errorf("expected evaluate help to point at evaluate policy, got:\n%s", long)
	}
	if strings.Contains(long, "Use `evaluate trail` or `evaluate trails`") {
		t.Errorf("expected evaluate help to stop recommending the deprecated commands, got:\n%s", long)
	}
}
