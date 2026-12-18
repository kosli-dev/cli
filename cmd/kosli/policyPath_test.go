package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func leadsOutside(path, boundary string) string {
	return "policy path " + path + " leads outside " + boundary + " through a link, so it is not read: give the path it leads to"
}

// workingDir is the working directory as the command sees it, which on macOS
// is not how t.TempDir spells it.
func workingDir(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	require.NoError(t, err)
	dir, err = filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	return dir
}

// untrustedCheckout is a working directory whose policy paths lead, through
// links its author committed, to files kept beside it. The test runs from it.
func (suite *EvaluatePolicyCommandTestSuite) untrustedCheckout() string {
	base := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(base, "outside", "secret.txt"), "TOKEN=outside-secret\n")
	checkout := filepath.Join(base, "checkout")
	writeFile(suite.T(), filepath.Join(checkout, "real", "policy.rego"), "package policy\n")
	symlink(suite.T(), filepath.Join("..", "outside", "secret.txt"), filepath.Join(checkout, "policy.rego"))
	symlink(suite.T(), filepath.Join("..", "outside"), filepath.Join(checkout, "policies"))
	symlink(suite.T(), "real", filepath.Join(checkout, "current"))
	symlink(suite.T(), filepath.Join("real", "policy.rego"), filepath.Join(checkout, "linked.rego"))
	suite.T().Chdir(checkout)
	return checkout
}

func (suite *EvaluatePolicyCommandTestSuite) TestAPathLeadingOutOfTheWorkingDirectoryIsRefused() {
	checkout := suite.untrustedCheckout()
	boundary := workingDir(suite.T())

	for _, tc := range []struct{ name, path string }{
		{"a link to a file", "policy.rego"},
		{"a link to a directory", "policies"},
		{"a link to a directory, with a trailing slash", "policies" + string(filepath.Separator)},
		{"a link partway along the path", filepath.Join("policies", "secret.txt")},
		{"an absolute path into the working directory", filepath.Join(checkout, "policies")},
	} {
		suite.Run(tc.name, func() {
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, tc.path))

			require.EqualError(suite.T(), err, leadsOutside(tc.path, boundary))
			require.Empty(suite.T(), fake.created)
		})
	}
}

func (suite *EvaluatePolicyCommandTestSuite) TestAPathLinkedWithinTheWorkingDirectoryIsRead() {
	suite.untrustedCheckout()

	for _, tc := range []struct {
		name, path string
		sent       []string
	}{
		{"a link to a directory", "current", []string{"policy.rego"}},
		{"a link to a file", "linked.rego", []string{"linked.rego"}},
		{"the working directory itself", filepath.Join(".", "real"), []string{"policy.rego"}},
	} {
		suite.Run(tc.name, func() {
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, tc.path))

			require.NoError(suite.T(), err)
			files := fake.created[0]["policy"].(map[string]any)["files"].(map[string]any)
			require.Equal(suite.T(), tc.sent, sortedKeys(files))
			require.Equal(suite.T(), "package policy\n", files[tc.sent[0]])
		})
	}
}

// gitCheckout is a repository whose policy paths lead, through links its
// author committed, to files kept beside it. The test does not run from it.
func (suite *EvaluatePolicyCommandTestSuite) gitCheckout() string {
	base := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(base, "outside", "secret.txt"), "TOKEN=outside-secret\n")
	writeFile(suite.T(), filepath.Join(base, "outside", ".git", "HEAD"), "ref: refs/heads/main\n")
	checkout := filepath.Join(base, "checkout")
	writeFile(suite.T(), filepath.Join(checkout, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeFile(suite.T(), filepath.Join(checkout, "ci", "real", "policy.rego"), "package policy\n")
	symlink(suite.T(), filepath.Join("..", "outside", "secret.txt"), filepath.Join(checkout, "policy.rego"))
	symlink(suite.T(), filepath.Join("..", "outside"), filepath.Join(checkout, "policies"))
	symlink(suite.T(), filepath.Join("ci", "real"), filepath.Join(checkout, "current"))
	return checkout
}

// The repository is the boundary wherever the command runs from: a wide
// working directory, such as /, would confine nothing.
func (suite *EvaluatePolicyCommandTestSuite) TestAPathLeadingOutOfItsRepositoryIsRefused() {
	checkout := suite.gitCheckout()

	for _, tc := range []struct{ name, from, path string }{
		{"run from elsewhere, a link to a file", "", filepath.Join(checkout, "policy.rego")},
		{"run from elsewhere, a link to a directory", "", filepath.Join(checkout, "policies")},
		{"run from elsewhere, a link partway along the path", "", filepath.Join(checkout, "policies", "secret.txt")},
		{"run from above the repository", filepath.Dir(checkout), filepath.Join("checkout", "policies")},
		{"run from a directory of the repository", filepath.Join(checkout, "ci"), filepath.Join("..", "policies")},
	} {
		suite.Run(tc.name, func() {
			if tc.from != "" {
				suite.T().Chdir(tc.from)
			}
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, tc.path))

			require.EqualError(suite.T(), err, leadsOutside(tc.path, checkout))
			require.Empty(suite.T(), fake.created)
		})
	}
}

