package kube

import (
	"strings"
	"testing"
)

func TestPullFailureHeadline(t *testing.T) {
	img := "cr.example/netshoot:latest"
	cases := []struct{ msg, want string }{
		{`failed to resolve reference "x": pull access denied, repository does not exist or may require authorization: authorization failed: no basic auth credentials`, "Registry login required (401)"},
		{`failed to authorize: failed to fetch anonymous token: unexpected status: 401 Unauthorized`, "Registry login required (401)"},
		{`failed to resolve reference "x": cr.example/netshoot:latest: not found`, "Image not found (404)"},
		{`manifest unknown: manifest unknown`, "Image not found (404)"},
		{`denied: requested access to the resource is denied`, "Access denied (403)"},
		{`dial tcp: lookup cr.example: no such host`, "Registry unreachable"},
		{`something else entirely`, ""},
	}
	for _, c := range cases {
		got := PullFailureHeadline(img, c.msg)
		if c.want == "" {
			if got != "" {
				t.Errorf("%q: want no headline, got %q", c.msg, got)
			}
			continue
		}
		if !strings.HasPrefix(got, c.want) {
			t.Errorf("%q: got %q, want prefix %q", c.msg, got, c.want)
		}
	}
}

func TestDebugContainersKeepImage(t *testing.T) {
	pod, cname, err := BuildNodeDebugPod("default", "n1", NodeOptions{Image: "busybox:latest", Profile: "general"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range pod.Spec.Containers {
		if c.Name == cname && c.ImagePullPolicy != DebugPullPolicy {
			t.Fatalf("node debug pull policy = %q", c.ImagePullPolicy)
		}
	}
}
