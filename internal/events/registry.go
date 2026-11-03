package events

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"
)

// Category groups event types in the catalog (PLAN.md §5.3).
type Category string

// Category values.
const (
	CategoryObservation Category = "observation"
	CategoryUserAction  Category = "user_action"
	CategorySystem      Category = "system"
)

// Spec describes one registered (type, version) payload.
type Spec struct {
	Type    string
	Version int
	// GoType is the payload struct type.
	GoType   reflect.Type
	Category Category
	// Stream documents the stream pattern, e.g. "entry:<ulid>".
	Stream string
	// Doc is a one-paragraph description for `tally events types`.
	Doc string
}

// Option configures a registration.
type Option func(*Spec)

// WithDoc sets the description shown by `tally events types`.
func WithDoc(doc string) Option { return func(s *Spec) { s.Doc = doc } }

// WithStream documents the stream pattern.
func WithStream(pattern string) Option { return func(s *Spec) { s.Stream = pattern } }

// WithCategory sets the catalog category.
func WithCategory(c Category) Option { return func(s *Spec) { s.Category = c } }

// Errors returned by decoding.
var (
	// ErrUnknownType means no version of the type is registered. Projectors
	// skip and count such events.
	ErrUnknownType = errors.New("events: unknown event type")
	// ErrUnknownVersion means the event is newer than this binary knows
	// (written by a newer binary before a rollback). Skip and count.
	ErrUnknownVersion = errors.New("events: unknown event type version")
	// ErrNotRegistered means a Go type was used that has no registration.
	ErrNotRegistered = errors.New("events: Go type is not registered")
)

type key struct {
	typ     string
	version int
}

type upcaster func(any) (any, error)

// Registry maps event types and versions to Go payload types and holds the
// upcasters between versions. It is safe for concurrent use. Most code uses
// the package-level [Default] registry, which holds the v1 catalog; tests may
// build their own with [NewRegistry].
type Registry struct {
	mu        sync.RWMutex
	byKey     map[key]Spec
	byGo      map[reflect.Type]Spec
	latest    map[string]int
	upcasters map[key]upcaster // keyed by the source version
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{
		byKey:     map[key]Spec{},
		byGo:      map[reflect.Type]Spec{},
		latest:    map[string]int{},
		upcasters: map[key]upcaster{},
	}
}

// Default is the process-wide registry holding the v1 catalog (catalog.go).
var Default = NewRegistry()

// Register registers T as the payload of (typ, version) in [Default] and
// returns its spec. It panics on a duplicate type/version, a Go type used
// twice, a version < 1, or a non-struct T: registrations happen at init time
// and a mistake there is a programming error.
func Register[T any](typ string, version int, opts ...Option) Spec {
	return RegisterIn[T](Default, typ, version, opts...)
}

// RegisterIn is [Register] for an explicit registry.
func RegisterIn[T any](r *Registry, typ string, version int, opts ...Option) Spec {
	gt := reflect.TypeFor[T]()
	if gt.Kind() != reflect.Struct {
		panic(fmt.Sprintf("events: payload of %s v%d must be a struct, got %s", typ, version, gt))
	}
	if typ == "" || version < 1 {
		panic(fmt.Sprintf("events: invalid registration %q v%d", typ, version))
	}
	s := Spec{Type: typ, Version: version, GoType: gt}
	for _, o := range opts {
		o(&s)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key{typ, version}
	if _, dup := r.byKey[k]; dup {
		panic(fmt.Sprintf("events: %s v%d registered twice", typ, version))
	}
	if prev, dup := r.byGo[gt]; dup {
		panic(fmt.Sprintf("events: Go type %s already registered as %s v%d", gt, prev.Type, prev.Version))
	}
	r.byKey[k] = s
	r.byGo[gt] = s
	if version > r.latest[typ] {
		r.latest[typ] = version
	}
	return s
}

// RegisterUpcaster registers fn, which converts the payload of (typ, from)
// into the payload of (typ, from+1). Both versions must already be registered
// with exactly the Go types From and To. Decode chains upcasters from the
// stored version up to the latest one.
func RegisterUpcaster[From, To any](r *Registry, typ string, from int, fn func(From) (To, error)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	src, ok1 := r.byKey[key{typ, from}]
	dst, ok2 := r.byKey[key{typ, from + 1}]
	if !ok1 || !ok2 {
		panic(fmt.Sprintf("events: upcaster %s v%d→v%d needs both versions registered", typ, from, from+1))
	}
	if src.GoType != reflect.TypeFor[From]() || dst.GoType != reflect.TypeFor[To]() {
		panic(fmt.Sprintf("events: upcaster %s v%d→v%d has the wrong Go types", typ, from, from+1))
	}
	if _, dup := r.upcasters[key{typ, from}]; dup {
		panic(fmt.Sprintf("events: upcaster %s v%d registered twice", typ, from))
	}
	r.upcasters[key{typ, from}] = func(v any) (any, error) { return fn(v.(From)) }
}

// Lookup returns the spec of (typ, version).
func (r *Registry) Lookup(typ string, version int) (Spec, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.byKey[key{typ, version}]
	return s, ok
}

// Latest returns the newest registered version of typ.
func (r *Registry) Latest(typ string) (Spec, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.latest[typ]
	if !ok {
		return Spec{}, false
	}
	return r.byKey[key{typ, v}], true
}

// SpecOf returns the spec registered for the Go type of v (a value or pointer).
func (r *Registry) SpecOf(v any) (Spec, error) {
	t := reflect.TypeOf(v)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.byGo[t]
	if !ok {
		return Spec{}, fmt.Errorf("%w: %v", ErrNotRegistered, t)
	}
	return s, nil
}

// Specs returns every registration sorted by type, then version.
func (r *Registry) Specs() []Spec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Spec, 0, len(r.byKey))
	for _, s := range r.byKey {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		return out[i].Version < out[j].Version
	})
	return out
}

