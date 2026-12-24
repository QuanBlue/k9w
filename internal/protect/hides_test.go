package protect

import "testing"

func TestGuardedReaderHidesObjectsOfProtectedNamespaces(t *testing.T) {
	r := New([]string{"k9w"}).GuardReader(editor, &stubReader{})
	h, ok := r.(interface {
		HidesObject(kind, ns, name string) bool
	})
	if !ok {
		t.Fatalf("%T does not hide objects", r)
	}
	if !h.HidesObject("pods", "k9w", "web") || h.HidesObject("pods", "default", "web") {
		t.Fatal("wrong objects hidden")
	}
}
