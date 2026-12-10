package taba

import "testing"

func TestHasBitbucketRepositoryReadsRegistryRemotes(t *testing.T) {
	c := &Context{Registry: Registry{Repos: []Repo{{Name: "api", Remote: "git@github.com:example/api.git"}, {Name: "web", Remote: "https://example.invalid/web.git"}}}}
	if c.HasBitbucketRepository() {
		t.Fatal("a registry without Bitbucket remotes reported one")
	}
	for _, remote := range []string{"git@bitbucket.org:example/site.git", "https://bitbucket.org/example/site.git", "ssh://git@bitbucket.org/example/site"} {
		c.Registry.Repos = append(c.Registry.Repos[:2], Repo{Name: "site", Remote: remote})
		if !c.HasBitbucketRepository() {
			t.Fatalf("%s is not recognised as Bitbucket", remote)
		}
	}
}
