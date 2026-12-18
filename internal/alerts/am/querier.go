package am

import (
	"context"
	"errors"

	"github.com/prometheus/alertmanager/api/v2/models"
	"github.com/prometheus/alertmanager/pkg/labels"
)

// AlertFilter selects alerts the way the query of API v2 does. The four state
// flags are the parameters active, silenced, inhibited and unprocessed (all
// true unless the caller turned one off); Receiver is a regular expression
// anchored at both ends by the caller, used as given, "" meaning any;
// Matchers must all match.
type AlertFilter struct {
	Active, Silenced, Inhibited, Unprocessed bool
	Receiver                                 string
	Matchers                                 []*labels.Matcher
}

// Querier is what API v2 (internal/app) reads and changes in a cluster's
// engine. It works on any replica from the stored state and does no
// authorization: the caller does. The alerts Service implements it; the API
// tests use a fake.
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
	// PutSilence creates a silence, or updates the one named by s.ID, after
	// upstream's validation (ErrInvalid), with createdBy forced to by. It
	// returns the ID.
	PutSilence(ctx context.Context, cluster string, s *models.PostableSilence, by string) (string, error)
	ExpireSilence(ctx context.Context, cluster, id string) error
}

// Errors of a Querier: the object (or the cluster's engine) does not exist, or
// the request is not valid.
var ErrNotFound, ErrInvalid = errors.New("am: not found"), errors.New("am: invalid")
