package objstore

import (
	"crypto/x509"
	"errors"
	"net/http/httptest"
	"testing"
)

// Without the system roots the STS transport still trusts the CA file: the
// pool starts empty and holds that CA only.
func TestSTSTransportWithoutSystemRoots(t *testing.T) {
	old := systemCertPool
	systemCertPool = func() (*x509.CertPool, error) { return nil, errors.New("no system roots") }
	t.Cleanup(func() { systemCertPool = old })
	srv := httptest.NewTLSServer(nil)
	defer srv.Close()
	tr, err := STSTransport(certFile(t, srv))
	if err != nil {
		t.Fatal(err)
	}
	want := x509.NewCertPool()
	want.AddCert(srv.Certificate())
	if !tr.TLSClientConfig.RootCAs.Equal(want) {
		t.Fatal("the pool is not the CA file alone")
	}
}
