package clusters

import (
	"errors"
	"testing"
)

func TestServerURLMustNotHaveAPath(t *testing.T) {
	for server, ok := range map[string]bool{
		"https://host:6443":                              true,
		"https://host:6443/":                             true,
		"https://host:6443/api/v1/namespaces/x/secrets?": false,
		"https://rancher.example/k8s/clusters/c-1":       false,
	} {
		_, err := resolve(Spec{Server: server, Token: "tkn"}, nil)
		if (err == nil) != ok {
			t.Errorf("%s: %v, want ok=%v", server, err, ok)
		}
		var ie *InvalidError
		if err != nil && (!errors.As(err, &ie) || ie.Field != "server") {
			t.Errorf("%s: %v is not a validation error", server, err)
		}
	}
}
