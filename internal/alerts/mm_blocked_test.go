package alerts

import (
	"fmt"
	"net/http"
	"testing"
)

func TestDeliveryFailedNoteNamesProxyBlock(t *testing.T) {
	mm := &mmMessenger{}
	bare := fmt.Errorf("send: %w", &mmError{Status: http.StatusForbidden})
	if got := deliveryFailedNoteForErr(mm, bare); got != mmBlockedFailNote {
		t.Fatalf("bare 403 note = %q", got)
	}
	withID := &mmError{Status: http.StatusForbidden, ID: "api.context.permissions.app_error"}
	if got := deliveryFailedNoteForErr(mm, withID); got != mmDeliveryFailNote {
		t.Fatalf("403 with id note = %q", got)
	}
	if got := deliveryFailedNoteForErr(mm, fmt.Errorf("boom")); got != mmDeliveryFailNote {
		t.Fatalf("other error note = %q", got)
	}
}
