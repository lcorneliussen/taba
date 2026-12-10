package taba

func (c *Context) HasBitbucketRepository() bool {
	for _, r := range c.Registry.Repos {
		if _, host := catchUpForge(r.Remote); host == "bitbucket.org" {
			return true
		}
	}
	return false
}
