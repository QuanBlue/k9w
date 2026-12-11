package settings

import (
	"errors"
	"testing"
)

func TestCheckRuntime(t *testing.T) {
	tests := []struct {
		name    string
		data    map[string][]byte
		wantErr bool
		newer   bool
	}{
		{
			name: "nil map",
			data: nil,
		},
		{
			name: "empty map",
			data: map[string][]byte{},
		},
		{
			name: "valid settings",
			data: map[string][]byte{
				FileName: []byte(`{"version":1,"values":{"read-only":"true","feature-exec":"false"}}`),
			},
		},
		{
			name: "valid empty values",
			data: map[string][]byte{
				FileName: []byte(`{"version":1,"values":{}}`),
			},
		},
		{
			name: "unexpected key only",
			data: map[string][]byte{
				"other.json": []byte(`{"version":1,"values":{}}`),
			},
			wantErr: true,
		},
		{
			name: "extra unexpected key",
			data: map[string][]byte{
				FileName: []byte(`{"version":1,"values":{}}`),
				"extra":  []byte("x"),
			},
			wantErr: true,
		},
		{
			name: "broken json",
			data: map[string][]byte{
				FileName: []byte(`{"version":1,`),
			},
			wantErr: true,
		},
		{
			name: "wrong values type",
			data: map[string][]byte{
				FileName: []byte(`{"version":1,"values":"not-an-object"}`),
			},
			wantErr: true,
		},
		{
			name: "newer format version",
			data: map[string][]byte{
				FileName: []byte(`{"version":2,"values":{"read-only":"true"}}`),
			},
			wantErr: true,
			newer:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckRuntime(tt.data)
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("CheckRuntime() = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatal("CheckRuntime() = nil, want error")
			}
			if tt.newer != errors.Is(err, ErrNewer) {
				t.Fatalf("CheckRuntime() = %v, errors.Is(ErrNewer) = %v, want %v", err, errors.Is(err, ErrNewer), tt.newer)
			}
		})
	}
}
