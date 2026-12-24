package kube

import (
	"testing"

	"k8s.io/client-go/rest"
)

// A clientset that cannot be built is a nil interface, so a caller's nil check
// holds (debug test of a shared-identity cluster).
func TestUnbuildableClientsetIsNil(t *testing.T) {
	f, err := NewImpersonatingFactory(&rest.Config{Host: "https://127.0.0.1:1", TLSClientConfig: rest.TLSClientConfig{CAData: []byte("junk")}}, "x", DefaultGroups, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cs, err := f.OwnClientset(); err == nil || cs != nil {
		t.Errorf("own: %v %v", cs, err)
	}
	if cs, err := f.ClientsetFor(Identity{Username: "ann", Groups: []string{"k9w:viewer"}}); err == nil || cs != nil {
		t.Errorf("impersonated: %v %v", cs, err)
	}
}