// A link the checkout's author wrote must not move the boundary to a
// repository it leads to: the boundary is the repository the link is in.
func (suite *EvaluatePolicyCommandTestSuite) TestALinkCannotMoveTheBoundaryToAnotherRepository() {
	checkout := suite.gitCheckout()
	other := filepath.Join(filepath.Dir(checkout), "outside", "other-repo")
	writeFile(suite.T(), filepath.Join(other, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeFile(suite.T(), filepath.Join(other, "secret.txt"), "TOKEN=other-secret\n")

	for _, path := range []string{
		filepath.Join(checkout, "policies", "other-repo"),
		filepath.Join(checkout, "policies", "other-repo", "secret.txt"),
	} {
		suite.Run(path, func() {
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, path))

			require.EqualError(suite.T(), err, leadsOutside(path, checkout))
			require.Empty(suite.T(), fake.created)
		})
	}
}

// A link above the repository, such as a linked temporary or home directory,
// is the machine's own and leaves the repository as the boundary.
func (suite *EvaluatePolicyCommandTestSuite) TestALinkAboveTheRepositoryLeavesItTheBoundary() {
	checkout := suite.gitCheckout()
	alias := filepath.Join(suite.T().TempDir(), "alias")
	symlink(suite.T(), filepath.Dir(checkout), alias)

	suite.Run("a path inside the repository is read", func() {
		server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

		_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, filepath.Join(alias, "checkout", "current")))

		require.NoError(suite.T(), err)
		require.Len(suite.T(), fake.created, 1)
	})
	suite.Run("a link out of the repository is refused", func() {
		server, fake := newFakeEvaluations(suite.T(), verdictAllowed)
		path := filepath.Join(alias, "checkout", "policies")

		_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, path))

		require.EqualError(suite.T(), err, leadsOutside(path, filepath.Join(alias, "checkout")))
		require.Empty(suite.T(), fake.created)
	})
}

func (suite *EvaluatePolicyCommandTestSuite) TestAPathLinkedWithinItsRepositoryIsRead() {
	checkout := suite.gitCheckout()
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, filepath.Join(checkout, "current")))

	require.NoError(suite.T(), err)
	files := fake.created[0]["policy"].(map[string]any)["files"].(map[string]any)
	require.Equal(suite.T(), []string{"policy.rego"}, sortedKeys(files))
}

// A path in no repository and outside the working directory has its own
// directory as the boundary, so a link beside what it leads to is read.
func (suite *EvaluatePolicyCommandTestSuite) TestAPathElsewhereIsHeldToItsOwnDirectory() {
	elsewhere := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(elsewhere, "outside", "policy.rego"), "package outside\n")
	writeFile(suite.T(), filepath.Join(elsewhere, "dir", "real", "policy.rego"), "package policy\n")
	symlink(suite.T(), "real", filepath.Join(elsewhere, "dir", "current"))
	symlink(suite.T(), filepath.Join("real", "policy.rego"), filepath.Join(elsewhere, "dir", "linked.rego"))
	symlink(suite.T(), filepath.Join("..", "outside"), filepath.Join(elsewhere, "dir", "away"))
	symlink(suite.T(), filepath.Join("..", "outside", "policy.rego"), filepath.Join(elsewhere, "dir", "away.rego"))

	for name, sent := range map[string]string{"current": "policy.rego", "linked.rego": "linked.rego"} {
		suite.Run(name+" is read", func() {
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, filepath.Join(elsewhere, "dir", name)))

			require.NoError(suite.T(), err)
			files := fake.created[0]["policy"].(map[string]any)["files"].(map[string]any)
			require.Equal(suite.T(), map[string]any{sent: "package policy\n"}, files)
		})
	}
	for _, name := range []string{"away", "away.rego"} {
		suite.Run(name+" is refused", func() {
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)
			link := filepath.Join(elsewhere, "dir", name)

			_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, link))

			require.EqualError(suite.T(), err, leadsOutside(link, filepath.Join(elsewhere, "dir")))
			require.Empty(suite.T(), fake.created)
		})
	}
}

// A Kubernetes ConfigMap is mounted as links: each file to ..data/<file>, and
// ..data to a dated directory beside it.
func (suite *EvaluatePolicyCommandTestSuite) configMapMount() string {
	mount := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(mount, "..2026_12_18", "policy.rego"), "package policy\n")
	symlink(suite.T(), "..2026_12_18", filepath.Join(mount, "..data"))
	symlink(suite.T(), filepath.Join("..data", "policy.rego"), filepath.Join(mount, "policy.rego"))
	return mount
}