// NewDraft builds a draft for payload data, whose Go type must be registered;
// Type and TypeVersion come from the registration.
func (r *Registry) NewDraft(stream string, data any, m Meta) (Draft, error) {
	s, err := r.SpecOf(data)
	if err != nil {
		return Draft{}, err
	}
	b, err := json.Marshal(data)
	if err != nil {
		return Draft{}, fmt.Errorf("events: marshal %s: %w", s.Type, err)
	}
	return Draft{
		ID: m.ID, Stream: stream, ExpectedVersion: m.ExpectedVersion,
		Type: s.Type, TypeVersion: s.Version, OccurredAt: m.OccurredAt,
		Source: m.Source, Actor: m.Actor, CausationID: m.CausationID, CorrelationID: m.CorrelationID,
		Data: b,
	}, nil
}

// NewDraft is [Registry.NewDraft] on [Default].
func NewDraft(stream string, data any, m Meta) (Draft, error) {
	return Default.NewDraft(stream, data, m)
}

// Decode unmarshals env.Data into the Go type of (env.Type, env.TypeVersion)
// and upcasts it to the latest registered version. It returns the value (not
// a pointer) and the spec of the version returned. Unknown fields in Data are
// ignored, for forward compatibility.
func (r *Registry) Decode(env Envelope) (any, Spec, error) {
	r.mu.RLock()
	src, ok := r.byKey[key{env.Type, env.TypeVersion}]
	latest, known := r.latest[env.Type]
	r.mu.RUnlock()
	switch {
	case !known:
		return nil, Spec{}, fmt.Errorf("%w: %s", ErrUnknownType, env.Type)
	case !ok:
		return nil, Spec{}, fmt.Errorf("%w: %s v%d (latest known v%d)", ErrUnknownVersion, env.Type, env.TypeVersion, latest)
	}
	ptr := reflect.New(src.GoType)
	if err := json.Unmarshal(env.Data, ptr.Interface()); err != nil {
		return nil, Spec{}, fmt.Errorf("events: decode %s v%d (event %s): %w", env.Type, env.TypeVersion, env.ID, err)
	}
	v := ptr.Elem().Interface()
	cur := src
	for cur.Version < latest {
		r.mu.RLock()
		up, ok := r.upcasters[key{cur.Type, cur.Version}]
		next := r.byKey[key{cur.Type, cur.Version + 1}]
		r.mu.RUnlock()
		if !ok {
			return nil, Spec{}, fmt.Errorf("events: no upcaster for %s v%d→v%d", cur.Type, cur.Version, cur.Version+1)
		}
		var err error
		if v, err = up(v); err != nil {
			return nil, Spec{}, fmt.Errorf("events: upcast %s v%d→v%d (event %s): %w", cur.Type, cur.Version, cur.Version+1, env.ID, err)
		}
		cur = next
	}
	return v, cur, nil
}

// Decode is [Registry.Decode] on [Default].
func Decode(env Envelope) (any, Spec, error) { return Default.Decode(env) }

// DecodeAs decodes env with r and asserts the latest-version payload is T.
func DecodeAs[T any](r *Registry, env Envelope) (T, error) {
	var zero T
	v, s, err := r.Decode(env)
	if err != nil {
		return zero, err
	}
	t, ok := v.(T)
	if !ok {
		return zero, fmt.Errorf("events: %s v%d decodes to %s, not %s", s.Type, s.Version, s.GoType, reflect.TypeFor[T]())
	}
	return t, nil
}
