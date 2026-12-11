package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/QuanBlue/k9w/internal/integrity"
)

// ErrNewer: the settings were written by a newer k9w.
var ErrNewer = errors.New("settings: written by a newer k9w")

// Check reads the content of a settings file as a Store with key would: it
// parses, its values are valid, and its MAC is valid under key (a file without
// one is accepted while pending is set). A nil key accepts an unsigned file
// only. It returns the file's values.
func Check(raw []byte, key []byte, pending bool) (map[string]string, error) {
	var v struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("settings: %w", err)
	}
	if v.Version > Version {
		return nil, fmt.Errorf("%w (format %d, this k9w reads %d)", ErrNewer, v.Version, Version)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var f File
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("settings: %w", err)
	}
	if f.Values == nil {
		f.Values = map[string]string{}
	}
	if f.Pending != nil && f.Pending.Previous == nil {
		f.Pending.Previous = map[string]string{}
	}
	if err := f.Validate(); err != nil {
		return nil, err
	}
	sig := f.MAC
	f.MAC = ""
	switch {
	case key == nil && sig == "":
		return f.Values, nil
	case key == nil:
		return nil, fmt.Errorf("%w: signed, but the keys have no integrity key", ErrIntegrity)
	}
	err := integrity.Verify(key, settingsDomain, f.Clone(), sig)
	if err == nil || (errors.Is(err, integrity.ErrMissing) && pending) {
		return f.Values, nil
	}
	return nil, fmt.Errorf("%w: the settings do not verify with the integrity key of the same backup", ErrIntegrity)
}

// CheckRuntime checks the data of the Secret k9w-settings (the live Admin
// overrides of a cluster) in a backup. Empty: nothing was overridden. The
// values are checked again when the server reads them.
func CheckRuntime(data map[string][]byte) error {
	if len(data) == 0 {
		return nil
	}
	raw, ok := data[FileName]
	if !ok || len(data) != 1 {
		return errors.New("settings: unexpected data in the runtime settings")
	}
	var v struct {
		Version int               `json:"version"`
		Values  map[string]string `json:"values"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return fmt.Errorf("settings: the runtime settings cannot be read: %w", err)
	}
	if v.Version > Version {
		return fmt.Errorf("%w (format %d, this k9w reads %d)", ErrNewer, v.Version, Version)
	}
	return nil
}
