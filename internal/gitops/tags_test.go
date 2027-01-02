package gitops

import (
	"testing"

	"github.com/apm-go/apm/internal/manifest"
)

func TestParseTagsOutput(t *testing.T) {
	output := `abc123def456	refs/tags/v1.0.0
def789abc012	refs/tags/v1.1.0
111222333444	refs/tags/v2.0.0-rc.1
`
	tags := parseTagsOutput(output)
	if len(tags) != 3 {
		t.Fatalf("expected 3 tags, got %d", len(tags))
	}
	if tags[0].Name != "v1.0.0" || tags[0].Commit != "abc123def456" {
		t.Errorf("tag 0: %+v", tags[0])
	}
	if tags[1].Name != "v1.1.0" {
		t.Errorf("tag 1: %+v", tags[1])
	}
	if tags[2].Name != "v2.0.0-rc.1" {
		t.Errorf("tag 2: %+v", tags[2])
	}
}

func TestParseTagsOutput_AnnotatedTagIsItsCommit(t *testing.T) {
	output := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\trefs/tags/v0.4.3\n" +
		"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\trefs/tags/v0.4.3^{}\n" +
		"cccccccccccccccccccccccccccccccccccccccc\trefs/tags/v0.5.0\n"
	tags := parseTagsOutput(output)
	if len(tags) != 2 {
		t.Fatalf("tags = %+v, want 2", tags)
	}
	if tags[0].Name != "v0.4.3" || tags[0].Commit != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Errorf("annotated tag = %+v, want the commit of its ^{} line", tags[0])
	}
	if tags[1].Name != "v0.5.0" || tags[1].Commit != "cccccccccccccccccccccccccccccccccccccccc" {
		t.Errorf("lightweight tag = %+v", tags[1])
	}
}

func TestParseTagsOutput_Empty(t *testing.T) {
	tags := parseTagsOutput("")
	if len(tags) != 0 {
		t.Errorf("expected 0 tags, got %d", len(tags))
	}
}

func TestRealTagListerResolveCloneURLForRef_PreservesArtifactoryRoute(t *testing.T) {
	ref := &manifest.DependencyReference{
		Host:              "art.corp",
		RepoURL:           "owner/repo",
		Owner:             "owner",
		Repo:              "repo",
		ArtifactoryPrefix: "artifactory/github",
		Source:            "git",
	}
	want := "https://art.corp/artifactory/github/owner/repo.git"
	if got := (&RealTagLister{}).resolveCloneURLForRef(ref); got != want {
		t.Errorf("resolveCloneURLForRef() = %q, want %q", got, want)
	}
}

func TestAzureDevOpsURL(t *testing.T) {
	for _, remote := range []string{"https://dev.azure.com/acme/proj/_git/in", "https://acme.visualstudio.com:8443/proj/_git/in", "https://dev.azure.com/acme/my%20project/_git/in"} {
		for _, spec := range []string{"main", "v1.0.0", "^1.0.0"} {
			d, err := manifest.ParseDepString(remote + "#" + spec)
			if err != nil {
				t.Fatal(err)
			}
			tags := &RealTagLister{}
			for _, got := range []string{tags.resolveCloneURLForRef(d), tags.resolveCloneURL(remote), (&RealPackageLoader{}).CloneURL(d)} {
				if got != remote {
					t.Fatalf("%s: got %s, want %s", spec, got, remote)
				}
			}
		}
	}
}
