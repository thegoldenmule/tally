// Package repoidentity selects existing repository IDs while capturing events.
package repoidentity

import (
	"context"

	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/repos"
	"github.com/thegoldenmule/tally/internal/runtime/gitmeta"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Catalog resolves physical roots against a snapshot of the repository catalog.
// Load it once per capture batch. Replay consumes only the selected IDs.
type Catalog struct {
	known    []model.Repo
	roots    map[string]string
	physical map[string]string
}

// New indexes the rows from repos.List, in catalog order.
func New(known []model.Repo) *Catalog {
	c := &Catalog{known: known, roots: make(map[string]string, len(known))}
	for _, r := range known {
		if r.Root != "" && (c.roots[r.Root] == "" || r.ID == model.RepoIDForRoot(r.Root)) {
			c.roots[r.Root] = r.ID
		}
	}
	return c
}

// Load reads the catalog. A memory-only event store has no projection handle.
func Load(ctx context.Context, q db.DBTX) (*Catalog, error) {
	if q == nil {
		return New(nil), nil
	}
	known, err := repos.List(ctx, q)
	if err != nil {
		return nil, err
	}
	return New(known), nil
}

// ID prefers the ID already bound to the physical root. reported, when set,
// is the spelling verified by the hook before the spool record was written.
func (c *Catalog) ID(root, reported, fallback string) string {
	if root == "" || fallback == "" {
		return fallback
	}
	if id := c.roots[root]; id != "" {
		return id
	}
	if id := c.roots[reported]; id != "" {
		c.roots[root] = id
		return id
	}
	// The first capture after upgrade may use the physical spelling directly
	// (or a linked worktree). Check live legacy roots only on a catalog miss.
	if c.physical == nil {
		c.physical = make(map[string]string)
		for _, r := range c.known {
			if p := gitmeta.CanonicalRoot(r.Root); p != "" && p != r.Root && c.physical[p] == "" {
				c.physical[p] = r.ID
			}
		}
	}
	if id := c.physical[root]; id != "" {
		return id
	}
	return fallback
}

// IDs keeps the checkout's own legacy ID available to checkout-scoped rules
// when Git metadata identifies a distinct main checkout.
func (c *Catalog) IDs(root, common, reported, repoID, checkoutID string) (string, string) {
	if common == "" {
		return c.ID(root, reported, repoID), checkoutID
	}
	return c.ID(common, "", repoID), c.ID(root, reported, checkoutID)
}
