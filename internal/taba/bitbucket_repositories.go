package taba

import (
	"net/url"
	"strings"
)

func remoteHost(remote string) string {
	remote = strings.TrimSpace(remote)
	if strings.Contains(remote, "://") {
		if u, err := url.Parse(remote); err == nil {
			return strings.ToLower(u.Hostname())
		}
		return ""
	}
	if m := scpRemote.FindStringSubmatch(remote); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

func (c *Context) HasBitbucketRepository() bool {
	for _, r := range c.Registry.Repos {
		if remoteHost(r.Remote) == "bitbucket.org" {
			return true
		}
	}
	return false
}
