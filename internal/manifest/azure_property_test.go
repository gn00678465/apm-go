package manifest

import (
	"fmt"
	"testing"
)

func TestAzureDevOpsURLProperty(t *testing.T) {
	for i := 0; i < 50; i++ {
		path := fmt.Sprintf("proj%d/_git/in%d", i, i)
		for _, prefix := range []string{"https://dev.azure.com/acme/", "https://acme.visualstudio.com/", "https://dev.azure.com:8443/acme/", "ssh://git@dev.azure.com:2222/acme/"} {
			want := prefix + path
			if prefix[0] == 's' {
				want = fmt.Sprintf("git@ssh.dev.azure.com:v3/acme/proj%d/in%d", i, i)
			}
			d, err := ParseDepString(prefix + path + "/sub#main")
			if err != nil {
				t.Fatal(err)
			}
			got := d.CloneURL("github.com")
			if got != want || d.VirtualPath != "sub" || d.RepoURL != fmt.Sprintf("acme/proj%d/in%d", i, i) {
				t.Fatalf("%s: %+v -> %s, want %s", prefix, d, got, want)
			}
			again, err := ParseDepString(got)
			if err != nil || again.RepoURL != d.RepoURL || again.CloneURL("") != got {
				t.Fatalf("%s: %+v %v", got, again, err)
			}
		}
	}
}
