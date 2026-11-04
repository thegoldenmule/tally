package calendar

import (
	"context"
	"errors"
	"strings"

	"github.com/oklog/ulid/v2"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/store"
)

// Manager configures sources: it keeps the secret in the [SecretStore] and
// appends calendar.source_* events (the API and the CLI call it). The secret
// is the ICS URL, the .ics file path, or [CalDAVSecret.Encode] output.
type Manager struct {
	Appender store.Appender
	Secrets  *SecretStore
	// NewID mints source ids (default: a lower-case ULID).
	NewID func() string
}

// SourceSpec is the configuration of one source.
type SourceSpec struct {
	Kind        model.CalendarSourceKind
	DisplayName string
	// Secret is the URL, path or CalDAV credentials JSON. On Update an empty
	// Secret keeps the stored one.
	Secret string
	// ApprovedHosts are extra egress hosts the user approved.
	ApprovedHosts []string
	// AllowPrivate lets the source's own host resolve to a private address
	// (CCR K-1; a self-hosted CalDAV server on the LAN).
	AllowPrivate bool
}

func (s SourceSpec) host() string {
	switch s.Kind {
	case model.CalendarICSURL:
		return hostOf(s.Secret)
	case model.CalendarCalDAV:
		if c, err := ParseCalDAVSecret(s.Secret); err == nil {
			return hostOf(c.URL)
		}
	}
	return ""
}

func (s SourceSpec) validate(secretRequired bool) error {
	switch s.Kind {
	case model.CalendarICSURL, model.CalendarICSFile, model.CalendarCalDAV:
	default:
		return errors.New("calendar: unknown source kind")
	}
	if strings.TrimSpace(s.DisplayName) == "" {
		return errors.New("calendar: a source needs a display name")
	}
	if secretRequired && s.Secret == "" {
		return errors.New("calendar: a source needs a URL, file or credentials")
	}
	if s.Secret != "" && s.Kind != model.CalendarICSFile && s.host() == "" {
		return errors.New("calendar: the URL is not valid")
	}
	return nil
}

// Add stores the secret and appends calendar.source_added. It returns the new
// source id.
func (m *Manager) Add(ctx context.Context, spec SourceSpec) (string, error) {
	if err := spec.validate(true); err != nil {
		return "", err
	}
	id := strings.ToLower(ulid.Make().String())
	if m.NewID != nil {
		id = m.NewID()
	}
	ref := SecretRef(id)
	if err := m.Secrets.Set(ref, spec.Secret); err != nil {
		return "", err
	}
	d, err := events.NewDraft(events.CalendarStream(id), events.CalendarSourceAddedV1{
		Kind: spec.Kind, DisplayName: spec.DisplayName, SecretRef: ref, Host: spec.host(), ApprovedHosts: spec.ApprovedHosts,
		AllowPrivate: spec.AllowPrivate,
	}, events.Meta{Source: events.SourceCalendar, Actor: events.ActorUser, ExpectedVersion: events.ExpectNew})
	if err == nil {
		_, err = m.Appender.Append(ctx, []events.Draft{d})
	}
	if err != nil {
		_ = m.Secrets.Delete(ref)
		return "", err
	}
	return id, nil
}

// Update replaces a source's whole configuration (calendar.source_updated).
// current is the source's present configuration, used to keep the host when
// the secret is not replaced.
func (m *Manager) Update(ctx context.Context, current Source, spec SourceSpec) error {
	if err := spec.validate(false); err != nil {
		return err
	}
	host := current.Host
	if spec.Secret != "" {
		if err := m.Secrets.Set(current.SecretRef, spec.Secret); err != nil {
			return err
		}
		host = spec.host()
	}
	d, err := events.NewDraft(events.CalendarStream(current.ID), events.CalendarSourceUpdatedV1{
		Kind: spec.Kind, DisplayName: spec.DisplayName, SecretRef: current.SecretRef, Host: host,
		ApprovedHosts: append([]string{}, spec.ApprovedHosts...),
		AllowPrivate:  spec.AllowPrivate,
	}, events.Meta{Source: events.SourceCalendar, Actor: events.ActorUser})
	if err != nil {
		return err
	}
	_, err = m.Appender.Append(ctx, []events.Draft{d})
	return err
}

// Remove appends calendar.source_removed and deletes the secret. Past
// occurrences stay in the log.
func (m *Manager) Remove(ctx context.Context, src Source) error {
	d, err := events.NewDraft(events.CalendarStream(src.ID), events.CalendarSourceRemovedV1{},
		events.Meta{Source: events.SourceCalendar, Actor: events.ActorUser})
	if err != nil {
		return err
	}
	if _, err := m.Appender.Append(ctx, []events.Draft{d}); err != nil {
		return err
	}
	return m.Secrets.Delete(src.SecretRef)
}
