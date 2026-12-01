package stats

import (
	"errors"
	"fmt"

	"github.com/QuanBlue/k9w/internal/store"
)

// Schema is the format of the stored statistics, as a backup's manifest names
// it, and DataKey the data key that holds them in their store.
const (
	Schema  = fileVersion
	DataKey = dataKey
)

// ForSecret checks stored statistics (from a Secret or a stats.json) and
// returns them as a Secret keeps them: compressed, at most MaxStored bytes
// (the oldest detail merged if needed). A newer format is refused.
func ForSecret(raw []byte) ([]byte, error) {
	d, err := decode(raw)
	if err != nil {
		if errors.Is(err, errNewer) {
			return nil, fmt.Errorf("%w: the statistics", store.ErrNewerSchema)
		}
		return nil, err
	}
	return encode(d, MaxStored)
}

// Check reads stored statistics: a newer format or a damaged document is an
// error.
func Check(raw []byte) error {
	_, err := ForSecret(raw)
	return err
}