func (suite *EvaluatePolicyCommandTestSuite) TestAConfigMapMountIsRead() {
	mount := suite.configMapMount()

	for name, path := range map[string]string{"the file": filepath.Join(mount, "policy.rego"), "the directory": mount} {
		suite.Run(name, func() {
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, path))

			require.NoError(suite.T(), err)
			files := fake.created[0]["policy"].(map[string]any)["files"].(map[string]any)
			require.Equal(suite.T(), map[string]any{"policy.rego": "package policy\n"}, files)
		})
	}
}

// The working directory is where the command was started, not something a
// checkout's author wrote, so a link on the way to it moves no boundary.
func (suite *EvaluatePolicyCommandTestSuite) TestARelativePathIsReadFromALinkedWorkingDirectory() {
	base := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(base, "home", ".git", "HEAD"), "ref: refs/heads/main\n")
	checkout := filepath.Join(base, "disk", "checkout")
	writeFile(suite.T(), filepath.Join(checkout, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeFile(suite.T(), filepath.Join(checkout, "policy.rego"), "package policy\n")
	symlink(suite.T(), filepath.Join("..", "disk"), filepath.Join(base, "home", "work"))
	suite.T().Chdir(filepath.Join(base, "home", "work", "checkout"))
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, "policy.rego"))

	require.NoError(suite.T(), err)
	require.Len(suite.T(), fake.created, 1)
}

func (suite *EvaluatePolicyCommandTestSuite) TestAFileOverTheBundleLimitGivenAsAPathIsNamed() {
	big := filepath.Join(suite.T().TempDir(), "big.rego")
	writeFile(suite.T(), big, strings.Repeat("#", 6<<20))
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, big))

	require.EqualError(suite.T(), err, "policy file "+big+" is over the 1048576 byte limit of a policy bundle")
	require.Empty(suite.T(), fake.created)
}

func (suite *EvaluatePolicyCommandTestSuite) TestLocalEvaluationNamesADirectoryGivenAsThePolicy() {
	directory := suite.T().TempDir()
	input := filepath.Join(suite.T().TempDir(), "input.json")
	writeFile(suite.T(), input, "{}")

	_, _, _, _, err := executeCommandC("evaluate input --input-file " + input + " --policy " + directory)

	require.EqualError(suite.T(), err, "policy path "+directory+" is a directory, and --policy takes one file")
}

func (suite *EvaluatePolicyCommandTestSuite) TestAPathAboveTheWorkingDirectoryIsRead() {
	suite.untrustedCheckout()
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, filepath.Join("..", "outside")))

	require.NoError(suite.T(), err)
	files := fake.created[0]["policy"].(map[string]any)["files"].(map[string]any)
	require.Equal(suite.T(), []string{"secret.txt"}, sortedKeys(files))
}

func (suite *EvaluatePolicyCommandTestSuite) TestAMissingPathIsNamed() {
	suite.untrustedCheckout()
	server, _ := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, "no-such.rego"))

	require.ErrorContains(suite.T(), err, "failed to read policy file: open no-such.rego: ")
	require.ErrorIs(suite.T(), err, os.ErrNotExist)
}

func (suite *EvaluatePolicyCommandTestSuite) TestTheHelpSaysAPathLeadingElsewhereIsRefused() {
	_, help, _, _, err := executeCommandC("evaluate policy --help")

	require.NoError(suite.T(), err)
	require.Contains(suite.T(), help, "is refused when a link along\nit leads outside that repository or directory")

	_, help, _, _, err = executeCommandC("evaluate trail --help")

	require.NoError(suite.T(), err)
	require.Contains(suite.T(), help, "is refused when a link along it leads outside that repository\nor directory")
}

// Local evaluation prints the line of a policy that fails to parse, so what a
// link leads to must not be read at all.
func (suite *EvaluatePolicyCommandTestSuite) TestLocalEvaluationRefusesAPolicyLeadingOutOfTheWorkingDirectory() {
	suite.untrustedCheckout()
	input := filepath.Join(suite.T().TempDir(), "input.json")
	writeFile(suite.T(), input, "{}")

	_, output, _, _, err := executeCommandC("evaluate input --input-file " + input + " --policy policy.rego")

	require.EqualError(suite.T(), err, leadsOutside("policy.rego", workingDir(suite.T())))
	require.NotContains(suite.T(), output, "outside-secret")
}

func (suite *PublishRegoPolicyCommandTestSuite) TestAPathLeadingOutOfTheWorkingDirectoryIsRefused() {
	base := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(base, "outside", "secret.txt"), "TOKEN=outside-secret\n")
	checkout := filepath.Join(base, "checkout")
	require.NoError(suite.T(), os.MkdirAll(checkout, 0755))
	symlink(suite.T(), filepath.Join("..", "outside"), filepath.Join(checkout, "policies"))
	suite.T().Chdir(checkout)
	server, fake := newFakeRegoPolicies(suite.T(), regoPolicyValid)

	_, _, _, _, err := executeCommandC(suite.publishCmd(server.URL, "pr-approved --path policies --input-schema trails"))

	require.EqualError(suite.T(), err, leadsOutside("policies", workingDir(suite.T())))
	require.Empty(suite.T(), fake.published)
}
