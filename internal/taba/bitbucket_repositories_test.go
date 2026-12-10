package taba

import "testing"

func TestHasBitbucketRepositoryReadsRegistryRemotes(t *testing.T) {
	c := &Context{Registry: Registry{Repos: []Repo{{Name: "api", Remote: "git@github.com:example/api.git"}, {Name: "web", Remote: "https://example.invalid/bitbucket.org/web.git"}, {Name: "local", Remote: "/srv/bitbucket.org/site.git"}}}}
	if c.HasBitbucketRepository() {
		t.Fatal("a registry without Bitbucket remotes reported one")
	}
	for _, remote := range []string{"git@bitbucket.org:example/site.git", "https://bitbucket.org/example/site.git", "ssh://git@bitbucket.org/example/site", "https://user@bitbucket.org/example/site.git", "ssh://git@bitbucket.org:22/example/site.git", "https://Bitbucket.org/example/group/site.git"} {
		c.Registry.Repos = append(c.Registry.Repos[:3], Repo{Name: "site", Remote: remote})
		if !c.HasBitbucketRepository() {
			t.Fatalf("%s is not recognised as Bitbucket", remote)
		}
	}
}
