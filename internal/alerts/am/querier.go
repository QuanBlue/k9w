package am

import (
	"context"
	"errors"

	"github.com/prometheus/alertmanager/api/v2/models"
	"github.com/prometheus/alertmanager/pkg/labels"
)

// AlertFilter selects alerts as the filter parameters of API v2 do.
type AlertFilter struct {
	Active, Silenced, Inhibited, Unprocessed bool
	// Receiver is a regular expression on the receiver name ("" any).
	Receiver string
	Matchers []*labels.Matcher
}

// Querier reads and changes the Alertmanager state of a cluster for API v2.
// It works on any replica from the stored state. It does no authorization:
// the caller does.
type Querier interface {
	// Status has config.original = the YAML without secrets.
	Status(ctx context.Context, cluster string) (*models.AlertmanagerStatus, error)
	Receivers(ctx context.Context, cluster string) ([]*models.Receiver, error)
	// Alerts have status.state, silencedBy, inhibitedBy and receivers filled.
	Alerts(ctx context.Context, cluster string, f AlertFilter) (models.GettableAlerts, error)
	Groups(ctx context.Context, cluster string, f AlertFilter) (models.AlertGroups, error)
	Silences(ctx context.Context, cluster string) (models.GettableSilences, error)
	// Silence returns ErrNotFound for an unknown id.
	Silence(ctx context.Context, cluster, id string) (*models.GettableSilence, error)
	// PutSilence creates a silence, or updates the one with s.ID, after
	// upstream's validation (ErrInvalid); by is who did it. It returns the ID.
	PutSilence(ctx context.Context, cluster string, s *models.PostableSilence, by string) (string, error)
	ExpireSilence(ctx context.Context, cluster, id string) error
}

// Errors of a Querier.
var ErrNotFound, ErrInvalid = errors.New("am: not found"), errors.New("am: invalid")
