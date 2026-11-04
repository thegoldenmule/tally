package scenario

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/engine"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/spool"
	"github.com/thegoldenmule/tally/internal/store"
)

// Stage prepares a data directory for a daemon: it creates the database
// with every projector and appends [Scenario.Drafts], then copies the
// scenario's spool records into <data>/spool/incoming, named <id>.json as
// the hook names them. The daemon's spool ingester picks them up.
func Stage(ctx context.Context, sc Scenario, p runtime.Paths) error {
	if err := StageEvents(ctx, sc, p); err != nil {
		return err
	}
	return StageSpool(sc, p)
}

// StageEvents is the database half of [Stage].
func StageEvents(ctx context.Context, sc Scenario, p runtime.Paths) error {
	if err := runtime.EnsureDirs(p); err != nil {
		return err
	}
	reg, err := projectors.Registry()
	if err != nil {
		return err
	}
	d, err := store.Open(ctx, p.DB, store.Options{Projections: reg, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		return err
	}
	drafts, err := sc.Drafts()
	if err == nil {
		_, err = d.Append(ctx, drafts)
	}
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	return err
}

// StageSpool is the spool half of [Stage]: it copies the records into
// <data>/spool/incoming.
func StageSpool(sc Scenario, p runtime.Paths) error {
	files, err := sc.SpoolFiles()
	if err != nil {
		return err
	}
	incoming := filepath.Join(p.Spool, spool.IncomingDir)
	if err := os.MkdirAll(incoming, 0o700); err != nil {
		return err
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		var rec struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(b, &rec); err != nil || rec.ID == "" {
			return fmt.Errorf("scenario %s: %s: no record id", sc.Name, f)
		}
		if err := os.WriteFile(filepath.Join(incoming, rec.ID+".json"), b, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// Want returns the DayModel a daemon must serve for the staged scenario:
// the engine run on inputs.json, as of now (ReadyForReview). It equals
// expected.json apart from ReadyForReview, which the tests check.
func (sc Scenario) Want(now time.Time) (model.DayModel, error) {
	loc, err := sc.Zone()
	if err != nil {
		return model.DayModel{}, err
	}
	dm := engine.Propose(sc.Date, loc, sc.Inputs, sc.Settings)
	dm.ReadyForReview = daymodel.ReadyForReview(sc.Date, loc, sc.Settings, now)
	return dm, nil
}
